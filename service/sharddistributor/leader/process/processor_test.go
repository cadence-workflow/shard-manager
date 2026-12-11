package process

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/cadence-workflow/shard-manager/common"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

type testDependencies struct {
	ctrl         *gomock.Controller
	store        *store.MockStore
	election     *store.MockElection
	timeSource   clock.MockedTimeSource
	factory      Factory
	cfg          config.Namespace
	sdConfig     *config.Config
	observedLogs *observer.ObservedLogs

	maxAssignShardsExecutors int
}

func setupProcessorTest(t *testing.T) *testDependencies {
	ctrl := gomock.NewController(t)
	mockedClock := clock.NewMockedTimeSource()
	deps := &testDependencies{
		ctrl:       ctrl,
		store:      store.NewMockStore(ctrl),
		election:   store.NewMockElection(ctrl),
		timeSource: mockedClock,
		cfg:        config.Namespace{Name: "test-ns", ShardNum: 2, Type: config.NamespaceTypeFixed},

		maxAssignShardsExecutors: 100,
	}
	deps.store.EXPECT().MaxAssignShardsExecutors().DoAndReturn(func() int {
		return deps.maxAssignShardsExecutors
	}).AnyTimes()
	deps.sdConfig = &config.Config{
		LoadBalancingMode: func(namespace string) string {
			return config.LoadBalancingModeNAIVE
		},
		LoadBalancingNaive: config.LoadBalancingNaiveConfig{
			MaxDeviation: func(namespace string) float64 {
				return 2.0
			},
		},
	}

	logger, observedLogs := testlogger.NewObserved(t)
	deps.observedLogs = observedLogs

	deps.factory = NewProcessorFactory(
		logger,
		metrics.NewNoopMetricsClient(),
		mockedClock,
		config.ShardDistribution{
			Process: config.LeaderProcess{
				Period:       time.Second,
				HeartbeatTTL: time.Second,
			},
		},
		deps.sdConfig,
	)
	return deps
}

func TestRunAndTerminate(t *testing.T) {
	defer goleak.VerifyNone(t)

	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election)
	ctx, cancel := context.WithCancel(context.Background())

	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{}, nil).AnyTimes()
	// The term only ends when the store closes the channel, which it does when ctx ends.
	// A closed channel lets the term finish so Terminate does not block.
	updateChan := make(chan int64)
	close(updateChan)
	mocks.store.EXPECT().SubscribeToExecutorStatusChanges(gomock.Any(), mocks.cfg.Name).Return(updateChan, nil).AnyTimes()

	err := processor.Run(ctx)
	require.NoError(t, err)

	err = processor.Run(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "processor is already running")

	err = processor.Terminate(context.Background())
	require.NoError(t, err)

	err = processor.Terminate(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "processor has not been started")

	cancel()
}

func TestTerminate_DoesNotWaitForRebalanceCooldown(t *testing.T) {
	defer goleak.VerifyNone(t)

	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election)

	// The channel stays open, so only the end of the term can stop the loop.
	updateChan := make(chan int64, 1)
	updateChan <- 1
	mocks.store.EXPECT().SubscribeToExecutorStatusChanges(gomock.Any(), mocks.cfg.Name).Return(updateChan, nil)
	// Only the initial rebalance runs, the pending change ends with the term.
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{}, nil).Times(1)

	require.NoError(t, processor.Run(context.Background()))
	// The pending change is waiting for the cooldown.
	mocks.timeSource.BlockUntil(1)

	// The clock is never advanced, so the cooldown never expires.
	done := make(chan struct{})
	go func() {
		assert.NoError(t, processor.Terminate(context.Background()))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Terminate waited for the rebalance cooldown")
	}
}

func TestRebalanceShards_InitialDistribution(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	state := map[string]store.HeartbeatState{
		"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-2": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{Executors: state}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
			assert.Len(t, request.ShardAssignments, 2)
			assert.Len(t, request.ShardAssignments["exec-1"].AssignedShards, 1)
			assert.Len(t, request.ShardAssignments["exec-2"].AssignedShards, 1)
			assert.Lenf(t, request.ShardAssignments["exec-1"].ShardHandoverStats, 0, "no handover stats should be present on initial assignment")
			assert.Lenf(t, request.ShardAssignments["exec-2"].ShardHandoverStats, 0, "no handover stats should be present on initial assignment")
			return nil
		},
	)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)
}

func TestRebalanceShards_ExecutorRemoved(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	heartbeats := map[string]store.HeartbeatState{
		"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-2": {Status: types.ExecutorStatusDRAINING, LastHeartbeat: now},
	}
	assignments := map[string]store.AssignedState{
		"exec-2": {
			AssignedShards: map[string]*types.ShardAssignment{
				"0": {Status: types.AssignmentStatusREADY},
				"1": {Status: types.AssignmentStatusREADY},
			},
		},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignments,
		},
		Executors: heartbeats}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
			assert.Len(t, request.ShardAssignments["exec-1"].AssignedShards, 2)
			require.Contains(t, request.ShardAssignments, "exec-2", "the draining executor's emptied assignment has to be written out")
			assert.Len(t, request.ShardAssignments["exec-2"].AssignedShards, 0)
			assert.Lenf(t, request.ShardAssignments["exec-1"].ShardHandoverStats, 2, "both shards move from the draining executor in the snapshot")
			assert.Lenf(t, request.ShardAssignments["exec-2"].ShardHandoverStats, 0, "no handover stats should be present for drained executor")
			return nil
		},
	)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)
}

