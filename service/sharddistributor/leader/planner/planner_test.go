package planner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestPlan(t *testing.T) {
	namespace := "test-ns"
	shardNum := int64(4)

	keptShardID := "0"
	drainedShardID := "1"
	staleExecutorShardIDs := []string{"2", "3"}

	keptExecutorID := "exec-kept"
	newExecutorID := "exec-new"
	staleExecutorID := "exec-stale"

	storedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
		keptExecutorID:  {keptShardID, drainedShardID},
		staleExecutorID: staleExecutorShardIDs,
	})
	assignableExecutors := map[string]struct{}{keptExecutorID: {}, newExecutorID: {}}
	namespaceState := &store.NamespaceState{
		AssignmentState: store.AssignmentState{
			DrainedShards: map[string]struct{}{drainedShardID: {}},
		},
	}

	t.Run("keeps assignable owners, drops drained shards and hands out shards without an owner", func(t *testing.T) {
		planner := New(namespace, shardNum, naiveLoadBalancingConfig(), clock.NewMockedTimeSource(), testlogger.New(t))

		plan, err := planner.Plan(namespaceState, storedDistribution, assignableExecutors, metrics.NoopScope)
		require.NoError(t, err)

		assert.Equal(t, staleExecutorShardIDs, plan.ReassignedShards)

		keptShardOwner, _ := plan.Distribution.OwnerOf(keptShardID)
		assert.Equal(t, keptExecutorID, keptShardOwner, "a shard on an assignable executor should keep its owner")
		_, drainedShardHasOwner := plan.Distribution.OwnerOf(drainedShardID)
		assert.False(t, drainedShardHasOwner, "a drained shard should not be assigned")
		assert.False(t, plan.Distribution.HasExecutor(staleExecutorID), "a stale executor should not be in the plan")
		// Round robin hands one of the two shards without an owner to each executor, whatever the start.
		assert.Equal(t, 2, plan.Distribution.ShardCountOf(keptExecutorID))
		assert.Equal(t, 1, plan.Distribution.ShardCountOf(newExecutorID))

		assert.ElementsMatch(t, staleExecutorShardIDs, storedDistribution.ShardsOf(staleExecutorID), "the stored distribution should not change")
	})

	t.Run("an unsupported load balancing mode fails", func(t *testing.T) {
		sdConfig := &config.Config{
			LoadBalancingMode: func(namespace string) string { return config.LoadBalancingModeINVALID },
		}
		planner := New(namespace, shardNum, sdConfig, clock.NewMockedTimeSource(), testlogger.New(t))

		_, err := planner.Plan(namespaceState, storedDistribution, assignableExecutors, metrics.NoopScope)
		assert.ErrorContains(t, err, "load balance: unsupported load balancing mode")
	})
}

