package planner

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strconv"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/loadbalancer"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

type Plan struct {
	Distribution         *assignment.Distribution
	ShardsThatHadNoOwner []string
}

type Planner struct {
	namespace  string
	shardIDs   []string
	sdConfig   *config.Config
	timeSource clock.TimeSource
	logger     log.Logger
}

func New(namespace string, shardNum int64, sdConfig *config.Config, timeSource clock.TimeSource, logger log.Logger) *Planner {
	return &Planner{
		namespace:  namespace,
		shardIDs:   allShardIDs(shardNum),
		sdConfig:   sdConfig,
		timeSource: timeSource,
		logger:     logger,
	}
}

func (p *Planner) Plan(
	namespaceState *store.NamespaceState,
	storedDistribution *assignment.Distribution,
	assignableExecutors map[string]struct{},
	metricsLoopScope metrics.Scope,
) (Plan, error) {
	assignableExecutorIDs := slices.Collect(maps.Keys(assignableExecutors))
	assignableShardIDs := withoutDrainedShards(p.shardIDs, namespaceState.DrainedShards)

	// Shards stay on executors that are assignable. Executors without shards get some from the others.
	plannedDistribution := keepShardsOnAssignableExecutors(storedDistribution, assignableShardIDs, assignableExecutors)
	plannedDistribution = stealShardsForEmptyExecutors(plannedDistribution)

	// Shards without an owner are distributed round robin.
	shardsWithoutOwner := findShardsWithoutOwner(plannedDistribution, assignableShardIDs)
	roundRobinStart := rand.Intn(len(assignableExecutorIDs))
	plannedDistribution = assignShardsWithoutOwner(plannedDistribution, shardsWithoutOwner, assignableExecutorIDs, roundRobinStart)

	loadBalanceMoves, err := loadbalancer.PlanRebalance(
		p.sdConfig,
		p.namespace,
		namespaceState,
		plannedDistribution,
		p.timeSource.Now(),
		p.logger,
		metricsLoopScope,
	)
	if err != nil {
		return Plan{}, fmt.Errorf("load balance: %w", err)
	}
	plannedDistribution, err = applyMoves(plannedDistribution, loadBalanceMoves)
	if err != nil {
		return Plan{}, fmt.Errorf("apply load balance moves: %w", err)
	}

	plan := Plan{
		Distribution:         plannedDistribution,
		ShardsThatHadNoOwner: shardsWithoutOwner,
	}
	return plan, nil
}

// keepShardsOnAssignableExecutors returns the stored shards whose owner is assignable. Every assignable
// executor is part of the returned distribution, also without shards.
func keepShardsOnAssignableExecutors(
	storedDistribution *assignment.Distribution,
	shardIDs []string,
	assignableExecutors map[string]struct{},
) *assignment.Distribution {
	keptDistribution := assignment.NewDistribution()
	for executorID := range assignableExecutors {
		keptDistribution.AddExecutor(executorID)
	}

	for _, shardID := range shardIDs {
		owner, hasOwner := storedDistribution.OwnerOf(shardID)
		_, ownerIsAssignable := assignableExecutors[owner]
		if hasOwner && ownerIsAssignable {
			keptDistribution.Assign(shardID, owner)
		}
	}
	return keptDistribution
}

func findShardsWithoutOwner(distribution *assignment.Distribution, shardIDs []string) []string {
	var shardsWithoutOwner []string
	for _, shardID := range shardIDs {
		if _, hasOwner := distribution.OwnerOf(shardID); !hasOwner {
			shardsWithoutOwner = append(shardsWithoutOwner, shardID)
		}
	}
	return shardsWithoutOwner
}

// stealShardsForEmptyExecutors returns the distribution with shards taken from the executors that hold
// some and given to the executors that hold none, so a new executor gets a share without waiting for
// load balancing.
func stealShardsForEmptyExecutors(distribution *assignment.Distribution) *assignment.Distribution {
	filledDistribution := distribution.Clone()

	executors := distribution.Executors()
	var emptyExecutors []string
	var executorsWithShards []string
	minShardsCurrentlyAssigned := 0
	for _, executorID := range executors {
		shardCount := distribution.ShardCountOf(executorID)
		if shardCount == 0 {
			emptyExecutors = append(emptyExecutors, executorID)
			continue
		}
		executorsWithShards = append(executorsWithShards, executorID)
		if minShardsCurrentlyAssigned == 0 || shardCount < minShardsCurrentlyAssigned {
			minShardsCurrentlyAssigned = shardCount
		}
	}

	// If there are no empty executors or no executors with shards, we don't need to do anything.
	if len(emptyExecutors) == 0 || len(executorsWithShards) == 0 {
		return filledDistribution
	}

	// We calculate the number of shards to assign each of the empty executors. The idea is to assume all current executors have
	// the same number of shards `minShardsCurrentlyAssigned`. We use the minimum so when stealing we don't have to worry about
	// stealing more shards that the executors have.
	// We then calculate the total number of assumed shards `minShardsCurrentlyAssigned * len(executorsWithShards)` and divide it by the
	// number of current executors. This gives us the number of shards per executor, thus the number of shards to assign to each of the
	// empty executors.
	shardsPerEmptyExecutor := minShardsCurrentlyAssigned * len(executorsWithShards) / len(executors)

	shardsLeftToGiveByExecutor := make(map[string][]string, len(executorsWithShards))
	for _, executorID := range executorsWithShards {
		shardsLeftToGiveByExecutor[executorID] = distribution.ShardsOf(executorID)
	}

	stealRound := 0
	for i := 0; i < shardsPerEmptyExecutor; i++ {
		for _, emptyExecutor := range emptyExecutors {
			executorToStealFrom := executorsWithShards[stealRound%len(executorsWithShards)]
			stealRound++

			stolenShard := shardsLeftToGiveByExecutor[executorToStealFrom][0]
			shardsLeftToGiveByExecutor[executorToStealFrom] = shardsLeftToGiveByExecutor[executorToStealFrom][1:]
			filledDistribution.Assign(stolenShard, emptyExecutor)
		}
	}
	return filledDistribution
}

// assignShardsWithoutOwner returns the distribution with the shards handed out round robin to the
// assignable executors, starting at assignableExecutorIDs[roundRobinStart].
func assignShardsWithoutOwner(
	distribution *assignment.Distribution,
	shardsWithoutOwner []string,
	assignableExecutorIDs []string,
	roundRobinStart int,
) *assignment.Distribution {
	assignedDistribution := distribution.Clone()
	for i, shardID := range shardsWithoutOwner {
		executorID := assignableExecutorIDs[(roundRobinStart+i)%len(assignableExecutorIDs)]
		assignedDistribution.Assign(shardID, executorID)
	}
	return assignedDistribution
}

func applyMoves(distribution *assignment.Distribution, moves []assignment.Move) (*assignment.Distribution, error) {
	movedDistribution := distribution.Clone()
	for _, move := range moves {
		if err := movedDistribution.ApplyMove(move); err != nil {
			return nil, err
		}
	}
	return movedDistribution, nil
}

func allShardIDs(shardNum int64) []string {
	shardIDs := make([]string, shardNum)
	for i := range shardNum {
		shardIDs[i] = strconv.FormatInt(i, 10)
	}
	return shardIDs
}

func withoutDrainedShards(shardIDs []string, drainedShards map[string]struct{}) []string {
	assignableShardIDs := make([]string, 0, len(shardIDs))
	for _, shardID := range shardIDs {
		if _, drained := drainedShards[shardID]; !drained {
			assignableShardIDs = append(assignableShardIDs, shardID)
		}
	}
	return assignableShardIDs
}
