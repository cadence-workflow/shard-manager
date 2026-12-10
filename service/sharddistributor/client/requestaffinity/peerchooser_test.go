package requestaffinity

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/yarpc/yarpcerrors"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
)

func TestPeerChooser_Choose(t *testing.T) {
	withAddress := map[string]string{clientcommon.GrpcAddressMetadataKey: "127.0.0.1:7953"}
	tests := map[string]struct {
		shardKey    string
		shardNumErr error
		metadata    map[string]string
		ownerErr    error
		wantAddress string
		wantCode    yarpcerrors.Code
	}{
		// With 16 shards "user-1" hashes onto shard 12.
		"routes to the owner":  {shardKey: "user-1", metadata: withAddress, wantAddress: "127.0.0.1:7953"},
		"no shard key":         {wantCode: yarpcerrors.CodeInvalidArgument},
		"no shard count":       {shardKey: "user-1", shardNumErr: spectatorclient.ErrNoShardNum, wantCode: yarpcerrors.CodeFailedPrecondition},
		"drained shard":        {shardKey: "user-1", ownerErr: &types.ShardDrainedError{}, wantCode: yarpcerrors.CodeFailedPrecondition},
		"owner lookup fails":   {shardKey: "user-1", ownerErr: assert.AnError, wantCode: yarpcerrors.CodeUnavailable},
		"owner has no address": {shardKey: "user-1", wantCode: yarpcerrors.CodeInternal},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			peerTransport := grpc.NewTransport()
			require.NoError(t, peerTransport.Start())
			defer peerTransport.Stop()

			spectator := spectatorclient.NewMockSpectator(gomock.NewController(t))
			spectator.EXPECT().GetShardNum(gomock.Any()).Return(int64(16), tt.shardNumErr).MaxTimes(1)
			spectator.EXPECT().GetShardOwner(gomock.Any(), "12").
				Return(&spectatorclient.ShardOwner{Metadata: tt.metadata}, tt.ownerErr).MaxTimes(1)
			chooser := NewPeerChooser(peerTransport, clock.NewMockedTimeSource(), time.Minute, zap.NewNop())
			chooser.Spectator = KeySpectator{spectator}

			p, _, err := chooser.Choose(context.Background(), &transport.Request{ShardKey: tt.shardKey})
			if tt.wantAddress != "" {
				require.NoError(t, err)
				assert.Equal(t, tt.wantAddress, p.Identifier())
				return
			}
			assert.Equal(t, tt.wantCode, yarpcerrors.FromError(err).Code())
		})
	}
}