func TestRebalanceShards_ClearsAssignmentOfLiveNonAssignableExecutor(t *testing.T) {
	const nonAssignable, healthy = "host-a@uuid-1", "host-b@uuid-1"

	tests := []struct {
		name         string
		status       types.ExecutorStatus
		drainedHosts map[string]store.DrainedHost
	}{
		{
			name:   "draining executor",
			status: types.ExecutorStatusDRAINING,
		},
		{
			name:         "active executor on a drained host",
			status:       types.ExecutorStatusACTIVE,
			drainedHosts: map[string]store.DrainedHost{"host-a": {Hostname: "host-a"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mocks := setupProcessorTest(t)
			processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

			now := mocks.timeSource.Now()
			mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
				AssignmentState: store.AssignmentState{
					ShardAssignments: map[string]store.AssignedState{
						nonAssignable: {
							AssignedShards: map[string]*types.ShardAssignment{
								"0": {Status: types.AssignmentStatusREADY},
								"1": {Status: types.AssignmentStatusREADY},
							},
						},
					},
				},
				Executors: map[string]store.HeartbeatState{
					healthy: {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
					nonAssignable: {
						Status:        tt.status,
						LastHeartbeat: now,
						HostMetadata:  &types.HostMetadata{HostName: "host-a"},
					},
				},

				DrainedHosts: tt.drainedHosts,
			}, nil)
			mocks.election.EXPECT().Guard().Return(store.NopGuard())
			mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
					assert.Len(t, request.ShardAssignments[healthy].AssignedShards, 2)

					require.Contains(t, request.ShardAssignments, nonAssignable, "the emptied assignment has to be written out")
					emptied := request.ShardAssignments[nonAssignable]
					assert.Empty(t, emptied.AssignedShards, "the executor must stop being told to serve its old shards")
					assert.Empty(t, request.ExecutorsToDelete, "a heartbeating executor is not stale")
					return nil
				},
			)

			err := processor.rebalanceShards(context.Background())
			require.NoError(t, err)
		})
	}
}

func TestRebalanceShards_ExecutorStale(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	heartbeats := map[string]store.HeartbeatState{
		"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-2": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-2 * time.Second)},
	}
	assignments := map[string]store.AssignedState{
		"exec-1": {
			AssignedShards: map[string]*types.ShardAssignment{
				"0": {Status: types.AssignmentStatusREADY},
			},
		},
		"exec-2": {
			AssignedShards: map[string]*types.ShardAssignment{
				"1": {Status: types.AssignmentStatusREADY},
			},
		},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignments,
		},
		Executors: heartbeats}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
			assert.Len(t, request.ShardAssignments, 1)
			assert.Len(t, request.ShardAssignments["exec-1"].AssignedShards, 2)
			assert.Len(t, request.ShardAssignments["exec-1"].ShardHandoverStats, 1, "only shard 1 should have handover stats")
			assert.Equal(t, []string{"exec-2"}, request.ExecutorsToDelete)
			return nil
		},
	)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)
}

func TestRebalanceShards_WritesChangesOverStoreLimitInSeveralWrites(t *testing.T) {
	mocks := setupProcessorTest(t)
	mocks.maxAssignShardsExecutors = 2
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	heartbeats := map[string]store.HeartbeatState{
		"exec-1":     {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-2":     {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-stale": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-2 * time.Second)},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignmentsFor("exec-stale", "0", "1"),
		},
		Executors: heartbeats}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard()).Times(2)

	ownersByShard := make(map[string]string)
	recordOwners := func(request store.AssignShardsRequest) {
		for executorID, assignedState := range request.ShardAssignments {
			for shardID := range assignedState.AssignedShards {
				ownersByShard[shardID] = executorID
			}
		}
	}
	gomock.InOrder(
		mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
				// Moving one shard takes both executors the limit allows, so the stale executor keeps the other.
				require.Len(t, request.ShardAssignments, 2)
				assert.Len(t, request.ShardAssignments["exec-stale"].AssignedShards, 1)
				assert.Empty(t, request.ExecutorsToDelete, "the stale executor still holds a shard")
				recordOwners(request)
				return nil
			},
		),
		mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
				// The second write moves the other shard and deletes the stale executor it empties.
				require.Len(t, request.ShardAssignments, 1)
				assert.Equal(t, []string{"exec-stale"}, request.ExecutorsToDelete)
				recordOwners(request)
				return nil
			},
		),
	)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"exec-1", "exec-2"}, slices.Collect(maps.Values(ownersByShard)),
		"each active executor should own one of the two shards")
}

func TestRebalanceShards_FailsWhenAShardMoveDoesNotFitInOneWrite(t *testing.T) {
	mocks := setupProcessorTest(t)
	// A move changes its source and destination executor, so it needs room for two.
	mocks.maxAssignShardsExecutors = 1
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	heartbeats := map[string]store.HeartbeatState{
		"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-2": {Status: types.ExecutorStatusDRAINING, LastHeartbeat: now},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: map[string]store.AssignedState{
				"exec-1": assignedStateWithShards("0"),
				"exec-2": assignedStateWithShards("1"),
			},
		},
		Executors: heartbeats}, nil)

	err := processor.rebalanceShards(context.Background())
	assert.ErrorContains(t, err, "split assignment into writes: 1 shard changes do not fit in a write of at most 1 executors")
}

func TestRebalanceShards_StopsAtFailedWrite(t *testing.T) {
	mocks := setupProcessorTest(t)
	mocks.maxAssignShardsExecutors = 2
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	heartbeats := map[string]store.HeartbeatState{
		"exec-1":     {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-2":     {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-stale": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-2 * time.Second)},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignmentsFor("exec-stale", "0", "1"),
		},
		Executors: heartbeats}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())

	// The term ends before the first write, so its guard fails and the second step is not written.
	errTermEnded := errors.New("term ended")
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).Return(errTermEnded)

	err := processor.rebalanceShards(context.Background())
	assert.ErrorIs(t, err, errTermEnded)
}

func TestRebalanceShards_NoActiveExecutors(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	state := map[string]store.HeartbeatState{
		"exec-1": {Status: types.ExecutorStatusDRAINING, LastHeartbeat: now},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{Executors: state}, nil)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)
}