func TestKeepShardsOnAssignableExecutors(t *testing.T) {
	tests := []struct {
		name                string
		storedShards        map[string][]string
		shardIDs            []string
		assignableExecutors map[string]struct{}
		drainedShards       map[string]struct{}

		expectedKeptShards map[string][]string
	}{
		{
			name:                "assignable executors keep their shards, also the ones without shards",
			storedShards:        map[string][]string{"exec-1": {"0"}},
			shardIDs:            []string{"0", "1", "2"},
			assignableExecutors: map[string]struct{}{"exec-1": {}, "exec-2": {}},

			expectedKeptShards: map[string][]string{"exec-1": {"0"}, "exec-2": {}},
		},
		{
			name:                "shards of an executor that is not assignable are not kept",
			storedShards:        map[string][]string{"exec-1": {"0"}, "exec-draining": {"1"}},
			shardIDs:            []string{"0", "1"},
			assignableExecutors: map[string]struct{}{"exec-1": {}},

			expectedKeptShards: map[string][]string{"exec-1": {"0"}},
		},
		{
			name:                "drained shards are not kept",
			storedShards:        map[string][]string{"exec-1": {"0", "1"}},
			shardIDs:            []string{"0", "1"},
			assignableExecutors: map[string]struct{}{"exec-1": {}},
			drainedShards:       map[string]struct{}{"1": {}},

			expectedKeptShards: map[string][]string{"exec-1": {"0"}},
		},
		{
			name:                "shards that are not in the shard IDs are not kept",
			storedShards:        map[string][]string{"exec-1": {"0", "5"}},
			shardIDs:            []string{"0", "1"},
			assignableExecutors: map[string]struct{}{"exec-1": {}},

			expectedKeptShards: map[string][]string{"exec-1": {"0"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			storedDistribution := assignment.DistributionFromShardsByExecutor(tc.storedShards)

			keptDistribution := keepShardsOnAssignableExecutors(storedDistribution, tc.shardIDs, tc.assignableExecutors, tc.drainedShards)

			expectedKeptDistribution := assignment.DistributionFromShardsByExecutor(tc.expectedKeptShards)
			assert.Equal(t, expectedKeptDistribution, keptDistribution)
		})
	}
}

func TestFindShardsWithoutOwner(t *testing.T) {
	tests := []struct {
		name          string
		shards        map[string][]string
		shardIDs      []string
		drainedShards map[string]struct{}

		expectedShardsWithoutOwner []string
	}{
		{
			name:                       "shards no executor holds have no owner",
			shards:                     map[string][]string{"exec-1": {"0"}, "exec-2": {}},
			shardIDs:                   []string{"0", "1", "2"},
			expectedShardsWithoutOwner: []string{"1", "2"},
		},
		{
			name:                       "drained shards are left out",
			shards:                     map[string][]string{"exec-1": {"0"}},
			shardIDs:                   []string{"0", "1", "2"},
			drainedShards:              map[string]struct{}{"1": {}},
			expectedShardsWithoutOwner: []string{"2"},
		},
		{
			name:                       "every shard has an owner",
			shards:                     map[string][]string{"exec-1": {"0", "1"}},
			shardIDs:                   []string{"0", "1"},
			expectedShardsWithoutOwner: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			distribution := assignment.DistributionFromShardsByExecutor(tc.shards)

			shardsWithoutOwner := findShardsWithoutOwner(distribution, tc.shardIDs, tc.drainedShards)

			assert.Equal(t, tc.expectedShardsWithoutOwner, shardsWithoutOwner)
		})
	}
}

func TestFillEmptyExecutors(t *testing.T) {
	cases := []struct {
		name                           string
		shardsByExecutor               map[string][]string
		expectedShardsPerEmptyExecutor int
	}{
		{
			name:             "no executors",
			shardsByExecutor: map[string][]string{},
		},
		{
			name: "no empty executors",
			shardsByExecutor: map[string][]string{
				"exec-1": {"shard-1", "shard-2", "shard-3", "shard-4", "shard-5", "shard-6"},
				"exec-2": {"shard-7", "shard-8"},
			},
		},
		{
			name: "empty executor",
			shardsByExecutor: map[string][]string{
				"exec-1": {"shard-1", "shard-2", "shard-3", "shard-4", "shard-5", "shard-6"},
				"exec-2": {"shard-7", "shard-8", "shard-9", "shard-10"},
				"exec-3": {},
			},
			expectedShardsPerEmptyExecutor: 2,
		},
		{
			name:                           "all empty executors",
			shardsByExecutor:               map[string][]string{"exec-1": {}, "exec-2": {}, "exec-3": {}},
			expectedShardsPerEmptyExecutor: 0,
		},
		{
			name: "multiple empty executors",
			shardsByExecutor: map[string][]string{
				"exec-1": {"shard-1", "shard-2", "shard-3", "shard-4", "shard-5", "shard-6", "shard-7", "shard-8", "shard-9", "shard-10"},
				"exec-2": {"shard-11", "shard-12", "shard-13", "shard-14", "shard-15", "shard-16", "shard-17"},
				"exec-3": {"shard-18", "shard-19", "shard-20", "shard-21", "shard-22", "shard-23", "shard-24"},
				"exec-4": {},
				"exec-5": {},
			},
			expectedShardsPerEmptyExecutor: 4,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			distribution := assignment.DistributionFromShardsByExecutor(c.shardsByExecutor)
			originalDistribution := distribution.Clone()

			filledDistribution := fillEmptyExecutors(distribution)

			for executorID, originalShards := range c.shardsByExecutor {
				if len(originalShards) == 0 {
					assert.Equal(t, c.expectedShardsPerEmptyExecutor, filledDistribution.ShardCountOf(executorID), "empty executor %s should get its share", executorID)
				} else {
					assert.LessOrEqual(t, filledDistribution.ShardCountOf(executorID), len(originalShards), "executor %s should only give shards away", executorID)
				}
			}
			assert.Equal(t, originalDistribution.AssignedShardCount(), filledDistribution.AssignedShardCount(), "every shard should keep an owner")
			assert.Equal(t, originalDistribution, distribution, "the given distribution should not change")
		})
	}
}

