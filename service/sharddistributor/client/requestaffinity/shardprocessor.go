package requestaffinity

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
)

// ShardProcessor counts the requests a shard serves. The requests themselves run in the service's handlers.
type ShardProcessor struct {
	timeSource clock.TimeSource
	requests   atomic.Int64

	reportMu   sync.Mutex
	lastReport time.Time
}

// ShardProcessorFactory creates a counting processor for each shard the executor is assigned.
type ShardProcessorFactory struct {
	TimeSource clock.TimeSource
}

var _ executorclient.ShardProcessorFactory[*ShardProcessor] = (*ShardProcessorFactory)(nil)

func (f *ShardProcessorFactory) NewShardProcessor(string) (*ShardProcessor, error) {
	return &ShardProcessor{timeSource: f.TimeSource, lastReport: f.TimeSource.Now()}, nil
}

func (p *ShardProcessor) RecordRequest() {
	p.requests.Add(1)
}

// GetShardReport reports requests per second since the previous report. The shard distributor smooths it.
func (p *ShardProcessor) GetShardReport() executorclient.ShardReport {
	p.reportMu.Lock()
	defer p.reportMu.Unlock()

	// A shard of a fixed namespace is never done, so it is always ready.
	report := executorclient.ShardReport{Status: types.ShardStatusREADY}
	now := p.timeSource.Now()
	elapsed := now.Sub(p.lastReport)
	if elapsed <= 0 {
		return report
	}
	p.lastReport = now
	report.ShardLoad = float64(p.requests.Swap(0)) / elapsed.Seconds()
	return report
}

func (p *ShardProcessor) SetShardStatus(types.ShardStatus) {}

func (p *ShardProcessor) Start(context.Context) error { return nil }

func (p *ShardProcessor) Stop() {}
