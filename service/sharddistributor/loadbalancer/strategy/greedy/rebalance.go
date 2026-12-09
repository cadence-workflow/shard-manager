package greedy

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

const minShardSmoothedLoadForMove = 0.01

type moveCandidate struct {
	shardID      string
	smoothedLoad float64
	from         string
	to           string
}

// PlanRebalance returns shard moves that balance the load of the distribution. It does not change the
// distribution.
func PlanRebalance(
	cfg config.LoadBalancingGreedyConfig,
	namespace string,
	namespaceState *store.NamespaceState,
	distribution *assignment.Distribution,
	now time.Time,
	logger log.Logger,
	metricsScope metrics.Scope,
) ([]assignment.Move, error) {
	now = now.UTC()
	workingDistribution := distribution.Clone()
	loads, meanLoad, ok := computeExecutorLoads(workingDistribution, namespaceState)
	if !ok {
		return nil, nil
	}

	moveBudget := computeMoveBudget(distribution.AssignedShardCount(), cfg.MoveBudgetProportion(namespace))
	if moveBudget <= 0 {
		return nil, nil
	}
	moves := make([]assignment.Move, 0, moveBudget)
	movedShards := make(map[string]struct{})
	movedReportedLoad := 0.0

	// Plan multiple moves per cycle (within budget), recomputing eligibility after each move.
	// Stop early once sources/destinations are empty, i.e. imbalance is within hysteresis bands.
	for moveBudget > 0 {
		candidate, moved, err := planAndApplyNextMove(cfg, namespace, namespaceState, workingDistribution, loads, meanLoad, movedShards, now)
		if err != nil {
			return nil, err
		}
		if !moved {
			break
		}

		move := assignment.Move{
			ShardID: candidate.shardID,
			From:    candidate.from,
			To:      candidate.to,
		}
		moves = append(moves, move)
		logGreedyMove(logger, loads, move, candidate.smoothedLoad)
		sourceExecutor := namespaceState.Executors[move.From]
		movedShardReport := sourceExecutor.ReportedShards[move.ShardID]
		if movedShardReport != nil {
			movedReportedLoad += movedShardReport.ShardLoad
		}
		moveBudget--
	}
	if len(moves) > 0 && metricsScope != nil {
		metricsScope.AddCounter(metrics.ShardDistributorAssignLoopLoadBasedMoves, int64(len(moves)))
		metricsScope.AddCounter(metrics.ShardDistributorAssignLoopMovedShardLoad, int64(movedReportedLoad))
	}
	return moves, nil
}

func computeExecutorLoads(distribution *assignment.Distribution, state *store.NamespaceState) (map[string]float64, float64, bool) {
	executorIDs := distribution.Executors()
	if len(executorIDs) == 0 {
		return nil, 0, false
	}

	averageMeasured := averageMeasuredShardLoad(distribution, state.ShardStats)
	loads := make(map[string]float64, len(executorIDs))
	total := 0.0
	for _, executorID := range executorIDs {
		loads[executorID] = 0
		for _, shardID := range distribution.ShardsOf(executorID) {
			load := effectiveShardLoad(shardID, state.ShardStats, averageMeasured)
			loads[executorID] += load
			total += load
		}
	}

	mean := total / float64(len(executorIDs))
	return loads, mean, true
}

func computeMoveBudget(totalShards int, proportion float64) int {
	if totalShards <= 0 || proportion <= 0 {
		return 0
	}
	return int(math.Ceil(proportion * float64(totalShards)))
}

