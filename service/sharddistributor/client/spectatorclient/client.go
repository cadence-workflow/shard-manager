package spectatorclient

import (
	"context"
	"fmt"

	"github.com/uber-go/tally"
	"go.uber.org/fx"
	"go.uber.org/zap"

	sharddistributorv1 "github.com/cadence-workflow/shard-manager/.gen/proto/sharddistributor/v1"
	"github.com/cadence-workflow/shard-manager/client/sharddistributor"
	"github.com/cadence-workflow/shard-manager/client/wrappers/grpc"
	"github.com/cadence-workflow/shard-manager/client/wrappers/hedged"
	"github.com/cadence-workflow/shard-manager/client/wrappers/metered"
	"github.com/cadence-workflow/shard-manager/client/wrappers/retryable"
	timeoutwrapper "github.com/cadence-workflow/shard-manager/client/wrappers/timeout"
	"github.com/cadence-workflow/shard-manager/common"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
)

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination interface_mock.go . Spectator

// EnabledFunc is a function that returns true if the spectator is enabled
// This is used to disable the spectator in the case of a migration
type EnabledFunc func() bool

type Spectators struct {
	spectators map[string]Spectator
}

func (s *Spectators) ForNamespace(namespace string) (Spectator, error) {
	spectator, ok := s.spectators[namespace]
	if !ok {
		return nil, fmt.Errorf("spectator not found for namespace %s", namespace)
	}
	return spectator, nil
}

func (s *Spectators) Start(ctx context.Context) error {
	for namespace, spectator := range s.spectators {
		if err := spectator.Start(ctx); err != nil {
			return fmt.Errorf("start spectator for namespace %s: %w", namespace, err)
		}
	}
	return nil
}

func (s *Spectators) Stop() {
	for _, spectator := range s.spectators {
		spectator.Stop()
	}
}

func NewSpectators(params Params) (*Spectators, error) {
	spectators := make(map[string]Spectator)
	for _, namespace := range params.Config.Namespaces {
		spectator, err := NewSpectatorWithNamespace(params, namespace.Namespace)
		if err != nil {
			return nil, fmt.Errorf("create spectator for namespace %s: %w", namespace.Namespace, err)
		}

		spectators[namespace.Namespace] = spectator
	}
	return &Spectators{spectators: spectators}, nil
}

type Spectator interface {
	Start(ctx context.Context) error
	Stop()

	// GetShardOwner returns the owner of a shard
	GetShardOwner(ctx context.Context, shardKey string) (*ShardOwner, error)

	// GetShardNum returns the number of shards in the namespace, once the first state has arrived
	GetShardNum(ctx context.Context) (int64, error)

	// LookupShardOwner is GetShardOwner from local state only, so it never blocks. A nil owner means
	// none is known, and ErrNoState means no state has arrived.
	LookupShardOwner(shardKey string) (*ShardOwner, error)

	// LookupShardNum is GetShardNum without waiting, so it returns ErrNoState until state arrives.
	LookupShardNum() (int64, error)
}

// newClient adds hedging, timeouts, retries and metrics to a raw shard distributor client.
func newClient(client sharddistributor.Client, timeSource clock.TimeSource, metricsScope tally.Scope, hedgeShare func() float64) sharddistributor.Client {
	// Hedging sits inside the timeout so both attempts share one deadline, and inside the retries so a hedge
	// is a single call rather than a second retry loop.
	client = hedged.NewShardDistributorClient(client, timeSource, metricsScope, hedgeShare)
	client = timeoutwrapper.NewShardDistributorClient(client, timeoutwrapper.ShardDistributorDefaultTimeout)
	client = retryable.NewShardDistributorClient(client, common.CreateShardDistributorServiceRetryPolicy(), common.IsServiceTransientError)
	return metered.NewShardDistributorClient(client, metrics.NewClient(metricsScope, metrics.ShardDistributor, metrics.MigrationConfig{}))
}

type Params struct {
	fx.In

	YarpcClient  sharddistributorv1.ShardDistributorAPIYARPCClient
	MetricsScope tally.Scope
	Logger       *zap.Logger
	Config       clientcommon.Config
	TimeSource   clock.TimeSource

	Enabled EnabledFunc `optional:"true"`

	// HedgeShare is the share of unary calls to the shard distributor that may be hedged. It is read on
	// every call, so callers can back it with dynamic config. 0 turns hedging off, nil means 0.1.
	HedgeShare func() float64 `optional:"true"`
}

// NewSpectatorWithNamespace creates a spectator for a specific namespace
func NewSpectatorWithNamespace(params Params, namespace string) (Spectator, error) {
	return newSpectatorImpl(params, namespace)
}

// NewSpectator creates a spectator for the single namespace in config
func NewSpectator(params Params) (Spectator, error) {
	cfg, err := params.Config.GetSingleConfig()
	if err != nil {
		return nil, err
	}
	return newSpectatorImpl(params, cfg.Namespace)
}

func newSpectatorImpl(params Params, namespace string) (Spectator, error) {
	// Get config for the specified namespace
	namespaceConfig, err := params.Config.GetConfigForNamespace(namespace)
	if err != nil {
		return nil, fmt.Errorf("get config for namespace %s: %w", namespace, err)
	}

	client := newClient(grpc.NewShardDistributorClient(params.YarpcClient), params.TimeSource, params.MetricsScope, params.HedgeShare)
	return newSpectatorWithConfig(client, params, namespaceConfig)
}

func newSpectatorWithConfig(client sharddistributor.Client, params Params, namespaceConfig *clientcommon.NamespaceConfig) (Spectator, error) {
	enabled := params.Enabled
	if enabled == nil {
		enabled = func() bool { return true }
	}

	registry := newRegistry()
	// Buffered, so the poller never blocks and a request already pending covers a new one.
	reconnect := make(chan struct{}, 1)

	impl := &spectatorImpl{
		namespace: namespaceConfig.Namespace,
		client:    client,
		logger:    params.Logger,
		registry:  registry,
		watcher: &streamWatcher{
			namespace:  namespaceConfig.Namespace,
			client:     client,
			registry:   registry,
			reconnect:  reconnect,
			enabled:    enabled,
			scope:      params.MetricsScope,
			logger:     params.Logger,
			timeSource: params.TimeSource,
		},
		poller: &poller{
			namespace:  namespaceConfig.Namespace,
			client:     client,
			registry:   registry,
			timeSource: params.TimeSource,
			logger:     params.Logger,
			enabled:    enabled,
			reconnect:  reconnect,
		},
	}

	return impl, nil
}

// Module creates a spectator module using auto-selection (single namespace only)
func Module() fx.Option {
	return fx.Module("shard-distributor-spectator-client",
		fx.Provide(NewSpectators),
		fx.Invoke(func(spectators *Spectators, lc fx.Lifecycle) {
			lc.Append(fx.StartStopHook(spectators.Start, spectators.Stop))
		}),
	)
}
