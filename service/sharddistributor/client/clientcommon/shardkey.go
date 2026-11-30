package clientcommon

import (
	"strconv"

	farm "github.com/dgryski/go-farm"
)

// ShardKeyToShardID maps a request shard key to one of the shardNum shards of a namespace.
// Changing the mapping moves every key to a new shard, so callers and executors must agree on it.
func ShardKeyToShardID(shardKey string, shardNum int64) string {
	shard := uint64(farm.Fingerprint32([]byte(shardKey))) % uint64(shardNum)
	return strconv.FormatUint(shard, 10)
}