func TestRebalanceShards_EmitsDrainedHostsGauge(t *testing.T) {
	drainedHosts := map[string]store.DrainedHost{
		"host-a": {Hostname: "host-a"},
		"host-b": {Hostname: "host-b"},
	}

	tests := []struct {
		name         string
		executorHost string
		drainedHosts map[string]store.DrainedHost
		want         float64
	}{
		{
			name:         "no drained hosts",
			executorHost: "host-c",
			want:         0,
		},
		{
			name:         "assignable executors remain",
			executorHost: "host-c",
			drainedHosts: drainedHosts,
			want:         2,
		},
		{
			name:         "every executor is on a drained host",
			executorHost: "host-a",
			drainedHosts: drainedHosts,
			want:         2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mocks := setupProcessorTest(t)
			processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)
			testScope := tally.NewTestScope("test", nil)
			processor.metricsClient = metrics.NewClient(testScope, metrics.ShardDistributor, metrics.MigrationConfig{})

			mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
				AssignmentState: store.AssignmentState{
					ShardAssignments: assignmentsFor("exec-1", "0", "1"),
				},
				Executors: map[string]store.HeartbeatState{
					"exec-1": {
						Status:        types.ExecutorStatusACTIVE,
						LastHeartbeat: mocks.timeSource.Now(),
						HostMetadata:  &types.HostMetadata{HostName: tt.executorHost},
					},
				},
				DrainedHosts: tt.drainedHosts,
			}, nil)

			err := processor.rebalanceShards(context.Background())
			require.NoError(t, err)

			gauges := testScope.Snapshot().Gauges()
			metricTags := "namespace=test-ns,namespace_type=fixed,operation=ShardAssignLoop"
			assert.Equal(t, tt.want, gauges["test.shard_distributor_drained_hosts+"+metricTags].Value())
		})
	}
}

func TestRebalanceShards_NoActiveExecutors_WithStaleExecutors(t *testing.T) {
	t.Run("one stale executor", func(t *testing.T) {
		mocks := setupProcessorTest(t)
		processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

		now := mocks.timeSource.Now()
		executorStates := map[string]store.HeartbeatState{
			"exec-1": {Status: types.ExecutorStatusDRAINING, LastHeartbeat: now},
			"exec-2": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-10 * time.Minute)},
		}
		expectedStaleExecutorIDs := []string{"exec-2"}

		mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
			Executors: executorStates,
		}, nil)

		mocks.election.EXPECT().Guard().Return(store.NopGuard())
		mocks.store.EXPECT().DeleteExecutors(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, namespace string, executorIDs []string, _ store.GuardFunc) error {
				assert.ElementsMatch(t, expectedStaleExecutorIDs, executorIDs)
				assert.Equal(t, mocks.cfg.Name, namespace)
				return nil
			})

		err := processor.rebalanceShards(context.Background())
		require.NoError(t, err)
	})

	t.Run("all stale executor", func(t *testing.T) {
		mocks := setupProcessorTest(t)
		processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

		now := mocks.timeSource.Now()
		executorStates := map[string]store.HeartbeatState{
			"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-10 * time.Minute)},
			"exec-2": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-10 * time.Minute)},
		}
		expectedStaleExecutorIDs := []string{"exec-1", "exec-2"}

		mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
			Executors: executorStates,
		}, nil)

		mocks.election.EXPECT().Guard().Return(store.NopGuard())
		mocks.store.EXPECT().DeleteExecutors(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, namespace string, executorIDs []string, _ store.GuardFunc) error {
				assert.ElementsMatch(t, expectedStaleExecutorIDs, executorIDs)
				assert.Equal(t, mocks.cfg.Name, namespace)
				return nil
			})

		err := processor.rebalanceShards(context.Background())
		require.NoError(t, err)
	})
}

func TestCleanupStaleExecutors(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)
	now := mocks.timeSource.Now()

	heartbeats := map[string]store.HeartbeatState{
		"exec-active": {LastHeartbeat: now},
		"exec-stale":  {LastHeartbeat: now.Add(-_defaultHeartbeatTTL).Add(-1 * time.Second)},
		"exec-orphan": {},
	}

	namespaceState := &store.NamespaceState{Executors: heartbeats}

	staleExecutors := processor.identifyStaleExecutors(namespaceState)
	assert.Equal(t, map[string]struct{}{"exec-stale": {}, "exec-orphan": {}}, staleExecutors)
}

func TestClassifyExecutors(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)
	now := mocks.timeSource.Now()

	activeExecutorID := "exec-active"
	drainingExecutorID := "exec-draining"
	drainedHostExecutorID := "host-a@uuid-1"
	staleExecutorID := "exec-stale"

	namespaceState := &store.NamespaceState{
		Executors: map[string]store.HeartbeatState{
			activeExecutorID:   {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
			drainingExecutorID: {Status: types.ExecutorStatusDRAINING, LastHeartbeat: now},
			drainedHostExecutorID: {
				Status:        types.ExecutorStatusACTIVE,
				LastHeartbeat: now,
				HostMetadata:  &types.HostMetadata{HostName: "host-a"},
			},
			staleExecutorID: {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-_defaultHeartbeatTTL).Add(-time.Second)},
		},
		DrainedHosts: map[string]store.DrainedHost{"host-a": {Hostname: "host-a"}},
	}

	executors := processor.classifyExecutors(namespaceState)

	assert.Equal(t, map[string]struct{}{activeExecutorID: {}}, executors.assignable)
	assert.Equal(t, map[string]struct{}{drainingExecutorID: {}, drainedHostExecutorID: {}}, executors.nonAssignable)
	assert.Equal(t, map[string]struct{}{staleExecutorID: {}}, executors.stale, "a stale executor is stale even when its status is active")
}

func TestCleanupStaleShardStats(t *testing.T) {
	t.Run("stale shard stats are deleted", func(t *testing.T) {
		mocks := setupProcessorTest(t)
		processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

		now := mocks.timeSource.Now().UTC()

		heartbeats := map[string]store.HeartbeatState{
			"exec-active": {LastHeartbeat: now, Status: types.ExecutorStatusACTIVE},
			"exec-stale":  {LastHeartbeat: now.Add(-_defaultHeartbeatTTL).Add(-1 * time.Second)},
		}

		assignments := map[string]store.AssignedState{
			"exec-active": {
				AssignedShards: map[string]*types.ShardAssignment{
					"shard-1": {Status: types.AssignmentStatusREADY},
					"shard-2": {Status: types.AssignmentStatusREADY},
				},
			},
			"exec-stale": {
				AssignedShards: map[string]*types.ShardAssignment{
					"shard-3": {Status: types.AssignmentStatusREADY},
				},
			},
		}

		staleCutoff := now.Add(-_defaultHeartbeatTTL).Add(-1 * time.Second)
		shardStats := map[string]store.ShardStatistics{
			"shard-1": {SmoothedLoad: 1.0, LastUpdateTime: now, LastMoveTime: now},
			"shard-2": {SmoothedLoad: 2.0, LastUpdateTime: now, LastMoveTime: now},
			"shard-3": {SmoothedLoad: 3.0, LastUpdateTime: staleCutoff, LastMoveTime: staleCutoff},
		}

		namespaceState := &store.NamespaceState{
			AssignmentState: store.AssignmentState{
				ShardAssignments: assignments,
			},
			Executors:  heartbeats,
			ShardStats: shardStats}

		staleShardStats := processor.identifyStaleShardStats(namespaceState)
		assert.Equal(t, []string{"shard-3"}, staleShardStats)
	})

	t.Run("recent shard stats are preserved", func(t *testing.T) {
		mocks := setupProcessorTest(t)
		processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

		now := mocks.timeSource.Now()

		expiredExecutor := now.Add(-_defaultHeartbeatTTL).Add(-1 * time.Second)
		namespaceState := &store.NamespaceState{
			AssignmentState: store.AssignmentState{
				ShardAssignments: map[string]store.AssignedState{},
			},
			Executors: map[string]store.HeartbeatState{
				"exec-stale": {LastHeartbeat: expiredExecutor},
			},
			ShardStats: map[string]store.ShardStatistics{
				"shard-1": {SmoothedLoad: 5.0, LastUpdateTime: now, LastMoveTime: now},
			}}

		staleShardStats := processor.identifyStaleShardStats(namespaceState)
		assert.Empty(t, staleShardStats)
	})

}

