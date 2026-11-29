package executorclient

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc"
	yarpcgrpc "go.uber.org/yarpc/transport/grpc"

	sharddistributorv1 "github.com/cadence-workflow/shard-manager/.gen/proto/sharddistributor/v1"
	"github.com/cadence-workflow/shard-manager/client/sharddistributorexecutor"
	clientgrpc "github.com/cadence-workflow/shard-manager/client/wrappers/grpc"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/dynamicconfig"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/handler"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/namespaces"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
	grpcwrapper "github.com/cadence-workflow/shard-manager/service/sharddistributor/wrappers/grpc"
)

// gRPC does not send an empty assignment, so the executor receives a response without one.
func TestHeartbeatOverGRPC_NoShardsAssigned_StopsRunningShards(t *testing.T) {
	ctrl := gomock.NewController(t)

	namespace := "test-namespace"
	executorID := "test-executor-id"
	runningShardID := "test-shard-id1"

	assignmentWithoutShards := &store.AssignedState{AssignedShards: map[string]*types.ShardAssignment{}}
	executorState := store.ExecutorState{Assignment: assignmentWithoutShards}
	storage := store.NewMockStore(ctrl)
	storage.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(executorState, nil)
	storage.EXPECT().RecordHeartbeat(gomock.Any(), namespace, executorID, gomock.Any()).Return(nil)

	registry := namespaces.MustNewRegistry(config.ShardDistribution{
		Namespaces: []config.Namespace{{Name: namespace, Type: config.NamespaceTypeFixed, ShardNum: 1}},
	})
	shardDistributorConfig := config.NewConfig(dynamicconfig.NewNopCollection())
	executorHandler := handler.NewExecutorHandler(
		testlogger.New(t),
		registry,
		storage,
		clock.NewMockedTimeSource(),
		shardDistributorConfig,
		metrics.NoopClient,
	)
	shardDistributorClient := newGRPCExecutorClient(t, executorHandler)

	shardStopped := make(chan struct{})
	shardProcessor := NewMockShardProcessor(ctrl)
	shardProcessor.EXPECT().GetShardReport().Return(ShardReport{Status: types.ShardStatusREADY})
	shardProcessor.EXPECT().Stop().Do(func() { close(shardStopped) })

	executor := newTestExecutor(shardDistributorClient, nil, nil)
	executor.managedProcessors.Store(runningShardID, newManagedProcessor(shardProcessor, processorStateStarted))

	err := executor.heartbeatAndUpdateAssignment(context.Background(), "")
	require.NoError(t, err)

	runningShards := executor.GetShardStatusReports()
	require.Empty(t, runningShards)
	<-shardStopped
}

// newGRPCExecutorClient serves the executor handler over gRPC and returns a client that calls it.
func newGRPCExecutorClient(t *testing.T, executorHandler handler.Executor) sharddistributorexecutor.Client {
	t.Helper()

	serviceName := "shard-distributor"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	transport := yarpcgrpc.NewTransport()
	dispatcher := yarpc.NewDispatcher(yarpc.Config{
		Name:     serviceName,
		Inbounds: yarpc.Inbounds{transport.NewInbound(listener)},
		Outbounds: yarpc.Outbounds{
			serviceName: {Unary: transport.NewSingleOutbound(listener.Addr().String())},
		},
	})
	grpcwrapper.NewExecutorGRPCExecutor(executorHandler).Register(dispatcher)
	err = dispatcher.Start()
	require.NoError(t, err)
	t.Cleanup(func() { _ = dispatcher.Stop() })

	yarpcClient := sharddistributorv1.NewShardDistributorExecutorAPIYARPCClient(dispatcher.ClientConfig(serviceName))
	return clientgrpc.NewShardDistributorExecutorClient(yarpcClient)
}
