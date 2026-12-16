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
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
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

type cachedNamespaceState struct {
	shardToExecutor  map[string]*store.ShardOwner   // shardID -> shardOwner
	executorToShards map[*store.ShardOwner][]string // executor -> shardIDs
	drainedShards    map[string]struct{}            // set of shard IDs marked drained
	lastRevision     int64                          // etcd store revision of the last applied state
	assignmentRev    int64                          // assignment revision of the last applied state
}

func newCachedNamespaceState() cachedNamespaceState {
	return cachedNamespaceState{
		shardToExecutor:  make(map[string]*store.ShardOwner),
		executorToShards: make(map[*store.ShardOwner][]string),
		drainedShards:    make(map[string]struct{}),
	}
}

type shardCache struct {
	sync.RWMutex
	state         cachedNamespaceState
	namespace     string
	namespaceType string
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
func NewShardCache(nsCfg config.Namespace, executorStore store.Store, logger log.Logger, timeSource clock.TimeSource) ShardCache {
	return newShardCache(nsCfg, executorStore, logger, timeSource)
}

func newShardCache(nsCfg config.Namespace, executorStore store.Store, logger log.Logger, timeSource clock.TimeSource) *shardCache {
	return &shardCache{
		state:          newCachedNamespaceState(),
		namespace:      nsCfg.Name,
		namespaceType:  nsCfg.Type,
		logger:         logger.WithTags(tag.ShardNamespace(nsCfg.Name)),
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
	// A range namespace has no shards, so skip the lookup and its etcd read.
	if c.namespaceType == config.NamespaceTypeRange {
		return nil, store.ErrShardNotFound
	}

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
// loaded state at all
func (c *shardCache) lookupDrained(shardID string) (drained, loaded bool) {
	c.RLock()
	defer c.RUnlock()

	_, drained = c.state.drainedShards[shardID]
	return drained, c.state.lastRevision > 0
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

func (c *shardCache) RangeCover() *store.RangeCover {
	c.RLock()
	defer c.RUnlock()
	return c.rangeCover
}

func (c *shardCache) GetShardAssignmentsIfNewer(knownRevision int64) (store.AssignmentSnapshot, bool) {
	c.RLock()
	defer c.RUnlock()
	if c.state.assignmentRev <= knownRevision {
		return store.AssignmentSnapshot{AssignmentRevision: c.state.assignmentRev}, false
	}
	return c.snapshotLocked(), true
}

// snapshotLocked copies the cached state. The caller must hold the lock.
func (c *shardCache) snapshotLocked() store.AssignmentSnapshot {
	shardAssignments := make(map[*store.ShardOwner][]string, len(c.state.executorToShards))
	for executor, shardIDs := range c.state.executorToShards {
		shardAssignments[executor] = slices.Clone(shardIDs)
	}

	return store.AssignmentSnapshot{
		ExecutorToShards:   shardAssignments,
		DrainedShards:      maps.Clone(c.state.drainedShards),
		RangeCover:         c.rangeCover,
		AssignmentRevision: c.state.assignmentRev,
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

// applyNamespaceState drops the other type's assignments, which can only be leftovers from a type switch.
func (c *shardCache) applyNamespaceState(state *store.AssignmentState) bool {
	rangeNamespace := c.namespaceType == config.NamespaceTypeRange
	shardOwners := make(map[string]*store.ShardOwner)
	newState := cachedNamespaceState{
		shardToExecutor:  make(map[string]*store.ShardOwner),
		executorToShards: make(map[*store.ShardOwner][]string),
		drainedShards:    state.DrainedShards,
		lastRevision:     state.Revision,
		assignmentRev:    state.AssignmentRevision,
	}
	for executorID, executorMetadata := range state.ExecutorMetadata {
		shardOwner := getOrCreateShardOwner(shardOwners, executorID)

		if assigned, ok := state.ShardAssignments[executorID]; ok && !rangeNamespace {
			shardIDs := make([]string, 0, len(assigned.AssignedShards))
			for shardID := range assigned.AssignedShards {
				newState.shardToExecutor[shardID] = shardOwner
				shardIDs = append(shardIDs, shardID)
			}
			newState.executorToShards[shardOwner] = shardIDs
		}

		maps.Copy(shardOwner.Metadata, executorMetadata)
	}

	var ranges []*store.RangeAssignment
	if rangeNamespace {
		ranges = state.Ranges
	}
	return c.replaceNamespaceState(newState, shardOwners, ranges)
}

func (c *shardCache) replaceNamespaceState(
	newState cachedNamespaceState,
	shardOwners map[string]*store.ShardOwner,
	ranges []*store.RangeAssignment,
) bool {
	c.Lock()
	defer c.Unlock()

	if newState.lastRevision <= c.state.lastRevision {
		c.logger.Debug("skipping stale cache update",
			tag.Dynamic("storeRevision", newState.lastRevision),
			tag.Dynamic("lastRevision", c.state.lastRevision),
		)
		return false
	}

	cover := c.nextRangeCoverLocked(ranges)
	addRangeOwners(newState.executorToShards, cover, shardOwners)

	c.state = newState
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

// addRangeOwners adds each cover owner with an empty shard list.
// An owner with no metadata record is skipped, since a client could not route to it.
func addRangeOwners(executorState map[*store.ShardOwner][]string, cover *store.RangeCover, owners map[string]*store.ShardOwner) {
	if cover == nil {
		return
	}
	for _, r := range cover.Ranges() {
		if owner, ok := owners[r.ExecutorID]; ok {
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
	shardOwner, ok := c.state.shardToExecutor[shardID]
	c.RUnlock()
	if ok {
		return shardOwner, nil
	}

	if err := c.refreshSingleFlight(ctx); err != nil {
		return nil, fmt.Errorf("refresh for namespace %s: %w", c.namespace, err)
	}

	c.RLock()
	shardOwner, ok = c.state.shardToExecutor[shardID]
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