func TestCleanupShardStats(t *testing.T) {
	mocks := setupProcessorTest(t)
	mocks.sdConfig.LoadBalancingMode = func(string) string { return config.LoadBalancingModeGREEDY }
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	stale := mocks.timeSource.Now().Add(-_defaultHeartbeatTTL).Add(-time.Second)
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		ShardStats: map[string]store.ShardStatistics{"shard-1": {LastUpdateTime: stale, LastMoveTime: stale}},
	}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().DeleteShardStats(gomock.Any(), mocks.cfg.Name, []string{"shard-1"}, gomock.Any()).Return(nil)

	processor.cleanupShardStats(context.Background())
}

func TestRebalance_StoreErrors(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)
	expectedErr := errors.New("store is down")

	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(nil, expectedErr)
	err := processor.rebalanceShards(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), expectedErr.Error())

	now := mocks.timeSource.Now()
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		Executors: map[string]store.HeartbeatState{"e": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now}},
	}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).Return(expectedErr)
	err = processor.rebalanceShards(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), expectedErr.Error())
}

func TestRunLoop_SubscriptionError(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	gomock.InOrder(
		mocks.store.EXPECT().SubscribeToExecutorStatusChanges(gomock.Any(), mocks.cfg.Name).Return(nil, errors.New("subscription failed")),
		mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{}, nil),
	)

	processor.runTerm(context.Background())
}

func TestRebalanceShards_NoShardsToReassign(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)
	testScope := tally.NewTestScope("test", nil)
	processor.metricsClient = metrics.NewClient(testScope, metrics.ShardDistributor, metrics.MigrationConfig{})

	now := mocks.timeSource.Now()
	heartbeats := map[string]store.HeartbeatState{
		// Set the last heartbeat to 500ms ago to verify the oldest executor heartbeat lag metric.
		"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now.Add(-500 * time.Millisecond)},
	}
	assignments := map[string]store.AssignedState{
		"exec-1": {
			AssignedShards: map[string]*types.ShardAssignment{
				"0": {Status: types.AssignmentStatusREADY},
				"1": {Status: types.AssignmentStatusREADY},
			},
		},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignments,
		},
		Executors: heartbeats}, nil)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)

	gauges := testScope.Snapshot().Gauges()
	metricTags := "namespace=test-ns,namespace_type=fixed,operation=ShardAssignLoop"
	assert.Equal(t, float64(2), gauges["test.shard_distributor_active_shards+"+metricTags].Value())
	assert.Equal(t, float64(500), gauges["test.shard_distributor_oldest_executor_heartbeat_lag+"+metricTags].Value())
}

func assignmentsFor(executorID string, shardIDs ...string) map[string]store.AssignedState {
	return map[string]store.AssignedState{executorID: assignedStateWithShards(shardIDs...)}
}

func assignedStateWithShards(shardIDs ...string) store.AssignedState {
	assigned := make(map[string]*types.ShardAssignment, len(shardIDs))
	for _, shardID := range shardIDs {
		assigned[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
	}
	return store.AssignedState{AssignedShards: assigned}
}

func TestRebalanceShards_DrainedShardsAreDroppedFromExecutors(t *testing.T) {
	mocks := setupProcessorTest(t)

	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignmentsFor("exec-1", "0", "1"),
			DrainedShards:    map[string]struct{}{"1": {}},
		},
		Executors: map[string]store.HeartbeatState{
			"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		}}, nil)

	// Shard "1" is drained, so only active shard "0" remains assigned.
	mocks.election.EXPECT().Guard().Return(store.NopGuard())

	var request store.AssignShardsRequest
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, req store.AssignShardsRequest, _ store.GuardFunc) error {
			request = req
			return nil
		})

	// Triggering rebalance to reassign the shards
	require.NoError(t, processor.rebalanceShards(context.Background()))

	require.Contains(t, request.ShardAssignments, "exec-1", "exec-1 had the drained shard")
	assigned := request.ShardAssignments["exec-1"].AssignedShards

	assert.Equal(t, []string{"0"}, slices.Sorted(maps.Keys(assigned)), "drained shard is dropped")
}

func TestRebalanceShards_AlreadyUnassignedDrainedShardsSkipAssign(t *testing.T) {
	mocks := setupProcessorTest(t)

	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()

	// shard "2" is drained and unassigned
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignmentsFor("exec-1", "0", "1"),
			DrainedShards:    map[string]struct{}{"2": {}},
		},
		Executors: map[string]store.HeartbeatState{
			"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		}}, nil)

	// shards should not move, drained shards should not be assigned back
	require.NoError(t, processor.rebalanceShards(context.Background()))
	assert.NotEmpty(t, mocks.observedLogs.FilterMessage("No changes to distribution detected. Skipping rebalance.").All())

}

