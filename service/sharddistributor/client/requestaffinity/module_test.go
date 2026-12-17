package requestaffinity

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/fx"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/rpc"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
)

// The service builds its YARPC config from the middleware, and provides nothing else the module needs.
func TestExecutorModule_ProvidesMiddleware(t *testing.T) {
	err := fx.ValidateApp(
		fx.Provide(
			func() tally.Scope { return tally.NoopScope },
			zap.NewNop,
			func(m *InboundMiddleware) yarpc.Config {
				return yarpc.Config{Name: "server", InboundMiddleware: yarpc.InboundMiddleware{Unary: m}}
			},
			func(yarpc.Config) yarpc.ClientConfig { return nil },
		),
		ExecutorModule(),
	)
	assert.NoError(t, err)
}

func TestClientConfig_Defaults(t *testing.T) {
	got := clientConfig(clientConfigParams{YARPCConfig: yarpc.Config{Name: "server"}})
	assert.Equal(t, clientcommon.Config{Namespaces: []clientcommon.NamespaceConfig{{Namespace: "server", HeartBeatInterval: time.Second}}}, got)
}

func TestClientConfig_KeepsServiceValues(t *testing.T) {
	got := clientConfig(clientConfigParams{
		Config:      Config{Namespace: "namespace", HeartbeatInterval: 5 * time.Second, PeerTTL: time.Minute},
		YARPCConfig: yarpc.Config{Name: "server"},
	})
	want := clientcommon.Config{
		Namespaces: []clientcommon.NamespaceConfig{{Namespace: "namespace", HeartBeatInterval: 5 * time.Second}},
		PeerTTL:    time.Minute,
	}
	assert.Equal(t, want, got)
}

func TestWithAPIs_AddsToTheList(t *testing.T) {
	m := &InboundMiddleware{}
	WithAPIs("foo.v1.FooAPI")(m)
	WithAPIs("bar.v1.BarAPI", "baz.v1.BazAPI")(m)
	assert.Equal(t, []string{"foo.v1.FooAPI", "bar.v1.BarAPI", "baz.v1.BazAPI"}, m.APIs)
}

func TestExecutorHost_PublishesInboundAddress(t *testing.T) {
	ctrl := gomock.NewController(t)
	executor := executorclient.NewMockExecutor[*ShardProcessor](ctrl)
	executor.EXPECT().GetMetadata().Return(map[string]string{"zone": "dca"})
	var published map[string]string
	executor.EXPECT().SetMetadata(gomock.Any()).Do(func(m map[string]string) { published = m })
	executor.EXPECT().Start(gomock.Any())
	executor.EXPECT().Stop()
	h, address := newTestExecutorHost(t, spectatorWithShards(ctrl, nil), executor)
	ip, err := rpc.ListenIP()
	require.NoError(t, err)
	_, port, err := net.SplitHostPort(address)
	require.NoError(t, err)

	require.NoError(t, h.start(context.Background()))
	assert.Equal(t, map[string]string{"zone": "dca", clientcommon.GrpcAddressMetadataKey: net.JoinHostPort(ip.String(), port)}, published)
	assert.NoError(t, h.stop())
}

func TestExecutorHost_KeepsAddressSetByService(t *testing.T) {
	ctrl := gomock.NewController(t)
	// SetMetadata is not expected, so the service's address is left as it is.
	executor := executorclient.NewMockExecutor[*ShardProcessor](ctrl)
	executor.EXPECT().GetMetadata().Return(map[string]string{clientcommon.GrpcAddressMetadataKey: "10.0.0.1:7953"})
	executor.EXPECT().Start(gomock.Any())
	executor.EXPECT().Stop()
	h, _ := newTestExecutorHost(t, spectatorWithShards(ctrl, nil), executor)

	require.NoError(t, h.start(context.Background()))
	assert.NoError(t, h.stop())
}

func TestExecutorHost_RequiresFixedNamespace(t *testing.T) {
	ctrl := gomock.NewController(t)
	// Neither started nor asked for metadata, since the executor would heartbeat without a routable namespace.
	executor := executorclient.NewMockExecutor[*ShardProcessor](ctrl)
	h, _ := newTestExecutorHost(t, spectatorWithShards(ctrl, spectatorclient.ErrNoShardNum), executor)

	assert.ErrorIs(t, h.start(context.Background()), spectatorclient.ErrNoShardNum)
}

func TestExecutorHost_RequiresGRPCInbound(t *testing.T) {
	_, err := newExecutorHost(executorHostParams{YARPCConfig: yarpc.Config{Name: "server"}})
	assert.ErrorContains(t, err, "needs a gRPC inbound")
}

func spectatorWithShards(ctrl *gomock.Controller, shardNumErr error) spectatorclient.Spectator {
	spectator := spectatorclient.NewMockSpectator(ctrl)
	spectator.EXPECT().Start(gomock.Any())
	spectator.EXPECT().GetShardNum(gomock.Any()).Return(int64(16), shardNumErr)
	spectator.EXPECT().Stop().MaxTimes(1)
	return spectator
}

// newTestExecutorHost returns a host on a started dispatcher, and the address the dispatcher listens on.
func newTestExecutorHost(t *testing.T, spectator spectatorclient.Spectator, executor executorclient.Executor[*ShardProcessor]) (*executorHost, string) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	cfg := yarpc.Config{Name: "server", Inbounds: yarpc.Inbounds{grpc.NewTransport().NewInbound(listener)}}
	m := &InboundMiddleware{}
	h, err := newExecutorHost(executorHostParams{
		Middleware:  m,
		Spectator:   spectator,
		Executor:    executor,
		YARPCConfig: cfg,
		Logger:      zap.NewNop(),
		TimeSource:  clock.NewMockedTimeSource(),
	})
	require.NoError(t, err)
	assert.Equal(t, &InboundMiddleware{Spectator: KeySpectator{spectator}, Executor: executor, Forwarder: m.Forwarder}, m)
	assert.NotNil(t, m.Forwarder)

	dispatcher := yarpc.NewDispatcher(cfg)
	require.NoError(t, dispatcher.Start())
	t.Cleanup(func() { assert.NoError(t, dispatcher.Stop()) })
	return h, listener.Addr().String()
}
