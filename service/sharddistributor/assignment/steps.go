package assignment

import (
	"maps"
)

// Step is a set of executor changes that fit in one write, and the distribution they leave.
type Step struct {
	// Distribution is the distribution once this step and the steps before it are written.
	Distribution      *Distribution
	ExecutorsToWrite  []string
	ExecutorsToDelete []string
}

func (s Step) changesNothing() bool {
	return len(s.ExecutorsToWrite) == 0 && len(s.ExecutorsToDelete) == 0
}

// Steps returns the steps that move storedDistribution to plannedDistribution, each changing at
// most maxChangedExecutors executors. An executor is written when its shards change or when it is new. An
// executor in executorsToDeleteWhenEmpty is deleted once it holds no shards.
func Steps(
	storedDistribution *Distribution,
	plannedDistribution *Distribution,
	executorsToDeleteWhenEmpty map[string]struct{},
	maxChangedExecutors int,
) []Step {
	currentDistribution := storedDistribution
	remainingExecutorsToDelete := maps.Clone(executorsToDeleteWhenEmpty)

	var steps []Step
	for {
		step := nextStep(currentDistribution, plannedDistribution, remainingExecutorsToDelete, maxChangedExecutors)
		if step.changesNothing() {
			return steps
		}
		steps = append(steps, step)

		currentDistribution = step.Distribution
		for _, executorID := range step.ExecutorsToDelete {
			delete(remainingExecutorsToDelete, executorID)
		}
	}
}

// nextStep returns the changes from currentDistribution toward plannedDistribution that fit in
// maxChangedExecutors. Shard changes are fitted first, then executors the plan adds, then executors to
// delete that hold no shards.
func nextStep(
	currentDistribution *Distribution,
	plannedDistribution *Distribution,
	executorsToDeleteWhenEmpty map[string]struct{},
	maxChangedExecutors int,
) Step {
	shardChanges := findShardChanges(currentDistribution, plannedDistribution)
	prioritizedChanges := shardsWithoutOwnerInPlanFirst(shardChanges, plannedDistribution)
	addedExecutors := findAddedExecutors(currentDistribution, plannedDistribution)

	nextDistribution := currentDistribution.Clone()
	changedExecutors := changedExecutorSet{
		executorIDs:         make(map[string]struct{}),
		maxChangedExecutors: maxChangedExecutors,
	}

	for _, change := range prioritizedChanges {
		changeFitsInStep := changedExecutors.tryAdd(change.affectedExecutors()...)
		if changeFitsInStep {
			change.applyTo(nextDistribution)
		}
	}

	for _, executorID := range addedExecutors {
		executorFitsInStep := changedExecutors.tryAdd(executorID)
		if executorFitsInStep {
			nextDistribution.AddExecutor(executorID)
		}
	}

	var executorsToDelete []string
	for executorID := range executorsToDeleteWhenEmpty {
		if nextDistribution.ShardCountOf(executorID) > 0 {
			continue
		}
		deletionFitsInStep := changedExecutors.tryAdd(executorID)
		if deletionFitsInStep {
			executorsToDelete = append(executorsToDelete, executorID)
		}
	}

	executorsToWrite := changedExecutors.without(executorsToDelete)
	return Step{
		Distribution:      nextDistribution,
		ExecutorsToWrite:  executorsToWrite,
		ExecutorsToDelete: executorsToDelete,
	}
}

func findAddedExecutors(currentDistribution, plannedDistribution *Distribution) []string {
	var addedExecutors []string
	for _, executorID := range plannedDistribution.Executors() {
		if !currentDistribution.HasExecutor(executorID) {
			addedExecutors = append(addedExecutors, executorID)
		}
	}
	return addedExecutors
}

// findShardChanges returns a change for every shard whose planned owner differs from its current owner.
func findShardChanges(currentDistribution, plannedDistribution *Distribution) []shardChange {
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

func shardsWithoutOwnerInPlanFirst(shardChanges []shardChange, plannedDistribution *Distribution) []shardChange {
	var changesWithoutOwnerInPlan, changesWithOwnerInPlan []shardChange
	for _, change := range shardChanges {
		if currentOwnerIsInPlan(change, plannedDistribution) {
			changesWithOwnerInPlan = append(changesWithOwnerInPlan, change)
		} else {
			changesWithoutOwnerInPlan = append(changesWithoutOwnerInPlan, change)
		}
	}
	return append(changesWithoutOwnerInPlan, changesWithOwnerInPlan...)
}

func currentOwnerIsInPlan(change shardChange, plannedDistribution *Distribution) bool {
	return change.from != "" && plannedDistribution.HasExecutor(change.from)
}
