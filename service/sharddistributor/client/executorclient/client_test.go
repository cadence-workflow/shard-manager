package executorclient

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/hostname"
)

const testUniqueID = "00000000-0000-0000-0000-000000000001"

func TestModule(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockShardProcessorFactory := NewMockShardProcessorFactory[*MockShardProcessor](ctrl)
	shardDistributorExecutorClient := NewMockClient(ctrl)
	shardDistributorExecutorClient.EXPECT().
		Heartbeat(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&types.ExecutorHeartbeatResponse{}, nil).
		AnyTimes()
	// Example config
	config := clientcommon.Config{
		Namespaces: []clientcommon.NamespaceConfig{
			{
				Namespace:         "test-namespace",
				HeartBeatInterval: 5 * time.Second,
			},
		},
	}

	// Create a test app with the library, check that it starts and stops
	// and publishes the executor as ExecutorInfo.
	var got struct {
		fx.In

		Executor Executor[*MockShardProcessor]
		Infos    []ExecutorInfo `group:"shard-distributor-executors"`
	}

	fxtest.New(t,
		fx.Provide(func() Client {
			return shardDistributorExecutorClient
		}),
		fx.Supply(
			fx.Annotate(tally.NoopScope, fx.As(new(tally.Scope))),
			zap.NewNop(),
			fx.Annotate(mockShardProcessorFactory, fx.As(new(ShardProcessorFactory[*MockShardProcessor]))),
			fx.Annotate(clock.NewMockedTimeSource(), fx.As(new(clock.TimeSource))),
			config,
		),
		Module[*MockShardProcessor](),
		fx.Populate(&got),
	).RequireStart().RequireStop()

	require.Len(t, got.Infos, 1)
	assert.Equal(t, "test-namespace", got.Infos[0].GetNamespace())
	assert.Equal(t, got.Executor.GetExecutorID(), got.Infos[0].GetExecutorID())
	assert.Empty(t, got.Infos[0].GetShardStatusReports())
}

func TestNewExecutor_ExecutorID(t *testing.T) {
	ctrl := gomock.NewController(t)

	var heartbeatedIDs []string
	client := NewMockClient(ctrl)
	client.EXPECT().
		Heartbeat(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, request *types.ExecutorHeartbeatRequest, _ ...yarpc.CallOption) (*types.ExecutorHeartbeatResponse, error) {
			heartbeatedIDs = append(heartbeatedIDs, request.ExecutorID)
			return &types.ExecutorHeartbeatResponse{}, nil
		}).AnyTimes()

	params := Params[*MockShardProcessor]{
		ExecutorClient:        client,
		MetricsScope:          tally.NoopScope,
		Logger:                zap.NewNop(),
		ShardProcessorFactory: NewMockShardProcessorFactory[*MockShardProcessor](ctrl),
		TimeSource:            clock.NewMockedTimeSource(),
		Config: clientcommon.Config{
			Namespaces: []clientcommon.NamespaceConfig{
				{
					Namespace:         "test-namespace",
					HeartBeatInterval: 5 * time.Second,
				},
			},
		},
	}

	first, err := NewExecutor(params)
	require.NoError(t, err)
	second, err := NewExecutor(params)
	require.NoError(t, err)

	assert.NotEmpty(t, first.GetExecutorID())
	assert.Equal(t, first.GetExecutorID(), first.GetExecutorID(), "executor ID should be stable across calls")
	assert.NotEqual(t, first.GetExecutorID(), second.GetExecutorID(), "each executor should heartbeat under its own ID")

	// The reported ID must be the one the executor actually heartbeats with,
	// since the executor and its heartbeat manager hold separate copies of it.
	require.NoError(t, first.(*executorImpl[*MockShardProcessor]).heartbeater.DrainingHeartbeat())
	require.NoError(t, second.(*executorImpl[*MockShardProcessor]).heartbeater.DrainingHeartbeat())
	assert.Equal(t, []string{first.GetExecutorID(), second.GetExecutorID()}, heartbeatedIDs)
}

func TestBuildExecutorID(t *testing.T) {
	assert.Equal(t, "executor-1@"+testUniqueID, buildExecutorID("executor-1", testUniqueID))
}

