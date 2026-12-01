package manager

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/cache"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/candidate"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/namespaces"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestNew(t *testing.T) {
	cfg := config.ShardDistribution{Namespaces: []config.Namespace{
		{Name: "static", Type: config.NamespaceTypeFixed, ShardNum: 1},
		{Name: "overridden", Type: config.NamespaceTypeFixed, ShardNum: 1},
	}}
	fixedShardNums := map[string]int{"overridden": 8192}

	mockStore := store.NewMockStore(gomock.NewController(t))
	for _, ns := range cfg.Namespaces {
		mockStore.EXPECT().SubscribeToNamespaceChanges(ns.Name).Return((<-chan struct{})(make(chan struct{})), nil)
	}

	lifecycle := fxtest.NewLifecycle(t)
	m := New(Params{
		Registry: namespaces.MustNewRegistry(cfg),
		Store:    mockStore,
		Config: &config.Config{
			FixedShardNum: func(namespace string) int {
				return fixedShardNums[namespace]
			},
		},
		Logger:          testlogger.New(t),
		MetricsClient:   metrics.NewNoopMetricsClient(),
		TimeSource:      clock.NewRealTimeSource(),
		ElectionFactory: stubElectionFactory{onStop: func() {}},
		Lifecycle:       lifecycle,
	})
	lifecycle.RequireStart()
	defer lifecycle.RequireStop()

	tests := []struct {
		name       string
		namespace  string
		wantErr    error
		wantConfig config.Namespace
	}{
		{
			name:       "static config",
			namespace:  "static",
			wantConfig: config.Namespace{Name: "static", Type: config.NamespaceTypeFixed, ShardNum: 1},
		},
		{
			name:       "shard count overridden by dynamic config",
			namespace:  "overridden",
			wantConfig: config.Namespace{Name: "overridden", Type: config.NamespaceTypeFixed, ShardNum: 8192},
		},
		{name: "unknown", namespace: "unknown", wantErr: &types.NamespaceNotFoundError{Namespace: "unknown"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ns, err := m.Get(tt.namespace)
			if tt.wantErr != nil {
				require.Equal(t, tt.wantErr, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.namespace, ns.Name())
			assert.Equal(t, tt.wantConfig, ns.Config())
			assert.NotNil(t, ns.Cache())
			assert.NotNil(t, ns.Candidate())
		})
	}

	assert.Len(t, m.List(), 2)
}

type mockComponents struct {
	cache     *cache.MockShardCache
	candidate *candidate.MockCandidate
}

func newMockComponents(ctrl *gomock.Controller) mockComponents {
	return mockComponents{cache: cache.NewMockShardCache(ctrl), candidate: candidate.NewMockCandidate(ctrl)}
}

