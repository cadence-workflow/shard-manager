package integrationtest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/testcluster"
)

func TestExecutorsRunEveryShardOnce(t *testing.T) {
	cluster := testcluster.New(t, testcluster.Options{})
	firstExecutor := cluster.StartExecutor(t, "host-1")
	secondExecutor := cluster.StartExecutor(t, "host-2")

	cluster.WaitForAllShardsRunning(t, firstExecutor, secondExecutor)
}

func TestSecondExecutorReceivesShardsWhenJoining(t *testing.T) {
	numShards := 8
	cluster := testcluster.New(t, testcluster.Options{ShardNum: int64(numShards)})

	firstExecutor := cluster.StartExecutor(t, "host-1")
	firstExecutor.WaitForShardCount(t, numShards)

	secondExecutor := cluster.StartExecutor(t, "host-2")
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.NotEmpty(collect, secondExecutor.RunningShards(), "expected executor %s to run at least one shard", secondExecutor.ID())
	}, 30*time.Second, 50*time.Millisecond)

	cluster.WaitForAllShardsRunning(t, firstExecutor, secondExecutor)
}