func TestRebalanceShards_WithUnassignedShards(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	heartbeats := map[string]store.HeartbeatState{
		"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
	}
	// Note: shard "1" is missing from assignments
	assignments := map[string]store.AssignedState{
		"exec-1": {
			AssignedShards: map[string]*types.ShardAssignment{
				"0": {Status: types.AssignmentStatusREADY},
			},
		},
	}
	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignments,
		},
		Executors: heartbeats}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
			assert.Len(t, request.ShardAssignments["exec-1"].AssignedShards, 2, "Both shards should now be assigned to exec-1")
			return nil
		},
	)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)
}

func TestRebalanceShards_AppliesNaiveLoadBalancingPlan(t *testing.T) {
	mocks := setupProcessorTest(t)
	mocks.cfg.ShardNum = 3
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := mocks.timeSource.Now()
	// exec-2 is overloaded, so naive should move one shard to exec-1.
	heartbeats := map[string]store.HeartbeatState{
		"exec-1": {
			Status:        types.ExecutorStatusACTIVE,
			LastHeartbeat: now,
			ReportedShards: map[string]*types.ShardStatusReport{
				"0": {ShardLoad: 5.0},
			},
		},
		"exec-2": {
			Status:        types.ExecutorStatusACTIVE,
			LastHeartbeat: now,
			ReportedShards: map[string]*types.ShardStatusReport{
				"1": {ShardLoad: 30.0},
				"2": {ShardLoad: 20.0},
			},
		},
	}
	assignments := map[string]store.AssignedState{
		"exec-1": {AssignedShards: map[string]*types.ShardAssignment{"0": {Status: types.AssignmentStatusREADY}}},
		"exec-2": {AssignedShards: map[string]*types.ShardAssignment{"1": {Status: types.AssignmentStatusREADY}, "2": {Status: types.AssignmentStatusREADY}}},
	}

	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignments,
		},
		Executors: heartbeats}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
			assert.Len(t, request.ShardAssignments["exec-1"].AssignedShards, 2)
			assert.Len(t, request.ShardAssignments["exec-2"].AssignedShards, 1)
			return nil
		},
	)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)
}

func TestRebalanceShards_AppliesGreedyLoadBalancingPlan(t *testing.T) {
	mocks := setupProcessorTest(t)
	initialShardsPerExecutor := 50
	mocks.cfg.ShardNum = int64(2 * initialShardsPerExecutor)
	// With 100 shards total, a 1% move budget permits one shard move.
	expectedMovedShards := 1

	mocks.sdConfig.LoadBalancingMode = func(namespace string) string {
		return config.LoadBalancingModeGREEDY
	}
	mocks.sdConfig.LoadBalancingGreedy = config.LoadBalancingGreedyConfig{
		PerShardCooldown: func(namespace string) time.Duration {
			return time.Minute
		},
		MoveBudgetProportion: func(namespace string) float64 {
			return 0.01
		},
		HysteresisUpperBand: func(namespace string) float64 {
			return 1.15
		},
		HysteresisLowerBand: func(namespace string) float64 {
			return 0.90
		},
		SevereImbalanceRatio: func(namespace string) float64 {
			return 1.3
		},
	}
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)
	logger, logs := testlogger.NewObserved(t)
	processor.logger = logger

	now := mocks.timeSource.Now()
	// exec-1 has higher smoothed load, so greedy should move one shard to exec-2.
	heartbeats := map[string]store.HeartbeatState{
		"exec-1": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
		"exec-2": {Status: types.ExecutorStatusACTIVE, LastHeartbeat: now},
	}
	assignments := map[string]store.AssignedState{
		"exec-1": {AssignedShards: make(map[string]*types.ShardAssignment)},
		"exec-2": {AssignedShards: make(map[string]*types.ShardAssignment)},
	}
	shardStats := make(map[string]store.ShardStatistics)
	for i := range initialShardsPerExecutor {
		shardID := strconv.Itoa(i)
		assignments["exec-1"].AssignedShards[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
		shardStats[shardID] = store.ShardStatistics{SmoothedLoad: 3.0, LastUpdateTime: now}
	}
	for i := range initialShardsPerExecutor {
		shardID := strconv.Itoa(initialShardsPerExecutor + i)
		assignments["exec-2"].AssignedShards[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
		shardStats[shardID] = store.ShardStatistics{SmoothedLoad: 1.0, LastUpdateTime: now}
	}

	mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: assignments,
		},
		Executors:  heartbeats,
		ShardStats: shardStats}, nil)
	mocks.election.EXPECT().Guard().Return(store.NopGuard())
	mocks.store.EXPECT().AssignShards(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, request store.AssignShardsRequest, _ store.GuardFunc) error {
			assert.Len(t, request.ShardAssignments["exec-1"].AssignedShards, initialShardsPerExecutor-expectedMovedShards)
			assert.Len(t, request.ShardAssignments["exec-2"].AssignedShards, initialShardsPerExecutor+expectedMovedShards)
			return nil
		},
	)
	mocks.store.EXPECT().RecordShardStatisticsBatch(gomock.Any(), mocks.cfg.Name, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, updates []store.ExecutorShardStatistics) error {
			updatesByExecutor := make(map[string]map[string]store.ShardStatistics, len(updates))
			for _, update := range updates {
				updatesByExecutor[update.ExecutorID] = update.Statistics
			}
			assert.Len(t, updatesByExecutor["exec-1"], initialShardsPerExecutor-expectedMovedShards)
			assert.Len(t, updatesByExecutor["exec-2"], initialShardsPerExecutor+expectedMovedShards)
			return assert.AnError
		},
	)

	err := processor.rebalanceShards(context.Background())
	require.NoError(t, err)
	entries := logs.FilterMessage("failed to record shard statistics after assignment").All()
	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.WarnLevel, entries[0].Level)
}

