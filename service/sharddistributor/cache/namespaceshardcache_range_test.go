package cache

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

var testRangeNamespace = config.Namespace{Name: "range-namespace", Type: config.NamespaceTypeRange}

// testCover builds the smallest valid cover, one range over the whole key space.
func testCover(t *testing.T, owner string) []*store.RangeAssignment {
	t.Helper()
	whole, err := types.NewFinalRange(make([]byte, 8))
	require.NoError(t, err)
	return []*store.RangeAssignment{{Range: whole, ExecutorID: owner, Status: types.AssignmentStatusREADY}}
}

func TestShardCache_RangeCoverFollowsNamespaceState(t *testing.T) {
	// A zero range fails cover validation.
	invalid := []*store.RangeAssignment{{}}
	// Every state carries these metadata records. "unregistered" is deliberately absent.
	metadata := map[string]map[string]string{
		"old":   {"grpc_address": "old:1"},
		"new":   {"grpc_address": "new:1"},
		"stale": {"grpc_address": "stale:1"},
	}

	// initial is applied at revision 2 when set. An empty wantOwner means no cover.
	tests := []struct {
		name          string
		initial       []*store.RangeAssignment
		next          []*store.RangeAssignment
		nextShards    map[string]store.AssignedState
		nextRev       int64
		wantApplied   bool
		wantOwner     string
		wantExecutors map[string][]string
		wantLog       bool
	}{
		{name: "no cover written yet", next: []*store.RangeAssignment{}, nextRev: 3, wantApplied: true, wantExecutors: map[string][]string{}},
		{name: "invalid first cover is not served", next: invalid, nextRev: 3, wantApplied: true, wantExecutors: map[string][]string{}, wantLog: true},
		{name: "newer cover replaces the previous one", initial: testCover(t, "old"), next: testCover(t, "new"), nextRev: 3, wantApplied: true, wantOwner: "new", wantExecutors: map[string][]string{"new": nil}},
		{name: "invalid cover keeps the previous one", initial: testCover(t, "old"), next: invalid, nextRev: 3, wantApplied: true, wantOwner: "old", wantExecutors: map[string][]string{"old": nil}, wantLog: true},
		{name: "deleted cover is cleared", initial: testCover(t, "old"), next: []*store.RangeAssignment{}, nextRev: 3, wantApplied: true, wantExecutors: map[string][]string{}},
		{name: "stale snapshot is dropped whole", initial: testCover(t, "old"), next: testCover(t, "stale"), nextRev: 1, wantOwner: "old", wantExecutors: map[string][]string{"old": nil}},
		{name: "owner without a metadata record is left out", next: testCover(t, "unregistered"), nextRev: 3, wantApplied: true, wantOwner: "unregistered", wantExecutors: map[string][]string{}},
		{
			name:          "stored shards are dropped",
			next:          testCover(t, "new"),
			nextShards:    map[string]store.AssignedState{"new": {AssignedShards: map[string]*types.ShardAssignment{"shard-1": {}}}, "old": {AssignedShards: map[string]*types.ShardAssignment{"shard-2": {}}}},
			nextRev:       3,
			wantApplied:   true,
			wantOwner:     "new",
			wantExecutors: map[string][]string{"new": nil},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, logs := testlogger.NewObserved(t)
			c := newShardCache(testRangeNamespace, nil, logger, clock.NewMockedTimeSource())
			if tt.initial != nil {
				c.applyNamespaceState(&store.AssignmentState{Revision: 2, ExecutorMetadata: metadata, Ranges: tt.initial})
			}
			next := &store.AssignmentState{Revision: tt.nextRev, ExecutorMetadata: metadata, ShardAssignments: tt.nextShards, Ranges: tt.next}
			assert.Equal(t, tt.wantApplied, c.applyNamespaceState(next))
			assert.Equal(t, tt.wantLog, logs.FilterMessage("invalid range cover, keeping the previous one").Len() == 1)

			snapshot := c.GetShardAssignments()
			executors := make(map[string][]string, len(snapshot.ExecutorToShards))
			for owner, shardIDs := range snapshot.ExecutorToShards {
				executors[owner.ExecutorID] = shardIDs
				assert.Equal(t, metadata[owner.ExecutorID], owner.Metadata)
			}
			assert.Equal(t, tt.wantExecutors, executors)

			assert.Same(t, snapshot.RangeCover, c.RangeCover())
			if tt.wantOwner == "" {
				assert.Nil(t, snapshot.RangeCover)
				return
			}
			require.NotNil(t, snapshot.RangeCover)
			assert.Equal(t, tt.wantOwner, snapshot.RangeCover.Ranges()[0].ExecutorID)
		})
	}
}

func TestShardCache_FixedNamespaceIgnoresRanges(t *testing.T) {
	c := newTestShardCache(t, "fixed-namespace", nil)
	state := namespaceState(2, map[string]testExecutor{"exec-1": {shards: []string{"shard-1"}}})
	state.Ranges = testCover(t, "exec-1")
	require.True(t, c.applyNamespaceState(state))

	assert.Nil(t, c.GetShardAssignments().RangeCover)
}

func TestShardCache_GetShardOwner_RangeNamespace(t *testing.T) {
	// A range namespace's cache must answer without reading the store.
	// The deadline stops the test from hanging if it does read.
	c := newShardCache(testRangeNamespace, store.NewMockStore(gomock.NewController(t)), testlogger.New(t), clock.NewMockedTimeSource())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	_, err := c.GetShardOwner(ctx, "shard-1")
	assert.ErrorIs(t, err, store.ErrShardNotFound)
}
