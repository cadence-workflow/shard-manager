// Package storetest provides fixtures for tests that need store types.
package storetest

import (
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// NamespaceStateBuilder builds a store.NamespaceState one executor and one shard at a time.
// It stores heartbeats and statistics as given and never fills in timestamps.
type NamespaceStateBuilder struct {
	state *store.NamespaceState
}

func NewNamespaceState() *NamespaceStateBuilder {
	return &NamespaceStateBuilder{state: &store.NamespaceState{
		AssignmentState: store.AssignmentState{
			ShardAssignments: make(map[string]store.AssignedState),
		},
		Executors:  make(map[string]store.HeartbeatState),
		ShardStats: make(map[string]store.ShardStatistics),
	}}
}

// WithExecutor adds an executor with an empty assignment, or updates the heartbeat of an existing one.
func (b *NamespaceStateBuilder) WithExecutor(executorID string, heartbeat store.HeartbeatState) *NamespaceStateBuilder {
	b.state.Executors[executorID] = heartbeat
	b.ensureAssignment(executorID)
	return b
}

// WithShard assigns a ready shard to the executor and sets the shard's statistics.
// The executor has no heartbeat unless WithExecutor adds one.
// A zero stats.LastUpdateTime means the shard has never been measured.
func (b *NamespaceStateBuilder) WithShard(executorID, shardID string, stats store.ShardStatistics) *NamespaceStateBuilder {
	b.ensureAssignment(executorID)
	b.state.ShardAssignments[executorID].AssignedShards[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
	b.state.ShardStats[shardID] = stats
	return b
}

func (b *NamespaceStateBuilder) Build() *store.NamespaceState {
	return b.state
}

func (b *NamespaceStateBuilder) ensureAssignment(executorID string) {
	if _, ok := b.state.ShardAssignments[executorID]; !ok {
		b.state.ShardAssignments[executorID] = store.AssignedState{AssignedShards: make(map[string]*types.ShardAssignment)}
	}
}
