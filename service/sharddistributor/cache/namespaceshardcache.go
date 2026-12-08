package cache

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/cadence-workflow/shard-manager/common/backoff"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

const (
	// refreshSingleFlightKey is the shared singleflight key for cache-miss
	// triggered full refreshes.
	refreshSingleFlightKey = "refresh"

	// refreshOperationTimeout caps how long a singleflighted refresh can keep
	// the singleflight key occupied. The etcd client config
	// only sets DialTimeout, so without this bound a hung Get would block
	// every joiner indefinitely.
	refreshOperationTimeout = 5 * time.Second

	// Retry bounds for a failed refresh.
	refreshRetryInitialInterval = 10 * time.Millisecond
	refreshRetryMaxInterval     = time.Second

	// Reconcile interval for periodic reconciliations.
	reconcileInterval    = 10 * time.Second
	reconcileJitterCoeff = 0.2
)

type namespaceSnapshot struct {
	shardToExecutor  map[string]*store.ShardOwner   // shardID -> shardOwner
	executorToShards map[*store.ShardOwner][]string // executor -> shardIDs
	drainedShards    map[string]struct{}            // set of shard IDs marked drained
	lastRevision     int64                          // etcd store revision of the last applied snapshot
	assignmentRev    int64                          // assignment revision of the last applied snapshot
}

func newNamespaceSnapshot() namespaceSnapshot {
	return namespaceSnapshot{
		shardToExecutor:  make(map[string]*store.ShardOwner),
		executorToShards: make(map[*store.ShardOwner][]string),
		drainedShards:    make(map[string]struct{}),
	}
}

type shardCache struct {
	sync.RWMutex
	snapshot      namespaceSnapshot
	namespace     string
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	logger        log.Logger
	executorStore store.Store
	pubSub        *executorStatePubSub
	timeSource    clock.TimeSource

	// refreshSF deduplicates concurrent cache-miss refreshes. When N callers
	// simultaneously miss the cache, only one of them performs the etcd read;
	// the rest wait on the shared result.
	refreshSF singleflight.Group
	// refreshTimeout bounds an in-flight refresh; defaults to
	// refreshOperationTimeout.
	refreshTimeout time.Duration

	// rangeCover is the last valid range cover read, nil while no ranges are stored or none was valid.
	rangeCover *store.RangeCover
}

var _ ShardCache = (*shardCache)(nil)

// NewShardCache builds the cache of one namespace.
func NewShardCache(namespace string, executorStore store.Store, logger log.Logger, timeSource clock.TimeSource) ShardCache {
	return newShardCache(namespace, executorStore, logger, timeSource)
}

func newShardCache(namespace string, executorStore store.Store, logger log.Logger, timeSource clock.TimeSource) *shardCache {
	return &shardCache{
		snapshot:       newNamespaceSnapshot(),
		namespace:      namespace,
		logger:         logger.WithTags(tag.ShardNamespace(namespace)),
		executorStore:  executorStore,
		pubSub:         newExecutorStatePubSub(),
		timeSource:     timeSource,
		refreshTimeout: refreshOperationTimeout,
	}
}

func (c *shardCache) Start() error {
	changeCh, err := c.executorStore.SubscribeToNamespaceChanges(c.namespace)
	if err != nil {
		return fmt.Errorf("subscribe to namespace changes: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.wg.Go(func() { c.namespaceRefreshLoop(ctx, changeCh) })

	return nil
}

func (c *shardCache) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
}

// GetShardOwner returns the owner of the shard.
// Drained shards return ErrShardDrained rather than the last assigned owner
func (c *shardCache) GetShardOwner(ctx context.Context, shardID string) (*store.ShardOwner, error) {
	drained, err := c.IsShardDrained(ctx, shardID)
	if err != nil {
		return nil, fmt.Errorf("check shard drained: %w", err)
	}
	if drained {
		return nil, store.ErrShardDrained
	}

	shardOwner, err := c.lookupShardOwner(ctx, shardID)
	if err != nil {
		return nil, fmt.Errorf("lookup shard owner: %w", err)
	}
	if shardOwner != nil {
		return shardOwner, nil
	}

	return nil, store.ErrShardNotFound
}

// IsShardDrained answers from the cached drained set, which the namespace watch keeps current
func (c *shardCache) IsShardDrained(ctx context.Context, shardID string) (bool, error) {
	if drained, loaded := c.lookupDrained(shardID); loaded {
		return drained, nil
	}

	if err := c.refreshSingleFlight(ctx); err != nil {
		return false, fmt.Errorf("refresh for namespace %s: %w", c.namespace, err)
	}

	drained, _ := c.lookupDrained(shardID)
	return drained, nil
}

// lookupDrained reports whether the shard is drained, and whether the cache holds a
// loaded snapshot at all
func (c *shardCache) lookupDrained(shardID string) (drained, loaded bool) {
	c.RLock()
	defer c.RUnlock()

	_, drained = c.snapshot.drainedShards[shardID]
	return drained, c.snapshot.lastRevision > 0
}

func (c *shardCache) Subscribe() (<-chan struct{}, func()) {
	return c.pubSub.subscribe()
}

// newRefreshRetrier handles the backoff for failed refreshes (never expires).
func newRefreshRetrier(timeSource clock.TimeSource) backoff.Retrier {
	retryPolicy := backoff.NewExponentialRetryPolicy(refreshRetryInitialInterval)
	retryPolicy.SetMaximumInterval(refreshRetryMaxInterval)
	retryPolicy.SetExpirationInterval(backoff.NoInterval)
	return backoff.NewRetrier(retryPolicy, timeSource)
}

func (c *shardCache) namespaceRefreshLoop(ctx context.Context, changeCh <-chan struct{}) {
	retrier := newRefreshRetrier(c.timeSource)

	delay := c.nextDelay(nil, retrier)
	for c.waitForRefresh(ctx, changeCh, delay) {
		err := c.refreshWithTimeout(ctx)
		if ctx.Err() != nil {
			return
		}
		delay = c.nextDelay(err, retrier)
	}
}

// waitForRefresh waits for a change signal or delay, returning false on stop.
func (c *shardCache) waitForRefresh(ctx context.Context, changeCh <-chan struct{}, delay time.Duration) bool {
	timer := c.timeSource.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		c.logger.Info("context done, exiting namespaceRefreshLoop")
		return false

	case _, ok := <-changeCh:
		if !ok {
			c.logger.Info("namespace change channel closed, exiting namespaceRefreshLoop")
			return false
		}
		return true

	case <-timer.Chan():
		return true
	}
}

