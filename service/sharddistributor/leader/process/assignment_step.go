package process

import (
	"cmp"
	"maps"
	"slices"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// assignmentWrites holds the changes from the stored distribution toward a planned one, split into
// steps that each fit in one AssignShards request.
type assignmentWrites struct {
	// steps are the writes in the order they apply. Each step starts from what the steps before it wrote.
	steps []assignmentStep
	// deferredShards counts the shard changes left for a later rebalance.
	deferredShards int
}

// assignmentStep is the part of a planned distribution that one AssignShards request can hold.
type assignmentStep struct {
	// changedAssignments holds the new shards of every executor this step writes.
	changedAssignments map[string][]string
	// executorsToDelete are the stale executors that hold no shards after this step.
	executorsToDelete []string
}

// shardChange moves one shard from its stored owner to its planned owner.
type shardChange struct {
	shardID string
	// from loses the shard. It is empty when the shard has no stored owner.
	from string
	// to gains the shard. It is empty when no executor should own the shard anymore.
	to string
	// needsNewOwner is true when the shard has no stored owner or its stored owner is not assignable.
	needsNewOwner bool
}

// affectedExecutors returns the executors whose assignment the change touches.
func (c shardChange) affectedExecutors() []string {
	var affectedExecutors []string
	if c.from != "" {
		affectedExecutors = append(affectedExecutors, c.from)
	}
	if c.to != "" {
		affectedExecutors = append(affectedExecutors, c.to)
	}
	return affectedExecutors
}

// changedExecutorBudget counts the executors a step changes, up to what one AssignShards request holds.
// An executor counts once, however many of its shards change.
type changedExecutorBudget struct {
	changedExecutors    map[string]struct{}
	maxChangedExecutors int
}

// tryMarkExecutorsChanged counts the executors only if they all fit within the budget, and returns
// whether they did.
func (b *changedExecutorBudget) tryMarkExecutorsChanged(executorIDs ...string) bool {
	executorsAfterAdd := len(b.changedExecutors)
	for _, executorID := range executorIDs {
		if _, alreadyCounted := b.changedExecutors[executorID]; !alreadyCounted {
			executorsAfterAdd++
		}
	}
	if executorsAfterAdd > b.maxChangedExecutors {
		return false
	}
	for _, executorID := range executorIDs {
		b.changedExecutors[executorID] = struct{}{}
	}
	return true
}

// splitAssignmentChangesIntoSteps returns at most maxSteps steps, each with at most maxChangedExecutors
// writes and deletes, that move storedAssignments toward plannedAssignments. An executor missing from
// plannedAssignments loses its shards, and a stale executor is deleted once it holds no shards.
func splitAssignmentChangesIntoSteps(
	storedAssignments map[string]store.AssignedState,
	plannedAssignments map[string][]string,
	assignableExecutors map[string]struct{},
	staleExecutors map[string]struct{},
	maxChangedExecutors int,
	maxSteps int,
) assignmentWrites {
	// The shards each executor holds once the steps so far are written.
	shardsAfterWrites := make(map[string]map[string]struct{}, len(storedAssignments))
	for executorID, assignedState := range storedAssignments {
		shards := make(map[string]struct{}, len(assignedState.AssignedShards))
		for shardID := range assignedState.AssignedShards {
			shards[shardID] = struct{}{}
		}
		shardsAfterWrites[executorID] = shards
	}
	// The stale executors that no step has deleted yet.
	remainingStaleExecutors := maps.Clone(staleExecutors)

	writes := assignmentWrites{}
	for len(writes.steps) < maxSteps {
		step, deferredShards := nextAssignmentStep(
			shardsAfterWrites,
			plannedAssignments,
			assignableExecutors,
			remainingStaleExecutors,
			maxChangedExecutors,
		)
		writes.deferredShards = deferredShards
		stepChangesNothing := len(step.changedAssignments) == 0 && len(step.executorsToDelete) == 0
		if stepChangesNothing {
			break
		}
		writes.steps = append(writes.steps, step)

		// The next step starts from what this one writes.
		for executorID, shardIDs := range step.changedAssignments {
			shardsAfterWrites[executorID] = shardSet(shardIDs)
		}
		for _, executorID := range step.executorsToDelete {
			delete(shardsAfterWrites, executorID)
			delete(remainingStaleExecutors, executorID)
		}
	}
	return writes
}

// nextAssignmentStep returns the changes from shardsByExecutor toward plannedAssignments that fit in
// maxChangedExecutors writes and deletes, and the number of shard changes that did not fit. It moves
// whole shards, the ones that need a new owner first.
func nextAssignmentStep(
	shardsByExecutor map[string]map[string]struct{},
	plannedAssignments map[string][]string,
	assignableExecutors map[string]struct{},
	staleExecutors map[string]struct{},
	maxChangedExecutors int,
) (assignmentStep, int) {
	shardChanges := findShardChanges(shardsByExecutor, plannedAssignments, assignableExecutors)
	slices.SortFunc(shardChanges, needsNewOwnerFirst)

	// A copy of the current shards, which the changes below are applied to.
	shardsAfterStep := make(map[string]map[string]struct{}, len(shardsByExecutor))
	for executorID, shards := range shardsByExecutor {
		shardsAfterStep[executorID] = maps.Clone(shards)
	}

	nextStep := assignmentStep{}
	deferredShards := 0
	budget := changedExecutorBudget{
		changedExecutors:    make(map[string]struct{}),
		maxChangedExecutors: maxChangedExecutors,
	}
	for _, change := range shardChanges {
		if !budget.tryMarkExecutorsChanged(change.affectedExecutors()...) {
			deferredShards++
			continue
		}
		applyShardChange(shardsAfterStep, change)
	}

	// Assignable executors without an assignment record get an empty one.
	for executorID := range assignableExecutors {
		if _, hasAssignment := shardsAfterStep[executorID]; hasAssignment {
			continue
		}
		if budget.tryMarkExecutorsChanged(executorID) {
			shardsAfterStep[executorID] = make(map[string]struct{})
		}
	}

	// Stale executors are deleted once they hold no shards.
	for executorID := range staleExecutors {
		if len(shardsAfterStep[executorID]) > 0 {
			continue
		}
		if budget.tryMarkExecutorsChanged(executorID) {
			nextStep.executorsToDelete = append(nextStep.executorsToDelete, executorID)
			delete(shardsAfterStep, executorID)
		}
	}

	nextStep.changedAssignments = make(map[string][]string, len(budget.changedExecutors))
	for executorID := range budget.changedExecutors {
		// Executors deleted in this step have no assignment left to write.
		shards, hasAssignment := shardsAfterStep[executorID]
		if !hasAssignment {
			continue
		}
		nextStep.changedAssignments[executorID] = slices.Collect(maps.Keys(shards))
	}
	return nextStep, deferredShards
}

// findShardChanges returns a change for every shard whose planned owner differs from its stored owner.
func findShardChanges(
	shardsByExecutor map[string]map[string]struct{},
	plannedAssignments map[string][]string,
	assignableExecutors map[string]struct{},
) []shardChange {
	storedOwnersByShard := make(map[string]string)
	for executorID, shards := range shardsByExecutor {
		for shardID := range shards {
			storedOwnersByShard[shardID] = executorID
		}
	}
	plannedOwnersByShard := make(map[string]string)
	for executorID, shards := range plannedAssignments {
		for _, shardID := range shards {
			plannedOwnersByShard[shardID] = executorID
		}
	}

	var shardChanges []shardChange
	// Shards with a stored owner that move to another owner or that no executor should own anymore,
	// such as a shard that was just drained. plannedOwner is empty for those.
	for shardID, storedOwner := range storedOwnersByShard {
		plannedOwner := plannedOwnersByShard[shardID]
		if storedOwner == plannedOwner {
			continue
		}
		_, storedOwnerIsAssignable := assignableExecutors[storedOwner]
		change := shardChange{
			shardID:       shardID,
			from:          storedOwner,
			to:            plannedOwner,
			needsNewOwner: !storedOwnerIsAssignable,
		}
		shardChanges = append(shardChanges, change)
	}

	// Shards with a planned owner but no stored owner, such as a shard that was just undrained.
	for shardID, plannedOwner := range plannedOwnersByShard {
		if _, hasStoredOwner := storedOwnersByShard[shardID]; hasStoredOwner {
			continue
		}
		change := shardChange{
			shardID:       shardID,
			from:          "",
			to:            plannedOwner,
			needsNewOwner: true,
		}
		shardChanges = append(shardChanges, change)
	}
	return shardChanges
}

// needsNewOwnerFirst orders the changes that need a new owner first, then by shard ID.
func needsNewOwnerFirst(a, b shardChange) int {
	if a.needsNewOwner != b.needsNewOwner {
		if a.needsNewOwner {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.shardID, b.shardID)
}

func shardSet(shardIDs []string) map[string]struct{} {
	shards := make(map[string]struct{}, len(shardIDs))
	for _, shardID := range shardIDs {
		shards[shardID] = struct{}{}
	}
	return shards
}

func applyShardChange(shardsByExecutor map[string]map[string]struct{}, change shardChange) {
	if change.from != "" {
		delete(shardsByExecutor[change.from], change.shardID)
	}
	if change.to == "" {
		return
	}
	if shardsByExecutor[change.to] == nil {
		shardsByExecutor[change.to] = make(map[string]struct{})
	}
	shardsByExecutor[change.to][change.shardID] = struct{}{}
}
