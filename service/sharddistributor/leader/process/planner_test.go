package process

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
)

func TestKeepAssignableShards(t *testing.T) {
	tests := []struct {
		name                string
		storedShards        map[string][]string
		shardNum            int64
		assignableExecutors map[string]struct{}
		drainedShards       map[string]struct{}

		expectedKeptShards       map[string][]string
		expectedShardsToReassign []string
	}{
		{
			name:                "assignable executors keep their shards and get unowned ones reassigned",
			storedShards:        map[string][]string{"exec-1": {"0"}},
			shardNum:            3,
			assignableExecutors: map[string]struct{}{"exec-1": {}, "exec-2": {}},

			expectedKeptShards:       map[string][]string{"exec-1": {"0"}, "exec-2": {}},
			expectedShardsToReassign: []string{"1", "2"},
		},
		{
			name:                "shards of an executor that is not assignable need a new owner",
			storedShards:        map[string][]string{"exec-1": {"0"}, "exec-draining": {"1"}},
			shardNum:            2,
			assignableExecutors: map[string]struct{}{"exec-1": {}},

			expectedKeptShards:       map[string][]string{"exec-1": {"0"}},
			expectedShardsToReassign: []string{"1"},
		},
		{
			name:                "drained shards are neither kept nor reassigned",
			storedShards:        map[string][]string{"exec-1": {"0", "1"}},
			shardNum:            3,
			assignableExecutors: map[string]struct{}{"exec-1": {}},
			drainedShards:       map[string]struct{}{"1": {}, "2": {}},

			expectedKeptShards: map[string][]string{"exec-1": {"0"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			storedDistribution := assignment.DistributionFromShardsByExecutor(tc.storedShards)

			keptDistribution, shardsToReassign := keepAssignableShards(storedDistribution, tc.shardNum, tc.assignableExecutors, tc.drainedShards)

			expectedKeptDistribution := assignment.DistributionFromShardsByExecutor(tc.expectedKeptShards)
			assert.Equal(t, expectedKeptDistribution, keptDistribution)
			assert.Equal(t, tc.expectedShardsToReassign, shardsToReassign)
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

func TestReassignShards(t *testing.T) {
	assignableExecutorIDs := []string{"exec-1", "exec-2", "exec-3"}
	shardsToReassign := []string{"0", "1", "2", "3"}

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

			reassignedDistribution := reassignShards(distribution, shardsToReassign, assignableExecutorIDs, tc.roundRobinStart)

			expectedReassignedDistribution := assignment.DistributionFromShardsByExecutor(tc.expectedShards)
			assert.Equal(t, expectedReassignedDistribution, reassignedDistribution)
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

func TestMakeShards(t *testing.T) {
	shards := makeShards(5)

	assert.Equal(t, []string{"0", "1", "2", "3", "4"}, shards)
}
