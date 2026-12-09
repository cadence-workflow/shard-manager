package shardmanager

import (
	"context"
	"os"
	"testing"

	"github.com/urfave/cli/v3"

	"github.com/cadence-workflow/shard-manager/common/config"
)

func TestBuildCLIEnvVars(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "default",
			want: "development",
		},
		{
			name: "shard manager key",
			env:  map[string]string{config.EnvKeyEnvironment: "prod"},
			want: "prod",
		},
		{
			name: "legacy key",
			env:  map[string]string{config.LegacyEnvKeyEnvironment: "staging"},
			want: "staging",
		},
		{
			name: "shard manager key wins over legacy key",
			env: map[string]string{
				config.EnvKeyEnvironment:       "prod",
				config.LegacyEnvKeyEnvironment: "staging",
			},
			want: "prod",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{config.EnvKeyEnvironment, config.LegacyEnvKeyEnvironment} {
				t.Setenv(k, "") // restores the original value after the test
				os.Unsetenv(k)
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			var got string
			app := BuildCLI("", "")
			app.Commands = nil
			app.Action = func(_ context.Context, c *cli.Command) error {
				got = getEnvironment(c)
				return nil
			}

			if err := app.Run(context.Background(), []string{"server"}); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got != tt.want {
				t.Errorf("environment = %q, want %q", got, tt.want)
			}
		})
	}
}
