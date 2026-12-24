package storetest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestNamespaceStateBuilder(t *testing.T) {
	now := time.Now().UTC()
	heartbeat := store.HeartbeatState{Status: types.ExecutorStatusACTIVE, LastHeartbeat: now}

	got := NewNamespaceState().
		WithShard("exec-1", "measured", store.ShardStatistics{SmoothedLoad: 2, LastUpdateTime: now}).
		WithShard("exec-1", "never-measured", store.ShardStatistics{}).
		WithExecutor("exec-1", heartbeat).
		WithExecutor("exec-empty", heartbeat).
		WithShard("exec-no-heartbeat", "orphan", store.ShardStatistics{SmoothedLoad: 1}).
		Build()

	ready := &types.ShardAssignment{Status: types.AssignmentStatusREADY}
	assert.Equal(t, &store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: map[string]store.AssignedState{
				"exec-1":            {AssignedShards: map[string]*types.ShardAssignment{"measured": ready, "never-measured": ready}},
				"exec-empty":        {AssignedShards: map[string]*types.ShardAssignment{}},
				"exec-no-heartbeat": {AssignedShards: map[string]*types.ShardAssignment{"orphan": ready}},
			},
		},
		Executors: map[string]store.HeartbeatState{"exec-1": heartbeat, "exec-empty": heartbeat},
		ShardStats: map[string]store.ShardStatistics{
			"measured":       {SmoothedLoad: 2, LastUpdateTime: now},
			"never-measured": {},
			"orphan":         {SmoothedLoad: 1},
		},
	}, got)
}
