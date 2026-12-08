package spectatorclient

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/cadence-workflow/shard-manager/common/hash"
	"github.com/cadence-workflow/shard-manager/common/types"
	csync "github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient/sync"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

var errStoppedBeforeState = errors.New("spectator stopped before receiving state")

// registry is the namespace state the spectator routes on. The stream and the poller both update it.
type registry struct {
	mu sync.RWMutex
	routingState
	// shardNum is the number of shards in the namespace, zero from servers that do not send it
	shardNum int64
	// applied is the assignment revision of the applied state, which the stream or the poller delivered
	applied int64
	// streamed is the assignment revision the current stream last delivered, -1 until it delivers
	streamed int64
	// ready is released once state has been applied
	ready *csync.ResettableSignal
}

// routingState is built from one response and replaced whole.
type routingState struct {
	// Map from shard ID to shard owner (executor ID + metadata), empty when the response carries ranges
	shardToOwner map[string]*ShardOwner
	// Map from executor ID to owner, including executors that own only ranges
	owners map[string]*ShardOwner
	// drainedShards is the local drain set
	drainedShards map[string]struct{}
	// rangeCover maps every key to a range when set, and is nil when the response carried no cover or an invalid one
	rangeCover *store.RangeCover
}

func newRegistry() *registry {
	return &registry{ready: csync.NewResettableSignal()}
}

// applyStreamed applies state the stream delivered. The revision counts as delivered even when the
// state is refused, so a stream sending stale state still looks behind.
// A non-nil error reports a range cover that failed validation, and the rest of the state was applied.
func (r *registry) applyStreamed(response *types.WatchNamespaceStateResponse) (bool, error) {
	state, coverErr := buildState(response)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.streamed = response.AssignmentRevision
	if !r.replace(response.AssignmentRevision, response.ShardNum, state) {
		return false, nil
	}
	return true, coverErr
}

func (r *registry) applyPolled(response *types.WatchNamespaceStateResponse) (bool, error) {
	state, coverErr := buildState(response)

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.replace(response.AssignmentRevision, response.ShardNum, state) {
		return false, nil
	}
	return true, coverErr
}

// resetStreamed marks that the current stream has delivered nothing yet.
func (r *registry) resetStreamed() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.streamed = -1
}

// replace swaps in the state and reports whether it did. State older than the applied state is refused.
// Callers hold the lock.
func (r *registry) replace(revision, shardNum int64, state routingState) bool {
	// Refused state releases waiters too, since the held state is newer.
	r.ready.Done()
	// Old servers send no revision (0), so their state is always applied.
	if revision != 0 && revision < r.applied {
		return false
	}
	r.routingState = state
	// Servers that predate the shard count send none, and polls can reach them during a rollout.
	if shardNum != 0 {
		r.shardNum = shardNum
	}
	r.applied = revision
	return true
}

// buildState leaves an invalid range cover out of the state and returns its error. A response that
// carries ranges fills no shard map, so an invalid cover never falls through to the shard map.
func buildState(response *types.WatchNamespaceStateResponse) (routingState, error) {
	isRange := len(response.RangeAssignments) > 0
	// Build inverted map: shard ID -> shard owner (executor ID + metadata)
	shardToOwner := make(map[string]*ShardOwner)
	owners := make(map[string]*ShardOwner, len(response.Executors))
	for _, executor := range response.Executors {
		owner := &ShardOwner{
			ExecutorID: executor.ExecutorID,
			Metadata:   executor.Metadata,
		}
		owners[executor.ExecutorID] = owner
		if isRange {
			continue
		}
		for _, shard := range executor.AssignedShards {
			shardToOwner[shard.ShardKey] = owner
		}
	}

	drainedShards := make(map[string]struct{}, len(response.DrainedShardKeys))
	for _, shardKey := range response.DrainedShardKeys {
		drainedShards[shardKey] = struct{}{}
	}

	state := routingState{shardToOwner: shardToOwner, owners: owners, drainedShards: drainedShards}
	if !isRange {
		return state, nil
	}
	cover, err := fromTypesRangeCover(response.RangeAssignments)
	if err != nil {
		return state, fmt.Errorf("build range cover: %w", err)
	}
	state.rangeCover = cover
	return state, nil
}

// fromTypesRangeCover leaves ModRevision zero, since the wire carries no etcd revision.
func fromTypesRangeCover(assignments []*types.RangeAssignment) (*store.RangeCover, error) {
	ranges := make([]*store.RangeAssignment, 0, len(assignments))
	for _, a := range assignments {
		ranges = append(ranges, &store.RangeAssignment{
			ID:         a.GetID(),
			Range:      a.GetRange(),
			ExecutorID: a.GetExecutorID(),
			Status:     a.GetStatus(),
		})
	}
	return store.NewRangeCover(ranges)
}

// lookup waits until state has been applied or the registry is closed.
func (r *registry) lookup(ctx context.Context, shardKey string) (owner *ShardOwner, drained bool, err error) {
	if err := r.ready.Wait(ctx); err != nil {
		return nil, false, fmt.Errorf("wait for first state: %w", err)
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	_, drained = r.drainedShards[shardKey]
	if r.rangeCover != nil {
		// An owner the response does not list yields nil, which the caller treats as a miss.
		return r.owners[r.rangeCover.GetRangeForKey(hash.Fingerprint64String(shardKey)).ExecutorID], drained, nil
	}
	return r.shardToOwner[shardKey], drained, nil
}

// getShardNum waits like lookup, then returns the shard count of the applied state.
func (r *registry) getShardNum(ctx context.Context) (int64, error) {
	if err := r.ready.Wait(ctx); err != nil {
		return 0, fmt.Errorf("wait for first state: %w", err)
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	// Stop releases the wait too, and then no state has been applied.
	if r.shardToOwner == nil {
		return 0, errStoppedBeforeState
	}
	return r.shardNum, nil
}

// resetReady makes lookup wait until state is applied again.
func (r *registry) resetReady() {
	r.ready.Reset()
}

// close releases waiters, since no state arrives once the spectator has stopped.
func (r *registry) close() {
	r.ready.Done()
}

func (r *registry) appliedRevision() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.applied
}

// streamBehind reports whether the current stream has not delivered the polled assignment revision,
// and the revision it last delivered. State from an older server carries no revision and cannot be compared.
func (r *registry) streamBehind(polled int64) (streamed int64, behind bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.streamed, r.streamed != 0 && r.streamed < polled
}
