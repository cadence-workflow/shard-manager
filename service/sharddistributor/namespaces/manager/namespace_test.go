package manager

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/cache"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
)

func TestNamespaceStartStop(t *testing.T) {
	tests := []struct {
		name     string
		expect   func(shardCache *cache.MockShardCache, electionHandler *election.MockHandler)
		wantErr  string
		wantLogs []string
	}{
		{
			name: "election runs only while the cache is started",
			expect: func(shardCache *cache.MockShardCache, electionHandler *election.MockHandler) {
				gomock.InOrder(
					shardCache.EXPECT().Start().Return(nil),
					electionHandler.EXPECT().Start(),

					electionHandler.EXPECT().Stop(),
					shardCache.EXPECT().Stop(),
				)
			},
			wantLogs: []string{
				"info: a Starting", "info: a Started",
				"info: a Stopping", "info: a Stopped",
			},
		},
		{
			name: "cache start failure does not start the election",
			expect: func(shardCache *cache.MockShardCache, _ *election.MockHandler) {
				shardCache.EXPECT().Start().Return(errors.New("boom"))
			},
			wantErr:  `start cache of namespace "a": boom`,
			wantLogs: []string{"info: a Starting", "error: a StartFailed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			shardCache, electionHandler := cache.NewMockShardCache(ctrl), election.NewMockHandler(ctrl)
			tt.expect(shardCache, electionHandler)
			logger, logs := testlogger.NewObserved(t)
			ns := newNamespace(config.Namespace{Name: "a"}, logger, shardCache, electionHandler)

			if err := ns.Start(); tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				ns.Stop()
			}

			var gotLogs []string
			for _, entry := range logs.All() {
				fields := entry.ContextMap()
				gotLogs = append(gotLogs, fmt.Sprintf("%v: %v %v", entry.Level, fields["shard-namespace"], fields["lifecycle"]))
			}
			assert.Equal(t, tt.wantLogs, gotLogs)
		})
	}
}
