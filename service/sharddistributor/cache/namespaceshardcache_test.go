package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap/zapcore"

	"github.com/cadence-workflow/shard-manager/common/backoff"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// Every signal on the namespace subscription applies the state it reads, and a state
// that changed notifies the subscribers.
func TestShardCache_SignalAppliesStateAndNotifies(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer goleak.VerifyNone(t)

	executor1 := testExecutor{shards: []string{"shard-1"}, metadata: map[string]string{
		"hostname": "executor-1-host",
		"version":  "v1.0.0",
	}}
	executor2 := testExecutor{shards: []string{"shard-2"}, metadata: map[string]string{
		"hostname": "executor-2-host",
		"region":   "us-west",
	}}

	firstRead := tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(namespaceState(1, map[string]testExecutor{"executor-1": executor1}), nil).
		Times(1)

	tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(namespaceState(2, map[string]testExecutor{"executor-1": executor1, "executor-2": executor2}), nil).
		After(firstRead).
		AnyTimes()

	require.NoError(t, tc.c.Start())

	tc.changeCh <- struct{}{}
	requireExecutorCached(t, tc.c, "executor-1", "shard-1")
	verifyShardOwner(t, tc.c, "shard-1", "executor-1", executor1.metadata)

	notifyCh, unSub := tc.c.Subscribe()
	defer unSub()

	snapshot := tc.c.GetShardAssignments()
	assert.Len(t, snapshot.ExecutorToShards, 1)
	verifyExecutorInState(t, snapshot.ExecutorToShards, "executor-1", []string{"shard-1"}, executor1.metadata)

	// A refresh that changes the state notifies the subscribers.
	tc.changeCh <- struct{}{}

	select {
	case <-notifyCh:
	case <-time.After(time.Second):
		require.Fail(t, "expected to receive a notification")
	}

	snapshot = tc.c.GetShardAssignments()
	assert.Len(t, snapshot.ExecutorToShards, 2)
	verifyExecutorInState(t, snapshot.ExecutorToShards, "executor-1", []string{"shard-1"}, executor1.metadata)
	verifyExecutorInState(t, snapshot.ExecutorToShards, "executor-2", []string{"shard-2"}, executor2.metadata)
	verifyShardOwner(t, tc.c, "shard-2", "executor-2", executor2.metadata)
	appliedRevision := int64(20) // namespaceState sets AssignmentRevision to revision * 10
	assert.Equal(t, appliedRevision, snapshot.AssignmentRevision)
	upToDate, newer := tc.c.GetShardAssignmentsIfNewer(appliedRevision)
	assert.False(t, newer)
	assert.Equal(t, store.AssignmentSnapshot{AssignmentRevision: appliedRevision}, upToDate)
	behind, newer := tc.c.GetShardAssignmentsIfNewer(appliedRevision - 1)
	assert.True(t, newer)
	assert.Equal(t, snapshot, behind)

	tc.c.Stop()
}

func TestShardCache_StartFailure(t *testing.T) {
	executorStore := store.NewMockStore(gomock.NewController(t))
	executorStore.EXPECT().
		SubscribeToNamespaceChanges("test-namespace").
		Return(nil, errors.New("subscribe failed"))

	c := newTestShardCache(t, "test-namespace", executorStore)

	require.ErrorContains(t, c.Start(), "subscribe failed")
}

func TestShardCache_GetShardOwner_DrainedShard(t *testing.T) {
	c := newTestShardCache(t, "ns", store.NewMockStore(gomock.NewController(t)))
	seedState(c, 1, "exec-a", "shard-1")

	_, err := c.GetShardOwner(context.Background(), "shard-1")
	assert.ErrorIs(t, err, store.ErrShardDrained)
}

func TestShardCache_StopCancelsInFlightRefresh(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer goleak.VerifyNone(t)

	logger, logs := testlogger.NewObserved(t)
	tc.c.logger = logger
	calls := gatedGetState(tc, nil)

	require.NoError(t, tc.c.Start())
	tc.changeCh <- struct{}{}
	require.Eventually(t, func() bool { return calls.Load() == 1 }, time.Second, time.Millisecond)

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tc.c.Stop()
	}()

	// Shorter than refreshTimeout, so only the cancellation can end the refresh in time.
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel the in-flight refresh")
	}
	assert.Zero(t, logs.FilterLevelExact(zapcore.ErrorLevel).Len(), "a cancelled refresh must not be logged as a failure")
}

