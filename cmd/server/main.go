package main

import (
	"context"
	"os"

	"github.com/cadence-workflow/shard-manager/cmd/server/shardmanager"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/tools/common/commoncli"

	_ "github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd" // needed for shard distributor shard/heartbeat and leader election
)

// main entry point for the Shard Manager server
func main() {
	app := shardmanager.BuildCLI(metrics.ReleaseVersion, metrics.Revision)
	commoncli.ExitHandler(app.Run(context.Background(), os.Args))
}
