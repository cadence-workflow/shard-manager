package cache

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

const testRangeNamespace = "range-namespace"

// eightByteBound builds a fingerprint-width bound whose first byte is firstByte.
func eightByteBound(firstByte byte) []byte {
	return []byte{firstByte, 0, 0, 0, 0, 0, 0, 0}
}

// testCover is the smallest valid cover: one range over the whole key space.
func testCover(t *testing.T, owner string) []*store.RangeAssignment {
	t.Helper()
	whole, err := types.NewFinalRange(eightByteBound(0x00))
	require.NoError(t, err)
	return []*store.RangeAssignment{{Range: whole, ExecutorID: owner, Status: types.AssignmentStatusREADY}}
}

// testInvalidCover leaves a gap below the first range.
func testInvalidCover(t *testing.T) []*store.RangeAssignment {
	t.Helper()
	final, err := types.NewFinalRange(eightByteBound(0x80))
	require.NoError(t, err)
	return []*store.RangeAssignment{{Range: final, ExecutorID: "executor-invalid"}}
}

func TestShardCache_RangeCoverFollowsNamespaceState(t *testing.T) {
	tests := []struct {
		name string
		// initial is applied at revision 2 when set.
		initial     []*store.RangeAssignment
		next        []*store.RangeAssignment
		nextRev     int64
		wantApplied bool
		wantOwner   string
		wantMetric  bool
	}{
		{
			name:        "no cover written yet",
			next:        []*store.RangeAssignment{},
			nextRev:     3,
			wantApplied: true,
		},
		{
			name:        "invalid first cover fails closed",
			next:        testInvalidCover(t),
			nextRev:     3,
			wantApplied: true,
			wantMetric:  true,
		},
		{
			name:        "newer cover replaces the previous one",
			initial:     testCover(t, "old"),
			next:        testCover(t, "new"),
			nextRev:     3,
			wantApplied: true,
			wantOwner:   "new",
		},
		{
			name:        "invalid cover keeps the previous one",
			initial:     testCover(t, "old"),
			next:        testInvalidCover(t),
			nextRev:     3,
			wantApplied: true,
			wantOwner:   "old",
			wantMetric:  true,
		},
		{
			name:        "cover disappearing keeps the previous one",
			initial:     testCover(t, "old"),
			next:        []*store.RangeAssignment{},
			nextRev:     3,
			wantApplied: true,
			wantOwner:   "old",
			wantMetric:  true,
		},
		{
			name:    "stale read cannot replace a newer cover",
			initial: testCover(t, "old"),
			next:    testCover(t, "stale"),
			nextRev: 1,
			// The stale snapshot is dropped whole, so the shard state does not advance either.
			wantApplied: false,
			wantOwner:   "old",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			metricsClient := metrics.NewMockClient(ctrl)
			if tt.wantMetric {
				scope := metrics.NewMockScope(ctrl)
				metricsClient.EXPECT().
					Scope(metrics.ShardDistributorRangeCoverScope, metrics.NamespaceTag(testRangeNamespace)).
					Return(scope)
				scope.EXPECT().IncCounter(metrics.ShardDistributorRangeCoverInvalid)
			}

			c := newShardCache(testRangeNamespace, nil, testlogger.New(t), clock.NewMockedTimeSource(), metricsClient)
			if tt.initial != nil {
				c.applyNamespaceState(&store.AssignmentState{Revision: 2, Ranges: tt.initial})
			}
			applied := c.applyNamespaceState(&store.AssignmentState{Revision: tt.nextRev, Ranges: tt.next})
			assert.Equal(t, tt.wantApplied, applied)

			assignment, err := c.GetRangeForShardKey(context.Background(), eightByteBound(0x00))
			if tt.wantOwner == "" {
				require.ErrorIs(t, err, ErrRangeCoverNotReady)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantOwner, assignment.ExecutorID)
		})
	}
}

func TestShardCache_GetRangeForShardKey_ReadsStoreOnlyWhenCold(t *testing.T) {
	tests := []struct {
		name      string
		state     *store.AssignmentState
		err       error
		wantOwner string
		wantReads int
	}{
		{
			name:      "cold cache loads the cover",
			state:     &store.AssignmentState{Revision: 1, Ranges: testCover(t, "executor-1")},
			wantOwner: "executor-1",
			wantReads: 1,
		},
		{
			name:      "cold namespace without a cover loads once",
			state:     &store.AssignmentState{Revision: 1},
			wantReads: 1,
		},
		{
			name:      "failed cold read is retried",
			err:       errors.New("etcd unavailable"),
			wantReads: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			executorStore := store.NewMockStore(ctrl)
			executorStore.EXPECT().
				GetAssignmentState(gomock.Any(), testRangeNamespace).
				Return(tt.state, tt.err).
				Times(tt.wantReads)

			c := newTestShardCache(t, testRangeNamespace, executorStore)

			// Bounded so an unexpected mock call, which calls runtime.Goexit inside the
			// singleflight goroutine, fails the test instead of hanging it.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			for i := 0; i < 2; i++ {
				assignment, err := c.GetRangeForShardKey(ctx, eightByteBound(0x00))
				if tt.err != nil {
					require.ErrorIs(t, err, tt.err)
				}
				if tt.wantOwner == "" {
					require.ErrorIs(t, err, ErrRangeCoverNotReady)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, tt.wantOwner, assignment.ExecutorID)
			}
		})
	}
}
