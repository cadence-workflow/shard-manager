package requestaffinity

import (
	"context"
	"strconv"

	farm "github.com/dgryski/go-farm"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
)

// KeySpectator looks up shards by request key, such as a user ID, instead of by shard ID.
type KeySpectator struct {
	spectatorclient.Spectator
}

// GetShardOwnerByKey returns the owner of the shard a request key hashes onto, and that shard's ID.
func (s KeySpectator) GetShardOwnerByKey(ctx context.Context, key string) (owner *spectatorclient.ShardOwner, shardID string, err error) {
	shardNum, err := s.GetShardNum(ctx)
	if err != nil {
		return nil, "", err
	}
	shardID = shardIDForKey(key, shardNum)
	owner, err = s.GetShardOwner(ctx, shardID)
	if err != nil {
		return nil, "", err
	}
	return owner, shardID, nil
}

// LookupShardOwnerByKey is GetShardOwnerByKey from local state only, so it never blocks.
func (s KeySpectator) LookupShardOwnerByKey(key string) (owner *spectatorclient.ShardOwner, shardID string, err error) {
	shardNum, err := s.LookupShardNum()
	if err != nil {
		return nil, "", err
	}
	shardID = shardIDForKey(key, shardNum)
	owner, err = s.LookupShardOwner(shardID)
	if err != nil {
		return nil, "", err
	}
	return owner, shardID, nil
}

// shardIDForKey maps a request key to one of the shardNum shards of a namespace.
// Changing the mapping moves every key to a new shard, so callers and executors must agree on it.
func shardIDForKey(key string, shardNum int64) string {
	shard := farm.Fingerprint64([]byte(key)) % uint64(shardNum)
	return strconv.FormatUint(shard, 10)
}
