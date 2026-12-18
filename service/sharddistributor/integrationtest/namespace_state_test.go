package integrationtest

import (
	"context"
	"testing"

	"slices"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/testcluster"
)

func TestGetNamespaceStateIfNewer(t *testing.T) {
	cluster := testcluster.New(t, testcluster.Options{})
	executor := cluster.StartExecutor(t, "host-1")
	cluster.WaitForAllShardsRunning(t, executor)

	// Call without a revision to get the current assignment revision.
	initial, err := cluster.API.GetNamespaceStateIfNewer(context.Background(), &types.GetNamespaceStateIfNewerRequest{
		Namespace: cluster.Namespace,
	})
	require.NoError(t, err)
	require.NotNil(t, initial.State)
	currentRev := initial.AssignmentRevision

	// Calling again with the current revision returns no state.
	same, err := cluster.API.GetNamespaceStateIfNewer(context.Background(), &types.GetNamespaceStateIfNewerRequest{
		Namespace:          cluster.Namespace,
		AssignmentRevision: currentRev,
	})
	require.NoError(t, err)
	assert.Nil(t, same.State)

	// Drain one shard so etcd advances the namespace revision.
	drainedShard := executor.RunningShards()[0]
	err = cluster.API.DrainShards(context.Background(), &types.DrainShardsRequest{
		Namespace: cluster.Namespace,
		ShardKeys: []string{drainedShard},
	})
	require.NoError(t, err)

	// Polling with the old revision eventually returns the new state with the drained shard.
	updated := cluster.WaitForNamespaceStateNewerThan(t, currentRev, func(state *types.WatchNamespaceStateResponse) bool {
		return slices.Contains(state.DrainedShardKeys, drainedShard)
	})

	assert.Contains(t, updated.DrainedShardKeys, drainedShard)
}
