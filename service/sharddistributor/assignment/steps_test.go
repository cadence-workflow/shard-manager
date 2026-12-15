package assignment

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNextStep(t *testing.T) {
	tests := []struct {
		name                string
		storedShards        map[string][]string
		plannedShards       map[string][]string
		staleExecutors      map[string]struct{}
		maxChangedExecutors int

		expectedWrittenShards     map[string][]string
		expectedExecutorsToDelete []string
	}{
		{
			name: "changes that fit are written, new executors get an assignment and empty stale executors are deleted",
			storedShards: map[string][]string{
				"exec-a":     {"shard-1"},
				"exec-stale": {"shard-2"},
			},
			plannedShards: map[string][]string{
				"exec-a":   {"shard-1", "shard-2"},
				"exec-new": nil,
			},
			staleExecutors:      map[string]struct{}{"exec-stale": {}},
			maxChangedExecutors: 3,

			expectedWrittenShards: map[string][]string{
				"exec-a":   {"shard-1", "shard-2"},
				"exec-new": nil,
			},
			expectedExecutorsToDelete: []string{"exec-stale"},
		},
		{
			// Only the move of shard-2 fits, and no executor in the plan serves it.
			name: "shards that no planned executor serves move first",
			storedShards: map[string][]string{
				"exec-a":        {"shard-1"},
				"exec-draining": {"shard-2"},
			},
			plannedShards: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
				"exec-c": {"shard-2"},
			},
			maxChangedExecutors: 2,

			expectedWrittenShards: map[string][]string{
				"exec-c":        {"shard-2"},
				"exec-draining": nil,
			},
		},
		{
			// The move takes the whole budget, so exec-new is not written yet.
			name: "a new executor without shards waits for budget left after the shard changes",
			storedShards: map[string][]string{
				"exec-a": {"shard-1"},
				"exec-b": nil,
			},
			plannedShards: map[string][]string{
				"exec-a":   nil,
				"exec-b":   {"shard-1"},
				"exec-new": nil,
			},
			maxChangedExecutors: 2,

			expectedWrittenShards: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
			},
		},
		{
			name: "a stale executor is deleted in the step that empties it",
			storedShards: map[string][]string{
				"exec-a":     nil,
				"exec-c":     {"shard-2"},
				"exec-d":     nil,
				"exec-stale": {"shard-1"},
			},
			plannedShards: map[string][]string{
				"exec-a": {"shard-1"},
				"exec-c": nil,
				"exec-d": {"shard-2"},
			},
			staleExecutors:      map[string]struct{}{"exec-stale": {}},
			maxChangedExecutors: 2,

			expectedWrittenShards: map[string][]string{
				"exec-a": {"shard-1"},
			},
			expectedExecutorsToDelete: []string{"exec-stale"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			storedDistribution := DistributionFromShardsByExecutor(tc.storedShards)
			plannedDistribution := DistributionFromShardsByExecutor(tc.plannedShards)

			step := nextStep(
				storedDistribution,
				plannedDistribution,
				tc.staleExecutors,
				tc.maxChangedExecutors,
			)

			assert.Equal(t, tc.expectedWrittenShards, writtenShards(step))
			assert.ElementsMatch(t, tc.expectedExecutorsToDelete, step.ExecutorsToDelete)
		})
	}
}

func TestNextStep_StaleExecutorKeepsTheShardsThatDoNotFit(t *testing.T) {
	storedDistribution := DistributionFromShardsByExecutor(map[string][]string{
		"exec-a":     nil,
		"exec-b":     nil,
		"exec-stale": {"shard-1", "shard-2"},
	})
	plannedDistribution := DistributionFromShardsByExecutor(map[string][]string{
		"exec-a": {"shard-1"},
		"exec-b": {"shard-2"},
	})
	staleExecutors := map[string]struct{}{"exec-stale": {}}
	maxChangedExecutors := 2

	step := nextStep(storedDistribution, plannedDistribution, staleExecutors, maxChangedExecutors)

	// Either move fits on its own, and the one that does not stays on the stale executor.
	assert.Empty(t, step.ExecutorsToDelete, "the stale executor still holds a shard")
	assert.Equal(t, 1, step.Distribution.ShardCountOf("exec-stale"))
	movedShards := step.Distribution.ShardCountOf("exec-a") + step.Distribution.ShardCountOf("exec-b")
	assert.Equal(t, 1, movedShards)
}

func TestSteps(t *testing.T) {
	// The stale executor holds four shards, and each move to an active executor changes two executors.
	storedDistribution := DistributionFromShardsByExecutor(map[string][]string{
		"exec-a":     nil,
		"exec-b":     nil,
		"exec-c":     nil,
		"exec-d":     nil,
		"exec-stale": {"shard-1", "shard-2", "shard-3", "shard-4"},
	})
	plannedShards := map[string][]string{
		"exec-a": {"shard-1"},
		"exec-b": {"shard-2"},
		"exec-c": {"shard-3"},
		"exec-d": {"shard-4"},
	}
	plannedDistribution := DistributionFromShardsByExecutor(plannedShards)
	staleExecutors := map[string]struct{}{"exec-stale": {}}
	maxChangedExecutors := 2

	steps := Steps(storedDistribution, plannedDistribution, staleExecutors, maxChangedExecutors)

	require.Len(t, steps, 4)
	var deletedExecutors []string
	for _, step := range steps {
		changedExecutors := len(step.ExecutorsToWrite) + len(step.ExecutorsToDelete)
		assert.LessOrEqual(t, changedExecutors, maxChangedExecutors, "every step should fit in one write")
		deletedExecutors = append(deletedExecutors, step.ExecutorsToDelete...)
	}
	// The last move empties the stale executor, which is already counted, so it is deleted in that step.
	assert.Equal(t, []string{"exec-stale"}, deletedExecutors)

	writtenDistribution := steps[len(steps)-1].Distribution
	for executorID, expectedShards := range plannedShards {
		assert.ElementsMatch(t, expectedShards, writtenDistribution.ShardsOf(executorID), "executor %s", executorID)
	}
}

func TestSteps_WritesExecutorsThePlanAdds(t *testing.T) {
	storedDistribution := DistributionFromShardsByExecutor(map[string][]string{"exec-a": {"shard-1"}})
	plannedDistribution := DistributionFromShardsByExecutor(map[string][]string{
		"exec-a":   {"shard-1"},
		"exec-new": nil,
	})

	steps := Steps(storedDistribution, plannedDistribution, nil, 10)

	require.Len(t, steps, 1)
	assert.Equal(t, []string{"exec-new"}, steps[0].ExecutorsToWrite, "the new executor should get an assigned state without shards")
	assert.Empty(t, steps[0].ExecutorsToDelete)
}

// writtenShards returns the sorted shards that the step writes for each executor it writes.
func writtenShards(step Step) map[string][]string {
	shardsByExecutor := make(map[string][]string, len(step.ExecutorsToWrite))
	for _, executorID := range step.ExecutorsToWrite {
		shardsByExecutor[executorID] = slices.Sorted(slices.Values(step.Distribution.ShardsOf(executorID)))
	}
	return shardsByExecutor
}