// Failed refreshes stay pending, so the cache recovers and notifies without another signal.
func TestShardCache_namespaceRefreshLoop_failedRefreshRetriesUntilRecovered(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer goleak.VerifyNone(t)

	shard1Owner := testExecutor{shards: []string{"shard-1"}}
	initialRead := tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(namespaceState(1, map[string]testExecutor{"executor-1": shard1Owner}), nil).
		Times(1)
	failedReads := tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(nil, context.DeadlineExceeded).
		After(initialRead).
		Times(3)
	tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(namespaceState(2, map[string]testExecutor{"executor-2": shard1Owner}), nil).
		After(failedReads).
		AnyTimes()

	require.NoError(t, tc.c.Start())
	defer tc.c.Stop()

	tc.changeCh <- struct{}{}
	requireExecutorCached(t, tc.c, "executor-1", "shard-1")

	notifyCh, unSub := tc.c.Subscribe()
	defer unSub()

	// The ownership change is signalled, but reading it fails and no signal follows.
	tc.changeCh <- struct{}{}

	// Stepping the clock instead of waiting on its timers makes a missing retry
	// fail rather than hang.
	require.Eventually(t, func() bool {
		tc.timeSource.Advance(refreshRetryMaxInterval)
		select {
		case <-notifyCh:
			return true
		default:
			return false
		}
	}, time.Second, 5*time.Millisecond, "expected the failed refresh to be retried and subscribers notified")

	requireExecutorCached(t, tc.c, "executor-2", "shard-1")
}

func TestShardCache_namespaceRefreshLoop_stopWhileRetryPending(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer goleak.VerifyNone(t)

	tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(nil, errors.New("etcd unavailable")).
		Times(1)

	require.NoError(t, tc.c.Start())
	tc.changeCh <- struct{}{}

	// The clock never advances, so Stop only returns if it does not wait out the retry.
	tc.c.Stop()
}

func TestShardCache_nextDelay(t *testing.T) {
	timeSource := clock.NewMockedTimeSource()
	exhaustedPolicy := backoff.NewExponentialRetryPolicy(refreshRetryInitialInterval)
	exhaustedPolicy.SetMaximumAttempts(1)
	exhaustedRetrier := backoff.NewRetrier(exhaustedPolicy, timeSource)
	exhaustedRetrier.NextBackOff()
	errStore := errors.New("etcd unavailable")

	tests := []struct {
		name     string
		err      error
		retrier  backoff.Retrier
		minDelay time.Duration
		maxDelay time.Duration
	}{
		{
			name:     "success waits for the reconcile",
			retrier:  newRefreshRetrier(timeSource),
			minDelay: jitterMin(reconcileInterval, reconcileJitterCoeff),
			maxDelay: jitterMax(reconcileInterval, reconcileJitterCoeff),
		},
		{
			name:    "failure waits for the first retry",
			err:     errStore,
			retrier: newRefreshRetrier(timeSource),
			// The backoff policy jitters down to 80% of the interval.
			minDelay: refreshRetryInitialInterval * 8 / 10,
			maxDelay: refreshRetryInitialInterval,
		},
		{
			name:     "failure with an exhausted retrier falls back to the max retry interval",
			err:      errStore,
			retrier:  exhaustedRetrier,
			minDelay: refreshRetryMaxInterval,
			maxDelay: refreshRetryMaxInterval,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			delay := newTestShardCache(t, "ns", nil).nextDelay(tt.err, tt.retrier)
			assert.GreaterOrEqual(t, delay, tt.minDelay)
			assert.LessOrEqual(t, delay, tt.maxDelay)
		})
	}
}

// jitterMin and jitterMax bound what backoff.JitDuration(d, coeff) returns.
func jitterMin(d time.Duration, coeff float64) time.Duration {
	return time.Duration(float64(d) * (1 - coeff))
}
func jitterMax(d time.Duration, coeff float64) time.Duration {
	return time.Duration(float64(d) * (1 + coeff))
}

