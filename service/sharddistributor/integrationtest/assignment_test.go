package integrationtest

import (
	"testing"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/testcluster"
)

func TestExecutorsRunEveryShardOnce(t *testing.T) {
	cluster := testcluster.New(t, testcluster.Options{})
	firstExecutor := cluster.StartExecutor(t, "host-1")
	secondExecutor := cluster.StartExecutor(t, "host-2")

	cluster.WaitForAllShardsRunning(t, firstExecutor, secondExecutor)
}
