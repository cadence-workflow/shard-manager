package process

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// initialRangeBits sets the cover to 1<<initialRangeBits ranges, which stay fixed until ranges can split.
const initialRangeBits = 6

func (p *namespaceProcessor) rebalanceRanges(ctx context.Context, namespaceState *store.NamespaceState, metricsLoopScope metrics.Scope) error {
	executors := p.classifyExecutors(namespaceState)
	cover, err := p.getOrCreateRangeCover(ctx, namespaceState, executors.assignable, metricsLoopScope)
	if err != nil {
		return err
	}
	cover, err = p.reassignRangesToAssignableExecutors(ctx, cover, executors.assignable, metricsLoopScope)
	if err != nil {
		return err
	}
	return p.deleteStaleNonOwners(ctx, cover, executors.stale)
}

// A nil cover means none is stored and no executor can own one.
func (p *namespaceProcessor) getOrCreateRangeCover(ctx context.Context, namespaceState *store.NamespaceState, assignableExecutors map[string]struct{}, metricsLoopScope metrics.Scope) (*store.RangeCover, error) {
	if len(namespaceState.Ranges) > 0 {
		cover, err := store.NewRangeCover(namespaceState.Ranges)
		if err != nil {
			return nil, fmt.Errorf("stored range cover: %w", err)
		}
		return cover, nil
	}

	if len(assignableExecutors) == 0 {
		p.logger.Debug("No active executors found. Cannot create the range cover.")
		metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopNoActiveExecutors, 1)
		return nil, nil
	}
	executorIDs := slices.Collect(maps.Keys(assignableExecutors))
	cover, err := newInitialCover(executorIDs)
	if err != nil {
		return nil, fmt.Errorf("build initial range cover: %w", err)
	}
	if err := p.shardStore.AssignRanges(ctx, p.namespaceCfg.Name, store.AssignRangesRequest{Cover: cover}, p.election.Guard()); err != nil {
		return nil, fmt.Errorf("assign ranges: %w", err)
	}
	p.logger.Info("Created initial range cover", tag.ShardExecutors(executorIDs))
	return cover, nil
}

// reassignRangesToAssignableExecutors returns the cover as stored after the move, writing it only when a range moved.
func (p *namespaceProcessor) reassignRangesToAssignableExecutors(ctx context.Context, cover *store.RangeCover, assignableExecutors map[string]struct{}, metricsLoopScope metrics.Scope) (*store.RangeCover, error) {
	if cover == nil {
		return nil, nil
	}
	if len(assignableExecutors) == 0 {
		p.logger.Debug("No active executors found. Cannot move ranges.")
		metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopNoActiveExecutors, 1)
		return cover, nil
	}
	moved, previousOwners, err := moveRangesToAssignableExecutors(cover, assignableExecutors)
	if err != nil {
		return nil, fmt.Errorf("move ranges: %w", err)
	}
	if len(previousOwners) == 0 {
		return cover, nil
	}
	if err := p.shardStore.AssignRanges(ctx, p.namespaceCfg.Name, store.AssignRangesRequest{Cover: moved}, p.election.Guard()); err != nil {
		return nil, fmt.Errorf("assign ranges: %w", err)
	}
	p.logger.Info("Moved ranges to assignable executors", tag.Dynamic("moved-ranges", len(previousOwners)), tag.ShardExecutors(slices.Compact(slices.Sorted(slices.Values(previousOwners)))))
	return moved, nil
}

// deleteStaleNonOwners keeps stale executors that own a range, since deleting one would leave its ranges unroutable.
func (p *namespaceProcessor) deleteStaleNonOwners(ctx context.Context, cover *store.RangeCover, staleExecutors map[string]struct{}) error {
	owners := make(map[string]struct{})
	if cover != nil {
		for _, r := range cover.Ranges() {
			owners[r.ExecutorID] = struct{}{}
		}
	}
	var toDelete []string
	for executorID := range staleExecutors {
		if _, owns := owners[executorID]; !owns {
			toDelete = append(toDelete, executorID)
		}
	}
	if len(toDelete) == 0 {
		return nil
	}
	p.logger.Info("Deleting stale executors that own no range", tag.ShardExecutors(toDelete))
	if err := p.shardStore.DeleteExecutors(ctx, p.namespaceCfg.Name, toDelete, p.election.Guard()); err != nil {
		return fmt.Errorf("delete stale executors: %w", err)
	}
	return nil
}

// newInitialCover splits the fingerprint space into equal ranges and assigns them round-robin to executorIDs.
// executorIDs must not be empty.
func newInitialCover(executorIDs []string) (*store.RangeCover, error) {
	count := uint64(1) << initialRangeBits
	ranges := make([]*store.RangeAssignment, 0, count)
	for i := range count {
		low := binary.BigEndian.AppendUint64(nil, i<<(64-initialRangeBits))
		var r types.Range
		var err error
		if i == count-1 {
			r, err = types.NewFinalRange(low)
		} else {
			r, err = types.NewRange(low, binary.BigEndian.AppendUint64(nil, (i+1)<<(64-initialRangeBits)))
		}
		if err != nil {
			return nil, err
		}
		ranges = append(ranges, &store.RangeAssignment{
			ID:         uuid.NewString(),
			Range:      r,
			ExecutorID: executorIDs[i%uint64(len(executorIDs))],
			Status:     types.AssignmentStatusREADY,
		})
	}
	return store.NewRangeCover(ranges)
}

// moveRangesToAssignableExecutors gives each range whose owner is not assignable to the assignable executor that owns
// the fewest ranges so far, the smallest ID first on a tie. It also returns the previous owner of each moved range.
// assignableExecutors must not be empty.
func moveRangesToAssignableExecutors(cover *store.RangeCover, assignableExecutors map[string]struct{}) (*store.RangeCover, []string, error) {
	ranges := cover.Ranges()
	rangeCounts := make(map[string]int)
	for _, r := range ranges {
		rangeCounts[r.ExecutorID]++
	}
	executorIDs := slices.Sorted(maps.Keys(assignableExecutors))

	var previousOwners []string
	for i, r := range ranges {
		if _, assignable := assignableExecutors[r.ExecutorID]; assignable {
			continue
		}
		newOwner := slices.MinFunc(executorIDs, func(a, b string) int { return cmp.Compare(rangeCounts[a], rangeCounts[b]) })
		moved := *r
		moved.ExecutorID = newOwner
		ranges[i] = &moved
		rangeCounts[newOwner]++
		previousOwners = append(previousOwners, r.ExecutorID)
	}
	movedCover, err := store.NewRangeCover(ranges)
	if err != nil {
		return nil, nil, err
	}
	return movedCover, previousOwners, nil
}