// planAndApplyNextMove attempts to plan one beneficial move and applies it to
// the in-memory working assignments, executor loads, and moved-shard set. It
// returns moved=false when no eligible move is available and the caller should
// stop the rebalance pass.
func planAndApplyNextMove(
	cfg config.LoadBalancingGreedyConfig,
	namespace string,
	namespaceState *store.NamespaceState,
	workingDistribution *assignment.Distribution,
	loads map[string]float64,
	meanLoad float64,
	movedShards map[string]struct{},
	now time.Time,
) (moveCandidate, bool, error) {
	sourceExecutors, destinationExecutors := classifySourcesAndDestinations(
		loads,
		namespaceState,
		meanLoad,
		cfg.HysteresisUpperBand(namespace),
		cfg.HysteresisLowerBand(namespace),
	)
	if len(sourceExecutors) == 0 {
		return moveCandidate{}, false, nil
	}

	destinationExecutor, ok := selectDestinationExecutor(
		destinationExecutors,
		workingDistribution,
		namespaceState,
		loads,
		meanLoad,
		cfg.SevereImbalanceRatio(namespace),
	)
	if !ok {
		return moveCandidate{}, false, nil
	}

	candidate, found := findNextMoveCandidate(
		sourceExecutors,
		destinationExecutor,
		workingDistribution,
		namespaceState.ShardStats,
		loads,
		movedShards,
		now,
		cfg.PerShardCooldown(namespace),
	)
	if !found {
		return moveCandidate{}, false, nil
	}

	move := assignment.Move{ShardID: candidate.shardID, From: candidate.from, To: candidate.to}
	if err := workingDistribution.ApplyMove(move); err != nil {
		return moveCandidate{}, false, err
	}

	movedShards[candidate.shardID] = struct{}{}
	updateExecutorLoadsAfterMove(candidate.from, candidate.to, loads, candidate.smoothedLoad)

	return candidate, true, nil
}

// selectDestinationExecutor picks the least-loaded destination executor. If
// there are no destination executors, it falls back to all assignable executors
// only when the namespace is severely imbalanced.
func selectDestinationExecutor(
	destinationExecutors []string,
	workingDistribution *assignment.Distribution,
	namespaceState *store.NamespaceState,
	loads map[string]float64,
	meanLoad float64,
	severeImbalanceRatio float64,
) (string, bool) {
	if len(destinationExecutors) == 0 {
		if !isSevereImbalance(loads, meanLoad, severeImbalanceRatio) {
			return "", false
		}
		executorIDs := workingDistribution.Executors()
		allAssignableExecutors := make([]string, 0, len(executorIDs))
		for _, executorID := range executorIDs {
			if isAssignable(namespaceState, executorID) {
				allAssignableExecutors = append(allAssignableExecutors, executorID)
			}
		}
		if len(allAssignableExecutors) == 0 {
			return "", false
		}
		destinationExecutors = allAssignableExecutors
	}

	return findBestDestination(destinationExecutors, loads)
}

// findNextMoveCandidate searches sources by descending load and returns the
// first eligible source/shard pair for the destination.
func findNextMoveCandidate(
	sourceExecutors []string,
	destinationExecutor string,
	workingDistribution *assignment.Distribution,
	shardStats map[string]store.ShardStatistics,
	loads map[string]float64,
	movedShards map[string]struct{},
	now time.Time,
	perShardCooldown time.Duration,
) (moveCandidate, bool) {
	sortByDescendingLoad(sourceExecutors, loads)
	for _, sourceExecutor := range sourceExecutors {
		if sourceExecutor == destinationExecutor {
			continue
		}
		candidate, found := findBestShardForMove(
			workingDistribution,
			shardStats,
			sourceExecutor,
			destinationExecutor,
			loads,
			movedShards,
			now,
			perShardCooldown,
		)
		if !found {
			// No eligible shard for this source+destination (cooldown, or no beneficial move), try the next source.
			continue
		}

		return candidate, true
	}

	return moveCandidate{}, false
}

func classifySourcesAndDestinations(
	executorLoads map[string]float64,
	state *store.NamespaceState,
	meanLoad float64,
	upperBand float64,
	lowerBand float64,
) ([]string, []string) {
	sources := make([]string, 0)
	destinations := make([]string, 0)

	for executorID, load := range executorLoads {
		// Intentionally allow DRAINING executors as sources so they can shed shards.
		// Staleness is already filtered out of executorLoads by the caller, so it
		// does not need to be re-checked here.
		switch {
		case load > meanLoad*upperBand:
			sources = append(sources, executorID)
		case load < meanLoad*lowerBand && isAssignable(state, executorID):
			destinations = append(destinations, executorID)
		}
	}

	return sources, destinations
}

