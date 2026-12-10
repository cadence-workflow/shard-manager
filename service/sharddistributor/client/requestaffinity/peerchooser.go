package requestaffinity

import (
	"context"
	"time"

	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/yarpcerrors"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
)

// PeerChooser routes a request to the owner of the shard its shard key hashes onto.
type PeerChooser struct {
	spectatorclient.PeerChooserBase
	// Spectator is set after construction, since its client comes from the dispatcher the chooser is part of.
	Spectator KeySpectator
}

var _ peer.Chooser = (*PeerChooser)(nil)

func NewPeerChooser(peerTransport peer.Transport, timeSource clock.TimeSource, peerTTL time.Duration, logger *zap.Logger) *PeerChooser {
	return &PeerChooser{PeerChooserBase: spectatorclient.NewPeerChooserBase(peerTransport, timeSource, peerTTL, logger)}
}

func (c *PeerChooser) Choose(ctx context.Context, req *transport.Request) (peer.Peer, func(error), error) {
	if req.ShardKey == "" {
		return nil, nil, yarpcerrors.InvalidArgumentErrorf("request affinity requires a shard key")
	}

	owner, _, err := c.Spectator.GetShardOwnerByKey(ctx, req.ShardKey)
	if err != nil {
		return nil, nil, spectatorclient.ShardOwnerError(req.ShardKey, err)
	}

	p, err := c.PeerForOwner(owner, req.ShardKey)
	if err != nil {
		return nil, nil, err
	}
	return p, func(error) {}, nil
}
