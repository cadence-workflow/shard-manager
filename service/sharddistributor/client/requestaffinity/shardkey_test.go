package requestaffinity

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
)

func TestKeySpectator_ShardOwnerByKey(t *testing.T) {
	owner := &spectatorclient.ShardOwner{ExecutorID: "executor-1"}
	tests := map[string]struct {
		shardNumErr error
		ownerErr    error
		wantOwner   *spectatorclient.ShardOwner
		wantShardID string
		wantErr     error
	}{
		// With 16 shards "user-1" hashes onto shard 12.
		"owner of the hashed shard": {wantOwner: owner, wantShardID: "12"},
		"no shard count":            {shardNumErr: spectatorclient.ErrNoShardNum, wantErr: spectatorclient.ErrNoShardNum},
		"owner lookup fails":        {ownerErr: assert.AnError, wantErr: assert.AnError},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			spectator := spectatorclient.NewMockSpectator(gomock.NewController(t))
			spectator.EXPECT().GetShardNum(gomock.Any()).Return(int64(16), tt.shardNumErr)
			spectator.EXPECT().GetShardOwner(gomock.Any(), "12").Return(owner, tt.ownerErr).MaxTimes(1)
			spectator.EXPECT().LookupShardNum().Return(int64(16), tt.shardNumErr)
			spectator.EXPECT().LookupShardOwner("12").Return(owner, tt.ownerErr).MaxTimes(1)
			keySpectator := KeySpectator{spectator}

			gotOwner, shardID, err := keySpectator.GetShardOwnerByKey(context.Background(), "user-1")
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantOwner, gotOwner)
			assert.Equal(t, tt.wantShardID, shardID)

			gotOwner, shardID, err = keySpectator.LookupShardOwnerByKey("user-1")
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantOwner, gotOwner)
			assert.Equal(t, tt.wantShardID, shardID)
		})
	}
}

func TestShardIDForKey(t *testing.T) {
	assert.Equal(t, "0", shardIDForKey("user-1", 1))
	assert.Equal(t, "12", shardIDForKey("user-1", 16))
	assert.Equal(t, "1", shardIDForKey("user-2", 16))
	assert.Equal(t, "15", shardIDForKey("", 16))
	assert.Equal(t, "614126940044", shardIDForKey("user-1", 1<<40))
}
