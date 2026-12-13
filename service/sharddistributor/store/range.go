package store

import (
	"context"

	"github.com/cadence-workflow/shard-manager/common/types"
)

// RangeAssignment is the internal representation of range ownership.
type RangeAssignment struct {
	ID         string
	Range      types.Range
	ExecutorID string
	Status     types.AssignmentStatus
	// ModRevision is the etcd revision of the range key; 0 means the range is new.
	ModRevision int64
}

// RangeStore is the set of storage operations for range-based ownership.
type RangeStore interface {
	// ListRanges returns every range in a namespace, sorted by lower bound.
	ListRanges(ctx context.Context, namespace string) ([]*RangeAssignment, error)

	// AssignRanges writes every range of the cover in one guarded transaction,
	// failing on a stale guard or a cover larger than one transaction holds.
	// It deletes nothing, so the cover must include every stored range ID.
	AssignRanges(ctx context.Context, namespace string, request AssignRangesRequest, guard GuardFunc) error
}

// AssignRangesRequest is the complete target cover passed to AssignRanges.
type AssignRangesRequest struct {
	Cover *RangeCover
}