func TestBuildHandoverStats(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := time.Now().UTC()
	shardID := "shard-1"
	newExecutorID := "exec-new"

	type testCase struct {
		name             string
		previousOwner    string
		drained          bool
		drainedHosts     map[string]store.DrainedHost
		executors        map[string]store.HeartbeatState
		expectShardStats *store.ShardHandoverStats // nil means expect no handover stats
	}

	testCases := []testCase{
		{
			name:             "no previous owner -> stat without handover",
			executors:        map[string]store.HeartbeatState{},
			expectShardStats: nil,
		},
		{
			name:          "drained shard -> stat without handover",
			previousOwner: "old-exec",
			drained:       true,
			executors: map[string]store.HeartbeatState{
				"old-exec": {
					Status:        types.ExecutorStatusACTIVE,
					LastHeartbeat: now.Add(-10 * time.Second),
				},
			},
			expectShardStats: nil,
		},
		{
			name:          "same executor as previous -> nil",
			previousOwner: newExecutorID,
			executors: map[string]store.HeartbeatState{
				newExecutorID: {
					Status:        types.ExecutorStatusACTIVE,
					LastHeartbeat: now.Add(-10 * time.Second),
				},
			},
			expectShardStats: nil,
		},
		{
			name:             "prev executor different but heartbeat missing -> no handover",
			previousOwner:    "old-exec",
			executors:        map[string]store.HeartbeatState{},
			expectShardStats: nil,
		},
		{
			name:          "prev executor ACTIVE -> emergency handover",
			previousOwner: "old-active",
			executors: map[string]store.HeartbeatState{
				"old-active": {
					Status:        types.ExecutorStatusACTIVE,
					LastHeartbeat: now.Add(-10 * time.Second),
				},
			},
			expectShardStats: &store.ShardHandoverStats{
				HandoverType:                      types.HandoverTypeEMERGENCY,
				PreviousExecutorLastHeartbeatTime: now.Add(-10 * time.Second),
			},
		},
		{
			name:          "prev executor DRAINING -> graceful handover",
			previousOwner: "old-draining",
			executors: map[string]store.HeartbeatState{
				"old-draining": {
					Status:        types.ExecutorStatusDRAINING,
					LastHeartbeat: now.Add(-10 * time.Second),
				},
			},
			expectShardStats: &store.ShardHandoverStats{
				HandoverType:                      types.HandoverTypeGRACEFUL,
				PreviousExecutorLastHeartbeatTime: now.Add(-10 * time.Second),
			},
		},
		{
			name:          "prev executor DRAINED -> graceful handover",
			previousOwner: "old-drained",
			executors: map[string]store.HeartbeatState{
				"old-drained": {
					Status:        types.ExecutorStatusDRAINED,
					LastHeartbeat: now.Add(-10 * time.Second),
				},
			},
			expectShardStats: &store.ShardHandoverStats{
				HandoverType:                      types.HandoverTypeGRACEFUL,
				PreviousExecutorLastHeartbeatTime: now.Add(-10 * time.Second),
			},
		},
		{
			name:          "prev executor ACTIVE on drained host -> graceful handover",
			previousOwner: "host-a@uuid-1",
			drainedHosts: map[string]store.DrainedHost{
				"host-a": {Hostname: "host-a"},
			},
			executors: map[string]store.HeartbeatState{
				"host-a@uuid-1": {
					Status:        types.ExecutorStatusACTIVE,
					LastHeartbeat: now.Add(-10 * time.Second),
					HostMetadata:  &types.HostMetadata{HostName: "host-a"},
				},
			},
			expectShardStats: &store.ShardHandoverStats{
				HandoverType:                      types.HandoverTypeGRACEFUL,
				PreviousExecutorLastHeartbeatTime: now.Add(-10 * time.Second),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			storedDistribution := assignment.NewDistribution()
			if tc.previousOwner != "" {
				storedDistribution.Assign(shardID, tc.previousOwner)
			}
			drainedShards := make(map[string]struct{})
			if tc.drained {
				drainedShards[shardID] = struct{}{}
			}

			stats := processor.buildHandoverStats(
				&store.NamespaceState{
					AssignmentState: store.AssignmentState{
						DrainedShards: drainedShards,
					},
					Executors:    tc.executors,
					DrainedHosts: tc.drainedHosts,
				},
				storedDistribution,
				newExecutorID,
				[]string{shardID},
			)
			stat, ok := stats[shardID]
			if tc.expectShardStats == nil {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			require.Equal(t, *tc.expectShardStats, stat)
		})
	}
}

func TestBuildHandoverStats_MultipleShards(t *testing.T) {
	mocks := setupProcessorTest(t)
	processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

	now := time.Now().UTC()
	executorID := "exec-1"
	shardIDs := []string{"shard-1", "shard-2"}
	storedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{"old-active": {"shard-1"}})
	namespaceState := &store.NamespaceState{
		Executors: map[string]store.HeartbeatState{
			"old-active": {
				Status:        types.ExecutorStatusACTIVE,
				LastHeartbeat: now.Add(-10 * time.Second),
			},
		},
	}
	expected := map[string]store.ShardHandoverStats{
		"shard-1": {
			HandoverType:                      types.HandoverTypeEMERGENCY,
			PreviousExecutorLastHeartbeatTime: now.Add(-10 * time.Second),
		},
	}

	stats := processor.buildHandoverStats(namespaceState, storedDistribution, executorID, shardIDs)

	assert.Equal(t, expected, stats)
}

func TestFindDrainedAssignedShards(t *testing.T) {
	assignableExecutors := map[string]struct{}{"exec-1": {}, "exec-2": {}}

	tests := []struct {
		name                 string
		storedAssignedStates map[string]store.AssignedState
		drainedShards        map[string]struct{}

		expectedDrainedAssignedShards []string
	}{
		{
			name:                 "nothing drained",
			storedAssignedStates: map[string]store.AssignedState{"exec-1": assignedStateWithShards("0", "1")},
		},
		{
			name:                          "drained shards assigned to an assignable executor",
			storedAssignedStates:          map[string]store.AssignedState{"exec-1": assignedStateWithShards("0", "1", "2", "3")},
			drainedShards:                 map[string]struct{}{"0": {}, "1": {}, "2": {}, "3": {}},
			expectedDrainedAssignedShards: []string{"0", "1", "2", "3"},
		},
		{
			name:                 "drained shard assigned to an executor that is not assignable",
			storedAssignedStates: map[string]store.AssignedState{"exec-inactive": assignedStateWithShards("0", "1")},
			drainedShards:        map[string]struct{}{"1": {}},
		},
		{
			name:                 "drained shard is not assigned to any executor",
			storedAssignedStates: map[string]store.AssignedState{"exec-1": assignedStateWithShards("0", "2")},
			drainedShards:        map[string]struct{}{"1": {}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			namespaceState := &store.NamespaceState{
				AssignmentState: store.AssignmentState{
					ShardAssignments: tt.storedAssignedStates,
					DrainedShards:    tt.drainedShards,
				},
			}

			drainedAssignedShards := findDrainedAssignedShards(namespaceState, assignableExecutors)

			assert.ElementsMatch(t, tt.expectedDrainedAssignedShards, drainedAssignedShards)
		})
	}
}