func isAssignable(state *store.NamespaceState, executorID string) bool {
	executor, ok := state.Executor(executorID)
	return ok && executor.IsAssignable(nil)
}

func isSevereImbalance(executorLoads map[string]float64, meanLoad, severeImbalanceRatio float64) bool {
	if meanLoad <= 0 || severeImbalanceRatio <= 0 {
		return false
	}

	maxLoad := 0.0
	for _, load := range executorLoads {
		if load > maxLoad {
			maxLoad = load
		}
	}
	return maxLoad/meanLoad >= severeImbalanceRatio
}

func findBestDestination(destinationExecutors []string, executorLoads map[string]float64) (string, bool) {
	minExecutor := ""
	found := false
	var minLoad float64
	for _, executor := range destinationExecutors {
		load := executorLoads[executor]
		if !found || load < minLoad {
			minLoad = load
			minExecutor = executor
			found = true
		}
	}
	return minExecutor, found
}

func sortByDescendingLoad(executors []string, executorLoads map[string]float64) {
	slices.SortFunc(executors, func(a, b string) int {
		return cmp.Compare(executorLoads[b], executorLoads[a])
	})
}

func findBestShardForMove(
	workingDistribution *assignment.Distribution,
	shardStats map[string]store.ShardStatistics,
	source string,
	destination string,
	executorLoads map[string]float64,
	movedShards map[string]struct{},
	now time.Time,
	perShardCooldown time.Duration,
) (moveCandidate, bool) {
	sourceLoad := executorLoads[source]
	destLoad := executorLoads[destination]

	var bestCandidate moveCandidate
	bestBenefit := 0.0
	for _, shard := range workingDistribution.ShardsOf(source) {
		if _, ok := movedShards[shard]; ok {
			continue
		}

		stats, ok := shardStats[shard]
		if !ok || !hasSmoothedLoadUpdate(stats) {
			continue
		}
		if perShardCooldown > 0 && !stats.LastMoveTime.IsZero() && now.Sub(stats.LastMoveTime) < perShardCooldown {
			continue
		}

		load := stats.SmoothedLoad
		if load < minShardSmoothedLoadForMove {
			continue
		}

		benefit := computeBenefitOfMove(sourceLoad, destLoad, load)
		if benefit <= 0 {
			continue
		}
		if benefit > bestBenefit {
			bestBenefit = benefit
			bestCandidate = moveCandidate{
				shardID:      shard,
				smoothedLoad: load,
				from:         source,
				to:           destination,
			}
		}
	}

	return bestCandidate, bestCandidate.shardID != ""
}

// computeBenefitOfMove returns the reduction in squared executor load from
// moving shardLoad from source to destination. Positive values mean the move
// improves balance between the two executors.
func computeBenefitOfMove(sourceLoad, destLoad, shardLoad float64) float64 {
	squaredLoadBeforeMove := sourceLoad*sourceLoad + destLoad*destLoad
	afterSourceLoad := sourceLoad - shardLoad
	afterDestLoad := destLoad + shardLoad
	squaredLoadAfterMove := afterSourceLoad*afterSourceLoad + afterDestLoad*afterDestLoad
	return squaredLoadBeforeMove - squaredLoadAfterMove
}

func updateExecutorLoadsAfterMove(
	source string,
	destination string,
	executorLoads map[string]float64,
	shardLoad float64,
) {
	executorLoads[source] -= shardLoad
	executorLoads[destination] += shardLoad
}

func logGreedyMove(logger log.Logger, loads map[string]float64, move assignment.Move, shardLoad float64) {
	sourceLoadBefore := loads[move.From] + shardLoad
	destinationLoadBefore := loads[move.To] - shardLoad
	logger.Info("Greedy load-based shard move",
		tag.ShardKey(move.ShardID),
		tag.ShardExecutor(move.From),
		tag.Dynamic("destination_executor", move.To),
		tag.ShardLoad(fmt.Sprintf("%f", shardLoad)),
		tag.Dynamic("source_executor_load_before", sourceLoadBefore),
		tag.Dynamic("destination_executor_load_before", destinationLoadBefore),
	)
}
