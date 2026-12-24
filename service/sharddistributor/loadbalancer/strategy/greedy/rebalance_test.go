package greedy

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/storetest"
)

const testNamespace = "test-namespace"

func testGreedyConfig() config.LoadBalancingGreedyConfig {
	return config.LoadBalancingGreedyConfig{
		PerShardCooldown: func(namespace string) time.Duration {
			return time.Minute
		},
		MoveBudgetProportion: func(namespace string) float64 {
			return 0.01
		},
		HysteresisUpperBand: func(namespace string) float64 {
			return 1.15
		},
		HysteresisLowerBand: func(namespace string) float64 {
			return 0.90
		},
		SevereImbalanceRatio: func(namespace string) float64 {
			return 1.3
		},
	}
}

func activeHeartbeat(now time.Time) store.HeartbeatState {
	return store.HeartbeatState{Status: types.ExecutorStatusACTIVE, LastHeartbeat: now}
}

// TestLoadBalance_Convergence verifies the balancer moves shards from an overloaded executor to an underloaded one.
func TestLoadBalance_Convergence(t *testing.T) {
	cfg := testGreedyConfig()

	execA, execB := "exec-A", "exec-B"
	now := time.Now().UTC()

	state := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now))
	for i := range 50 {
		state.WithShard(execA, fmt.Sprintf("A-%d", i), store.ShardStatistics{SmoothedLoad: 3.0, LastUpdateTime: now})
	}
	for i := range 50 {
		state.WithShard(execB, fmt.Sprintf("B-%d", i), store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now})
	}
	namespaceState := state.Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.NotEmpty(t, moves)
	applyMoves(t, distribution, moves)
	assert.Less(t, distribution.ShardCountOf(execA), 50, "Overloaded executor should shed shards")
	assert.Greater(t, distribution.ShardCountOf(execB), 50, "Underloaded executor should receive shards")
}

// TestLoadBalance_SkipsNonBeneficialHotShard verifies we skip hot shards that would not improve balance.
func TestLoadBalance_SkipsNonBeneficialHotShard(t *testing.T) {
	cfg := testGreedyConfig()

	execA, execB := "exec-A", "exec-B"
	now := time.Now().UTC()

	// ExecA is overloaded, ExecB is underloaded.
	// "hot" is very large, and moving it would not reduce squared imbalance (gap < shard load).
	// "warm" is smaller and should be selected instead because it provides a positive benefit.
	namespaceState := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now)).
		WithShard(execA, "hot", store.ShardStatistics{SmoothedLoad: 10, LastUpdateTime: now}).
		WithShard(execA, "warm", store.ShardStatistics{SmoothedLoad: 2, LastUpdateTime: now}).
		WithShard(execB, "b-1", store.ShardStatistics{SmoothedLoad: 3, LastUpdateTime: now}).
		Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.NotEmpty(t, moves)
	applyMoves(t, distribution, moves)
	assert.True(t, slices.Contains(distribution.ShardsOf(execB), "warm"))
	assert.False(t, slices.Contains(distribution.ShardsOf(execB), "hot"))
}

func TestFindBestShardForMove_MinimumLoad(t *testing.T) {
	now := time.Now().UTC()

	for _, test := range []struct {
		name      string
		load      float64
		wantFound bool
	}{
		{name: "below minimum", load: minShardSmoothedLoadForMove - 0.001, wantFound: false},
		{name: "at minimum", load: minShardSmoothedLoadForMove, wantFound: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const shardID = "shard"
			distribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
				"source":      {shardID},
				"destination": {},
			})
			shardStats := map[string]store.ShardStatistics{
				shardID: {SmoothedLoad: test.load, LastUpdateTime: now},
			}
			executorLoads := map[string]float64{
				"source":      1,
				"destination": 0,
			}

			candidate, found := findBestShardForMove(
				distribution,
				shardStats,
				"source",
				"destination",
				executorLoads,
				map[string]struct{}{},
				now,
				0,
			)

			assert.Equal(t, test.wantFound, found)
			if test.wantFound {
				assert.Equal(t, shardID, candidate.shardID)
				assert.Equal(t, test.load, candidate.smoothedLoad)
			} else {
				assert.Empty(t, candidate.shardID)
			}
		})
	}
}