func TestAssignShardsWithoutOwner(t *testing.T) {
	assignableExecutorIDs := []string{"exec-1", "exec-2", "exec-3"}
	shardsWithoutOwner := []string{"0", "1", "2", "3"}

	tests := []struct {
		name            string
		roundRobinStart int
		expectedShards  map[string][]string
	}{
		{
			name:            "starts at the first executor",
			roundRobinStart: 0,
			expectedShards:  map[string][]string{"exec-1": {"0", "3"}, "exec-2": {"1"}, "exec-3": {"2"}},
		},
		{
			name:            "starts at the last executor and wraps around",
			roundRobinStart: 2,
			expectedShards:  map[string][]string{"exec-1": {"1"}, "exec-2": {"2"}, "exec-3": {"0", "3"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			distribution := assignment.DistributionFromShardsByExecutor(map[string][]string{"exec-1": {}, "exec-2": {}, "exec-3": {}})

			assignedDistribution := assignShardsWithoutOwner(distribution, shardsWithoutOwner, assignableExecutorIDs, tc.roundRobinStart)

			expectedDistribution := assignment.DistributionFromShardsByExecutor(tc.expectedShards)
			assert.Equal(t, expectedDistribution, assignedDistribution)
			assert.Zero(t, distribution.AssignedShardCount(), "the given distribution should not change")
		})
	}
}

func TestApplyMoves(t *testing.T) {
	t.Run("applies the moves in order", func(t *testing.T) {
		distribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
			"exec-a": {"shard-1", "shard-2"},
			"exec-b": {"shard-3", "shard-4"},
		})
		originalDistribution := distribution.Clone()
		moves := []assignment.Move{
			{ShardID: "shard-1", From: "exec-a", To: "exec-b"},
			{ShardID: "shard-3", From: "exec-b", To: "exec-a"},
		}

		movedDistribution, err := applyMoves(distribution, moves)

		require.NoError(t, err)
		expectedMovedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
			"exec-a": {"shard-2", "shard-3"},
			"exec-b": {"shard-1", "shard-4"},
		})
		assert.Equal(t, expectedMovedDistribution, movedDistribution)
		assert.Equal(t, originalDistribution, distribution, "the given distribution should not change")
	})

	t.Run("shard not found in source returns error", func(t *testing.T) {
		distribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
			"exec-a": {"shard-1"},
			"exec-b": {"shard-2"},
		})
		missingShardMove := assignment.Move{ShardID: "shard-missing", From: "exec-a", To: "exec-b"}

		_, err := applyMoves(distribution, []assignment.Move{missingShardMove})

		assert.ErrorContains(t, err, "shard shard-missing not found in source executor exec-a")
	})
}

func TestAllShardIDs(t *testing.T) {
	shardIDs := allShardIDs(5)

	assert.Equal(t, []string{"0", "1", "2", "3", "4"}, shardIDs)
}

// naiveLoadBalancingConfig plans no moves when no executor reports a load.
func naiveLoadBalancingConfig() *config.Config {
	return &config.Config{
		LoadBalancingMode: func(namespace string) string { return config.LoadBalancingModeNAIVE },
		LoadBalancingNaive: config.LoadBalancingNaiveConfig{
			MaxDeviation: func(namespace string) float64 { return 2.0 },
		},
	}
}
