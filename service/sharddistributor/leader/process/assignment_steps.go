package process

import (
	"cmp"
	"maps"
	"slices"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
)

// assignmentSteps holds the writes from the stored distribution toward the planned one, split into steps
// that each fit in one AssignShards request.
type assignmentSteps struct {
	steps []assignmentStep
	// deferredShards counts the shard changes left for a later rebalance.
	deferredShards int
}

type assignmentStep struct {
	// distribution is the distribution once this step and the steps before it are written.
	distribution      *assignment.Distribution
	executorsToWrite  []string
	executorsToDelete []string
}

// shardChange moves one shard from its current owner to its planned owner. from is empty when the shard has
// no owner, and to is empty when no executor should own it anymore.
type shardChange struct {
	shardID       string
	from          string
	to            string
	needsNewOwner bool
}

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

// splitIntoSteps returns at most maxSteps steps, each changing at most maxChangedExecutors executors, that
// move storedDistribution toward plannedDistribution. executorsToRewrite get an assigned state even when
// none of their shards change, and a stale executor is deleted once it holds no shards.
func splitIntoSteps(
	storedDistribution *assignment.Distribution,
	plannedDistribution *assignment.Distribution,
	executorsToRewrite map[string]struct{},
	staleExecutors map[string]struct{},
	maxChangedExecutors int,
	maxSteps int,
) assignmentSteps {
	currentDistribution := storedDistribution
	remainingRewrites := maps.Clone(executorsToRewrite)
	remainingStaleExecutors := maps.Clone(staleExecutors)

	var writes assignmentSteps
	for len(writes.steps) < maxSteps {
		step, deferredShards := nextAssignmentStep(currentDistribution, plannedDistribution, remainingRewrites, remainingStaleExecutors, maxChangedExecutors)
		writes.deferredShards = deferredShards
		stepChangesNothing := len(step.executorsToWrite) == 0 && len(step.executorsToDelete) == 0
		if stepChangesNothing {
			break
		}
		writes.steps = append(writes.steps, step)

		currentDistribution = step.distribution
		for _, executorID := range step.executorsToWrite {
			delete(remainingRewrites, executorID)
		}
		for _, executorID := range step.executorsToDelete {
			delete(remainingStaleExecutors, executorID)
		}
	}
	return writes
}

// nextAssignmentStep returns the changes from currentDistribution toward plannedDistribution that fit in
// maxChangedExecutors, and the number of shard changes that did not fit. Shards that need a new owner go first.
func nextAssignmentStep(
	currentDistribution *assignment.Distribution,
	plannedDistribution *assignment.Distribution,
	executorsToRewrite map[string]struct{},
	staleExecutors map[string]struct{},
	maxChangedExecutors int,
) (assignmentStep, int) {
	shardChanges := findShardChanges(currentDistribution, plannedDistribution)
	slices.SortFunc(shardChanges, needsNewOwnerFirst)

	nextDistribution := currentDistribution.Clone()
	budget := changedExecutorBudget{
		changedExecutors:    make(map[string]struct{}),
		maxChangedExecutors: maxChangedExecutors,
	}
	deferredShards := 0
	for _, change := range shardChanges {
		if !budget.tryMarkExecutorsChanged(change.affectedExecutors()...) {
			deferredShards++
			continue
		}
		if change.to == "" {
			nextDistribution.Unassign(change.shardID)
		} else {
			nextDistribution.Assign(change.shardID, change.to)
		}
	}

	for executorID := range executorsToRewrite {
		if budget.tryMarkExecutorsChanged(executorID) {
			nextDistribution.AddExecutor(executorID)
		}
	}

	step := assignmentStep{distribution: nextDistribution}
	deletedExecutors := make(map[string]struct{})
	for executorID := range staleExecutors {
		if nextDistribution.ShardCountOf(executorID) > 0 {
			continue
		}
		if budget.tryMarkExecutorsChanged(executorID) {
			step.executorsToDelete = append(step.executorsToDelete, executorID)
			deletedExecutors[executorID] = struct{}{}
		}
	}
	for executorID := range budget.changedExecutors {
		if _, deleted := deletedExecutors[executorID]; deleted {
			continue
		}
		step.executorsToWrite = append(step.executorsToWrite, executorID)
	}
	return step, deferredShards
}

// findShardChanges returns a change for every shard whose planned owner differs from its current owner.
// A shard needs a new owner when it has none or its owner is not in the plan.
func findShardChanges(currentDistribution, plannedDistribution *assignment.Distribution) []shardChange {
	var shardChanges []shardChange
	for _, currentOwner := range currentDistribution.Executors() {
		for _, shardID := range currentDistribution.ShardsOf(currentOwner) {
			plannedOwner, _ := plannedDistribution.OwnerOf(shardID)
			if plannedOwner == currentOwner {
				continue
			}
			change := shardChange{
				shardID:       shardID,
				from:          currentOwner,
				to:            plannedOwner,
				needsNewOwner: !plannedDistribution.HasExecutor(currentOwner),
			}
			shardChanges = append(shardChanges, change)
		}
	}

	for _, plannedOwner := range plannedDistribution.Executors() {
		for _, shardID := range plannedDistribution.ShardsOf(plannedOwner) {
			if _, hasOwner := currentDistribution.OwnerOf(shardID); hasOwner {
				continue
			}
			change := shardChange{
				shardID:       shardID,
				to:            plannedOwner,
				needsNewOwner: true,
			}
			shardChanges = append(shardChanges, change)
		}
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
