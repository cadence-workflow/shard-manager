package clientcommon

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShardKeyToShardID(t *testing.T) {
	assert.Equal(t, "0", ShardKeyToShardID("user-1", 1))
	assert.Equal(t, "12", ShardKeyToShardID("user-1", 16))
	assert.Equal(t, "8", ShardKeyToShardID("user-2", 16))
	assert.Equal(t, "10", ShardKeyToShardID("", 16))
	assert.Equal(t, "581942988", ShardKeyToShardID("user-1", 1<<40))
}
