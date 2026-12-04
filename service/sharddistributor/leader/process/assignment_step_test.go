package process

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestNextAssignmentStep(t *testing.T) {
	tests := []struct {
		name                string
		storedAssignments   map[string][]string
		plannedAssignments  map[string][]string
		assignableExecutors map[string]struct{}
		staleExecutors      map[string]struct{}
		maxChangedExecutors int

		expectedChangedAssignments map[string][]string
		expectedExecutorsToDelete  []string
		expectedDeferredShards     int
	}{
		{
			name: "changes that fit are written, new executors get an assignment and empty stale executors are deleted",
			storedAssignments: map[string][]string{
				"exec-a":     {"shard-1"},
				"exec-stale": {"shard-2"},
			},
			plannedAssignments: map[string][]string{
				"exec-a": {"shard-1", "shard-2"},
			},
			assignableExecutors: map[string]struct{}{"exec-a": {}, "exec-new": {}},
			staleExecutors:      map[string]struct{}{"exec-stale": {}},
			maxChangedExecutors: 3,

			expectedChangedAssignments: map[string][]string{
				"exec-a":   {"shard-1", "shard-2"},
				"exec-new": nil,
			},
			expectedExecutorsToDelete: []string{"exec-stale"},
		},
		{
			// Only the move of shard-2 fits, and no assignable executor serves it.
			name: "shards that no assignable executor serves move first",
			storedAssignments: map[string][]string{
				"exec-a":        {"shard-1"},
				"exec-draining": {"shard-2"},
			},
			plannedAssignments: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
				"exec-c": {"shard-2"},
			},
			assignableExecutors: map[string]struct{}{"exec-a": {}, "exec-b": {}, "exec-c": {}},
			maxChangedExecutors: 2,

			expectedChangedAssignments: map[string][]string{
				"exec-c":        {"shard-2"},
				"exec-draining": nil,
			},
			expectedDeferredShards: 1,
		},
		{
			// The move touches two executors, so storage stays as it is.
			name: "a move is deferred when it needs more executors than the limit",
			storedAssignments: map[string][]string{
				"exec-a": {"shard-1"},
				"exec-b": nil,
			},
			plannedAssignments: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
			},
			assignableExecutors: map[string]struct{}{"exec-a": {}, "exec-b": {}},
			maxChangedExecutors: 1,

			expectedChangedAssignments: map[string][]string{},
			expectedDeferredShards:     1,
		},
		{
			// The move takes the whole budget, so exec-new is not written yet.
			name: "a new executor without shards waits for budget left after the shard changes",
			storedAssignments: map[string][]string{
				"exec-a": {"shard-1"},
				"exec-b": nil,
			},
			plannedAssignments: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
			},
			assignableExecutors: map[string]struct{}{"exec-a": {}, "exec-b": {}, "exec-new": {}},
			maxChangedExecutors: 2,

			expectedChangedAssignments: map[string][]string{
				"exec-a": nil,
				"exec-b": {"shard-1"},
			},
		},
		{
			name: "a stale executor keeps the shards that do not fit",
			storedAssignments: map[string][]string{
				"exec-a":     nil,
				"exec-b":     nil,
				"exec-stale": {"shard-1", "shard-2"},
			},
			plannedAssignments: map[string][]string{
				"exec-a": {"shard-1"},
				"exec-b": {"shard-2"},
			},
			assignableExecutors: map[string]struct{}{"exec-a": {}, "exec-b": {}},
			staleExecutors:      map[string]struct{}{"exec-stale": {}},
			maxChangedExecutors: 2,

			expectedChangedAssignments: map[string][]string{
				"exec-a":     {"shard-1"},
				"exec-stale": {"shard-2"},
			},
			expectedDeferredShards: 1,
		},
		{
			name: "a stale executor is deleted in the round that empties it",
			storedAssignments: map[string][]string{
				"exec-a":     nil,
				"exec-c":     {"shard-2"},
				"exec-d":     nil,
				"exec-stale": {"shard-1"},
			},
			plannedAssignments: map[string][]string{
				"exec-a": {"shard-1"},
				"exec-c": nil,
				"exec-d": {"shard-2"},
			},
			assignableExecutors: map[string]struct{}{"exec-a": {}, "exec-c": {}, "exec-d": {}},
			staleExecutors:      map[string]struct{}{"exec-stale": {}},
			maxChangedExecutors: 2,

			expectedChangedAssignments: map[string][]string{
				"exec-a": {"shard-1"},
			},
			expectedExecutorsToDelete: []string{"exec-stale"},
			expectedDeferredShards:    1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			shardsByExecutor := shardSets(tc.storedAssignments)

			assignmentStep, deferredShards := nextAssignmentStep(
				shardsByExecutor,
				tc.plannedAssignments,
				tc.assignableExecutors,
				tc.staleExecutors,
				tc.maxChangedExecutors,
			)

			// The step returns each executor's shards in no particular order.
			for _, shardIDs := range assignmentStep.changedAssignments {
				slices.Sort(shardIDs)
			}
			assert.Equal(t, tc.expectedChangedAssignments, assignmentStep.changedAssignments)
			assert.ElementsMatch(t, tc.expectedExecutorsToDelete, assignmentStep.executorsToDelete)
			assert.Equal(t, tc.expectedDeferredShards, deferredShards)
		})
	}
}

