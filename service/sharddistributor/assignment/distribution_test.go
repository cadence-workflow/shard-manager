package assignment

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestDistributionFromAssignedStates(t *testing.T) {
	assignedStates := map[string]store.AssignedState{
		"exec-1": {AssignedShards: map[string]*types.ShardAssignment{
			"shard-2": {Status: types.AssignmentStatusREADY},
			"shard-1": {Status: types.AssignmentStatusREADY},
		}},
		"exec-empty": {},
	}

	distribution := DistributionFromAssignedStates(assignedStates)

	expectedDistribution := DistributionFromShardsByExecutor(map[string][]string{
		"exec-1":     {"shard-1", "shard-2"},
		"exec-empty": {},
	})
	assert.Equal(t, expectedDistribution, distribution)
}

func TestDistribution_Assign(t *testing.T) {
	distribution := DistributionFromShardsByExecutor(map[string][]string{"exec-1": {"shard-1"}})

	distribution.Assign("shard-1", "exec-2")

	owner, hasOwner := distribution.OwnerOf("shard-1")
	require.True(t, hasOwner)
	assert.Equal(t, "exec-2", owner)
	expectedDistribution := DistributionFromShardsByExecutor(map[string][]string{"exec-1": {}, "exec-2": {"shard-1"}})
	assert.Equal(t, expectedDistribution, distribution, "the previous owner should no longer hold the shard, and the new owner should be added")
}

func TestDistribution_ApplyMove(t *testing.T) {
	t.Run("moves the shard from its owner", func(t *testing.T) {
		distribution := DistributionFromShardsByExecutor(map[string][]string{"exec-1": {"shard-1"}, "exec-2": {}})
		move := Move{ShardID: "shard-1", From: "exec-1", To: "exec-2"}

		err := distribution.ApplyMove(move)

		require.NoError(t, err)
		expectedDistribution := DistributionFromShardsByExecutor(map[string][]string{"exec-1": {}, "exec-2": {"shard-1"}})
		assert.Equal(t, expectedDistribution, distribution)
	})

	t.Run("fails and changes nothing when the source does not hold the shard", func(t *testing.T) {
		shardsByExecutor := map[string][]string{"exec-1": {"shard-1"}, "exec-2": {}}
		distribution := DistributionFromShardsByExecutor(shardsByExecutor)
		move := Move{ShardID: "shard-1", From: "exec-2", To: "exec-1"}

		err := distribution.ApplyMove(move)

		assert.ErrorContains(t, err, "shard shard-1 not found in source executor exec-2")
		unchangedDistribution := DistributionFromShardsByExecutor(shardsByExecutor)
		assert.Equal(t, unchangedDistribution, distribution)
	})
}

func TestDistribution_Clone(t *testing.T) {
	shardsByExecutor := map[string][]string{"exec-1": {"shard-1"}, "exec-2": {}}
	distribution := DistributionFromShardsByExecutor(shardsByExecutor)

	clone := distribution.Clone()
	clone.Assign("shard-1", "exec-2")
	clone.AddExecutor("exec-3")

	unchangedDistribution := DistributionFromShardsByExecutor(shardsByExecutor)
	assert.Equal(t, unchangedDistribution, distribution, "changing the clone should not change the original")
	owner, _ := distribution.OwnerOf("shard-1")
	assert.Equal(t, "exec-1", owner)
}