func TestStartStop(t *testing.T) {
	tests := []struct {
		name     string
		expect   func(a, b, c mockComponents)
		wantErr  string
		wantLogs []string
	}{
		{
			name: "stops in reverse order",
			expect: func(a, b, c mockComponents) {
				gomock.InOrder(
					a.cache.EXPECT().Start().Return(nil),
					a.candidate.EXPECT().Start(),
					b.cache.EXPECT().Start().Return(nil),
					b.candidate.EXPECT().Start(),
					c.cache.EXPECT().Start().Return(nil),
					c.candidate.EXPECT().Start(),

					c.candidate.EXPECT().Stop(),
					c.cache.EXPECT().Stop(),
					b.candidate.EXPECT().Stop(),
					b.cache.EXPECT().Stop(),
					a.candidate.EXPECT().Stop(),
					a.cache.EXPECT().Stop(),
				)
			},
			wantLogs: []string{
				"info: a Starting", "info: a Started",
				"info: b Starting", "info: b Started",
				"info: c Starting", "info: c Started",
				"info: c Stopping", "info: c Stopped",
				"info: b Stopping", "info: b Stopped",
				"info: a Stopping", "info: a Stopped",
			},
		},
		{
			name: "start failure stops only the started namespaces",
			expect: func(a, b, _ mockComponents) {
				gomock.InOrder(
					a.cache.EXPECT().Start().Return(nil),
					a.candidate.EXPECT().Start(),
					b.cache.EXPECT().Start().Return(errors.New("boom")),

					a.candidate.EXPECT().Stop(),
					a.cache.EXPECT().Stop(),
				)
			},
			wantErr: `start cache of namespace "b": boom`,
			wantLogs: []string{
				"info: a Starting", "info: a Started",
				"info: b Starting", "error: b StartFailed",
				"info: a Stopping", "info: a Stopped",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			a, b, c := newMockComponents(ctrl), newMockComponents(ctrl), newMockComponents(ctrl)
			tt.expect(a, b, c)
			logger, logs := testlogger.NewObserved(t)
			noFixedShardNum := func(string) int { return 0 }
			m := newManager(logger, []Namespace{
				newNamespace(config.Namespace{Name: "a"}, noFixedShardNum, a.cache, a.candidate),
				newNamespace(config.Namespace{Name: "b"}, noFixedShardNum, b.cache, b.candidate),
				newNamespace(config.Namespace{Name: "c"}, noFixedShardNum, c.cache, c.candidate),
			})

			if err := m.Start(); tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				m.Stop()
			}

			var gotLogs []string
			for _, entry := range logs.All() {
				fields := entry.ContextMap()
				gotLogs = append(gotLogs, fmt.Sprintf("%v: %v %v", entry.Level, fields["shard-namespace"], fields["lifecycle"]))
			}
			assert.Equal(t, tt.wantLogs, gotLogs)
		})
	}
}

func TestNamespacesStopBeforeDispatcher(t *testing.T) {
	electionStopped := make(chan struct{})
	dispatcherConstructed := false

	mockStore := store.NewMockStore(gomock.NewController(t))
	mockStore.EXPECT().SubscribeToNamespaceChanges("test-namespace").Return((<-chan struct{})(make(chan struct{})), nil)

	app := fxtest.New(t,
		fx.Supply(
			namespaces.MustNewRegistry(config.ShardDistribution{
				Namespaces: []config.Namespace{
					{Name: "test-namespace", Type: config.NamespaceTypeFixed, ShardNum: 1},
				},
			}),
			fx.Annotate(mockStore, fx.As(new(store.Store))),
			&config.Config{FixedShardNum: func(string) int { return 0 }},
			fx.Annotate(testlogger.New(t), fx.As(new(log.Logger))),
			fx.Annotate(metrics.NewNoopMetricsClient(), fx.As(new(metrics.Client))),
			fx.Annotate(clock.NewRealTimeSource(), fx.As(new(clock.TimeSource))),
			fx.Annotate(stubElectionFactory{onStop: func() { close(electionStopped) }}, fx.As(new(election.Factory))),
		),
		fx.Provide(func(lifecycle fx.Lifecycle) yarpc.ClientConfig {
			dispatcherConstructed = true
			lifecycle.Append(fx.StopHook(func() error {
				select {
				case <-electionStopped:
					return nil
				case <-time.After(time.Second):
					return errors.New("dispatcher stopped before the leader election")
				}
			}))
			return &yarpc.Dispatcher{}
		}),
		Module,
		fx.Invoke(func(*Manager) {}),
	)

	app.RequireStart().RequireStop()

	// fx skips constructors nothing depends on, so without this the test would
	// pass vacuously if Params ever dropped the dispatcher dependency.
	require.True(t, dispatcherConstructed, "manager must depend on the dispatcher to order its shutdown against it")
}

// stubElectionFactory creates electors that never win and call onStop once
// their election is cancelled.
type stubElectionFactory struct {
	onStop func()
}

func (f stubElectionFactory) CreateElector(context.Context, config.Namespace) (election.Elector, error) {
	return stubElector(f), nil
}

type stubElector struct {
	onStop func()
}

func (e stubElector) Run(ctx context.Context) <-chan bool {
	leaderCh := make(chan bool)
	go func() {
		<-ctx.Done()
		e.onStop()
		close(leaderCh)
	}()
	return leaderCh
}
