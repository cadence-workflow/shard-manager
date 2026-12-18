// Package testcluster runs a shard distributor and its executors inside a test, connected over gRPC.
package testcluster

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"go.uber.org/yarpc"
	yarpcgrpc "go.uber.org/yarpc/transport/grpc"

	sharddistributorv1 "github.com/cadence-workflow/shard-manager/.gen/proto/sharddistributor/v1"
	"github.com/cadence-workflow/shard-manager/client/sharddistributor"
	"github.com/cadence-workflow/shard-manager/client/sharddistributorexecutor"
	clientgrpc "github.com/cadence-workflow/shard-manager/client/wrappers/grpc"
	timeoutwrapper "github.com/cadence-workflow/shard-manager/client/wrappers/timeout"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/dynamicconfig"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/sharddistributorfx"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/testhelper"
)

const (
	serviceName     = "shard-distributor"
	serverHostname  = "test-server"
	namespace       = "test-namespace"
	defaultShardNum = 8

	// etcd's minimum lease TTL, which is the shortest leadership term the leader store accepts.
	leadershipTerm         = 2 * time.Second
	failedElectionCooldown = time.Second

	waitTimeout  = 30 * time.Second
	pollInterval = 50 * time.Millisecond
)

// Options configures a cluster. The zero value is a usable configuration.
type Options struct {
	// ShardNum is the number of shards in the cluster's namespace.
	ShardNum int64
}

// Cluster is a running shard distributor with one fixed namespace, backed by etcd.
type Cluster struct {
	Namespace string
	ShardNum  int64

	// API is the client operators use, and ExecutorAPI the one executors heartbeat with.
	API         sharddistributor.Client
	ExecutorAPI sharddistributorexecutor.Client
}

// New starts a cluster that is stopped when the test ends.
func New(t *testing.T, options Options) *Cluster {
	t.Helper()

	shardNum := options.ShardNum
	if shardNum == 0 {
		shardNum = defaultShardNum
	}

	storeCluster := testhelper.SetupStoreTestCluster(t)
	shardDistribution := storeCluster.SDConfig
	shardDistribution.Namespaces = []config.Namespace{{Name: namespace, Type: config.NamespaceTypeFixed, ShardNum: shardNum}}
	shardDistribution.Process.Period = leadershipTerm
	shardDistribution.Election.FailedElectionCooldown = failedElectionCooldown

	dispatcher := newDispatcher(t)
	app := fxtest.New(t,
		testlogger.Module(t),
		fx.Supply(shardDistribution),
		fx.Supply(fx.Annotate(serverHostname, fx.ResultTags(`name:"hostname"`))),
		fx.Provide(
			func() metrics.Client { return metrics.NewNoopMetricsClient() },
			func() *dynamicconfig.Collection { return dynamicconfig.NewNopCollection() },
			func() clock.TimeSource { return clock.NewRealTimeSource() },
			func(lifecycle fx.Lifecycle) (*yarpc.Dispatcher, yarpc.ClientConfig) {
				lifecycle.Append(fx.StartStopHook(dispatcher.Start, dispatcher.Stop))
				return dispatcher, dispatcher
			},
		),
		etcd.Module,
		sharddistributorfx.Module,
		fx.Invoke(registerProcedures),
	)
	app.RequireStart()
	t.Cleanup(app.RequireStop)

	clientConfig := dispatcher.ClientConfig(serviceName)
	apiYARPCClient := sharddistributorv1.NewShardDistributorAPIYARPCClient(clientConfig)
	apiClient := clientgrpc.NewShardDistributorClient(apiYARPCClient)
	executorAPIYARPCClient := sharddistributorv1.NewShardDistributorExecutorAPIYARPCClient(clientConfig)

	return &Cluster{
		Namespace:   namespace,
		ShardNum:    shardNum,
		API:         timeoutwrapper.NewShardDistributorClient(apiClient, timeoutwrapper.ShardDistributorDefaultTimeout),
		ExecutorAPI: clientgrpc.NewShardDistributorExecutorClient(executorAPIYARPCClient),
	}
}

// WaitForAllShardsRunning waits until every shard runs on exactly one of the executors.
func (c *Cluster) WaitForAllShardsRunning(t *testing.T, executors ...*Executor) {
	t.Helper()

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		var runningShards []string
		for _, executor := range executors {
			runningShards = append(runningShards, executor.RunningShards()...)
		}
		slices.Sort(runningShards)
		distinctShards := slices.Compact(slices.Clone(runningShards))

		assert.Len(collect, runningShards, len(distinctShards), "every shard should run on one executor: %v", runningShards)
		assert.Len(collect, distinctShards, int(c.ShardNum), "every shard should be running")
	}, waitTimeout, pollInterval)
}

// WaitForNamespaceStateNewerThan waits until GetNamespaceStateIfNewer returns a state newer than
// revision that satisfies match.
func (c *Cluster) WaitForNamespaceStateNewerThan(t *testing.T, revision int64, match func(*types.WatchNamespaceStateResponse) bool) *types.WatchNamespaceStateResponse {
	t.Helper()

	var state *types.WatchNamespaceStateResponse
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		resp, err := c.API.GetNamespaceStateIfNewer(context.Background(), &types.GetNamespaceStateIfNewerRequest{
			Namespace:          c.Namespace,
			AssignmentRevision: revision,
		})
		if assert.NoError(collect, err) && assert.NotNil(collect, resp.State) && assert.True(collect, match(resp.State), "state did not match condition") {
			state = resp.State
		}
	}, waitTimeout, pollInterval)
	return state
}

// DrainHost drains a host the way an operator does, so its executors stop being assigned shards.
func (c *Cluster) DrainHost(t *testing.T, hostname string) {
	t.Helper()

	request := &types.DrainHostsRequest{
		Namespace: c.Namespace,
		Hosts:     []*types.DrainedHost{{Hostname: hostname}},
	}
	err := c.API.DrainHosts(context.Background(), request)
	require.NoError(t, err)
}

// newDispatcher returns a dispatcher that serves gRPC on a free local port and calls itself.
func newDispatcher(t *testing.T) *yarpc.Dispatcher {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	transport := yarpcgrpc.NewTransport()
	address := listener.Addr().String()
	return yarpc.NewDispatcher(yarpc.Config{
		Name:     serviceName,
		Inbounds: yarpc.Inbounds{transport.NewInbound(listener)},
		Outbounds: yarpc.Outbounds{
			serviceName: {
				Unary:  transport.NewSingleOutbound(address),
				Stream: transport.NewSingleOutbound(address),
			},
		},
	})
}

func registerProcedures(
	dispatcher *yarpc.Dispatcher,
	apiServer sharddistributorv1.ShardDistributorAPIYARPCServer,
	executorServer sharddistributorv1.ShardDistributorExecutorAPIYARPCServer,
) {
	dispatcher.Register(sharddistributorv1.BuildShardDistributorAPIYARPCProcedures(apiServer))
	dispatcher.Register(sharddistributorv1.BuildShardDistributorExecutorAPIYARPCProcedures(executorServer))
}