// TestLoadBalance_NoMoveNeeded verifies the balancer does nothing when already within hysteresis bands.
func TestLoadBalance_NoMoveNeeded(t *testing.T) {
	cfg := testGreedyConfig()

	execA, execB := "exec-A", "exec-B"
	now := time.Now().UTC()

	state := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now))
	for i := range 51 {
		state.WithShard(execA, fmt.Sprintf("A-%d", i), store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now})
	}
	for i := range 49 {
		state.WithShard(execB, fmt.Sprintf("B-%d", i), store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now})
	}
	namespaceState := state.Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.Empty(t, moves)
	assert.Len(t, distribution.ShardsOf(execA), 51)
	assert.Len(t, distribution.ShardsOf(execB), 49)
}

// TestLoadBalance_SevereImbalance_AllowsMoveWithoutDestinations verifies severe imbalance can trigger a relaxed destination set.
func TestLoadBalance_SevereImbalance_AllowsMoveWithoutDestinations(t *testing.T) {
	cfg := testGreedyConfig()

	cfg.HysteresisLowerBand = func(namespace string) float64 {
		return 0.1 // make destinations strict
	}
	cfg.SevereImbalanceRatio = func(namespace string) float64 {
		return 2.0
	}

	execA, execB, execC, execD, execE := "exec-A", "exec-B", "exec-C", "exec-D", "exec-E"
	now := time.Now().UTC()

	state := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now)).
		WithExecutor(execC, activeHeartbeat(now)).
		WithExecutor(execD, activeHeartbeat(now)).
		WithExecutor(execE, activeHeartbeat(now)).
		WithShard(execB, "b-1", store.ShardStatistics{SmoothedLoad: 50, LastUpdateTime: now}).
		WithShard(execC, "c-1", store.ShardStatistics{SmoothedLoad: 50, LastUpdateTime: now}).
		WithShard(execD, "d-1", store.ShardStatistics{SmoothedLoad: 50, LastUpdateTime: now}).
		WithShard(execE, "e-1", store.ShardStatistics{SmoothedLoad: 50, LastUpdateTime: now})
	// Make execA very overloaded (100 shards * 10 load each = 1000).
	for i := range 100 {
		state.WithShard(execA, fmt.Sprintf("a-%d", i), store.ShardStatistics{SmoothedLoad: 10, LastUpdateTime: now})
	}
	namespaceState := state.Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	initialA := distribution.ShardCountOf(execA)
	initialOther := distribution.ShardCountOf(execB) + distribution.ShardCountOf(execC) + distribution.ShardCountOf(execD) + distribution.ShardCountOf(execE)
	expectedBudget := computeMoveBudget(len(namespaceState.ShardStats), cfg.MoveBudgetProportion(testNamespace))

	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.NotEmpty(t, moves)
	applyMoves(t, distribution, moves)

	assert.Len(t, distribution.ShardsOf(execA), initialA-expectedBudget, "execA should shed budgeted shards")
	totalOther := distribution.ShardCountOf(execB) + distribution.ShardCountOf(execC) + distribution.ShardCountOf(execD) + distribution.ShardCountOf(execE)
	assert.Equal(t, initialOther+expectedBudget, totalOther, "Destinations should gain budgeted shards")
}

// TestLoadBalance_NoDestinations_NotSevere verifies we do not relax destinations without severe imbalance.
func TestLoadBalance_NoDestinations_NotSevere(t *testing.T) {
	cfg := testGreedyConfig()

	cfg.HysteresisLowerBand = func(namespace string) float64 {
		return 0.1 // make destinations very strict
	}
	cfg.SevereImbalanceRatio = func(namespace string) float64 {
		return 10.0
	}

	execA, execB := "exec-A", "exec-B"
	now := time.Now().UTC()

	state := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now)).
		WithShard(execB, "b-1", store.ShardStatistics{SmoothedLoad: 50, LastUpdateTime: now})
	for i := range 10 {
		state.WithShard(execA, fmt.Sprintf("a-%d", i), store.ShardStatistics{SmoothedLoad: 10, LastUpdateTime: now})
	}
	namespaceState := state.Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.Empty(t, moves)
	assert.Len(t, distribution.ShardsOf(execA), 10)
	assert.Len(t, distribution.ShardsOf(execB), 1)
}

