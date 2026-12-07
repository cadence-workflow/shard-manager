package spectatorclient

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/yarpc/yarpcerrors"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
)

func TestPeerChooserBase_PeerForOwner(t *testing.T) {
	peerTransport := grpc.NewTransport()
	require.NoError(t, peerTransport.Start())
	defer peerTransport.Stop()
	base := NewPeerChooserBase(clientcommon.NewPeerCache(peerTransport, clock.NewRealTimeSource(), time.Minute, zap.NewNop()))

	p, err := base.PeerForOwner(&ShardOwner{Metadata: map[string]string{clientcommon.GrpcAddressMetadataKey: "127.0.0.1:7953"}}, "shard-1")
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:7953", p.Identifier())

	_, err = base.PeerForOwner(&ShardOwner{ExecutorID: "executor-1"}, "shard-1")
	assert.Equal(t, yarpcerrors.CodeInternal, yarpcerrors.FromError(err).Code(), "an owner without an address cannot be routed to")
}
