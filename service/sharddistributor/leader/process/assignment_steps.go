package process

import (
	"fmt"
	"maps"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
)

type assignmentStep struct {
	// distribution is the distribution once this step and the steps before it are written.
	distribution      *assignment.Distribution
	executorsToWrite  []string
	executorsToDelete []string
}

// shardChange moves one shard from its current owner to its planned owner. from is empty when the shard has
// no owner, and to is empty when no executor should own it anymore.
type shardChange struct {
	shardID string
	from    string
	to      string
}

func (c shardChange) applyTo(distribution *assignment.Distribution) {
	if c.to == "" {
		distribution.Unassign(c.shardID)
		return
	}
	distribution.Assign(c.shardID, c.to)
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

// splitIntoSteps returns the steps, each changing at most maxChangedExecutors executors, that move
// storedDistribution to plannedDistribution. executorsToRewrite and the executors the plan adds get an
// assigned state even when none of their shards change, and a stale executor is deleted once it holds no
// shards. It returns an error when a
// shard change needs more executors than one step allows, since that change could never be written.
func splitIntoSteps(
	storedDistribution *assignment.Distribution,
	plannedDistribution *assignment.Distribution,
	executorsToRewrite map[string]struct{},
	staleExecutors map[string]struct{},
	maxChangedExecutors int,
) ([]assignmentStep, error) {
	currentDistribution := storedDistribution
	remainingRewrites := findAddedExecutors(storedDistribution, plannedDistribution)
	maps.Copy(remainingRewrites, executorsToRewrite)
	remainingStaleExecutors := maps.Clone(staleExecutors)

	var steps []assignmentStep
	for {
		step, skippedShardChanges := nextAssignmentStep(currentDistribution, plannedDistribution, remainingRewrites, remainingStaleExecutors, maxChangedExecutors)
		stepChangesNothing := len(step.executorsToWrite) == 0 && len(step.executorsToDelete) == 0
		if stepChangesNothing {
			if skippedShardChanges > 0 {
				return nil, fmt.Errorf("%d shard changes do not fit in a write of at most %d executors", skippedShardChanges, maxChangedExecutors)
			}
			return steps, nil
		}
		steps = append(steps, step)

		currentDistribution = step.distribution
		for _, executorID := range step.executorsToWrite {
			delete(remainingRewrites, executorID)
		}
		for _, executorID := range step.executorsToDelete {
			delete(remainingStaleExecutors, executorID)
		}
	}
}

// nextAssignmentStep returns the changes from currentDistribution toward plannedDistribution that fit in
// maxChangedExecutors, and the number of shard changes left for a later step. Shard changes get the budget
// first, then executors to rewrite, then stale executors that hold no shards.
func nextAssignmentStep(
	currentDistribution *assignment.Distribution,
	plannedDistribution *assignment.Distribution,
	executorsToRewrite map[string]struct{},
	staleExecutors map[string]struct{},
	maxChangedExecutors int,
) (assignmentStep, int) {
	shardChanges := findShardChanges(currentDistribution, plannedDistribution)
	prioritizedChanges := shardsWithoutOwnerFirst(shardChanges, plannedDistribution)

	nextDistribution := currentDistribution.Clone()
	budget := changedExecutorBudget{
		changedExecutors:    make(map[string]struct{}),
		maxChangedExecutors: maxChangedExecutors,
	}
	skippedShardChanges := 0
	for _, change := range prioritizedChanges {
		if !budget.tryMarkExecutorsChanged(change.affectedExecutors()...) {
			skippedShardChanges++
			continue
		}
		change.applyTo(nextDistribution)
	}

	for executorID := range executorsToRewrite {
		if budget.tryMarkExecutorsChanged(executorID) {
			nextDistribution.AddExecutor(executorID)
		}
	}

	// A stale executor can only be deleted once it holds no shards, or its shards would lose their owner.
	deletableExecutors := executorsWithoutShards(staleExecutors, nextDistribution)
	for executorID := range deletableExecutors {
		budget.tryMarkExecutorsChanged(executorID)
	}

	var executorsToWrite, executorsToDelete []string
	for executorID := range budget.changedExecutors {
		if _, deletable := deletableExecutors[executorID]; deletable {
			executorsToDelete = append(executorsToDelete, executorID)
		} else {
			executorsToWrite = append(executorsToWrite, executorID)
		}
	}
	step := assignmentStep{
		distribution:      nextDistribution,
		executorsToWrite:  executorsToWrite,
		executorsToDelete: executorsToDelete,
	}
	return step, skippedShardChanges
}

func findAddedExecutors(currentDistribution, plannedDistribution *assignment.Distribution) map[string]struct{} {
	addedExecutors := make(map[string]struct{})
	for _, executorID := range plannedDistribution.Executors() {
		if !currentDistribution.HasExecutor(executorID) {
			addedExecutors[executorID] = struct{}{}
		}
	}
	return addedExecutors
}

func executorsWithoutShards(executorIDs map[string]struct{}, distribution *assignment.Distribution) map[string]struct{} {
	withoutShards := make(map[string]struct{})
	for executorID := range executorIDs {
		if distribution.ShardCountOf(executorID) == 0 {
			withoutShards[executorID] = struct{}{}
		}
	}
	return withoutShards
}

// findShardChanges returns a change for every shard whose planned owner differs from its current owner.
func findShardChanges(currentDistribution, plannedDistribution *assignment.Distribution) []shardChange {
	var shardChanges []shardChange
	for _, currentOwner := range currentDistribution.Executors() {
		for _, shardID := range currentDistribution.ShardsOf(currentOwner) {
			plannedOwner, _ := plannedDistribution.OwnerOf(shardID)
			if plannedOwner == currentOwner {
				continue
			}
			change := shardChange{
				shardID: shardID,
				from:    currentOwner,
				to:      plannedOwner,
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
				shardID: shardID,
				to:      plannedOwner,
			}
			shardChanges = append(shardChanges, change)
		}
	}
	return shardChanges
}

func shardsWithoutOwnerFirst(shardChanges []shardChange, plannedDistribution *assignment.Distribution) []shardChange {
	var changesWithoutOwner, changesWithOwner []shardChange
	for _, change := range shardChanges {
		if hasOwnerInPlan(change, plannedDistribution) {
			changesWithOwner = append(changesWithOwner, change)
		} else {
			changesWithoutOwner = append(changesWithoutOwner, change)
		}
	}
	prioritizedChanges := append(changesWithoutOwner, changesWithOwner...)
	return prioritizedChanges
}

func hasOwnerInPlan(change shardChange, plannedDistribution *assignment.Distribution) bool {
	return change.from != "" && plannedDistribution.HasExecutor(change.from)
}
