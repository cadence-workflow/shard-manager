package requestaffinity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/uber-go/tally"
	"go.uber.org/fx"
	"go.uber.org/yarpc"
	"go.uber.org/yarpc/api/middleware"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/zap"

	sharddistributorv1 "github.com/cadence-workflow/shard-manager/.gen/proto/sharddistributor/v1"
	grpcclient "github.com/cadence-workflow/shard-manager/client/wrappers/grpc"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/rpc"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
)

// Option configures the inbound middleware of ExecutorModule.
type Option func(*InboundMiddleware)

// WithAPIs routes only the procedures of these services, like "foo.v1.FooAPI", instead of all.
// Repeated calls add to the list.
func WithAPIs(apis ...string) Option {
	return func(m *InboundMiddleware) { m.APIs = append(m.APIs, apis...) }
}

// Config configures ExecutorModule. Services may provide it, and zero fields take their defaults.
type Config struct {
	// Namespace is the fixed namespace whose shards the keys hash onto. It defaults to the YARPC service name.
	Namespace         string        `yaml:"namespace"`
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"` // defaults to 1s
	PeerTTL           time.Duration `yaml:"peer_ttl"`           // defaults to 2m
}

// shardNumWait bounds how long startup waits for the shard manager, so its outage cannot block deploys.
const shardNumWait = 5 * time.Second

// readinessInterval is how often the host checks whether the spectator has state.
const readinessInterval = time.Second

// shardManagerOutbound is the outbound in the service's YARPC config that reaches the shard manager.
const shardManagerOutbound = "shard-manager"

// ExecutorModule serves each request of a fixed namespace on the owner of its shard. The service adds
// the provided *InboundMiddleware to its YARPC inbound middleware, and needs a gRPC inbound and a
// shard-manager outbound. Requests are forwarded between hosts over gRPC, whichever protocol they
// arrived on.
func ExecutorModule(opts ...Option) fx.Option {
	return fx.Module("shard-manager-request-affinity",
		fx.Provide(
			fx.Private,
			// Provide the time source for the executor.
			clock.NewRealTimeSource,
			clientConfig,
			sharddistributorv1.NewFxShardDistributorExecutorAPIYARPCClient(shardManagerOutbound),
			sharddistributorv1.NewFxShardDistributorAPIYARPCClient(shardManagerOutbound),
			func(c sharddistributorv1.ShardDistributorExecutorAPIYARPCClient) executorclient.Client {
				return grpcclient.NewShardDistributorExecutorClient(c)
			},
			func(timeSource clock.TimeSource) executorclient.ShardProcessorFactory[*ShardProcessor] {
				return &ShardProcessorFactory{TimeSource: timeSource}
			},
			executorclient.NewExecutor[*ShardProcessor],
			spectatorclient.NewSpectator,
			newExecutorHost,
		),
		fx.Provide(
			// The dispatcher's config takes the middleware, so it is bound to the host after construction.
			func(scope tally.Scope) *InboundMiddleware {
				m := &InboundMiddleware{MetricsScope: scope}
				for _, opt := range opts {
					opt(m)
				}
				return m
			},
			fx.Annotate(
				func(e executorclient.Executor[*ShardProcessor]) executorclient.ExecutorInfo { return e },
				fx.ResultTags(`group:"shard-distributor-executors"`),
			),
		),
		fx.Invoke(func(h *executorHost, lc fx.Lifecycle) {
			lc.Append(fx.StartStopHook(h.start, h.stop))
		}),
	)
}

type clientConfigParams struct {
	fx.In

	Config      Config `optional:"true"`
	YARPCConfig yarpc.Config
}

// clientConfig is the config of the module's executor and spectator, with defaults for zero fields.
func clientConfig(p clientConfigParams) clientcommon.Config {
	return clientcommon.Config{
		Namespaces: []clientcommon.NamespaceConfig{{
			Namespace:         cmp.Or(p.Config.Namespace, p.YARPCConfig.Name),
			HeartBeatInterval: cmp.Or(p.Config.HeartbeatInterval, time.Second),
		}},
		PeerTTL: p.Config.PeerTTL,
	}
}

type executorHostParams struct {
	fx.In

	Middleware  *InboundMiddleware
	Spectator   spectatorclient.Spectator
	Executor    executorclient.Executor[*ShardProcessor]
	YARPCConfig yarpc.Config
	Config      clientcommon.Config
	Logger      *zap.Logger
	TimeSource  clock.TimeSource
}

// executorHost runs the executor, the spectator and the forwarding outbound of ExecutorModule.
type executorHost struct {
	middleware *InboundMiddleware
	spectator  spectatorclient.Spectator
	executor   executorclient.Executor[*ShardProcessor]
	inbound    *grpc.Inbound
	outbound   *grpc.Outbound
	logger     *zap.Logger
	timeSource clock.TimeSource
	cancel     context.CancelFunc
	polling    sync.WaitGroup
}