// TestLoadBalance_BudgetConstraint verifies the balancer respects the move budget per pass.
func TestLoadBalance_BudgetConstraint(t *testing.T) {
	cfg := testGreedyConfig()

	execA, execB, execC, execD := "exec-A", "exec-B", "exec-C", "exec-D"
	now := time.Now().UTC()

	state := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now)).
		WithExecutor(execC, activeHeartbeat(now)).
		WithExecutor(execD, activeHeartbeat(now))
	for i := range 50 {
		state.WithShard(execA, fmt.Sprintf("A-%d", i), store.ShardStatistics{SmoothedLoad: 2.0, LastUpdateTime: now})
	}
	for i := range 50 {
		state.WithShard(execB, fmt.Sprintf("B-%d", i), store.ShardStatistics{SmoothedLoad: 2.0, LastUpdateTime: now})
	}
	for i := range 50 {
		state.WithShard(execC, fmt.Sprintf("C-%d", i), store.ShardStatistics{SmoothedLoad: 2.0, LastUpdateTime: now})
	}
	for i := range 25 {
		state.WithShard(execD, fmt.Sprintf("D-%d", i), store.ShardStatistics{SmoothedLoad: 0.2, LastUpdateTime: now})
	}
	namespaceState := state.Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	totalShards := len(namespaceState.ShardStats)
	expectedBudget := computeMoveBudget(totalShards, cfg.MoveBudgetProportion(testNamespace))
	initialHot := distribution.ShardCountOf(execA) + distribution.ShardCountOf(execB) + distribution.ShardCountOf(execC)
	initialD := distribution.ShardCountOf(execD)
	expectedHotAfter := initialHot - expectedBudget
	expectedDAfter := initialD + expectedBudget

	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.NotEmpty(t, moves)
	applyMoves(t, distribution, moves)
	shardsOnA := distribution.ShardCountOf(execA)
	shardsOnB := distribution.ShardCountOf(execB)
	shardsOnC := distribution.ShardCountOf(execC)
	shardsOnD := distribution.ShardCountOf(execD)
	assert.Equal(t, expectedHotAfter, shardsOnA+shardsOnB+shardsOnC, "Hot executors should shed budgeted shards")
	assert.Equal(t, expectedDAfter, shardsOnD, "execD should gain budgeted shards")
}

// TestLoadBalance_MultiMovePerCycle verifies multiple moves can be planned within a single pass up to the budget.
func TestLoadBalance_MultiMovePerCycle(t *testing.T) {
	cfg := testGreedyConfig()
	reportedShardLoad := 0.6
	expectedMoveCount := 2

	execA, execB := "exec-A", "exec-B"
	initialExecAShardCount := 100
	initialExecBShardCount := 50
	now := time.Now().UTC()

	reportedShards := make(map[string]*types.ShardStatusReport)
	for i := range initialExecAShardCount {
		reportedShards[fmt.Sprintf("A-%d", i)] = &types.ShardStatusReport{ShardLoad: reportedShardLoad}
	}

	state := storetest.NewNamespaceState().
		WithExecutor(execA, store.HeartbeatState{Status: types.ExecutorStatusACTIVE, LastHeartbeat: now, ReportedShards: reportedShards}).
		WithExecutor(execB, activeHeartbeat(now))
	for i := range initialExecAShardCount {
		state.WithShard(execA, fmt.Sprintf("A-%d", i), store.ShardStatistics{SmoothedLoad: 2.0, LastUpdateTime: now})
	}
	for i := range initialExecBShardCount {
		state.WithShard(execB, fmt.Sprintf("B-%d", i), store.ShardStatistics{SmoothedLoad: 0.1, LastUpdateTime: now})
	}
	namespaceState := state.Build()

	totalShards := len(namespaceState.ShardStats)
	expectedBudget := computeMoveBudget(totalShards, cfg.MoveBudgetProportion(testNamespace))
	require.Equal(t, expectedMoveCount, expectedBudget)
	// The counter accepts int64, so the aggregated 1.2 reported load is emitted as 1.
	expectedMovedLoad := int64(float64(expectedMoveCount) * reportedShardLoad)

	ctrl := gomock.NewController(t)
	metricsScope := metrics.NewMockScope(ctrl)
	metricsScope.EXPECT().AddCounter(metrics.ShardDistributorAssignLoopLoadBasedMoves, int64(expectedMoveCount)).Times(1)
	metricsScope.EXPECT().AddCounter(metrics.ShardDistributorAssignLoopMovedShardLoad, expectedMovedLoad).Times(1)

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metricsScope)
	require.NoError(t, err)
	require.Len(t, moves, expectedMoveCount)
	applyMoves(t, distribution, moves)
	assert.Equal(t, initialExecAShardCount-expectedBudget, distribution.ShardCountOf(execA), "ExecA should shed budgeted shards")
	assert.Equal(t, initialExecBShardCount+expectedBudget, distribution.ShardCountOf(execB), "ExecB should gain budgeted shards")
}

