package greedy

import (
	"time"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// PrepareAssignmentStatistics returns complete statistics maps for executors
// affected by an assignment change.
func PrepareAssignmentStatistics(
	previousDistribution assignment.DistributionReader,
	newDistribution assignment.DistributionReader,
	previousStatistics map[string]store.ShardStatistics,
	now time.Time,
) []store.ExecutorShardStatistics {
	executorsAffectedByAssignmentChange := findAffectedExecutors(previousDistribution, newDistribution)
	statisticsUpdatesForAffectedExecutors := buildStatisticsUpdates(
		executorsAffectedByAssignmentChange,
		previousDistribution,
		newDistribution,
		previousStatistics,
		now,
	)
	return statisticsUpdatesForAffectedExecutors
}

func findAffectedExecutors(
	previousDistribution assignment.DistributionReader,
	newDistribution assignment.DistributionReader,
) map[string]struct{} {
	executorsAffectedByAssignmentChange := make(map[string]struct{})
	for _, newOwnerID := range newDistribution.Executors() {
		for _, shardID := range newDistribution.ShardsOf(newOwnerID) {
			previousOwnerID, previouslyAssigned := previousDistribution.OwnerOf(shardID)
			if previouslyAssigned && previousOwnerID == newOwnerID {
				continue
			}

			executorsAffectedByAssignmentChange[newOwnerID] = struct{}{}
			if previouslyAssigned {
				executorsAffectedByAssignmentChange[previousOwnerID] = struct{}{}
			}
		}
	}
	return executorsAffectedByAssignmentChange
}

func buildStatisticsUpdates(
	executorsAffectedByAssignmentChange map[string]struct{},
	previousDistribution assignment.DistributionReader,
	newDistribution assignment.DistributionReader,
	previousStatistics map[string]store.ShardStatistics,
	now time.Time,
) []store.ExecutorShardStatistics {
	updates := make([]store.ExecutorShardStatistics, 0, len(executorsAffectedByAssignmentChange))
	for executorID := range executorsAffectedByAssignmentChange {
		newShardIDs := newDistribution.ShardsOf(executorID)
		statisticsByShard := make(map[string]store.ShardStatistics, len(newShardIDs))
		for _, shardID := range newShardIDs {
			previousOwnerID, hadPreviousOwner := previousDistribution.OwnerOf(shardID)
			shardStatistics, hasPreviousStatistics := previousStatistics[shardID]
			sameOwner := hadPreviousOwner && previousOwnerID == executorID
			hasStatisticsFromPreviousAssignment := hadPreviousOwner && hasPreviousStatistics

			if !sameOwner {
				if hasStatisticsFromPreviousAssignment {
					shardStatistics.LastMoveTime = now
				} else {
					shardStatistics = store.ShardStatistics{}
				}
			}

			// Store the zero value for unmeasured shards so a later move records LastMoveTime.
			statisticsByShard[shardID] = shardStatistics
		}
		updates = append(updates, store.ExecutorShardStatistics{
			ExecutorID: executorID,
			Statistics: statisticsByShard,
		})
	}

	return updates
}
