package integrationtest

import (
	"testing"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/testcluster"
)

func TestHostDrainMovesShardsOffTheDrainedHost(t *testing.T) {
	numShards := 8
	drainedHostname := "drained-host"

	cluster := testcluster.New(t, testcluster.Options{ShardNum: int64(numShards)})
	drainedExecutor := cluster.StartExecutor(t, drainedHostname)
	drainedExecutor.WaitForShardCount(t, numShards)
	receivingExecutor := cluster.StartExecutor(t, "receiving-host")

	cluster.DrainHost(t, drainedHostname)

	drainedExecutor.WaitForShardCount(t, 0)
	receivingExecutor.WaitForShardCount(t, numShards)
}

func TestUndrainedHostIsAssignedShardsAgain(t *testing.T) {
	numShards := 8
	undrainedHostname := "undrained-host"

	cluster := testcluster.New(t, testcluster.Options{ShardNum: int64(numShards)})
	undrainedExecutor := cluster.StartExecutor(t, undrainedHostname)
	otherExecutor := cluster.StartExecutor(t, "other-host")
	cluster.WaitForAllShardsRunning(t, undrainedExecutor, otherExecutor)

	cluster.DrainHost(t, undrainedHostname)
	undrainedExecutor.WaitForShardCount(t, 0)

	cluster.UndrainHost(t, undrainedHostname)
	undrainedExecutor.WaitForAnyShard(t)
}