func TestNewExecutor_HeartbeatHostMetadata(t *testing.T) {
	ctrl := gomock.NewController(t)

	var got *types.ExecutorHeartbeatRequest
	client := NewMockClient(ctrl)
	client.EXPECT().
		Heartbeat(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, request *types.ExecutorHeartbeatRequest, _ ...yarpc.CallOption) (*types.ExecutorHeartbeatResponse, error) {
			got = request
			return &types.ExecutorHeartbeatResponse{}, nil
		})

	params := Params[*MockShardProcessor]{
		ExecutorClient:        client,
		MetricsScope:          tally.NoopScope,
		Logger:                zap.NewNop(),
		ShardProcessorFactory: NewMockShardProcessorFactory[*MockShardProcessor](ctrl),
		TimeSource:            clock.NewMockedTimeSource(),
		Config: clientcommon.Config{
			Namespaces: []clientcommon.NamespaceConfig{
				{
					Namespace:         "test-namespace",
					HeartBeatInterval: 5 * time.Second,
				},
			},
		},
	}

	executor, err := NewExecutor(params)
	require.NoError(t, err)
	require.NoError(t, executor.(*executorImpl[*MockShardProcessor]).heartbeater.DrainingHeartbeat())

	require.NotNil(t, got)
	require.NotNil(t, got.HostMetadata)
	assert.NotEmpty(t, got.HostMetadata.HostName)
	assert.True(t, strings.HasPrefix(got.ExecutorID, got.HostMetadata.HostName+"@"))
	assert.NotContains(t, got.HostMetadata.HostName, "/")
	assert.LessOrEqual(t, len(got.HostMetadata.HostName), hostname.MaxLength)
}

func TestNewExecutor_ConfiguredHostname(t *testing.T) {
	ctrl := gomock.NewController(t)

	configuredHostname := "configured-host"

	var heartbeatRequest *types.ExecutorHeartbeatRequest
	client := NewMockClient(ctrl)
	client.EXPECT().
		Heartbeat(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, request *types.ExecutorHeartbeatRequest, _ ...yarpc.CallOption) (*types.ExecutorHeartbeatResponse, error) {
			heartbeatRequest = request
			return &types.ExecutorHeartbeatResponse{}, nil
		})

	params := Params[*MockShardProcessor]{
		ExecutorClient:        client,
		MetricsScope:          tally.NoopScope,
		Logger:                zap.NewNop(),
		ShardProcessorFactory: NewMockShardProcessorFactory[*MockShardProcessor](ctrl),
		TimeSource:            clock.NewMockedTimeSource(),
		Hostname:              ExecutorHostname(configuredHostname),
		Config: clientcommon.Config{
			Namespaces: []clientcommon.NamespaceConfig{
				{
					Namespace:         "test-namespace",
					HeartBeatInterval: 5 * time.Second,
				},
			},
		},
	}

	executor, err := NewExecutor(params)
	require.NoError(t, err)
	err = executor.(*executorImpl[*MockShardProcessor]).heartbeater.DrainingHeartbeat()
	require.NoError(t, err)

	require.NotNil(t, heartbeatRequest)
	require.NotNil(t, heartbeatRequest.HostMetadata)
	assert.Equal(t, configuredHostname, heartbeatRequest.HostMetadata.HostName)
	assert.True(t, strings.HasPrefix(executor.GetExecutorID(), configuredHostname+"@"))
}

// Create distinct mock processor types for testing multiple namespaces
type MockShardProcessor1 struct {
	*MockShardProcessor
}

type MockShardProcessor2 struct {
	*MockShardProcessor
}

func TestModuleWithNamespace(t *testing.T) {
	ctrl := gomock.NewController(t)
	shardDistributorExecutorClient := NewMockClient(ctrl)
	shardDistributorExecutorClient.EXPECT().
		Heartbeat(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&types.ExecutorHeartbeatResponse{}, nil).
		AnyTimes()

	mockFactory1 := NewMockShardProcessorFactory[*MockShardProcessor1](ctrl)
	mockFactory2 := NewMockShardProcessorFactory[*MockShardProcessor2](ctrl)

	// Multi-namespace config
	config := clientcommon.Config{
		Namespaces: []clientcommon.NamespaceConfig{
			{
				Namespace:         "namespace1",
				HeartBeatInterval: 5 * time.Second,
			},
			{
				Namespace:         "namespace2",
				HeartBeatInterval: 10 * time.Second,
			},
		},
	}

	// Create a test app with two namespace-specific modules using different processor types
	var got struct {
		fx.In

		Infos []ExecutorInfo `group:"shard-distributor-executors"`
	}

	fxtest.New(t,
		fx.Provide(func() Client {
			return shardDistributorExecutorClient
		}),
		fx.Supply(
			fx.Annotate(tally.NoopScope, fx.As(new(tally.Scope))),
			zap.NewNop(),
			fx.Annotate(clock.NewMockedTimeSource(), fx.As(new(clock.TimeSource))),
			fx.Annotate(mockFactory1, fx.As(new(ShardProcessorFactory[*MockShardProcessor1]))),
			fx.Annotate(mockFactory2, fx.As(new(ShardProcessorFactory[*MockShardProcessor2]))),
			config,
		),
		// Two namespace-specific modules with different processor types
		ModuleWithNamespace[*MockShardProcessor1]("namespace1"),
		ModuleWithNamespace[*MockShardProcessor2]("namespace2"),
		fx.Populate(&got),
	).RequireStart().RequireStop()

	require.Len(t, got.Infos, 2)
	namespaces := []string{got.Infos[0].GetNamespace(), got.Infos[1].GetNamespace()}
	assert.ElementsMatch(t, []string{"namespace1", "namespace2"}, namespaces)
}
