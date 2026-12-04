package spectatorclient

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/yarpc/yarpcerrors"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
)

func TestSpectatorPeerChooser_Choose_MissingShardKey(t *testing.T) {
	chooser := &SpectatorPeerChooser{
		logger: zap.NewNop(),
	}

	req := &transport.Request{
		ShardKey: "",
		Headers:  transport.NewHeaders(),
	}

	p, onFinish, err := chooser.Choose(context.Background(), req)

	assert.Error(t, err)
	assert.Nil(t, p)
	assert.Nil(t, onFinish)
	assert.Contains(t, err.Error(), "ShardKey")
}

func TestSpectatorPeerChooser_Choose_MissingNamespaceHeader(t *testing.T) {
	chooser := &SpectatorPeerChooser{
		logger: zap.NewNop(),
	}

	req := &transport.Request{
		ShardKey: "shard-1",
		Headers:  transport.NewHeaders(),
	}

	p, onFinish, err := chooser.Choose(context.Background(), req)

	assert.Error(t, err)
	assert.Nil(t, p)
	assert.Nil(t, onFinish)
	assert.Contains(t, err.Error(), "x-shard-distributor-namespace")
}

func TestSpectatorPeerChooser_Choose_SpectatorNotFound(t *testing.T) {
	chooser := &SpectatorPeerChooser{
		logger:     zap.NewNop(),
		spectators: &Spectators{spectators: make(map[string]Spectator)},
	}

	req := &transport.Request{
		ShardKey: "shard-1",
		Headers:  transport.NewHeaders().With(NamespaceHeader, "unknown-namespace"),
	}

	p, onFinish, err := chooser.Choose(context.Background(), req)

	assert.Error(t, err)
	assert.Nil(t, p)
	assert.Nil(t, onFinish)
	assert.Contains(t, err.Error(), "spectator not found")
}

func TestSpectatorPeerChooser_ConcurrentStartStop(t *testing.T) {
	defer goleak.VerifyNone(t)

	peerTransport := grpc.NewTransport()
	require.NoError(t, peerTransport.Start())
	defer peerTransport.Stop()

	timeSource := clock.NewMockedTimeSource()
	params := SpectatorPeerChooserParams{
		Transport:  peerTransport,
		Logger:     zap.NewNop(),
		TimeSource: timeSource,
	}
	chooser := NewSpectatorPeerChooser(params).(*SpectatorPeerChooser)

	namespace := "test-namespace"
	shardKey := "shard-1"
	cachedPeerAddress := "127.0.0.1:7953"

	mockSpectator := NewMockSpectator(gomock.NewController(t))
	mockSpectator.EXPECT().
		GetShardOwner(gomock.Any(), shardKey).
		Return(&ShardOwner{
			ExecutorID: "executor-1",
			Metadata:   map[string]string{clientcommon.GrpcAddressMetadataKey: cachedPeerAddress},
		}, nil)
	chooser.SetSpectators(&Spectators{spectators: map[string]Spectator{namespace: mockSpectator}})

	// Several outbounds can share one chooser, and yarpc starts and stops them concurrently.
	outbounds := 3
	callConcurrently := func(lifecycleMethod func() error) {
		var wg sync.WaitGroup
		for range outbounds {
			wg.Add(1)
			go func() {
				defer wg.Done()
				assert.NoError(t, lifecycleMethod())
			}()
		}
		wg.Wait()
	}

	callConcurrently(chooser.Start)
	assert.True(t, chooser.IsRunning(), "chooser should be running after Start")
	// The eviction loop's ticker is the clock's only waiter.
	timeSource.BlockUntil(1)

	req := &transport.Request{
		ShardKey: shardKey,
		Headers:  transport.NewHeaders().With(NamespaceHeader, namespace),
	}
	chosenPeer, _, err := chooser.Choose(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, cachedPeerAddress, chosenPeer.Identifier(), "Choose should route to the shard owner's address")

	callConcurrently(chooser.Stop)
	assert.False(t, chooser.IsRunning(), "chooser should not be running after Stop")
}

func TestSpectatorPeerChooser_SetSpectators(t *testing.T) {
	chooser := &SpectatorPeerChooser{
		logger: zap.NewNop(),
	}

	spectators := &Spectators{spectators: make(map[string]Spectator)}
	chooser.SetSpectators(spectators)

	assert.Equal(t, spectators, chooser.spectators)
}

func TestSpectatorPeerChooser_Choose_Success(t *testing.T) {
	ctrl := gomock.NewController(t)

	mockSpectator := NewMockSpectator(ctrl)
	peerTransport := grpc.NewTransport()
	require.NoError(t, peerTransport.Start())
	defer peerTransport.Stop()

	chooser := &SpectatorPeerChooser{
		logger: zap.NewNop(),
		peers:  clientcommon.NewPeerCache(peerTransport, clock.NewRealTimeSource(), time.Minute, zap.NewNop()),
		spectators: &Spectators{
			spectators: map[string]Spectator{
				"test-namespace": mockSpectator,
			},
		},
	}

	ctx := context.Background()
	req := &transport.Request{
		ShardKey: "shard-1",
		Headers:  transport.NewHeaders().With(NamespaceHeader, "test-namespace"),
	}

	// Mock spectator to return shard owner with grpc_address
	mockSpectator.EXPECT().
		GetShardOwner(ctx, "shard-1").
		Return(&ShardOwner{
			ExecutorID: "executor-1",
			Metadata: map[string]string{
				clientcommon.GrpcAddressMetadataKey: "127.0.0.1:7953",
			},
		}, nil)

	// Execute
	p, onFinish, err := chooser.Choose(ctx, req)

	// Assert
	assert.NoError(t, err)
	assert.NotNil(t, p)
	assert.NotNil(t, onFinish)
	assert.Equal(t, "127.0.0.1:7953", p.Identifier())
}

// Routing a drained shard must fail with a code callers do not retry
func TestSpectatorPeerChooser_Choose_DrainedShardIsNotRetryable(t *testing.T) {
	ctrl := gomock.NewController(t)

	mockSpectator := NewMockSpectator(ctrl)
	chooser := &SpectatorPeerChooser{
		logger: zap.NewNop(),
		spectators: &Spectators{
			spectators: map[string]Spectator{"ns": mockSpectator},
		},
	}

	req := &transport.Request{
		ShardKey: "shard-1",
		Headers:  transport.NewHeaders().With(NamespaceHeader, "ns"),
	}

	mockSpectator.EXPECT().
		GetShardOwner(gomock.Any(), "shard-1").
		Return(nil, &types.ShardDrainedError{Namespace: "ns", ShardKey: "shard-1"})

	p, onFinish, err := chooser.Choose(context.Background(), req)

	require.Error(t, err)
	assert.Nil(t, p)
	assert.Nil(t, onFinish)
	assert.Equal(t, yarpcerrors.CodeFailedPrecondition, yarpcerrors.FromError(err).Code())
}
