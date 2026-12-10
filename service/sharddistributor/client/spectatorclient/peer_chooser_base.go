package spectatorclient

import (
	"errors"
	"time"

	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/pkg/lifecycle"
	"go.uber.org/yarpc/yarpcerrors"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
)

// PeerChooserBase holds what peer choosers routing to shard owners share.
// Embedding it provides Start, Stop and IsRunning.
type PeerChooserBase struct {
	peers *clientcommon.PeerCache
	once  *lifecycle.Once
}

func NewPeerChooserBase(peerTransport peer.Transport, timeSource clock.TimeSource, peerTTL time.Duration, logger *zap.Logger) PeerChooserBase {
	return PeerChooserBase{
		peers: clientcommon.NewPeerCache(peerTransport, timeSource, peerTTL, logger),
		once:  lifecycle.NewOnce(),
	}
}

// PeerForOwner returns the peer at the grpc_address the owner publishes.
func (b *PeerChooserBase) PeerForOwner(owner *ShardOwner, shardKey string) (peer.Peer, error) {
	address := owner.Metadata[clientcommon.GrpcAddressMetadataKey]
	if address == "" {
		return nil, yarpcerrors.InternalErrorf("no grpc_address in metadata for executor %s owning shard %s", owner.ExecutorID, shardKey)
	}

	p, err := b.peers.Get(address)
	if err != nil {
		return nil, yarpcerrors.InternalErrorf("get or create peer for address %s: %v", address, err)
	}
	return p, nil
}

// ShardOwnerError tells callers whether retrying a failed shard owner lookup can help.
func ShardOwnerError(shardKey string, err error) error {
	// A missing shard count or a drained shard has no peer to route to, and retrying will not produce one.
	var drainedErr *types.ShardDrainedError
	if errors.Is(err, ErrNoShardNum) || errors.As(err, &drainedErr) {
		return yarpcerrors.FailedPreconditionErrorf("get shard owner for key %s: %v", shardKey, err)
	}
	return yarpcerrors.UnavailableErrorf("get shard owner for key %s: %v", shardKey, err)
}

// Start satisfies peer.Chooser. Several outbounds can share a chooser, so only the first call starts it.
func (b *PeerChooserBase) Start() error {
	return b.once.Start(func() error {
		b.peers.Start()
		return nil
	})
}

// Stop satisfies peer.Chooser. It returns once every cached peer is released.
func (b *PeerChooserBase) Stop() error {
	return b.once.Stop(func() error {
		b.peers.Stop()
		return nil
	})
}

func (b *PeerChooserBase) IsRunning() bool {
	return b.once.IsRunning()
}
