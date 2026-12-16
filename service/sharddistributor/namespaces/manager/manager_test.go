package manager

import (
	"context"
	"errors"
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
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/namespaces"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestNew(t *testing.T) {
	cfg := config.ShardDistribution{Namespaces: []config.Namespace{
		{Name: "a", Type: config.NamespaceTypeFixed, ShardNum: 1},
		{Name: "b", Type: config.NamespaceTypeFixed, ShardNum: 2},
		{Name: "c", Type: config.NamespaceTypeRange},
	}}

	mockStore := store.NewMockStore(gomock.NewController(t))
	for _, ns := range cfg.Namespaces {
		mockStore.EXPECT().SubscribeToNamespaceChanges(ns.Name).Return((<-chan struct{})(make(chan struct{})), nil)
	}

	lifecycle := fxtest.NewLifecycle(t)
	m := New(Params{
		Registry:        namespaces.MustNewRegistry(cfg),
		Store:           mockStore,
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
			name:       "a",
			namespace:  "a",
			wantConfig: config.Namespace{Name: "a", Type: config.NamespaceTypeFixed, ShardNum: 1},
		},
		{
			name:       "b",
			namespace:  "b",
			wantConfig: config.Namespace{Name: "b", Type: config.NamespaceTypeFixed, ShardNum: 2},
		},
		{
			name:       "c",
			namespace:  "c",
			wantConfig: config.Namespace{Name: "c", Type: config.NamespaceTypeRange},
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
		})
	}

	assert.Len(t, m.List(), 3)
}

func TestNew_RangeNamespaceCache(t *testing.T) {
	m := New(Params{
		Registry:        namespaces.MustNewRegistry(config.ShardDistribution{Namespaces: []config.Namespace{{Name: "range", Type: config.NamespaceTypeRange}}}),
		Store:           store.NewMockStore(gomock.NewController(t)),
		Logger:          testlogger.New(t),
		MetricsClient:   metrics.NewNoopMetricsClient(),
		TimeSource:      clock.NewRealTimeSource(),
		ElectionFactory: stubElectionFactory{onStop: func() {}},
		Lifecycle:       fxtest.NewLifecycle(t),
	})
	ns, err := m.Get("range")
	require.NoError(t, err)

	// A range namespace's cache must answer without reading the store.
	// The deadline stops the test from hanging if it does read.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err = ns.Cache().GetShardOwner(ctx, "1")
	assert.ErrorIs(t, err, store.ErrShardNotFound)
}

func TestStartStop(t *testing.T) {
	tests := []struct {
		name    string
		expect  func(a, b, c *MockNamespace)
		wantErr string
	}{
		{
			name: "stops in reverse order",
			expect: func(a, b, c *MockNamespace) {
				gomock.InOrder(
					a.EXPECT().Start().Return(nil),
					b.EXPECT().Start().Return(nil),
					c.EXPECT().Start().Return(nil),

					c.EXPECT().Stop(),
					b.EXPECT().Stop(),
					a.EXPECT().Stop(),
				)
			},
		},
		{
			name: "start failure stops only the started namespaces",
			expect: func(a, b, _ *MockNamespace) {
				gomock.InOrder(
					a.EXPECT().Start().Return(nil),
					b.EXPECT().Start().Return(errors.New("boom")),

					a.EXPECT().Stop(),
				)
			},
			wantErr: "boom",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			a, b, c := newMockNamespace(ctrl, "a"), newMockNamespace(ctrl, "b"), newMockNamespace(ctrl, "c")
			tt.expect(a, b, c)
			m := newManager([]Namespace{a, b, c})

			if err := m.Start(); tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				m.Stop()
			}
		})
	}
}

func newMockNamespace(ctrl *gomock.Controller, name string) *MockNamespace {
	ns := NewMockNamespace(ctrl)
	ns.EXPECT().Name().Return(name).AnyTimes()
	return ns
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
