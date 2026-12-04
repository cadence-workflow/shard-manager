package spectatorclient

import (
	"context"
	"errors"

	"go.uber.org/fx"
	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/pkg/lifecycle"
	"go.uber.org/yarpc/yarpcerrors"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
)

const (
	NamespaceHeader = "x-shard-distributor-namespace"
)

// SpectatorPeerChooserInterface extends peer.Chooser with SetSpectators method
type SpectatorPeerChooserInterface interface {
	peer.Chooser
	SetSpectators(spectators *Spectators)
}

// SpectatorPeerChooser is a peer.Chooser that uses the Spectator to route requests
// to the correct executor based on shard ownership.
// This is the shard distributor equivalent of Cadence's RingpopPeerChooser.
//
// Flow:
//  1. Client calls RPC with yarpc.WithShardKey("shard-key")
//  2. Choose() is called with req.ShardKey = "shard-key"
//  3. Query Spectator for shard owner
//  4. Extract grpc_address from owner metadata
//  5. Create/reuse peer for that address
//  6. Return peer to YARPC for connection
type SpectatorPeerChooser struct {
	spectators *Spectators
	logger     *zap.Logger
	peers      *clientcommon.PeerCache
	once       *lifecycle.Once
}

type SpectatorPeerChooserParams struct {
	fx.In
	Transport  peer.Transport
	Logger     *zap.Logger
	Config     clientcommon.Config
	TimeSource clock.TimeSource
}

// NewSpectatorPeerChooser creates a new peer chooser that routes based on shard distributor ownership
func NewSpectatorPeerChooser(
	params SpectatorPeerChooserParams,
) SpectatorPeerChooserInterface {
	return &SpectatorPeerChooser{
		logger: params.Logger,
		peers:  clientcommon.NewPeerCache(params.Transport, params.TimeSource, params.Config.GetPeerTTL(), params.Logger),
		once:   lifecycle.NewOnce(),
	}
}

// Start satisfies the peer.Chooser interface. A stopped chooser does not start again.
func (c *SpectatorPeerChooser) Start() error {
	return c.once.Start(c.start)
}

// Stop satisfies the peer.Chooser interface. It returns once the eviction loop
// has exited and every cached peer is released.
func (c *SpectatorPeerChooser) Stop() error {
	return c.once.Stop(c.stop)
}

// IsRunning satisfies the peer.Chooser interface
func (c *SpectatorPeerChooser) IsRunning() bool {
	return c.once.IsRunning()
}

// Choose returns a peer for the given shard key by:
// 0. Looking up the spectator for the namespace using the x-shard-distributor-namespace header
// 1. Looking up the shard owner via the Spectator
// 2. Extracting the grpc_address from the owner's metadata
// 3. Creating/reusing a peer for that address
//
// The ShardKey in the request is the shard key (e.g., shard ID)
// The function returns
// peer: the peer to use for the request
// onFinish: a function to call when the request is finished (currently no-op)
// err: the error if the request failed
func (c *SpectatorPeerChooser) Choose(ctx context.Context, req *transport.Request) (peer peer.Peer, onFinish func(error), err error) {
	if req.ShardKey == "" {
		return nil, nil, yarpcerrors.InvalidArgumentErrorf("chooser requires ShardKey to be non-empty")
	}

	// Get the spectator for the namespace
	namespace, ok := req.Headers.Get(NamespaceHeader)
	if !ok || namespace == "" {
		return nil, nil, yarpcerrors.InvalidArgumentErrorf("chooser requires x-shard-distributor-namespace header to be non-empty")
	}

	spectator, err := c.spectators.ForNamespace(namespace)
	if err != nil {
		return nil, nil, yarpcerrors.InvalidArgumentErrorf("get spectator for namespace %s: %w", namespace, err)
	}

	// Query spectator for shard owner
	owner, err := spectator.GetShardOwner(ctx, req.ShardKey)
	if err != nil {
		// A drained shard has no peer to route to and retrying will not produce one,
		// so it must not be reported as Unavailable, which callers retry.
		var drainedErr *types.ShardDrainedError
		if errors.As(err, &drainedErr) {
			return nil, nil, yarpcerrors.FailedPreconditionErrorf("shard %s is drained in namespace %s", req.ShardKey, namespace)
		}
		return nil, nil, yarpcerrors.UnavailableErrorf("get shard owner for key %s: %v", req.ShardKey, err)
	}

	// Extract GRPC address from owner metadata
	grpcAddress, ok := owner.Metadata[clientcommon.GrpcAddressMetadataKey]
	if !ok || grpcAddress == "" {
		return nil, nil, yarpcerrors.InternalErrorf("no grpc_address in metadata for executor %s owning shard %s", owner.ExecutorID, req.ShardKey)
	}

	// Get peer for this address
	p, err := c.peers.Get(grpcAddress)
	if err != nil {
		return nil, nil, yarpcerrors.InternalErrorf("get or create peer for address %s: %v", grpcAddress, err)
	}

	return p, func(error) {}, nil
}

func (c *SpectatorPeerChooser) SetSpectators(spectators *Spectators) {
	c.spectators = spectators
}

func (c *SpectatorPeerChooser) start() error {
	c.logger.Info("Starting shard distributor peer chooser")
	c.peers.Start()
	return nil
}

func (c *SpectatorPeerChooser) stop() error {
	c.logger.Info("Stopping shard distributor peer chooser")
	c.peers.Stop()
	return nil
}