// newExecutorHost binds the middleware during fx.New, before the dispatcher starts serving requests.
func newExecutorHost(p executorHostParams) (*executorHost, error) {
	inbound, grpcTransport, err := grpcInbound(p.YARPCConfig)
	if err != nil {
		return nil, err
	}

	// Forwarding over the service's outbound middleware keeps its tracing, auth and tenancy.
	spectator := KeySpectator{p.Spectator}
	chooser := NewPeerChooser(grpcTransport, p.TimeSource, p.Config.GetPeerTTL(), p.Logger)
	chooser.Spectator = spectator
	outbound := grpcTransport.NewOutbound(chooser)

	p.Middleware.Spectator = spectator
	p.Middleware.Executor = p.Executor
	p.Middleware.Forwarder = middleware.ApplyUnaryOutbound(outbound, p.YARPCConfig.OutboundMiddleware.Unary)
	return &executorHost{
		spectator:  p.Spectator,
		executor:   p.Executor,
		inbound:    inbound,
		outbound:   outbound,
		logger:     p.Logger,
		middleware: p.Middleware,
		timeSource: p.TimeSource,
	}, nil
}

// grpcInbound returns the service's gRPC inbound and its transport. Owners publish a grpc_address, so
// forwarded requests arrive there, and reusing the transport keeps its settings, like message size limits.
func grpcInbound(cfg yarpc.Config) (*grpc.Inbound, *grpc.Transport, error) {
	for _, in := range cfg.Inbounds {
		inbound, ok := in.(*grpc.Inbound)
		if !ok {
			continue
		}
		for _, t := range inbound.Transports() {
			if grpcTransport, ok := t.(*grpc.Transport); ok {
				return inbound, grpcTransport, nil
			}
		}
	}
	return nil, nil, errors.New("request affinity needs a gRPC inbound to receive forwarded requests")
}

// start runs after the dispatcher's start, since the spectator's client comes from the dispatcher.
func (h *executorHost) start(ctx context.Context) (err error) {
	if err := h.spectator.Start(ctx); err != nil {
		return err
	}
	// fx does not run the stop hook of a hook whose start failed.
	defer func() {
		if err != nil {
			h.spectator.Stop()
		}
	}()

	// Keys hash onto a fixed number of shards, so a namespace without a shard count cannot be routed.
	waitCtx, cancel := context.WithTimeout(ctx, shardNumWait)
	defer cancel()
	if _, shardNumErr := h.spectator.GetShardNum(waitCtx); errors.Is(shardNumErr, spectatorclient.ErrNoShardNum) {
		return fmt.Errorf("request affinity needs a fixed namespace: %w", shardNumErr)
	} else if shardNumErr != nil {
		// The spectator keeps trying, and requests are served here until the shard manager sends the state.
		h.logger.Error("request affinity starts without the namespace's state", zap.Error(shardNumErr))
	}

	if err := h.publishAddress(); err != nil {
		return err
	}
	if err := h.outbound.Start(); err != nil {
		return err
	}
	h.executor.Start(ctx)
	// Started last, since a failed start returns before polling could be stopped.
	pollCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h.cancel = cancel
	h.polling.Go(func() { h.pollReadiness(pollCtx) })
	return nil
}

func (h *executorHost) stop() error {
	h.cancel()
	h.polling.Wait()
	h.executor.Stop()
	err := h.outbound.Stop()
	h.spectator.Stop()
	return err
}

// pollReadiness keeps the middleware's ready flag in line with whether the spectator has state.
func (h *executorHost) pollReadiness(ctx context.Context) {
	ticker := h.timeSource.NewTicker(readinessInterval)
	defer ticker.Stop()
	for {
		h.checkReadiness(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.Chan():
		}
	}
}

func (h *executorHost) checkReadiness(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	_, err := h.spectator.GetShardNum(ctx)
	ready := err == nil
	if h.middleware.ready.Swap(ready) == ready {
		return
	}
	if ready {
		h.logger.Info("request affinity routes requests")
		return
	}
	h.logger.Error("request affinity serves requests locally, since the spectator has no state", zap.Error(err))
}

// publishAddress adds the address other hosts forward requests to, unless the service set one in its
// executor metadata, before the first heartbeat.
func (h *executorHost) publishAddress() error {
	metadata := h.executor.GetMetadata()
	if metadata[clientcommon.GrpcAddressMetadataKey] != "" {
		return nil
	}
	// The inbound usually listens on all interfaces, so advertise the IP other hosts can reach.
	ip, err := rpc.ListenIP()
	if err != nil {
		return fmt.Errorf("find the IP to advertise: %w", err)
	}
	_, port, err := net.SplitHostPort(h.inbound.Addr().String())
	if err != nil {
		return fmt.Errorf("read the gRPC inbound's port: %w", err)
	}
	metadata[clientcommon.GrpcAddressMetadataKey] = net.JoinHostPort(ip.String(), port)
	h.executor.SetMetadata(metadata)
	return nil
}
