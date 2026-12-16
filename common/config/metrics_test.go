package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"github.com/uber-go/tally/m3"
	"github.com/uber-go/tally/prometheus"

	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
)

func TestMetricsNewScope(t *testing.T) {
	noopTaggedScope := tally.NoopScope.Tagged(map[string]string{metrics.CadenceServiceTagName: "test"})

	tests := []struct {
		name      string
		cfg       Metrics
		wantEqual tally.Scope
	}{
		{
			name: "statsd",
			cfg: Metrics{
				Statsd: &Statsd{
					HostPort: "127.0.0.1:8125",
					Prefix:   "testStatsd",
				},
			},
		},
		{
			name: "statsd without hostPort falls back to noop",
			cfg: Metrics{
				Statsd: &Statsd{},
			},
			wantEqual: noopTaggedScope,
		},
		{
			name: "m3",
			cfg: Metrics{
				M3: &m3.Configuration{
					HostPort: "127.0.0.1:8125",
					Service:  "testM3",
					Env:      "devel",
				},
			},
		},
		{
			name: "prometheus",
			cfg: Metrics{
				Prometheus: &prometheus.Configuration{
					OnError:       "panic",
					TimerType:     "histogram",
					ListenAddress: "127.0.0.1:0",
				},
			},
		},
		{
			name:      "noop when unconfigured",
			cfg:       Metrics{},
			wantEqual: noopTaggedScope,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			scope := cfg.NewScope(testlogger.New(t), "test")
			require.NotNil(t, scope)
			if tt.wantEqual != nil {
				assert.Equal(t, tt.wantEqual, scope)
			}
		})
	}
}
