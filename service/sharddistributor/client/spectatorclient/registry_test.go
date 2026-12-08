package spectatorclient

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/hash"
	"github.com/cadence-workflow/shard-manager/common/types"
)

func TestRegistryLookup(t *testing.T) {
	r := newRegistry()
	r.applyPolled(&types.WatchNamespaceStateResponse{
		Executors: []*types.ExecutorShardAssignment{{
			ExecutorID:     "executor-1",
			AssignedShards: []*types.Shard{{ShardKey: "shard-1"}, {ShardKey: "shard-2"}},
		}},
		DrainedShardKeys: []string{"shard-2", "shard-3"},
	})

	tests := []struct {
		shardKey    string
		wantOwner   string
		wantDrained bool
	}{
		{shardKey: "shard-1", wantOwner: "executor-1"},
		{shardKey: "shard-2", wantOwner: "executor-1", wantDrained: true},
		{shardKey: "shard-3", wantDrained: true},
		{shardKey: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.shardKey, func(t *testing.T) {
			owner, drained, err := r.lookup(context.Background(), tt.shardKey)
			require.NoError(t, err)
			assert.Equal(t, tt.wantDrained, drained)
			if tt.wantOwner == "" {
				assert.Nil(t, owner)
				return
			}
			assert.Equal(t, tt.wantOwner, owner.ExecutorID)
		})
	}
}

func TestRegistryApplyReplacesState(t *testing.T) {
	r := newRegistry()
	r.applyPolled(&types.WatchNamespaceStateResponse{
		Executors:        []*types.ExecutorShardAssignment{{ExecutorID: "executor-1", AssignedShards: []*types.Shard{{ShardKey: "shard-1"}}}},
		DrainedShardKeys: []string{"shard-2"},
	})
	r.applyPolled(&types.WatchNamespaceStateResponse{})

	owner, _, _ := r.lookup(context.Background(), "shard-1")
	assert.Nil(t, owner, "the assignment is gone")
	_, drained, _ := r.lookup(context.Background(), "shard-2")
	assert.False(t, drained, "the drain is gone")
}

func TestRegistryLookupBeforeFirstState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := newRegistry().lookup(ctx, "shard-1")
	assert.ErrorIs(t, err, context.Canceled)
}

func TestRegistryRefusedStateReleasesWaiters(t *testing.T) {
	r := newRegistry()
	r.applyStreamed(&types.WatchNamespaceStateResponse{AssignmentRevision: 10})
	r.resetReady() // disabled and re-enabled
	r.applyStreamed(&types.WatchNamespaceStateResponse{AssignmentRevision: 9})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _, err := r.lookup(ctx, "shard-1")
	assert.NoError(t, err, "the held state is newer, so lookups must not block")
}

func TestRegistryRefusesOlderState(t *testing.T) {
	r := newRegistry()
	apply := func(revision int64) bool {
		applied, err := r.applyPolled(&types.WatchNamespaceStateResponse{AssignmentRevision: revision})
		require.NoError(t, err)
		return applied
	}
	assert.True(t, apply(10))
	assert.False(t, apply(9), "a host with an older cache must not roll the state back")
	assert.True(t, apply(0), "an older server sends no revision and is always applied")
}

// coverFor returns a cover in which only key resolves to owner.
func coverFor(t *testing.T, key, owner string) []*types.RangeAssignment {
	t.Helper()
	low := hash.Fingerprint64String(key)
	high := binary.BigEndian.AppendUint64(nil, binary.BigEndian.Uint64(low)+1)
	first, err := types.NewRange(make([]byte, 8), low)
	require.NoError(t, err)
	middle, err := types.NewRange(low, high)
	require.NoError(t, err)
	last, err := types.NewFinalRange(high)
	require.NoError(t, err)
	return []*types.RangeAssignment{
		{ID: "first", Range: first, ExecutorID: "other", Status: types.AssignmentStatusREADY},
		{ID: "middle", Range: middle, ExecutorID: owner, Status: types.AssignmentStatusREADY},
		{ID: "last", Range: last, ExecutorID: "other", Status: types.AssignmentStatusREADY},
	}
}