// TestLoadBalance_PerShardCooldownSkipsHotShard verifies a recently moved hot shard is skipped due to cooldown.
func TestLoadBalance_PerShardCooldownSkipsHotShard(t *testing.T) {
	cfg := testGreedyConfig()

	execA, execB := "exec-A", "exec-B"
	now := time.Now().UTC()
	cooldown := cfg.PerShardCooldown(testNamespace)
	require.True(t, cooldown > 0, "PerShardCooldown should be configured")
	recentMove := now.Add(-cooldown / 2)

	// ExecA has two hot shards. Hottest was moved recently and should be skipped.
	namespaceState := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now)).
		WithShard(execA, "hot-1", store.ShardStatistics{SmoothedLoad: 10.0, LastUpdateTime: now, LastMoveTime: recentMove}).
		WithShard(execA, "hot-2", store.ShardStatistics{SmoothedLoad: 9.0, LastUpdateTime: now}).
		WithShard(execA, "a-1", store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now}).
		WithShard(execA, "a-2", store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now}).
		WithShard(execA, "a-3", store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now}).
		WithShard(execB, "b-1", store.ShardStatistics{SmoothedLoad: 0.1, LastUpdateTime: now}).
		WithShard(execB, "b-2", store.ShardStatistics{SmoothedLoad: 0.1, LastUpdateTime: now}).
		WithShard(execB, "b-3", store.ShardStatistics{SmoothedLoad: 0.1, LastUpdateTime: now}).
		WithShard(execB, "b-4", store.ShardStatistics{SmoothedLoad: 0.1, LastUpdateTime: now}).
		WithShard(execB, "b-5", store.ShardStatistics{SmoothedLoad: 0.1, LastUpdateTime: now}).
		Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.NotEmpty(t, moves)
	applyMoves(t, distribution, moves)
	assert.True(t, slices.Contains(distribution.ShardsOf(execB), "hot-2"), "eligible hot shard should move")
	assert.False(t, slices.Contains(distribution.ShardsOf(execB), "hot-1"), "recently moved shard should not move")
}

