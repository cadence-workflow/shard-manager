package spectatorclient

import (
	"context"
	"errors"
	"fmt"

	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/client/sharddistributor"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon/tag"
)

// ErrNoShardNum means the shard distributor sent no shard count, so keys cannot be hashed onto shards.
// Retrying does not help until the shard distributor is upgraded.
var ErrNoShardNum = errors.New("shard distributor sent no shard count for the namespace")

// ShardOwner contains information about the executor that owns a shard
type ShardOwner struct {
	ExecutorID string
	Metadata   map[string]string
}

// spectatorImpl answers shard owner lookups from the registry. The stream watcher and the poller keep
// the registry current.
type spectatorImpl struct {
	namespace string
	client    sharddistributor.Client
	logger    *zap.Logger
	registry  *registry
	watcher   *streamWatcher
	poller    *poller
}

func (s *spectatorImpl) Start(ctx context.Context) error {
	s.watcher.Start(ctx)
	s.poller.Start(ctx)
	return nil
}

func (s *spectatorImpl) Stop() {
	s.poller.Stop()
	s.watcher.Stop()
	s.registry.close()
}

// GetShardOwner returns the full owner information including metadata for a given shard.
// It first waits for the initial state to be received, then checks the cache.
// If not found in cache, it falls back to querying the shard distributor directly.
//
// A drained shard is refused from the local state without an RPC. Drain is checked
// before ownership so the answer matches the shard distributor, which also refuses a
// drained shard while it still has an owner.
func (s *spectatorImpl) GetShardOwner(ctx context.Context, shardKey string) (*ShardOwner, error) {
	// Waits for the first state, to avoid flooding the shard distributor on startup
	owner, drained, err := s.registry.lookup(ctx, shardKey)
	if err != nil {
		return nil, fmt.Errorf("lookup shard owner: %w", err)
	}

	if drained {
		return nil, &types.ShardDrainedError{
			Namespace: s.namespace,
			ShardKey:  shardKey,
		}
	}

	if owner != nil {
		return owner, nil
	}

	// Cache miss - fall back to RPC call
	s.logger.Debug("Shard not found in cache, querying shard distributor",
		zap.String(tag.ShardKey, shardKey),
		zap.String(tag.Namespace, s.namespace))

	response, err := s.client.GetShardOwner(ctx, &types.GetShardOwnerRequest{
		Namespace: s.namespace,
		ShardKey:  shardKey,
	})
	if err != nil {
		return nil, fmt.Errorf("get shard owner from shard distributor: %w", err)
	}

	return &ShardOwner{
		ExecutorID: response.Owner,
		Metadata:   response.Metadata,
	}, nil
}

func (s *spectatorImpl) GetShardOwnerByKey(ctx context.Context, key string) (*ShardOwner, error) {
	shardNum, err := s.registry.getShardNum(ctx)
	if err != nil {
		return nil, fmt.Errorf("lookup shard count: %w", err)
	}
	if shardNum == 0 {
		return nil, fmt.Errorf("namespace %s: %w", s.namespace, ErrNoShardNum)
	}
	return s.GetShardOwner(ctx, clientcommon.ShardKeyToShardID(key, shardNum))
}
