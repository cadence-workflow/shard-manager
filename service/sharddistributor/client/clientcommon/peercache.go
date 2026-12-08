package clientcommon

import (
	"fmt"
	"sync"
	"time"

	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/peer/hostport"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon/tag"
)

type trackedPeer struct {
	peer     peer.Peer
	lastUsed time.Time
}

// PeerCache retains a peer for each address it is asked for, and releases peers unused for the TTL.
type PeerCache struct {
	transport  peer.Transport
	timeSource clock.TimeSource
	ttl        time.Duration
	logger     *zap.Logger

	mu    sync.Mutex
	peers map[string]*trackedPeer

	stopping chan struct{}
	stopWG   sync.WaitGroup
}

func NewPeerCache(transport peer.Transport, timeSource clock.TimeSource, ttl time.Duration, logger *zap.Logger) *PeerCache {
	return &PeerCache{
		transport:  transport,
		timeSource: timeSource,
		ttl:        ttl,
		logger:     logger,
		peers:      make(map[string]*trackedPeer),
		stopping:   make(chan struct{}),
	}
}

// Get returns the peer for the address, retaining it on first use.
func (c *PeerCache) Get(address string) (peer.Peer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if tp, ok := c.peers[address]; ok {
		tp.lastUsed = c.timeSource.Now()
		return tp.peer, nil
	}

	p, err := c.transport.RetainPeer(hostport.Identify(address), &noOpSubscriber{})
	if err != nil {
		return nil, fmt.Errorf("retain peer: %w", err)
	}
	c.peers[address] = &trackedPeer{peer: p, lastUsed: c.timeSource.Now()}
	return p, nil
}

// Start starts evicting stale peers. It must be called at most once.
func (c *PeerCache) Start() {
	c.stopWG.Go(func() {
		// Ticking at half the TTL evicts a peer within 1.5x the TTL of its last use.
		ticker := c.timeSource.NewTicker(c.ttl / 2)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.Chan():
				c.evictStalePeers()
			case <-c.stopping:
				return
			}
		}
	})
}

// Stop stops eviction and releases every peer. It must be called at most once.
func (c *PeerCache) Stop() {
	close(c.stopping)
	c.stopWG.Wait()

	c.mu.Lock()
	defer c.mu.Unlock()

	for addr, tp := range c.peers {
		if err := c.transport.ReleasePeer(tp.peer, &noOpSubscriber{}); err != nil {
			c.logger.Error("Failed to release peer", zap.Error(err), zap.String(tag.Address, addr))
		}
	}
	c.peers = make(map[string]*trackedPeer)
}

func (c *PeerCache) evictStalePeers() {
	now := c.timeSource.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	for addr, tp := range c.peers {
		if now.Sub(tp.lastUsed) > c.ttl {
			if err := c.transport.ReleasePeer(tp.peer, &noOpSubscriber{}); err != nil {
				c.logger.Error("Failed to release stale peer", zap.Error(err), zap.String(tag.Address, addr))
			}
			delete(c.peers, addr)
		}
	}
}

type noOpSubscriber struct{}

func (*noOpSubscriber) NotifyStatusChanged(peer.Identifier) {}