// nextDelay is the duration to wait before the next refresh, either a retry or a reconcile.
func (c *shardCache) nextDelay(err error, retrier backoff.Retrier) time.Duration {
	if err == nil {
		retrier.Reset()
		return backoff.JitDuration(reconcileInterval, reconcileJitterCoeff)
	}

	// The watch signals every host at once. The retry policy already jitters below its max,
	// so jittering again here would overshoot refreshRetryMaxInterval.
	// An exhausted retrier returns a non-positive delay, so this defensively falls back to the max
	// retry interval, we should never stop retrying.
	retryIn := retrier.NextBackOff()
	if retryIn <= 0 {
		retryIn = refreshRetryMaxInterval
	}
	c.logger.Error("failed to refresh namespace shard to executor, retrying",
		tag.Error(err), tag.Dynamic("retryIn", retryIn))
	return retryIn
}

func (c *shardCache) refresh(ctx context.Context) error {
	updated, err := c.refreshNamespaceState(ctx)
	if err != nil {
		return fmt.Errorf("refresh namespace state: %w", err)
	}

	if updated {
		c.pubSub.notifySubscribers()
	}
	return nil
}

// refreshWithTimeout refreshes under ctx bounded by refreshTimeout.
func (c *shardCache) refreshWithTimeout(ctx context.Context) error {
	refreshCtx, cancel := context.WithTimeout(ctx, c.refreshTimeout)
	defer cancel()
	return c.refresh(refreshCtx)
}

func (c *shardCache) GetShardAssignments() store.AssignmentSnapshot {
	c.RLock()
	defer c.RUnlock()
	return c.snapshotLocked()
}

func (c *shardCache) GetShardAssignmentsIfNewer(knownRevision int64) (store.AssignmentSnapshot, bool) {
	c.RLock()
	defer c.RUnlock()
	if c.snapshot.assignmentRev <= knownRevision {
		return store.AssignmentSnapshot{AssignmentRevision: c.snapshot.assignmentRev}, false
	}
	return c.snapshotLocked(), true
}

// snapshotLocked copies the cached state. The caller must hold the lock.
func (c *shardCache) snapshotLocked() store.AssignmentSnapshot {
	shardAssignments := make(map[*store.ShardOwner][]string, len(c.snapshot.executorToShards))
	for executor, shardIDs := range c.snapshot.executorToShards {
		shardAssignments[executor] = slices.Clone(shardIDs)
	}

	return store.AssignmentSnapshot{
		ExecutorToShards:   shardAssignments,
		DrainedShards:      maps.Clone(c.snapshot.drainedShards),
		RangeCover:         c.rangeCover,
		AssignmentRevision: c.snapshot.assignmentRev,
	}
}

// refreshNamespaceState reads every keyspace the cache tracks at one store revision.
func (c *shardCache) refreshNamespaceState(ctx context.Context) (bool, error) {
	state, err := c.executorStore.GetAssignmentState(ctx, c.namespace)
	if err != nil {
		return false, fmt.Errorf("get assignment state for namespace %s: %w", c.namespace, err)
	}

	return c.applyNamespaceState(state), nil
}

