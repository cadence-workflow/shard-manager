package clientcommon

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/peer/hostport"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
)

const testTTL = 2 * time.Minute

func newTestPeerCache(t *testing.T) (*PeerCache, clock.MockedTimeSource) {
	peerTransport := grpc.NewTransport()
	require.NoError(t, peerTransport.Start())
	t.Cleanup(func() { assert.NoError(t, peerTransport.Stop()) })

	timeSource := clock.NewMockedTimeSource()
	return NewPeerCache(peerTransport, timeSource, testTTL, zap.NewNop()), timeSource
}

func TestPeerCacheReusesPeer(t *testing.T) {
	cache, _ := newTestPeerCache(t)

	first, err := cache.Get("127.0.0.1:7953")
	require.NoError(t, err)
	second, err := cache.Get("127.0.0.1:7953")
	require.NoError(t, err)
	other, err := cache.Get("127.0.0.1:7954")
	require.NoError(t, err)

	assert.Same(t, first, second)
	assert.Equal(t, "127.0.0.1:7954", other.Identifier())
}

func TestPeerCacheEvictsStalePeers(t *testing.T) {
	tests := map[string]struct {
		idle        time.Duration
		wantEvicted bool
	}{
		"within the TTL": {idle: testTTL / 2},
		"at the TTL":     {idle: testTTL},
		"past the TTL":   {idle: testTTL + time.Millisecond, wantEvicted: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cache, timeSource := newTestPeerCache(t)
			_, err := cache.Get("127.0.0.1:7953")
			require.NoError(t, err)

			timeSource.Advance(tt.idle)
			cache.evictStalePeers()

			_, cached := cache.peers["127.0.0.1:7953"]
			assert.Equal(t, !tt.wantEvicted, cached)
		})
	}
}

func TestPeerCacheGetRefreshesLastUse(t *testing.T) {
	cache, timeSource := newTestPeerCache(t)
	_, err := cache.Get("127.0.0.1:7953")
	require.NoError(t, err)

	timeSource.Advance(testTTL)
	_, err = cache.Get("127.0.0.1:7953")
	require.NoError(t, err)
	timeSource.Advance(testTTL)
	cache.evictStalePeers()

	assert.Contains(t, cache.peers, "127.0.0.1:7953")
}

func TestPeerCacheStopReleasesPeers(t *testing.T) {
	defer goleak.VerifyNone(t)

	cache, timeSource := newTestPeerCache(t)
	cache.Start()
	// The eviction loop's ticker is the clock's only waiter.
	timeSource.BlockUntil(1)
	_, err := cache.Get("127.0.0.1:7953")
	require.NoError(t, err)

	cache.Stop()

	// Releasing again fails only if the cache already released its reference.
	err = cache.transport.ReleasePeer(hostport.Identify("127.0.0.1:7953"), &noOpSubscriber{})
	var noReferenceErr peer.ErrTransportHasNoReferenceToPeer
	assert.ErrorAs(t, err, &noReferenceErr)
}