// TestLoadBalance_NoDestinations verifies no moves are made when no executor is eligible as a destination.
func TestLoadBalance_NoDestinations(t *testing.T) {
	cfg := testGreedyConfig()

	execA, execB, execC, execD, execE := "exec-A", "exec-B", "exec-C", "exec-D", "exec-E"
	now := time.Now().UTC()

	// Mean:	104
	// Upper:	119.6
	// Lower:	93.6
	namespaceState := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now)).
		WithExecutor(execC, activeHeartbeat(now)).
		WithExecutor(execD, activeHeartbeat(now)).
		WithExecutor(execE, activeHeartbeat(now)).
		WithShard(execA, "s1", store.ShardStatistics{SmoothedLoad: 120, LastUpdateTime: now}).
		WithShard(execB, "s2", store.ShardStatistics{SmoothedLoad: 100, LastUpdateTime: now}).
		WithShard(execC, "s3", store.ShardStatistics{SmoothedLoad: 100, LastUpdateTime: now}).
		WithShard(execD, "s4", store.ShardStatistics{SmoothedLoad: 100, LastUpdateTime: now}).
		WithShard(execE, "s5", store.ShardStatistics{SmoothedLoad: 100, LastUpdateTime: now}).
		Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.Empty(t, moves)
	assert.Equal(t, []string{"s1"}, distribution.ShardsOf(execA))
	assert.Equal(t, []string{"s2"}, distribution.ShardsOf(execB))
	assert.Equal(t, []string{"s3"}, distribution.ShardsOf(execC))
	assert.Equal(t, []string{"s4"}, distribution.ShardsOf(execD))
	assert.Equal(t, []string{"s5"}, distribution.ShardsOf(execE))
}

// TestLoadBalance_ExecutorRemovedFromDestination verifies destinations are removed once they cross the lower band.
func TestLoadBalance_ExecutorRemovedFromDestination(t *testing.T) {
	cfg := testGreedyConfig()

	execA, execB, execC, execF := "exec-A", "exec-B", "exec-C", "exec-F"
	now := time.Now().UTC()

	state := storetest.NewNamespaceState().
		WithExecutor(execA, activeHeartbeat(now)).
		WithExecutor(execB, activeHeartbeat(now)).
		WithExecutor(execC, activeHeartbeat(now)).
		WithExecutor(execF, activeHeartbeat(now)).
		WithShard(execA, "sa_1", store.ShardStatistics{SmoothedLoad: 70, LastUpdateTime: now}).
		WithShard(execA, "sa_2", store.ShardStatistics{SmoothedLoad: 70, LastUpdateTime: now}).
		WithShard(execB, "sb_1", store.ShardStatistics{SmoothedLoad: 50, LastUpdateTime: now}).
		WithShard(execC, "sc_1", store.ShardStatistics{SmoothedLoad: 70, LastUpdateTime: now}).
		WithShard(execC, "sc_2", store.ShardStatistics{SmoothedLoad: 70, LastUpdateTime: now})
	// Around mean load (within upper and lower bound).
	// Enough shards to make move budget 2.
	for i := range 108 {
		state.WithShard(execF, fmt.Sprintf("sf_%d", i), store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now})
	}
	namespaceState := state.Build()

	distribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	moves, err := PlanRebalance(cfg, testNamespace, namespaceState, distribution, now, log.NewNoop(), metrics.NoopScope)
	require.NoError(t, err)
	require.NotEmpty(t, moves)
	applyMoves(t, distribution, moves)

	shardsOnA := distribution.ShardCountOf(execA)
	shardsOnC := distribution.ShardCountOf(execC)

	// execB starts as the only destination. After receiving one hot shard it exceeds
	// the lower hysteresis band, so it should accept at most one shard this cycle.
	assert.Len(t, distribution.ShardsOf(execB), 2, "Destination execB should gain only one shard")

	// One of the hot sources (execA or execC) should lose a shard to execB.
	// With multi-move planning, the remaining hot source may move a shard to the
	// newly underloaded executor, so final counts are non-deterministic between A/C.
	assert.Equal(t, 3, shardsOnA+shardsOnC, "Exactly one shard should move from {A,C} to execB")
	assert.True(t, shardsOnA == 1 || shardsOnC == 1, "Either execA or execC should shed a shard")
	assert.False(t, shardsOnA == 1 && shardsOnC == 1, "Not both execA and execC should shed a shard without receiving one")

	assert.Len(t, distribution.ShardsOf(execF), 108, "Filler executor execF should be untouched")
}

func applyMoves(t *testing.T, distribution *assignment.Distribution, moves []assignment.Move) {
	t.Helper()

	for _, move := range moves {
		err := distribution.ApplyMove(move)
		require.NoError(t, err)
	}
}