func TestFindExecutorsToRewrite(t *testing.T) {
	invalidAssignedState := store.AssignedState{AssignedShards: map[string]*types.ShardAssignment{
		"shard-1": {Status: types.AssignmentStatusINVALID},
	}}

	tests := []struct {
		name                 string
		storedAssignedStates map[string]store.AssignedState
		plannedShards        map[string][]string
		staleExecutors       map[string]struct{}

		expectedExecutorsToRewrite map[string]struct{}
	}{
		{
			name:                       "assigned state with only ready shards needs no rewrite",
			storedAssignedStates:       map[string]store.AssignedState{"exec-1": assignedStateWithShards("shard-1")},
			plannedShards:              map[string][]string{"exec-1": {"shard-1"}},
			expectedExecutorsToRewrite: map[string]struct{}{},
		},
		{
			name:                       "assigned state with a shard that is not ready is rewritten",
			storedAssignedStates:       map[string]store.AssignedState{"exec-1": invalidAssignedState},
			plannedShards:              map[string][]string{"exec-1": {"shard-1"}},
			expectedExecutorsToRewrite: map[string]struct{}{"exec-1": {}},
		},
		{
			name:                       "new executor gets an assigned state, also without shards",
			storedAssignedStates:       map[string]store.AssignedState{},
			plannedShards:              map[string][]string{"exec-new": {}},
			expectedExecutorsToRewrite: map[string]struct{}{"exec-new": {}},
		},
		{
			name:                       "executor missing from the plan with a shard that is not ready is rewritten",
			storedAssignedStates:       map[string]store.AssignedState{"exec-draining": invalidAssignedState},
			plannedShards:              map[string][]string{},
			expectedExecutorsToRewrite: map[string]struct{}{"exec-draining": {}},
		},
		{
			name:                       "stale executor is not rewritten",
			storedAssignedStates:       map[string]store.AssignedState{"exec-stale": invalidAssignedState},
			plannedShards:              map[string][]string{},
			staleExecutors:             map[string]struct{}{"exec-stale": {}},
			expectedExecutorsToRewrite: map[string]struct{}{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			storedDistribution := assignment.DistributionFromAssignedStates(tc.storedAssignedStates)
			plannedDistribution := assignment.DistributionFromShardsByExecutor(tc.plannedShards)

			executorsToRewrite := findExecutorsToRewrite(tc.storedAssignedStates, storedDistribution, plannedDistribution, tc.staleExecutors)

			assert.Equal(t, tc.expectedExecutorsToRewrite, executorsToRewrite)
		})
	}
}

func TestFindExecutorsToRewrite_ExecutorHoldingAShardOfAnotherExecutor(t *testing.T) {
	sharedShardID := "shard-1"
	ownerID := "exec-owner"
	otherHolderID := "exec-other"

	storedAssignedStates := map[string]store.AssignedState{
		ownerID:       assignedStateWithShards(sharedShardID),
		otherHolderID: assignedStateWithShards(sharedShardID, "shard-2"),
	}
	// Built by hand, so the test decides which executor the stored distribution gives the shared shard.
	storedDistribution := assignment.DistributionFromShardsByExecutor(map[string][]string{
		ownerID:       {sharedShardID},
		otherHolderID: {"shard-2"},
	})
	plannedDistribution := storedDistribution.Clone()

	executorsToRewrite := findExecutorsToRewrite(storedAssignedStates, storedDistribution, plannedDistribution, nil)

	assert.Equal(t, map[string]struct{}{otherHolderID: {}}, executorsToRewrite)
}

func TestEmitExecutorMetric(t *testing.T) {
	tests := []struct {
		name           string
		executors      map[string]store.HeartbeatState
		expectedCounts map[types.ExecutorStatus]int
	}{
		{
			name:           "empty executors",
			executors:      map[string]store.HeartbeatState{},
			expectedCounts: map[types.ExecutorStatus]int{},
		},
		{
			name: "single active executor",
			executors: map[string]store.HeartbeatState{
				"exec-1": {Status: types.ExecutorStatusACTIVE},
			},
			expectedCounts: map[types.ExecutorStatus]int{
				types.ExecutorStatusACTIVE: 1,
			},
		},
		{
			name: "multiple executors",
			executors: map[string]store.HeartbeatState{
				"exec-1": {Status: types.ExecutorStatusACTIVE},
				"exec-2": {Status: types.ExecutorStatusACTIVE},
				"exec-3": {Status: types.ExecutorStatusDRAINING},
				"exec-4": {Status: types.ExecutorStatusDRAINED},
			},
			expectedCounts: map[types.ExecutorStatus]int{
				types.ExecutorStatusACTIVE:   2,
				types.ExecutorStatusDRAINING: 1,
				types.ExecutorStatusDRAINED:  1,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mocks := setupProcessorTest(t)
			processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

			namespaceState := &store.NamespaceState{
				Executors: tt.executors,
			}

			metricsScope := metrics.NewMockScope(mocks.ctrl)

			for status, count := range tt.expectedCounts {
				taggedScope := metrics.NewMockScope(mocks.ctrl)
				metricsScope.EXPECT().Tagged(metrics.ExecutorStatusTag(status.String())).Return(taggedScope).Times(1)
				taggedScope.EXPECT().UpdateGauge(metrics.ShardDistributorTotalExecutors, float64(count)).Times(1)
			}

			processor.emitExecutorMetric(namespaceState, metricsScope)

		})
	}
}