func (c *shardCache) applyNamespaceState(state *store.AssignmentState) bool {
	shardOwners := make(map[string]*store.ShardOwner)
	snapshot := namespaceSnapshot{
		shardToExecutor:  make(map[string]*store.ShardOwner),
		executorToShards: make(map[*store.ShardOwner][]string),
		drainedShards:    state.DrainedShards,
		lastRevision:     state.Revision,
		assignmentRev:    state.AssignmentRevision,
	}
	for executorID, executorMetadata := range state.ExecutorMetadata {
		shardOwner := getOrCreateShardOwner(shardOwners, executorID)

		if assigned, ok := state.ShardAssignments[executorID]; ok {
			shardIDs := make([]string, 0, len(assigned.AssignedShards))
			for shardID := range assigned.AssignedShards {
				snapshot.shardToExecutor[shardID] = shardOwner
				shardIDs = append(shardIDs, shardID)
			}
			snapshot.executorToShards[shardOwner] = shardIDs
		}

		maps.Copy(shardOwner.Metadata, executorMetadata)
	}

	return c.replaceNamespaceState(snapshot, shardOwners, state.Ranges)
}

func (c *shardCache) replaceNamespaceState(
	next namespaceSnapshot,
	shardOwners map[string]*store.ShardOwner,
	ranges []*store.RangeAssignment,
) bool {
	c.Lock()
	defer c.Unlock()

	if next.lastRevision <= c.snapshot.lastRevision {
		c.logger.Debug("skipping stale cache update",
			tag.Dynamic("storeRevision", next.lastRevision),
			tag.Dynamic("lastRevision", c.snapshot.lastRevision),
		)
		return false
	}

	cover := c.nextRangeCoverLocked(ranges)
	addRangeOwners(next.executorToShards, cover, shardOwners)

	c.snapshot = next
	c.rangeCover = cover
	return true
}

// nextRangeCoverLocked returns nil when no ranges are stored, and the current cover when they do
// not form a valid one. The caller must hold the lock.
func (c *shardCache) nextRangeCoverLocked(ranges []*store.RangeAssignment) *store.RangeCover {
	// The read is at one revision, so an empty one means no ranges are stored.
	if len(ranges) == 0 {
		return nil
	}

	cover, err := store.NewRangeCover(ranges)
	if err != nil {
		c.logger.Error("invalid range cover, keeping the previous one", tag.Error(err))
		return c.rangeCover
	}
	return cover
}

// addRangeOwners adds each cover owner that has a metadata record, keeping the discrete shards it
// already has. An owner with no record is skipped, since a client could not route to it.
func addRangeOwners(executorState map[*store.ShardOwner][]string, cover *store.RangeCover, owners map[string]*store.ShardOwner) {
	if cover == nil {
		return
	}
	for _, r := range cover.Ranges() {
		owner, ok := owners[r.ExecutorID]
		if !ok {
			continue
		}
		if _, ok := executorState[owner]; !ok {
			executorState[owner] = nil
		}
	}
}

// getOrCreateShardOwner retrieves an existing ShardOwner from the map or creates a new one if it doesn't exist
func getOrCreateShardOwner(shardOwners map[string]*store.ShardOwner, executorID string) *store.ShardOwner {
	shardOwner, ok := shardOwners[executorID]
	if !ok {
		shardOwner = &store.ShardOwner{
			ExecutorID: executorID,
			Metadata:   make(map[string]string),
		}
		shardOwners[executorID] = shardOwner
	}
	return shardOwner
}

// lookupShardOwner returns the owner of the shard. On a miss it refreshes the cache and
// looks again, and it returns nil when the shard still has no owner.
func (c *shardCache) lookupShardOwner(ctx context.Context, shardID string) (*store.ShardOwner, error) {
	c.RLock()
	shardOwner, ok := c.snapshot.shardToExecutor[shardID]
	c.RUnlock()
	if ok {
		return shardOwner, nil
	}

	if err := c.refreshSingleFlight(ctx); err != nil {
		return nil, fmt.Errorf("refresh for namespace %s: %w", c.namespace, err)
	}

	c.RLock()
	shardOwner, ok = c.snapshot.shardToExecutor[shardID]
	c.RUnlock()
	if ok {
		return shardOwner, nil
	}
	return nil, nil
}

// refreshSingleFlight collapses concurrent cache-miss refreshes into a single
// etcd read.
func (c *shardCache) refreshSingleFlight(ctx context.Context) error {
	ch := c.refreshSF.DoChan(refreshSingleFlightKey, func() (interface{}, error) {
		// Detached from ctx so the leader's cancellation cannot poison the flight
		// for joiners. refreshWithTimeout still bounds it, so a hung etcd read
		// cannot hold the singleflight key indefinitely.
		return nil, c.refreshWithTimeout(context.Background())
	})

	select {
	case <-ctx.Done():
		return ctx.Err()
	case res := <-ch:
		return res.Err
	}
}
