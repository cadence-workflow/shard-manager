package process

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strconv"

	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/loadbalancer"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

type distributionPlan struct {
	distribution     *assignment.Distribution
	reassignedShards []string
}

func (p *namespaceProcessor) planDistribution(
	namespaceCfg config.Namespace,
	namespaceState *store.NamespaceState,
	storedDistribution *assignment.Distribution,
	assignableExecutors map[string]struct{},
	metricsLoopScope metrics.Scope,
) (distributionPlan, error) {
	assignableExecutorIDs := slices.Collect(maps.Keys(assignableExecutors))

	distribution := keepShardsOnAssignableExecutors(storedDistribution, namespaceCfg.ShardNum, assignableExecutors, namespaceState.DrainedShards)
	shardsWithoutOwner := findShardsWithoutOwner(distribution, namespaceCfg.ShardNum, namespaceState.DrainedShards)
	distribution = fillEmptyExecutors(distribution)
	roundRobinStart := rand.Intn(len(assignableExecutorIDs))
	distribution = reassignShards(distribution, shardsWithoutOwner, assignableExecutorIDs, roundRobinStart)

	loadBalanceMoves, err := loadbalancer.PlanRebalance(
		p.sdConfig,
		namespaceCfg.Name,
		namespaceState,
		distribution,
		p.timeSource.Now(),
		p.logger,
		metricsLoopScope,
	)
	if err != nil {
		return distributionPlan{}, fmt.Errorf("load balance: %w", err)
	}
	distribution, err = applyMoves(distribution, loadBalanceMoves)
	if err != nil {
		return distributionPlan{}, fmt.Errorf("apply load balance moves: %w", err)
	}

	plan := distributionPlan{
		distribution:     distribution,
		reassignedShards: shardsWithoutOwner,
	}
	return plan, nil
}

// keepShardsOnAssignableExecutors returns the stored shards whose owner is assignable. Every assignable
// executor is part of the returned distribution, also without shards.
func keepShardsOnAssignableExecutors(
	storedDistribution *assignment.Distribution,
	shardNum int64,
	assignableExecutors map[string]struct{},
	drainedShards map[string]struct{},
) *assignment.Distribution {
	keptDistribution := assignment.NewDistribution()
	for executorID := range assignableExecutors {
		keptDistribution.AddExecutor(executorID)
	}

	for _, shardID := range makeShards(shardNum) {
		if _, drained := drainedShards[shardID]; drained {
			continue
		}
		owner, hasOwner := storedDistribution.OwnerOf(shardID)
		_, ownerIsAssignable := assignableExecutors[owner]
		if hasOwner && ownerIsAssignable {
			keptDistribution.Assign(shardID, owner)
		}
	}
	return keptDistribution
}

func findShardsWithoutOwner(distribution *assignment.Distribution, shardNum int64, drainedShards map[string]struct{}) []string {
	var shardsWithoutOwner []string
	for _, shardID := range makeShards(shardNum) {
		if _, drained := drainedShards[shardID]; drained {
			continue
		}
		if _, hasOwner := distribution.OwnerOf(shardID); !hasOwner {
			shardsWithoutOwner = append(shardsWithoutOwner, shardID)
		}
	}
	return shardsWithoutOwner
}

// fillEmptyExecutors returns the distribution with shards taken from the executors that hold some and
// given to the executors that hold none, so a new executor gets a share without waiting for load
// balancing.
func fillEmptyExecutors(distribution *assignment.Distribution) *assignment.Distribution {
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
	// the same number of shards `minShardsCurrentlyAssigned`. We use the minimum so when steeling we don't have to worry about
	// steeling more shards that the executors have.
	// We then calculate the total number of assumed shards `minShardsCurrentlyAssigned * len(executorsWithShards)` and divide it by the
	// number of current executors. This gives us the number of shards per executor, thus the number of shards to assign to each of the
	// empty executors.
	numShardsToAssignEmptyExecutors := minShardsCurrentlyAssigned * len(executorsWithShards) / len(executors)

	shardsLeftToGiveByExecutor := make(map[string][]string, len(executorsWithShards))
	for _, executorID := range executorsWithShards {
		shardsLeftToGiveByExecutor[executorID] = distribution.ShardsOf(executorID)
	}

	stealRound := 0
	for i := 0; i < numShardsToAssignEmptyExecutors; i++ {
		for _, emptyExecutor := range emptyExecutors {
			executorToSteelFrom := executorsWithShards[stealRound%len(executorsWithShards)]
			stealRound++

			stolenShard := shardsLeftToGiveByExecutor[executorToSteelFrom][0]
			shardsLeftToGiveByExecutor[executorToSteelFrom] = shardsLeftToGiveByExecutor[executorToSteelFrom][1:]
			filledDistribution.Assign(stolenShard, emptyExecutor)
		}
	}
	return filledDistribution
}

// reassignShards returns the distribution with the shards handed out round robin to the assignable
// executors, starting at assignableExecutorIDs[roundRobinStart].
func reassignShards(
	distribution *assignment.Distribution,
	shardsToReassign []string,
	assignableExecutorIDs []string,
	roundRobinStart int,
) *assignment.Distribution {
	reassignedDistribution := distribution.Clone()
	for i, shardID := range shardsToReassign {
		executorID := assignableExecutorIDs[(roundRobinStart+i)%len(assignableExecutorIDs)]
		reassignedDistribution.Assign(shardID, executorID)
	}
	return reassignedDistribution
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

func makeShards(num int64) []string {
	shards := make([]string, num)
	for i := range num {
		shards[i] = strconv.FormatInt(i, 10)
	}
	return shards
}
