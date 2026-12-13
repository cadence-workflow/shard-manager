package testcluster

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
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
		Hostname:   executorclient.Hostname(hostname),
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

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.Len(collect, e.RunningShards(), shardCount, "shards running on executor %s", e.ID())
	}, waitTimeout, pollInterval)
}

// WaitForAnyShard waits until the executor runs at least one shard.
func (e *Executor) WaitForAnyShard(t *testing.T) {
	t.Helper()

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.NotEmpty(collect, e.RunningShards(), "shards running on executor %s", e.ID())
	}, waitTimeout, pollInterval)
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
