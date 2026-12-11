package executorstore

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/cadence-workflow/shard-manager/common/dynamicconfig/dynamicproperties"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdkeys"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdtypes"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/testhelper"
)

// putRangeFixture writes a range directly to etcd and records its ModRevision.
func putRangeFixture(t *testing.T, tc *testhelper.StoreTestCluster, assignment *store.RangeAssignment) {
	t.Helper()
	payload, err := json.Marshal(etcdtypes.FromRangeAssignment(assignment))
	require.NoError(t, err)
	resp, err := tc.Client.Put(context.Background(), etcdkeys.BuildRangeKey(tc.EtcdPrefix, tc.Namespace, assignment.ID), string(payload))
	require.NoError(t, err)
	assignment.ModRevision = resp.Header.Revision
}

func mustRange(t *testing.T, low, high []byte) types.Range {
	t.Helper()
	r, err := types.NewRange(low, high)
	require.NoError(t, err)
	return r
}

func mustFinalRange(t *testing.T, low []byte) types.Range {
	t.Helper()
	r, err := types.NewFinalRange(low)
	require.NoError(t, err)
	return r
}

// coverOf builds a complete cover of equal ranges, one per ID, all owned by one executor.
func coverOf(t *testing.T, ids ...string) *store.RangeCover {
	t.Helper()
	n := len(ids)
	ranges := make([]*store.RangeAssignment, n)
	for i := range n {
		low := []byte{byte(i * 256 / n), 0, 0, 0, 0, 0, 0, 0}
		r := mustFinalRange(t, low)
		if i < n-1 {
			r = mustRange(t, low, []byte{byte((i + 1) * 256 / n), 0, 0, 0, 0, 0, 0, 0})
		}
		ranges[i] = &store.RangeAssignment{ID: ids[i], Range: r, ExecutorID: "host-1@uuid-1", Status: types.AssignmentStatusREADY}
	}
	cover, err := store.NewRangeCover(ranges)
	require.NoError(t, err)
	return cover
}

func TestAssignRanges(t *testing.T) {
	// failedGuard stands in for a lost leadership term.
	failedGuard := func(txn store.Txn) (store.Txn, error) {
		return txn.(clientv3.Txn).If(clientv3.Compare(clientv3.CreateRevision("no-such-key"), "=", 1)), nil
	}
	tests := []struct {
		name    string
		ids     []string
		guard   store.GuardFunc
		wantErr string
	}{
		{name: "writes a cover at the transaction limit and moves the assignment version", ids: []string{"range-0", "range-1"}, guard: store.NopGuard()},
		{name: "writes nothing when the guard fails", ids: []string{"range-0", "range-1"}, guard: failedGuard, wantErr: store.ErrVersionConflict.Error()},
		{name: "rejects a cover over the transaction limit before writing", ids: []string{"range-0", "range-1", "range-2"}, guard: store.NopGuard(), wantErr: store.ErrTooManyAssignmentChanges.Error()},
		// A key with '/' in the ID cannot be read back, so the valid range before it must not be written either.
		{name: "rejects an invalid range ID before writing", ids: []string{"range-0", "bad/id"}, guard: store.NopGuard(), wantErr: "must not contain '/'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := testhelper.SetupStoreTestCluster(t)
			s := createStore(t, tc)
			// 4 ops leave room for 2 ranges after the guard and the assignment version.
			s.cfg.MaxEtcdTxnOps = dynamicproperties.GetIntPropertyFn(4)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			before, err := s.GetAssignmentState(ctx, tc.Namespace)
			require.NoError(t, err)
			cover := coverOf(t, tt.ids...)

			err = s.AssignRanges(ctx, tc.Namespace, store.AssignRangesRequest{Cover: cover}, tt.guard)

			after, stateErr := s.GetAssignmentState(ctx, tc.Namespace)
			require.NoError(t, stateErr)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, after.Ranges)
				assert.Equal(t, before.AssignmentRevision, after.AssignmentRevision)
				return
			}
			require.NoError(t, err)
			for _, r := range after.Ranges {
				r.ModRevision = 0
			}
			stored, err := store.NewRangeCover(after.Ranges)
			require.NoError(t, err)
			assert.Equal(t, cover, stored)
			assert.Greater(t, after.AssignmentRevision, before.AssignmentRevision)
		})
	}
}

func TestListRanges(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	s := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	empty, err := s.ListRanges(ctx, tc.Namespace)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	// IDs order opposite to their bounds, so the expected order cannot come from
	// etcd key order.
	high := &store.RangeAssignment{
		ID:    "range-high",
		Range: mustRange(t, []byte{0x80, 0, 0, 0, 0, 0, 0, 0}, []byte{0xc0, 0, 0, 0, 0, 0, 0, 0}),
	}
	final := &store.RangeAssignment{
		ID:    "range-final",
		Range: mustFinalRange(t, []byte{0xc0, 0, 0, 0, 0, 0, 0, 0}),
	}
	low := &store.RangeAssignment{
		ID:    "range-low",
		Range: mustRange(t, []byte{0x00, 0, 0, 0, 0, 0, 0, 0}, []byte{0x80, 0, 0, 0, 0, 0, 0, 0}),
	}

	for _, a := range []*store.RangeAssignment{low, high, final} {
		a.ExecutorID = "host-1@uuid-1"
		a.Status = types.AssignmentStatusREADY
	}
	putRangeFixture(t, tc, low)
	putRangeFixture(t, tc, high)
	putRangeFixture(t, tc, final)

	got, err := s.ListRanges(ctx, tc.Namespace)
	require.NoError(t, err)
	require.Equal(t, []*store.RangeAssignment{low, high, final}, got)
}

func TestListRanges_RejectsKeyWithSlashInID(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	s := createStore(t, tc)

	putRangeFixture(t, tc, &store.RangeAssignment{
		ID:         "bad/id",
		Range:      mustFinalRange(t, []byte{0x00, 0, 0, 0, 0, 0, 0, 0}),
		ExecutorID: "host-1@uuid-1",
	})

	_, err := s.ListRanges(context.Background(), tc.Namespace)
	require.ErrorContains(t, err, "must not contain '/'")
}
