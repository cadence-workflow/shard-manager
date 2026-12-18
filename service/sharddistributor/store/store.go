package store

import (
	"context"
	"fmt"
)

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination=store_mock.go Store
//go:generate gowrap gen -g -p . -i Store -t ./wrappers/templates/metered.tmpl -o ./wrappers/metered/store_generated.go -v handler=Wrapped

var (
	// ErrExecutorNotFound is an error that is returned when queries executor is not registered in the storage.
	ErrExecutorNotFound = fmt.Errorf("executor not found")

	// ErrShardNotFound is an error that is returned when a shard does not exist.
	ErrShardNotFound = fmt.Errorf("shard not found")

	// ErrShardDrained is returned for a shard that is drained.
	// Unlike ErrShardNotFound it must never lead to an assignment.
	ErrShardDrained = fmt.Errorf("shard drained")

	// ErrVersionConflict is an error that is returned if during operations some precondition failed.
	ErrVersionConflict = fmt.Errorf("version conflict")

	// ErrTooManyAssignmentChanges is returned for a write that exceeds MaxAssignShardsExecutors.
	ErrTooManyAssignmentChanges = fmt.Errorf("too many assignment changes")

	// ErrExecutorNotRunning is an error that is returned when shard is attempted to be assigned to a not running executor.
	ErrExecutorNotRunning = fmt.Errorf("executor not running")
)

// Txn represents a generic, backend-agnostic transaction.
// It is used as a vehicle for the GuardFunc to operate on.
type Txn interface{}

// GuardFunc is a function that applies a transactional precondition.
// It takes a generic transaction, applies a backend-specific guard,
// and returns the modified transaction.
type GuardFunc func(Txn) (Txn, error)

// NopGuard is a no-op guard that can be used when no transactional
// check is required. It simply returns the transaction as-is.
func NopGuard() GuardFunc {
	return func(txn Txn) (Txn, error) {
		return txn, nil
	}
}

// AssignShardsRequest is a request to assign shards to executors, and remove unused shards.
type AssignShardsRequest struct {
	// ShardAssignments holds the new assigned state of every executor whose assignment changes.
	// Key: ExecutorID
	ShardAssignments map[string]AssignedState
	// ExecutorsToDelete are deleted with everything stored for them.
	ExecutorsToDelete []string
	// ExpectedAssignmentRevision is the AssignmentRevision of the state the request was computed from.
	ExpectedAssignmentRevision int64
}

type Store interface {
	// GetState retrieves the current state of a namespace, including executors,
	// shard statistics, and shard assignments.
	GetState(ctx context.Context, namespace string) (*NamespaceState, error)

	// GetAssignmentState retrieves the assignment state of a namespace, which it
	// skips the host drains, statistics and reported shards that GetState decodes.
	GetAssignmentState(ctx context.Context, namespace string) (*AssignmentState, error)

	// MaxAssignShardsExecutors returns how many executors one AssignShards request can write and delete in total.
	MaxAssignShardsExecutors() int

	// AssignShards assigns multiple shards to executors within a namespace and
	// deletes specified executors.
	// The operation is atomic and guarded by the provided GuardFunc.
	// It returns the assignment revision after the write. It returns ErrVersionConflict and writes nothing
	// when the stored assignment revision is not the request's ExpectedAssignmentRevision.
	// It returns ErrTooManyAssignmentChanges for a request with more executors than MaxAssignShardsExecutors.
	AssignShards(ctx context.Context, namespace string, request AssignShardsRequest, guard GuardFunc) (int64, error)

	// RecordShardStatisticsBatch records complete statistics maps for multiple
	// executors.
	RecordShardStatisticsBatch(ctx context.Context, namespace string, updates []ExecutorShardStatistics) error

	// SubscribeToExecutorStatusChanges subscribes to changes of executors' status key within a namespace.
	SubscribeToExecutorStatusChanges(ctx context.Context, namespace string) (<-chan int64, error)

	// SubscribeToNamespaceChanges signals when executor assignments, executor metadata,
	// the drained shard set, or the range cover change. Sends are coalesced, and unchanged
	// rewrites are ignored. The channel is closed when the store stops.
	SubscribeToNamespaceChanges(namespace string) (<-chan struct{}, error)
	DeleteExecutors(ctx context.Context, namespace string, executorIDs []string, guard GuardFunc) error

	GetExecutorState(ctx context.Context, namespace string, executorID string) (ExecutorState, error)
	RecordHeartbeat(ctx context.Context, namespace, executorID string, state HeartbeatState) error
	RecordShardStatistics(ctx context.Context, namespace, executorID string, assignmentModRevision int64, statistics map[string]ShardStatistics) error

	DeleteShardStats(ctx context.Context, namespace string, shardIDs []string, guard GuardFunc) error

	// ResetNamespace deletes every key under the namespace prefix in storage,
	// including the leader key, executor heartbeats/status/metadata, shard
	// assignments, shard statistics, drained shards, and drained hosts. The
	// namespace itself stays configured at the service-config level; executors
	// will re-register on their next heartbeat and the next leader will rebuild
	// the assignment plan.
	//
	// This is intentionally NOT guarded by leadership: any in-flight leader
	// writes will fail their own leadership guard once the leader key is gone,
	// which is the desired outcome.
	//
	// Returns the number of keys removed by the underlying delete.
	ResetNamespace(ctx context.Context, namespace string) (int64, error)

	// DrainShards marks the given shards as drained for the namespace.
	// The operation is idempotent: shards that are already drained stay drained.
	DrainShards(ctx context.Context, namespace string, shardIDs []string) error

	// UndrainShards removes the given shards from the drained set for the namespace.
	// The operation is idempotent: shards that are not drained are ignored.
	//
	// Returns the subset of shardIDs that this call actually removed. A shard that
	// was already absent is excluded, so a repeated call reports nothing removed
	UndrainShards(ctx context.Context, namespace string, shardIDs []string) ([]string, error)

	// GetDrainedShards returns the shards currently drained for the namespace.
	GetDrainedShards(ctx context.Context, namespace string) ([]string, error)

	// DrainHosts marks the given hosts as drained for the namespace.
	// The operation is idempotent: a host that is already drained keeps its
	// original drain metadata (including drained_at).
	DrainHosts(ctx context.Context, namespace string, hosts []DrainedHost) error

	// UndrainHosts removes the given hosts from the drained set for the namespace.
	// The operation is idempotent: hosts that are not drained are ignored.
	//
	// Returns the subset of hostnames that this call actually removed. A host that
	// was already absent is excluded, so a repeated call reports nothing removed.
	UndrainHosts(ctx context.Context, namespace string, hostnames []string) ([]string, error)

	// GetDrainedHosts returns the hosts currently drained for the namespace.
	GetDrainedHosts(ctx context.Context, namespace string) ([]DrainedHost, error)

	// RangeStore provides storage operations for range-based namespaces.
	RangeStore
}