func TestSplitAssignmentChangesIntoSteps(t *testing.T) {
	// The stale executor holds four shards, and each move to an active executor changes two executors.
	storedAssignments := map[string][]string{
		"exec-a":     nil,
		"exec-b":     nil,
		"exec-c":     nil,
		"exec-d":     nil,
		"exec-stale": {"shard-1", "shard-2", "shard-3", "shard-4"},
	}
	plannedAssignments := map[string][]string{
		"exec-a": {"shard-1"},
		"exec-b": {"shard-2"},
		"exec-c": {"shard-3"},
		"exec-d": {"shard-4"},
	}
	assignableExecutors := map[string]struct{}{"exec-a": {}, "exec-b": {}, "exec-c": {}, "exec-d": {}}
	staleExecutors := map[string]struct{}{"exec-stale": {}}
	maxChangedExecutors := 2

	tests := []struct {
		name     string
		maxSteps int

		expectedSteps          int
		expectedDeferredShards int
		expectedAssignments    map[string][]string
	}{
		{
			// The last move empties the stale executor, which is already counted, so it is deleted in that step.
			name:     "steps that fit within the step limit write the whole plan",
			maxSteps: 10,

			expectedSteps:       4,
			expectedAssignments: plannedAssignments,
		},
		{
			name:     "changes after the step limit are deferred",
			maxSteps: 2,

			expectedSteps:          2,
			expectedDeferredShards: 2,
			expectedAssignments: map[string][]string{
				"exec-a":     {"shard-1"},
				"exec-b":     {"shard-2"},
				"exec-c":     nil,
				"exec-d":     nil,
				"exec-stale": {"shard-3", "shard-4"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			writes := splitAssignmentChangesIntoSteps(
				storedShards(storedAssignments),
				plannedAssignments,
				assignableExecutors,
				staleExecutors,
				maxChangedExecutors,
				tc.maxSteps,
			)

			require.Len(t, writes.steps, tc.expectedSteps)
			assert.Equal(t, tc.expectedDeferredShards, writes.deferredShards)

			// Writing the steps in order, as AssignShards does, gives the expected assignments.
			assignments := maps.Clone(storedAssignments)
			for _, step := range writes.steps {
				changedExecutors := len(step.changedAssignments) + len(step.executorsToDelete)
				assert.LessOrEqual(t, changedExecutors, maxChangedExecutors, "every step should fit in one write")
				for executorID, shardIDs := range step.changedAssignments {
					slices.Sort(shardIDs)
					assignments[executorID] = shardIDs
				}
				for _, executorID := range step.executorsToDelete {
					delete(assignments, executorID)
				}
			}
			assert.Equal(t, tc.expectedAssignments, assignments)
		})
	}
}

func shardSets(shardsByExecutor map[string][]string) map[string]map[string]struct{} {
	shardSetsByExecutor := make(map[string]map[string]struct{}, len(shardsByExecutor))
	for executorID, shardIDs := range shardsByExecutor {
		shardSetsByExecutor[executorID] = shardSet(shardIDs)
	}
	return shardSetsByExecutor
}

func storedShards(shardsByExecutor map[string][]string) map[string]store.AssignedState {
	storedAssignments := make(map[string]store.AssignedState, len(shardsByExecutor))
	for executorID, shardIDs := range shardsByExecutor {
		assigned := make(map[string]*types.ShardAssignment, len(shardIDs))
		for _, shardID := range shardIDs {
			assigned[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
		}
		storedAssignments[executorID] = store.AssignedState{AssignedShards: assigned}
	}
	return storedAssignments
}