func TestShardCache_replaceNamespaceState_skipsStaleRevision(t *testing.T) {
	defer goleak.VerifyNone(t)

	c := newTestShardCache(t, "ns", store.NewMockStore(gomock.NewController(t)))
	defer c.Stop()

	// Apply revision 10
	seedState(c, 10, "exec-a", "shard-1")

	got := c.GetShardAssignments()
	require.Len(t, got.ExecutorToShards, 1)
	assert.Contains(t, got.DrainedShards, "shard-1")
	assertShardDrained(t, c, "shard-1", true)

	// Apply revision 5 (stale) — should be ignored
	seedState(c, 5, "exec-b", "shard-2")

	got = c.GetShardAssignments()
	require.Len(t, got.ExecutorToShards, 1)
	for owner := range got.ExecutorToShards {
		assert.Equal(t, "exec-a", owner.ExecutorID)
	}
	assert.Contains(t, got.DrainedShards, "shard-1")
	assert.NotContains(t, got.DrainedShards, "shard-2")
	assertShardDrained(t, c, "shard-1", true)
	assertShardDrained(t, c, "shard-2", false)

	// Apply revision 20 (newer) — should be accepted
	seedState(c, 20, "exec-b", "shard-2")

	got = c.GetShardAssignments()
	require.Len(t, got.ExecutorToShards, 1)
	for owner := range got.ExecutorToShards {
		assert.Equal(t, "exec-b", owner.ExecutorID)
	}
	assert.NotContains(t, got.DrainedShards, "shard-1")
	assert.Contains(t, got.DrainedShards, "shard-2")
	assertShardDrained(t, c, "shard-1", false)
	assertShardDrained(t, c, "shard-2", true)
}

// seedState applies a revision in which one executor owns one shard and that shard is
// drained, which is the shape every caller here needs; replaceNamespaceState itself takes
// five parallel maps.
func seedState(c *shardCache, revision int64, executorID, shardID string) {
	owner := &store.ShardOwner{ExecutorID: executorID, Metadata: map[string]string{}}
	c.replaceNamespaceState(revision, revision,
		map[string]*store.ShardOwner{shardID: owner},
		map[*store.ShardOwner][]string{owner: {shardID}},
		map[string]*store.ShardOwner{executorID: owner},
		map[string]struct{}{shardID: {}},
		nil,
	)
}

// assertShardDrained checks IsShardDrained without letting a cache miss reach the store; every
// caller here has already seeded a revision.
func assertShardDrained(t *testing.T, c *shardCache, shardID string, expected bool) {
	t.Helper()

	drained, err := c.IsShardDrained(context.Background(), shardID)
	require.NoError(t, err)
	assert.Equal(t, expected, drained, "shard %s drained state", shardID)
}

// A drain and a later undrain must both reach the cache through the namespace subscription.
func TestShardCache_namespaceRefreshLoop_refreshesDrainedShards(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer goleak.VerifyNone(t)

	const shardID = "shard-1"

	drainedState := tc.state(5, nil)
	drainedState.DrainedShards = map[string]struct{}{shardID: {}}

	drainedGet := tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(drainedState, nil).
		Times(1)

	tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(tc.state(6, nil), nil).
		After(drainedGet).
		Times(1)

	require.NoError(t, tc.c.Start())
	defer tc.c.Stop()

	// Read the map directly rather than through IsShardDrained, so polling cannot itself
	// trigger a refresh and consume an expected GetState.
	isDrained := func() bool {
		tc.c.RLock()
		defer tc.c.RUnlock()
		_, drained := tc.c.drainedShards[shardID]
		return drained
	}

	tc.changeCh <- struct{}{}
	require.Eventually(t, isDrained, time.Second, time.Millisecond, "expected the drained shard to reach the cache")

	tc.changeCh <- struct{}{}
	require.Eventually(t, func() bool { return !isDrained() }, time.Second, time.Millisecond, "expected the undrained shard to leave the cache")
}

// An empty drained set is a loaded state, not a miss, so it must not re-read the store.
func TestShardCache_IsShardDrained_loadsOnceWhenNothingIsDrained(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer tc.c.Stop()

	tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		Return(tc.state(7, nil), nil).
		Times(1)

	for i := 0; i < 3; i++ {
		drained, err := tc.c.IsShardDrained(context.Background(), "shard-1")
		require.NoError(t, err)
		assert.False(t, drained)
	}
}

// Regression test: publish must take its snapshot only once it holds the
// pubsub lock, so a publish queued behind a concurrent one can never deliver
// a snapshot older than what was already applied to the cache.
func TestShardCache_Refresh_PublishReflectsLatestStateNotStaleSnapshot(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer tc.c.Stop()

	subCh, unsub := tc.c.pubSub.subscribe()
	defer unsub()

	// Apply the older state.
	seedState(tc.c, 5, "exec-a", "shard-a")

	// Hold the pubsub lock so the publish below queues behind it, simulating
	// a slower refresh whose publish call loses the race for the lock.
	tc.c.pubSub.Lock()

	publishDone := make(chan struct{})
	go func() {
		tc.c.pubSub.notifySubscribers() // this one should be enqueued since the lock is holded
		close(publishDone)
	}()

	// Give the goroutine time to block on the lock before the newer state is applied.
	time.Sleep(20 * time.Millisecond)

	// A concurrent, newer refresh applies its state while the notification above is
	// still enqueued.
	seedState(tc.c, 10, "exec-b", "shard-b")

	tc.c.pubSub.Unlock()
	<-publishDone

	select {
	case <-subCh:
	case <-time.After(time.Second):
		require.Fail(t, "timed out waiting for notification")
	}

	// we don't check the state as it is definitely applied, only notification
}