func TestEmitOldestExecutorHeartbeatLag(t *testing.T) {
	tests := []struct {
		name        string
		executors   map[string]store.HeartbeatState
		expectedLag *float64
	}{
		{
			name:        "empty executors",
			executors:   map[string]store.HeartbeatState{},
			expectedLag: nil,
		},
		{
			name: "single executor",
			executors: map[string]store.HeartbeatState{
				"exec-1": {Status: types.ExecutorStatusACTIVE},
			},
			expectedLag: common.Float64Ptr(5000),
		},
		{
			name: "multiple executors",
			executors: map[string]store.HeartbeatState{
				"exec-1": {Status: types.ExecutorStatusACTIVE},   // 5 seconds
				"exec-2": {Status: types.ExecutorStatusACTIVE},   // 10 seconds (oldest)
				"exec-3": {Status: types.ExecutorStatusDRAINING}, // 3 seconds
			},
			expectedLag: common.Float64Ptr(10000), // 10 seconds
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mocks := setupProcessorTest(t)
			processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

			now := mocks.timeSource.Now()

			if tt.name == "single executor" {
				tt.executors["exec-1"] = store.HeartbeatState{
					Status:        types.ExecutorStatusACTIVE,
					LastHeartbeat: now.Add(-5 * time.Second),
				}
			} else if tt.name == "multiple executors" {
				tt.executors["exec-1"] = store.HeartbeatState{
					Status:        types.ExecutorStatusACTIVE,
					LastHeartbeat: now.Add(-5 * time.Second),
				}
				tt.executors["exec-2"] = store.HeartbeatState{
					Status:        types.ExecutorStatusACTIVE,
					LastHeartbeat: now.Add(-10 * time.Second), // oldest
				}
				tt.executors["exec-3"] = store.HeartbeatState{
					Status:        types.ExecutorStatusDRAINING,
					LastHeartbeat: now.Add(-3 * time.Second),
				}
			}

			namespaceState := &store.NamespaceState{
				Executors: tt.executors,
			}

			metricsScope := metrics.NewMockScope(mocks.ctrl)

			if tt.expectedLag != nil {
				metricsScope.EXPECT().UpdateGauge(metrics.ShardDistributorOldestExecutorHeartbeatLag, *tt.expectedLag).Times(1)
			}

			processor.emitOldestExecutorHeartbeatLag(namespaceState, metricsScope)

		})
	}
}

func TestEmitMaxOwnersPerShardMetric(t *testing.T) {
	tests := []struct {
		name                 string
		shardAssignments     map[string]store.AssignedState
		expectedMaxExecutors float64
		expectedErrorShards  map[string][]string
	}{
		{
			name:                 "no shards",
			shardAssignments:     map[string]store.AssignedState{},
			expectedMaxExecutors: 0,
		},
		{
			name: "single shard, single executor",
			shardAssignments: map[string]store.AssignedState{
				"exec-1": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-1": {Status: types.AssignmentStatusREADY},
					},
				},
			},
			expectedMaxExecutors: 1,
		},
		{
			name: "multiple executors, different shard counts",
			shardAssignments: map[string]store.AssignedState{
				"exec-1": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-1": {Status: types.AssignmentStatusREADY},
						"shard-2": {Status: types.AssignmentStatusREADY},
						"shard-3": {Status: types.AssignmentStatusREADY},
					},
				},
				"exec-2": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-4": {Status: types.AssignmentStatusREADY},
					},
				},
			},
			expectedMaxExecutors: 1,
		},
		{
			name: "multiple executors, multiple owners per shard",
			shardAssignments: map[string]store.AssignedState{
				"exec-1": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-1": {Status: types.AssignmentStatusREADY},
						"shard-2": {Status: types.AssignmentStatusREADY},
						"shard-3": {Status: types.AssignmentStatusREADY},
					},
				},
				"exec-2": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-2": {Status: types.AssignmentStatusREADY},
						"shard-3": {Status: types.AssignmentStatusREADY},
						"shard-4": {Status: types.AssignmentStatusREADY},
					},
				},
			},
			expectedErrorShards: map[string][]string{
				"shard-2": {"exec-1", "exec-2"},
				"shard-3": {"exec-1", "exec-2"},
			},
			expectedMaxExecutors: 2,
		},
		{
			name: "multi-owned shard below the max owner count",
			shardAssignments: map[string]store.AssignedState{
				"exec-1": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-1": {Status: types.AssignmentStatusREADY},
						"shard-2": {Status: types.AssignmentStatusREADY},
					},
				},
				"exec-2": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-1": {Status: types.AssignmentStatusREADY},
						"shard-2": {Status: types.AssignmentStatusREADY},
					},
				},
				"exec-3": {
					AssignedShards: map[string]*types.ShardAssignment{
						"shard-1": {Status: types.AssignmentStatusREADY},
					},
				},
			},
			expectedErrorShards: map[string][]string{
				"shard-1": {"exec-1", "exec-2", "exec-3"},
				"shard-2": {"exec-1", "exec-2"},
			},
			expectedMaxExecutors: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mocks := setupProcessorTest(t)
			processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

			metricsScope := metrics.NewMockScope(mocks.ctrl)
			metricsScope.EXPECT().UpdateGauge(metrics.ShardDistributorMaxExecutorsPerShard, tt.expectedMaxExecutors).Times(1)

			loggerMock := log.NewMockLogger(mocks.ctrl)
			processor.logger = loggerMock
			expectedLogMessage := "shard owned by multiple executors"
			for shardID, executors := range tt.expectedErrorShards {
				loggerMock.EXPECT().Error(expectedLogMessage,
					tag.ShardKey(shardID),
					tag.ShardExecutors(executors),
					tag.ShardNamespace("test-ns"),
				).Return()
			}

			processor.emitMaxOwnersPerShardMetric(tt.shardAssignments, metricsScope)

		})
	}
}

func TestRunTerm_RebalancesOnStateChange(t *testing.T) {
	for name, changes := range map[string]int{
		"state change triggers a rebalance":           1,
		"no state change, only the initial rebalance": 0,
	} {
		t.Run(name, func(t *testing.T) {
			mocks := setupProcessorTest(t)
			processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)

			updateChan := make(chan int64, 1)
			for i := range changes {
				updateChan <- int64(i)
			}
			// Closing the channel ends the term once the pending change is handled.
			close(updateChan)
			gomock.InOrder(
				mocks.store.EXPECT().SubscribeToExecutorStatusChanges(gomock.Any(), mocks.cfg.Name).Return(updateChan, nil),
				mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{}, nil).Times(1+changes),
			)

			done := make(chan struct{})
			go func() {
				processor.runTerm(context.Background())
				close(done)
			}()
			// Each triggered rebalance waits for the cooldown, counted from the previous rebalance.
			for range changes {
				mocks.timeSource.BlockUntil(1)
				mocks.timeSource.Advance(processor.cfg.RebalanceCooldown)
			}
			<-done
		})
	}
}