func TestRegistryRangeLookup(t *testing.T) {
	shardOwner := &ShardOwner{ExecutorID: "shard-owner", Metadata: map[string]string{"grpc_address": "shard-owner:1"}}
	rangeOwner := &ShardOwner{ExecutorID: "range-owner", Metadata: map[string]string{"grpc_address": "range-owner:1"}}
	executors := []*types.ExecutorShardAssignment{
		{ExecutorID: shardOwner.ExecutorID, Metadata: shardOwner.Metadata, AssignedShards: []*types.Shard{{ShardKey: "key"}}},
		{ExecutorID: rangeOwner.ExecutorID, Metadata: rangeOwner.Metadata},
	}

	// initial is applied at revision 2 when set.
	tests := []struct {
		name        string
		initial     []*types.RangeAssignment
		next        []*types.RangeAssignment
		nextRev     int64
		wantApplied bool
		wantErr     bool
		wantOwner   *ShardOwner
	}{
		{name: "range response ignores assigned shards", next: coverFor(t, "key", "range-owner"), nextRev: 3, wantApplied: true, wantOwner: rangeOwner},
		{name: "cover owner the response does not list is not found", next: coverFor(t, "key", "unregistered"), nextRev: 3, wantApplied: true},
		{name: "newer cover replaces the previous one", initial: coverFor(t, "key", "range-owner"), next: coverFor(t, "key", "shard-owner"), nextRev: 3, wantApplied: true, wantOwner: shardOwner},
		{name: "empty cover clears the previous one", initial: coverFor(t, "key", "range-owner"), nextRev: 3, wantApplied: true, wantOwner: shardOwner},
		{name: "invalid cover drops the previous one", initial: coverFor(t, "key", "range-owner"), next: []*types.RangeAssignment{{}}, nextRev: 3, wantApplied: true, wantErr: true},
		{name: "invalid cover does not fall back to assigned shards", next: []*types.RangeAssignment{{}}, nextRev: 3, wantApplied: true, wantErr: true},
		{name: "stale invalid cover is refused without an error", initial: coverFor(t, "key", "range-owner"), next: []*types.RangeAssignment{{}}, nextRev: 1, wantOwner: rangeOwner},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRegistry()
			if tt.initial != nil {
				_, err := r.applyPolled(&types.WatchNamespaceStateResponse{AssignmentRevision: 2, Executors: executors, RangeAssignments: tt.initial})
				require.NoError(t, err)
			}

			applied, err := r.applyPolled(&types.WatchNamespaceStateResponse{AssignmentRevision: tt.nextRev, Executors: executors, RangeAssignments: tt.next})
			assert.Equal(t, tt.wantApplied, applied)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}

			owner, _, err := r.lookup(context.Background(), "key")
			require.NoError(t, err)
			assert.Equal(t, tt.wantOwner, owner)
		})
	}
}

func TestRegistryStreamBehind(t *testing.T) {
	tests := []struct {
		name         string
		delivered    []int64
		wantStreamed int64
		wantBehind   bool
	}{
		{name: "nothing delivered yet", wantStreamed: -1, wantBehind: true},
		{name: "behind", delivered: []int64{3}, wantStreamed: 3, wantBehind: true},
		{name: "caught up", delivered: []int64{5}, wantStreamed: 5},
		{name: "refused state still counts as delivered", delivered: []int64{6, 4}, wantStreamed: 4, wantBehind: true},
		{name: "older server sends no revision", delivered: []int64{0}, wantStreamed: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRegistry()
			r.resetStreamed()
			for _, revision := range tt.delivered {
				r.applyStreamed(&types.WatchNamespaceStateResponse{AssignmentRevision: revision})
			}
			streamed, behind := r.streamBehind(5)
			assert.Equal(t, tt.wantStreamed, streamed)
			assert.Equal(t, tt.wantBehind, behind)
		})
	}
}