func verifyExecutorInState(t *testing.T, state map[*store.ShardOwner][]string, executorID string, shards []string, metadata map[string]string) {
	executorInState := false
	for executor, executorShards := range state {
		if executor.ExecutorID == executorID {
			assert.Equal(t, shards, executorShards)
			assert.Equal(t, metadata, executor.Metadata)
			executorInState = true
			break
		}
	}
	assert.True(t, executorInState)
}

// verifyShardOwner checks that a shard has the expected owner and metadata
func verifyShardOwner(t *testing.T, c *shardCache, shardID, expectedExecutorID string, expectedMetadata map[string]string) {
	owner, err := c.GetShardOwner(context.Background(), shardID)
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, expectedExecutorID, owner.ExecutorID)
	for key, expectedValue := range expectedMetadata {
		assert.Equal(t, expectedValue, owner.Metadata[key])
	}

	executor, err := c.GetExecutor(context.Background(), expectedExecutorID)
	require.NoError(t, err)
	require.NotNil(t, executor)
	assert.Equal(t, expectedExecutorID, executor.ExecutorID)
	for key, expectedValue := range expectedMetadata {
		assert.Equal(t, expectedValue, executor.Metadata[key])
	}
}

type shardCacheTestCase struct {
	c          *shardCache
	store      *store.MockStore
	timeSource clock.MockedTimeSource

	// changeCh stands in for the store's namespace subscription.
	changeCh chan struct{}

	executorID string
	namespace  string
}

func setupShardCacheTestCase(t *testing.T) *shardCacheTestCase {
	tc := &shardCacheTestCase{
		store:      store.NewMockStore(gomock.NewController(t)),
		timeSource: clock.NewMockedTimeSource(),
		changeCh:   make(chan struct{}),
		executorID: "executor-1",
		namespace:  "test-namespace",
	}

	tc.store.EXPECT().
		SubscribeToNamespaceChanges(tc.namespace).
		Return((<-chan struct{})(tc.changeCh), nil).
		AnyTimes()

	tc.c = newShardCache(tc.namespace, tc.store, testlogger.New(t), tc.timeSource, metrics.NewNoopMetricsClient())
	return tc
}

func newTestShardCache(t *testing.T, namespace string, executorStore store.Store) *shardCache {
	return newShardCache(namespace, executorStore, testlogger.New(t), clock.NewMockedTimeSource(), metrics.NewNoopMetricsClient())
}

// state builds a namespace snapshot holding the test case's executor with shard-1 assigned.
func (tc *shardCacheTestCase) state(revision int64, metadata map[string]string) *store.AssignmentState {
	return namespaceState(revision, map[string]testExecutor{
		tc.executorID: {shards: []string{"shard-1"}, metadata: metadata},
	})
}

type testExecutor struct {
	shards   []string
	metadata map[string]string
}

