package cache

import (
	"testing"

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

// testCover is the smallest valid cover: one range over the whole key space.
func testCover(t *testing.T, owner string) []*store.RangeAssignment {
	t.Helper()
	whole, err := types.NewFinalRange(make([]byte, 8))
	require.NoError(t, err)
	return []*store.RangeAssignment{{Range: whole, ExecutorID: owner, Status: types.AssignmentStatusREADY}}
}

func TestShardCache_RangeCoverFollowsNamespaceState(t *testing.T) {
	// A zero range fails cover validation.
	invalid := []*store.RangeAssignment{{}}

	// initial is applied at revision 2 when set. An empty wantOwner means no cover.
	tests := []struct {
		name        string
		initial     []*store.RangeAssignment
		next        []*store.RangeAssignment
		nextRev     int64
		wantApplied bool
		wantOwner   string
		wantMetric  bool
	}{
		{name: "no cover written yet", next: []*store.RangeAssignment{}, nextRev: 3, wantApplied: true},
		{name: "invalid first cover is not served", next: invalid, nextRev: 3, wantApplied: true, wantMetric: true},
		{name: "newer cover replaces the previous one", initial: testCover(t, "old"), next: testCover(t, "new"), nextRev: 3, wantApplied: true, wantOwner: "new"},
		{name: "invalid cover keeps the previous one", initial: testCover(t, "old"), next: invalid, nextRev: 3, wantApplied: true, wantOwner: "old", wantMetric: true},
		{name: "cover disappearing keeps the previous one", initial: testCover(t, "old"), next: []*store.RangeAssignment{}, nextRev: 3, wantApplied: true, wantOwner: "old", wantMetric: true},
		{name: "stale snapshot is dropped whole", initial: testCover(t, "old"), next: testCover(t, "stale"), nextRev: 1, wantOwner: "old"},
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
			assert.Equal(t, tt.wantApplied, c.applyNamespaceState(&store.AssignmentState{Revision: tt.nextRev, Ranges: tt.next}))

			cover := c.GetShardAssignments().RangeCover
			if tt.wantOwner == "" {
				assert.Nil(t, cover)
				return
			}
			require.NotNil(t, cover)
			assert.Equal(t, tt.wantOwner, cover.Ranges()[0].ExecutorID)
		})
	}
}
