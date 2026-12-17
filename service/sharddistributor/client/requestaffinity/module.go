package requestaffinity

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/uber-go/tally"
	"go.uber.org/fx"
	"go.uber.org/yarpc"
	"go.uber.org/yarpc/api/middleware"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/zap"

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

// ExecutorModule serves each request of a fixed namespace on the owner of its shard. The service adds
// the provided *InboundMiddleware to its YARPC inbound middleware, and needs a gRPC inbound.
// Requests are forwarded between hosts over gRPC, whichever protocol they arrived on.
func ExecutorModule(namespace string, opts ...Option) fx.Option {
	return fx.Module("shard-manager-request-affinity",
		fx.Provide(
			fx.Private,
			// Provide the time source for the executor.
			clock.NewRealTimeSource,
			func(timeSource clock.TimeSource) executorclient.ShardProcessorFactory[*ShardProcessor] {
				return &ShardProcessorFactory{TimeSource: timeSource}
			},
			func(p executorclient.Params[*ShardProcessor]) (executorclient.Executor[*ShardProcessor], error) {
				return executorclient.NewExecutorWithNamespace(p, namespace)
			},
			func(p spectatorclient.Params) (spectatorclient.Spectator, error) {
				return spectatorclient.NewSpectatorWithNamespace(p, namespace)
			},
			func(p executorHostParams) (*executorHost, error) {
				return newExecutorHost(p, opts)
			},
		),
		fx.Provide(
			func(h *executorHost) *InboundMiddleware { return h.middleware },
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

type executorHostParams struct {
	fx.In

	Spectator    spectatorclient.Spectator
	Executor     executorclient.Executor[*ShardProcessor]
	YARPCConfig  yarpc.Config
	Config       clientcommon.Config
	MetricsScope tally.Scope
	Logger       *zap.Logger
	TimeSource   clock.TimeSource
}

// executorHost runs the executor, the spectator and the forwarding outbound of ExecutorModule.
type executorHost struct {
	middleware *InboundMiddleware
	spectator  spectatorclient.Spectator
	executor   executorclient.Executor[*ShardProcessor]
	inbound    *grpc.Inbound
	outbound   *grpc.Outbound
}

func newExecutorHost(p executorHostParams, opts []Option) (*executorHost, error) {
	inbound, grpcTransport, err := grpcInbound(p.YARPCConfig)
	if err != nil {
		return nil, err
	}

	// Forwarding over the service's outbound middleware keeps its tracing, auth and tenancy.
	spectator := KeySpectator{p.Spectator}
	chooser := NewPeerChooser(grpcTransport, p.TimeSource, p.Config.GetPeerTTL(), p.Logger)
	chooser.Spectator = spectator
	outbound := grpcTransport.NewOutbound(chooser)

	m := &InboundMiddleware{
		Spectator:    spectator,
		Executor:     p.Executor,
		MetricsScope: p.MetricsScope,
		Forwarder:    middleware.ApplyUnaryOutbound(outbound, p.YARPCConfig.OutboundMiddleware.Unary),
	}
	for _, opt := range opts {
		opt(m)
	}
	return &executorHost{
		middleware: m,
		spectator:  p.Spectator,
		executor:   p.Executor,
		inbound:    inbound,
		outbound:   outbound,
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
func (h *executorHost) start(ctx context.Context) error {
	if err := h.spectator.Start(ctx); err != nil {
		return err
	}
	// Keys hash onto a fixed number of shards, so a namespace without a shard count cannot be routed.
	if _, err := h.spectator.GetShardNum(ctx); err != nil {
		return fmt.Errorf("request affinity needs a fixed namespace: %w", err)
	}
	if err := h.publishAddress(); err != nil {
		return err
	}
	if err := h.outbound.Start(); err != nil {
		return err
	}
	h.executor.Start(ctx)
	return nil
}

func (h *executorHost) stop() error {
	h.executor.Stop()
	err := h.outbound.Stop()
	h.spectator.Stop()
	return err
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
