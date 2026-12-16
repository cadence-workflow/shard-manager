package process

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestNewInitialCover(t *testing.T) {
	executorIDs := []string{"exec-1", "exec-2", "exec-3"}
	cover, err := newInitialCover(executorIDs)
	require.NoError(t, err)

	ranges := cover.Ranges()
	require.Len(t, ranges, 64)
	// 64 equal ranges split the 2^64 space, so range i starts at i<<58.
	for i, r := range ranges {
		assert.Equal(t, binary.BigEndian.AppendUint64(nil, uint64(i)<<58), r.Range.LowInclusive, "range %d", i)
		assert.Equal(t, executorIDs[i%len(executorIDs)], r.ExecutorID, "range %d", i)
		assert.Equal(t, types.AssignmentStatusREADY, r.Status, "range %d", i)
	}

	// IDs must be new on every call, so an ID never names two different ranges.
	other, err := newInitialCover(executorIDs)
	require.NoError(t, err)
	ids := make(map[string]struct{})
	for _, r := range append(ranges, other.Ranges()...) {
		ids[r.ID] = struct{}{}
	}
	assert.Len(t, ids, 2*len(ranges), "range IDs must be unique within and across covers")
}

func TestRebalanceRanges(t *testing.T) {
	minBound := []byte{0, 0, 0, 0, 0, 0, 0, 0}
	wholeSpace, err := types.NewFinalRange(minBound)
	require.NoError(t, err)
	lowerHalf, err := types.NewRange(minBound, []byte{0x80, 0, 0, 0, 0, 0, 0, 0})
	require.NoError(t, err)
	errLeadershipLost := errors.New("leadership lost")
	mixedOwners, err := newInitialCover([]string{"exec-draining", "exec-hosted", "exec-gone"})
	require.NoError(t, err)

	tests := []struct {
		name string
		// An age over the 1s heartbeat TTL makes an executor stale.
		heartbeatAge map[string]time.Duration
		status       map[string]types.ExecutorStatus // ACTIVE unless listed
		drainedHosts []string
		ranges       []*store.RangeAssignment
		getStateErr  error
		guard        store.GuardFunc
		wantAssigned map[string]int // ranges per owner, or nil when no cover is written
		wantDeleted  []string
		wantNoActive int64
		wantErr      string
	}{
		{
			name:         "writes an initial cover across assignable executors and deletes stale ones",
			heartbeatAge: map[string]time.Duration{"exec-1": 0, "exec-2": 0, "exec-stale": 2 * time.Second},
			wantAssigned: map[string]int{"exec-1": 32, "exec-2": 32},
			wantDeleted:  []string{"exec-stale"},
		},
		{
			name:         "writes nothing when the stored cover is valid and no executor is stale",
			heartbeatAge: map[string]time.Duration{"exec-1": 0},
			ranges:       []*store.RangeAssignment{{ID: "range-1", Range: wholeSpace, ExecutorID: "exec-1"}},
		},
		{
			name:         "deletes stale executors when none can own a cover",
			heartbeatAge: map[string]time.Duration{"exec-stale-1": 2 * time.Second, "exec-stale-2": 2 * time.Second},
			wantDeleted:  []string{"exec-stale-1", "exec-stale-2"},
			wantNoActive: 1,
		},
		{
			name:         "keeps a stale owner of the stored cover when no executor is assignable, and deletes a stale non-owner",
			heartbeatAge: map[string]time.Duration{"exec-owner": 2 * time.Second, "exec-stale": 2 * time.Second},
			ranges:       []*store.RangeAssignment{{ID: "range-1", Range: wholeSpace, ExecutorID: "exec-owner"}},
			wantDeleted:  []string{"exec-stale"},
			wantNoActive: 1,
		},
		{
			name:         "moves a stale owner's ranges to an assignable executor, then deletes the owner",
			heartbeatAge: map[string]time.Duration{"exec-1": 0, "exec-owner": 2 * time.Second},
			ranges:       []*store.RangeAssignment{{ID: "range-1", Range: wholeSpace, ExecutorID: "exec-owner"}},
			wantAssigned: map[string]int{"exec-1": 1},
			wantDeleted:  []string{"exec-owner"},
		},
		{
			name:         "moves the ranges of owners that are draining, on a drained host or unrecorded, and keeps the first two",
			heartbeatAge: map[string]time.Duration{"exec-1": 0, "exec-draining": 0, "exec-hosted": 0},
			status:       map[string]types.ExecutorStatus{"exec-draining": types.ExecutorStatusDRAINING},
			drainedHosts: []string{"exec-hosted"},
			ranges:       mixedOwners.Ranges(),
			wantAssigned: map[string]int{"exec-1": 64},
		},
		{
			name:         "deletes nothing when moving the ranges fails under the leader guard",
			heartbeatAge: map[string]time.Duration{"exec-1": 0, "exec-owner": 2 * time.Second},
			ranges:       []*store.RangeAssignment{{ID: "range-1", Range: wholeSpace, ExecutorID: "exec-owner"}},
			guard:        func(store.Txn) (store.Txn, error) { return nil, errLeadershipLost },
			wantAssigned: map[string]int{"exec-1": 1},
			wantErr:      errLeadershipLost.Error(),
		},
		{
			name:         "writes nothing when the stored cover is invalid",
			heartbeatAge: map[string]time.Duration{"exec-stale": 2 * time.Second},
			ranges:       []*store.RangeAssignment{{ID: "range-1", Range: lowerHalf, ExecutorID: "exec-stale"}},
			wantErr:      "stored range cover",
		},
		{
			name:        "writes nothing when the state cannot be read",
			getStateErr: errors.New("etcd unavailable"),
			wantErr:     "get state",
		},
		{
			// The stale executor stays, because clean-up runs only after the cover is written.
			name:         "writes the cover under the leader guard",
			heartbeatAge: map[string]time.Duration{"exec-1": 0, "exec-stale": 2 * time.Second},
			guard:        func(store.Txn) (store.Txn, error) { return nil, errLeadershipLost },
			wantAssigned: map[string]int{"exec-1": 64},
			wantErr:      errLeadershipLost.Error(),
		},
		{
			name:         "deletes stale executors under the leader guard",
			heartbeatAge: map[string]time.Duration{"exec-1": 0, "exec-stale": 2 * time.Second},
			ranges:       []*store.RangeAssignment{{ID: "range-1", Range: wholeSpace, ExecutorID: "exec-1"}},
			guard:        func(store.Txn) (store.Txn, error) { return nil, errLeadershipLost },
			wantDeleted:  []string{"exec-stale"},
			wantErr:      errLeadershipLost.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mocks := setupProcessorTest(t)
			mocks.cfg = config.Namespace{Name: "test-ns", Type: config.NamespaceTypeRange}
			processor := mocks.factory.CreateProcessor(mocks.cfg, mocks.store, mocks.election).(*namespaceProcessor)
			testScope := tally.NewTestScope("test", nil)
			processor.metricsClient = metrics.NewClient(testScope, metrics.ShardDistributor, metrics.MigrationConfig{})

			now := mocks.timeSource.Now()
			executors := make(map[string]store.HeartbeatState)
			for id, age := range tt.heartbeatAge {
				executorStatus, ok := tt.status[id]
				if !ok {
					executorStatus = types.ExecutorStatusACTIVE
				}
				executors[id] = store.HeartbeatState{Status: executorStatus, LastHeartbeat: now.Add(-age), HostMetadata: &types.HostMetadata{HostName: id}}
			}
			drainedHosts := make(map[string]store.DrainedHost)
			for _, host := range tt.drainedHosts {
				drainedHosts[host] = store.DrainedHost{Hostname: host}
			}
			mocks.store.EXPECT().GetState(gomock.Any(), mocks.cfg.Name).Return(&store.NamespaceState{
				AssignmentState: store.AssignmentState{Ranges: tt.ranges},
				Executors:       executors,
				DrainedHosts:    drainedHosts,
			}, tt.getStateErr)
			guard := tt.guard
			if guard == nil {
				guard = store.NopGuard()
			}
			mocks.election.EXPECT().Guard().Return(guard).AnyTimes()
			// Unexpected store writes fail the test, so rows without these expectations assert no write.
			var assignCall *gomock.Call
			if tt.wantAssigned != nil {
				assignCall = mocks.store.EXPECT().AssignRanges(gomock.Any(), mocks.cfg.Name, gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, _ string, request store.AssignRangesRequest, guard store.GuardFunc) error {
						owned := make(map[string]int)
						for _, r := range request.Cover.Ranges() {
							owned[r.ExecutorID]++
						}
						assert.Equal(t, tt.wantAssigned, owned)
						// Calling the guard turns a failing guard into a failed write, which shows the write used the leader's guard.
						_, err := guard(nil)
						return err
					})
			}
			if tt.wantDeleted != nil {
				deleteCall := mocks.store.EXPECT().DeleteExecutors(gomock.Any(), mocks.cfg.Name, gomock.InAnyOrder(tt.wantDeleted), gomock.Any()).DoAndReturn(
					func(_ context.Context, _ string, _ []string, guard store.GuardFunc) error {
						_, err := guard(nil)
						return err
					})
				if assignCall != nil {
					deleteCall.After(assignCall)
				}
			}

			err := processor.rebalance(context.Background())
			noActive := int64(0)
			if counter, ok := testScope.Snapshot().Counters()["test.shard_distributor_shard_assign_no_active_executors+namespace=test-ns,namespace_type=range,operation=ShardAssignLoop"]; ok {
				noActive = counter.Value()
			}
			assert.Equal(t, tt.wantNoActive, noActive)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			// Range namespaces emit the shared namespace metrics, but no shard-only metrics.
			gauges := testScope.Snapshot().Gauges()
			assert.Contains(t, gauges, "test.shard_distributor_drained_hosts+namespace=test-ns,namespace_type=range,operation=ShardAssignLoop")
			assert.NotContains(t, gauges, "test.shard_distributor_active_shards+namespace=test-ns,namespace_type=range,operation=ShardAssignLoop")
			assert.NotContains(t, gauges, "test.shard_distributor_max_executors_per_shard+namespace=test-ns,namespace_type=range,operation=ShardAssignLoop")
		})
	}
}

