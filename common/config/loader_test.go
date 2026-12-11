package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type (
	itemsConfig struct {
		Item1 string `yaml:"item1"`
		Item2 string `yaml:"item2"`
	}

	testConfig struct {
		Items itemsConfig `yaml:"items"`
	}
)

func TestLoadBaseYaml(t *testing.T) {
	dir := t.TempDir()
	writeTestConfigFile(t, dir, "base.yaml", `
items:
  item1: base1
  item2: base2`)

	for _, env := range []string{"", "prod"} {
		for _, zone := range []string{"", "us-east-1a"} {
			t.Run(fmt.Sprintf("env=%s_zone=%s", env, zone), func(t *testing.T) {
				var cfg testConfig
				require.NoError(t, Load(env, dir, zone, &cfg))
				assert.Equal(t, "base1", cfg.Items.Item1)
				assert.Equal(t, "base2", cfg.Items.Item2)
			})
		}
	}
}

func TestLoadHierarchy(t *testing.T) {
	dir := t.TempDir()

	writeTestConfigFile(t, dir, "base.yaml", `
items:
  item1: base1
  item2: base2`)
	writeTestConfigFile(t, dir, "development.yaml", `
items:
  item1: development1`)
	writeTestConfigFile(t, dir, "prod.yaml", `
items:
  item1: prod1`)
	writeTestConfigFile(t, dir, "prod_dca.yaml", `
items:
  item1: prod_dca1`)

	tests := []struct {
		env   string
		zone  string
		item1 string
		item2 string
	}{
		{env: "", zone: "", item1: "development1", item2: "base2"},
		{env: "", zone: "dca", item1: "development1", item2: "base2"},
		{env: "", zone: "pdx", item1: "development1", item2: "base2"},
		{env: "development", zone: "", item1: "development1", item2: "base2"},
		{env: "development", zone: "dca", item1: "development1", item2: "base2"},
		{env: "development", zone: "pdx", item1: "development1", item2: "base2"},
		{env: "prod", zone: "", item1: "prod1", item2: "base2"},
		{env: "prod", zone: "dca", item1: "prod_dca1", item2: "base2"},
		{env: "prod", zone: "pdx", item1: "prod1", item2: "base2"},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("env=%s_zone=%s", tt.env, tt.zone), func(t *testing.T) {
			var cfg testConfig
			require.NoError(t, Load(tt.env, dir, tt.zone, &cfg))
			assert.Equal(t, tt.item1, cfg.Items.Item1)
			assert.Equal(t, tt.item2, cfg.Items.Item2)
		})
	}
}

func TestLoadInvalidPath(t *testing.T) {
	var cfg testConfig
	require.Error(t, Load("prod", "", "", &cfg))
}

func writeTestConfigFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
}
