package testcluster

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
)

const heartbeatInterval = 100 * time.Millisecond

// Executor is a real executor client whose shards do no work.
type Executor struct {
	client executorclient.Executor[*idleShardProcessor]
}

type idleShardProcessor struct{}

var _ executorclient.ShardProcessor = (*idleShardProcessor)(nil)

type idleShardProcessorFactory struct{}

// StartExecutor starts an executor on the given host that is stopped when the test ends.
func (c *Cluster) StartExecutor(t *testing.T, hostname string) *Executor {
	t.Helper()

	params := executorclient.Params[*idleShardProcessor]{
		ExecutorClient:        c.ExecutorAPI,
		MetricsScope:          tally.NoopScope,
		Logger:                testlogger.NewZap(t),
		ShardProcessorFactory: idleShardProcessorFactory{},
		Config: clientcommon.Config{
			Namespaces: []clientcommon.NamespaceConfig{{Namespace: c.Namespace, HeartBeatInterval: heartbeatInterval}},
		},
		TimeSource: clock.NewRealTimeSource(),
		Hostname:   executorclient.ExecutorHostname(hostname),
		Enabled:    func() bool { return true },
	}
	client, err := executorclient.NewExecutorWithNamespace(params, c.Namespace)
	require.NoError(t, err)

	client.Start(context.Background())
	t.Cleanup(client.Stop)

	return &Executor{client: client}
}

// ID returns the ID the executor heartbeats with.
func (e *Executor) ID() string {
	return e.client.GetExecutorID()
}

// RunningShards returns the IDs of the shards the executor is running, sorted.
func (e *Executor) RunningShards() []string {
	shardReports := e.client.GetShardStatusReports()
	return slices.Sorted(maps.Keys(shardReports))
}

// WaitForShardCount waits until the executor runs exactly the given number of shards.
func (e *Executor) WaitForShardCount(t *testing.T, shardCount int) {
	t.Helper()

	WaitFor(t, func() error {
		runningShards := e.RunningShards()
		if len(runningShards) != shardCount {
			return fmt.Errorf("executor %s runs shards %v, want %d shards", e.ID(), runningShards, shardCount)
		}
		return nil
	})
}

func (p *idleShardProcessor) Start(context.Context) error { return nil }

func (p *idleShardProcessor) Stop() {}

func (p *idleShardProcessor) GetShardReport() executorclient.ShardReport {
	return executorclient.ShardReport{Status: types.ShardStatusREADY}
}

func (p *idleShardProcessor) SetShardStatus(types.ShardStatus) {}

func (idleShardProcessorFactory) NewShardProcessor(string) (*idleShardProcessor, error) {
	return &idleShardProcessor{}, nil
}
