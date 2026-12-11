package process

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
)

func TestNextAssignmentStep(t *testing.T) {
	tests := []struct {
		name                string
		storedShards        map[string][]string
		plannedShards       map[string][]string
		executorsToRewrite  map[string]struct{}
		staleExecutors      map[string]struct{}
		maxChangedExecutors int

		expectedWrittenShards       map[string][]string
		expectedExecutorsToDelete   []string
		expectedSkippedShardChanges int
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
			executorsToRewrite:  map[string]struct{}{"exec-new": {}},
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
			expectedSkippedShardChanges: 1,
		},
		{
			// The move touches two executors, so storage stays as it is.
			name: "a move is skipped when it needs more executors than the limit",
			storedShards: map[string][]string{
				"exec-a": {"shard-1"},
				"exec-b": nil,
			},
			plannedShards: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
			},
			maxChangedExecutors: 1,

			expectedWrittenShards:       map[string][]string{},
			expectedSkippedShardChanges: 1,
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
			executorsToRewrite:  map[string]struct{}{"exec-new": {}},
			maxChangedExecutors: 2,

			expectedWrittenShards: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
			},
		},
		{
			name: "a stale executor is deleted in the round that empties it",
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
			expectedExecutorsToDelete:   []string{"exec-stale"},
			expectedSkippedShardChanges: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			storedDistribution := assignment.DistributionFromShardsByExecutor(tc.storedShards)
			plannedDistribution := assignment.DistributionFromShardsByExecutor(tc.plannedShards)

			step, skippedShardChanges := nextAssignmentStep(
				storedDistribution,
				plannedDistribution,
				tc.executorsToRewrite,
				tc.staleExecutors,
				tc.maxChangedExecutors,
			)

			assert.Equal(t, tc.expectedWrittenShards, writtenShards(step))
			assert.ElementsMatch(t, tc.expectedExecutorsToDelete, step.executorsToDelete)
			assert.Equal(t, tc.expectedSkippedShardChanges, skippedShardChanges)
		})
	}
}

func TestNextAssignmentStep_StaleExecutorKeepsTheShardsThatDoNotFit(t *testing.T) {
	storedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
		"exec-a":     nil,
		"exec-b":     nil,
		"exec-stale": {"shard-1", "shard-2"},
	})
	plannedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
		"exec-a": {"shard-1"},
		"exec-b": {"shard-2"},
	})
	staleExecutors := map[string]struct{}{"exec-stale": {}}
	maxChangedExecutors := 2

	step, skippedShardChanges := nextAssignmentStep(storedDistribution, plannedDistribution, nil, staleExecutors, maxChangedExecutors)

	// Either move fits on its own, and the one that does not stays on the stale executor.
	assert.Equal(t, 1, skippedShardChanges)
	assert.Empty(t, step.executorsToDelete, "the stale executor still holds a shard")
	assert.Equal(t, 1, step.distribution.ShardCountOf("exec-stale"))
	movedShards := step.distribution.ShardCountOf("exec-a") + step.distribution.ShardCountOf("exec-b")
	assert.Equal(t, 1, movedShards)
}

func TestSplitIntoSteps(t *testing.T) {
	// The stale executor holds four shards, and each move to an active executor changes two executors.
	storedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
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
	plannedDistribution := assignment.DistributionFromShardsByExecutor(plannedShards)
	staleExecutors := map[string]struct{}{"exec-stale": {}}

	t.Run("steps that each fit in one write cover the whole plan", func(t *testing.T) {
		maxChangedExecutors := 2

		steps, err := splitIntoSteps(storedDistribution, plannedDistribution, nil, staleExecutors, maxChangedExecutors)
		require.NoError(t, err)

		require.Len(t, steps, 4)
		var deletedExecutors []string
		for _, step := range steps {
			changedExecutors := len(step.executorsToWrite) + len(step.executorsToDelete)
			assert.LessOrEqual(t, changedExecutors, maxChangedExecutors, "every step should fit in one write")
			deletedExecutors = append(deletedExecutors, step.executorsToDelete...)
		}
		// The last move empties the stale executor, which is already counted, so it is deleted in that step.
		assert.Equal(t, []string{"exec-stale"}, deletedExecutors)

		writtenDistribution := steps[len(steps)-1].distribution
		for executorID, expectedShards := range plannedShards {
			assert.ElementsMatch(t, expectedShards, writtenDistribution.ShardsOf(executorID), "executor %s", executorID)
		}
	})

	t.Run("a move that needs more executors than one write allows fails", func(t *testing.T) {
		maxChangedExecutors := 1

		_, err := splitIntoSteps(storedDistribution, plannedDistribution, nil, staleExecutors, maxChangedExecutors)
		assert.ErrorContains(t, err, "4 shard changes do not fit in a write of at most 1 executors")
	})
}

func TestSplitIntoSteps_WritesExecutorsThePlanAdds(t *testing.T) {
	storedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{"exec-a": {"shard-1"}})
	plannedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
		"exec-a":   {"shard-1"},
		"exec-new": nil,
	})

	steps, err := splitIntoSteps(storedDistribution, plannedDistribution, nil, nil, 10)
	require.NoError(t, err)

	require.Len(t, steps, 1)
	assert.Equal(t, []string{"exec-new"}, steps[0].executorsToWrite, "the new executor should get an assigned state without shards")
	assert.Empty(t, steps[0].executorsToDelete)
}

// writtenShards returns the sorted shards that the step writes for each executor it writes.
func writtenShards(step assignmentStep) map[string][]string {
	shardsByExecutor := make(map[string][]string, len(step.executorsToWrite))
	for _, executorID := range step.executorsToWrite {
		shardsByExecutor[executorID] = slices.Sorted(slices.Values(step.distribution.ShardsOf(executorID)))
	}
	return shardsByExecutor
}
