package requestaffinity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/clock"
)

func TestShardProcessor_GetShardReport(t *testing.T) {
	timeSource := clock.NewMockedTimeSource()
	p := newTestShardProcessor(t, timeSource)
	p.RecordRequest()
	p.RecordRequest()

	// No time has passed, so the requests carry over to the next report.
	assert.Zero(t, p.GetShardReport().ShardLoad)

	timeSource.Advance(2 * time.Second)
	assert.Equal(t, 1.0, p.GetShardReport().ShardLoad)

	timeSource.Advance(time.Second)
	assert.Zero(t, p.GetShardReport().ShardLoad, "each report covers only the requests since the previous one")
}

func newTestShardProcessor(t *testing.T, timeSource clock.TimeSource) *ShardProcessor {
	p, err := (&ShardProcessorFactory{TimeSource: timeSource}).NewShardProcessor("shard-1")
	require.NoError(t, err)
	return p
}