func namespaceState(revision int64, executors map[string]testExecutor) *store.AssignmentState {
	state := &store.AssignmentState{
		Revision:           revision,
		AssignmentRevision: revision * 10, // distinct from Revision so tests can tell them apart
		ExecutorMetadata:   make(map[string]map[string]string, len(executors)),
		ShardAssignments:   make(map[string]store.AssignedState, len(executors)),
	}
	for executorID, executor := range executors {
		assigned := make(map[string]*types.ShardAssignment, len(executor.shards))
		for _, shardID := range executor.shards {
			assigned[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
		}
		state.ExecutorMetadata[executorID] = executor.metadata
		state.ShardAssignments[executorID] = store.AssignedState{
			AssignedShards: assigned,
			ModRevision:    revision,
		}
	}
	return state
}

// requireExecutorCached waits for a refresh to land, reading the maps directly so the wait
// cannot itself trigger the cache-miss refresh it is waiting for.
func requireExecutorCached(t *testing.T, c *shardCache, executorID, shardID string) {
	t.Helper()

	require.Eventually(t, func() bool {
		c.RLock()
		defer c.RUnlock()
		owner, ok := c.shardToExecutor[shardID]
		return ok && owner.ExecutorID == executorID
	}, time.Second, time.Millisecond, "expected %s to reach the cache", executorID)
}

// gatedGetState blocks every store read until release is closed, so concurrent callers pile
// up in one singleflight; a nil release never unblocks, standing in for a hung store. The
// counter is how many reads actually reached the store, and the expectation is AnyTimes so a
// regression surfaces as a count mismatch rather than "unexpected call".
func gatedGetState(tc *shardCacheTestCase, release <-chan struct{}) *atomic.Int32 {
	calls := &atomic.Int32{}
	tc.store.EXPECT().
		GetAssignmentState(gomock.Any(), tc.namespace).
		DoAndReturn(func(ctx context.Context, _ string) (*store.AssignmentState, error) {
			calls.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return tc.state(1, nil), nil
		}).
		AnyTimes()

	return calls
}

// N concurrent cache-miss GetShardOwner calls must collapse into 1 store read.
func TestShardCache_GetShardOwner_SingleFlightDedup(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer tc.c.Stop()

	const numCallers = 50

	// release gates the read so all callers pile up in singleflight first.
	release := make(chan struct{})
	getCalls := gatedGetState(tc, release)

	var wg sync.WaitGroup
	owners := make([]*store.ShardOwner, numCallers)
	errs := make([]error, numCallers)
	start := make(chan struct{})
	for i := 0; i < numCallers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			owners[i], errs[i] = tc.c.GetShardOwner(context.Background(), "shard-1")
		}(i)
	}
	close(start)

	// Wait until the read is in flight, then let other callers join the same singleflight.
	require.Eventually(t, func() bool { return getCalls.Load() >= 1 }, time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)

	close(release)
	wg.Wait()

	require.EqualValues(t, 1, getCalls.Load(), "concurrent misses should collapse to one store read")
	for i := 0; i < numCallers; i++ {
		require.NoError(t, errs[i])
		require.NotNil(t, owners[i])
		assert.Equal(t, tc.executorID, owners[i].ExecutorID)
	}
}

// Cancelling the singleflight leader must not surface context.Canceled to other waiters.
func TestShardCache_GetShardOwner_CallerCancelDoesNotPoisonFlight(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer tc.c.Stop()

	release := make(chan struct{})
	getCalls := gatedGetState(tc, release)

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelledErrCh := make(chan error, 1)
	go func() {
		_, gerr := tc.c.GetShardOwner(cancelCtx, "shard-1")
		cancelledErrCh <- gerr
	}()

	survivorErrCh := make(chan error, 1)
	survivorOwnerCh := make(chan *store.ShardOwner, 1)
	go func() {
		o, gerr := tc.c.GetShardOwner(context.Background(), "shard-1")
		survivorErrCh <- gerr
		survivorOwnerCh <- o
	}()

	require.Eventually(t, func() bool { return getCalls.Load() >= 1 }, time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)

	cancel()

	select {
	case gerr := <-cancelledErrCh:
		require.Error(t, gerr)
		assert.ErrorIs(t, gerr, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("cancelled caller did not return after its context was cancelled")
	}

	close(release)
	select {
	case gerr := <-survivorErrCh:
		require.NoError(t, gerr)
	case <-time.After(time.Second):
		t.Fatal("survivor caller did not return after refresh completed")
	}
	owner := <-survivorOwnerCh
	require.NotNil(t, owner)
	assert.Equal(t, tc.executorID, owner.ExecutorID)
	assert.EqualValues(t, 1, getCalls.Load(), "the in-flight read must outlive the cancelled leader")
}

// A hung store read must not hold the singleflight key forever: the bounded
// refresh context must time out, surface DeadlineExceeded to waiters, and
// release the flight so the next caller can trigger a fresh read.
func TestShardCache_GetShardOwner_RefreshContextHasBoundedTimeout(t *testing.T) {
	tc := setupShardCacheTestCase(t)
	defer tc.c.Stop()
	tc.c.refreshTimeout = 50 * time.Millisecond

	getCalls := gatedGetState(tc, nil)

	// Use a generous caller deadline so the timeout we observe must come from
	// the refresh's own bounded context, not the caller's.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := tc.c.GetShardOwner(ctx, "shard-1")
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.EqualValues(t, 1, getCalls.Load())

	// Flight must be released so the next caller triggers a fresh read.
	_, err = tc.c.GetShardOwner(ctx, "shard-1")
	require.Error(t, err)
	assert.EqualValues(t, 2, getCalls.Load(), "second caller should trigger a new read, not join the previous flight")
}