func TestMoveRangesToAssignableExecutors(t *testing.T) {
	tests := []struct {
		name           string
		owners         []string // the cover's owners, round-robin
		assignable     []string
		wantCounts     map[string]int
		wantMoved      int
		wantFirstOwner string
	}{
		{
			name:       "counts the ranges moved so far when placing the next",
			owners:     []string{"exec-1", "exec-2", "exec-gone"},
			assignable: []string{"exec-1", "exec-2"},
			wantCounts: map[string]int{"exec-1": 32, "exec-2": 32},
			wantMoved:  21,
		},
		{
			name:           "breaks a tie by the smallest executor ID",
			owners:         []string{"exec-gone"},
			assignable:     []string{"exec-b", "exec-a"},
			wantCounts:     map[string]int{"exec-a": 32, "exec-b": 32},
			wantMoved:      64,
			wantFirstOwner: "exec-a",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cover, err := newInitialCover(tt.owners)
			require.NoError(t, err)
			before := make([]store.RangeAssignment, 0, cover.Len())
			for _, r := range cover.Ranges() {
				before = append(before, *r)
			}
			assignable := make(map[string]struct{})
			for _, id := range tt.assignable {
				assignable[id] = struct{}{}
			}

			moved, previousOwners, err := moveRangesToAssignableExecutors(cover, assignable)
			require.NoError(t, err)

			assert.Len(t, previousOwners, tt.wantMoved)
			counts := make(map[string]int)
			for i, r := range moved.Ranges() {
				counts[r.ExecutorID]++
				assert.Equal(t, before[i].ID, r.ID)
				assert.Equal(t, before[i].Range, r.Range)
			}
			assert.Equal(t, tt.wantCounts, counts)
			if tt.wantFirstOwner != "" {
				assert.Equal(t, tt.wantFirstOwner, moved.Ranges()[0].ExecutorID)
			}
			for i, r := range cover.Ranges() {
				assert.Equal(t, before[i], *r)
			}
		})
	}
}
