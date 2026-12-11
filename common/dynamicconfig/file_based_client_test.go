package dynamicconfig

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/dynamicconfig/dynamicproperties"
	"github.com/cadence-workflow/shard-manager/common/log"
)

const testConfigPath = "config/testConfig.yaml"

func newTestFileBasedClient(t *testing.T, path string) Client {
	t.Helper()
	doneCh := make(chan struct{})
	t.Cleanup(func() {
		close(doneCh)
	})

	client, err := NewFileBasedClient(&FileBasedClientConfig{
		Filepath:     path,
		PollInterval: 5 * time.Second,
	}, log.NewNoop(), doneCh)
	require.NoError(t, err)
	return client
}

func TestFileBasedClientGetValue(t *testing.T) {
	client := newTestFileBasedClient(t, testConfigPath)

	t.Run("existing key returns configured default", func(t *testing.T) {
		v, err := client.GetValue(dynamicproperties.TestGetBoolPropertyKey)
		require.NoError(t, err)
		assert.Equal(t, false, v)
	})

	t.Run("non-existent key returns error and key default", func(t *testing.T) {
		v, err := client.GetValue(dynamicproperties.ShardDistributorLoadBalancingMode)
		require.Error(t, err)
		assert.Equal(t, dynamicproperties.ShardDistributorLoadBalancingMode.DefaultString(), v)
	})
}

func TestFileBasedClientGetValueWithFilters(t *testing.T) {
	client := newTestFileBasedClient(t, testConfigPath)

	tests := []struct {
		name    string
		filters map[dynamicproperties.Filter]interface{}
		want    bool
	}{
		{
			name: "matches domain constraint",
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName: "global-samples-domain",
			},
			want: true,
		},
		{
			name: "unmatched domain falls back to unconstrained value",
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName: "non-exist-domain",
			},
			want: false,
		},
		{
			name: "matches subset constraint when extra filter is present",
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName:   "samples-domain",
				dynamicproperties.TaskListName: "non-exist-tasklist",
			},
			want: true,
		},
		{
			name: "unknown filter falls back to unconstrained value",
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName:    "global-samples-domain1",
				dynamicproperties.UnknownFilter: "unknown-filter1",
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := client.GetValueWithFilters(dynamicproperties.TestGetBoolPropertyKey, tt.filters)
			require.NoError(t, err)
			assert.Equal(t, tt.want, v)
		})
	}
}

func TestFileBasedClientTypedGetters(t *testing.T) {
	client := newTestFileBasedClient(t, testConfigPath)

	t.Run("GetIntValue", func(t *testing.T) {
		v, err := client.GetIntValue(dynamicproperties.TestGetIntPropertyKey, nil)
		require.NoError(t, err)
		assert.Equal(t, 1000, v)

		v, err = client.GetIntValue(dynamicproperties.TestGetIntPropertyKey, map[dynamicproperties.Filter]interface{}{
			dynamicproperties.DomainName: "samples-domain",
		})
		require.NoError(t, err)
		assert.Equal(t, 1000, v)

		v, err = client.GetIntValue(dynamicproperties.TestGetIntPropertyKey, map[dynamicproperties.Filter]interface{}{
			dynamicproperties.DomainName: "global-samples-domain",
		})
		require.Error(t, err)
		assert.Equal(t, dynamicproperties.TestGetIntPropertyKey.DefaultInt(), v)
	})

	t.Run("GetFloatValue", func(t *testing.T) {
		v, err := client.GetFloatValue(dynamicproperties.TestGetFloat64PropertyKey, nil)
		require.NoError(t, err)
		assert.Equal(t, 12.0, v)

		v, err = client.GetFloatValue(dynamicproperties.TestGetFloat64PropertyKey, map[dynamicproperties.Filter]interface{}{
			dynamicproperties.DomainName: "samples-domain",
		})
		require.Error(t, err)
		assert.Equal(t, dynamicproperties.TestGetFloat64PropertyKey.DefaultFloat(), v)
	})

	t.Run("GetBoolValue", func(t *testing.T) {
		v, err := client.GetBoolValue(dynamicproperties.TestGetBoolPropertyKey, nil)
		require.NoError(t, err)
		assert.False(t, v)
	})

	t.Run("GetStringValue", func(t *testing.T) {
		v, err := client.GetStringValue(dynamicproperties.TestGetStringPropertyKey, map[dynamicproperties.Filter]interface{}{
			dynamicproperties.TaskListName: "random tasklist",
		})
		require.NoError(t, err)
		assert.Equal(t, "constrained-string", v)
	})

	t.Run("GetMapValue", func(t *testing.T) {
		v, err := client.GetMapValue(dynamicproperties.TestGetMapPropertyKey, nil)
		require.NoError(t, err)
		expectedVal := map[string]interface{}{
			"key1": "1",
			"key2": 1,
			"key3": []interface{}{
				false,
				map[string]interface{}{
					"key4": true,
					"key5": 2.1,
				},
			},
		}
		assert.Equal(t, expectedVal, v)
	})

	t.Run("GetDurationValue", func(t *testing.T) {
		v, err := client.GetDurationValue(dynamicproperties.TestGetDurationPropertyKey, nil)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, v)

		v, err = client.GetDurationValue(dynamicproperties.TestGetDurationPropertyKey, map[dynamicproperties.Filter]interface{}{
			dynamicproperties.DomainName: "samples-domain",
		})
		require.Error(t, err)
		assert.Equal(t, dynamicproperties.TestGetDurationPropertyKey.DefaultDuration(), v)

		v, err = client.GetDurationValue(dynamicproperties.TestGetDurationPropertyKey, map[dynamicproperties.Filter]interface{}{
			dynamicproperties.DomainName:   "samples-domain",
			dynamicproperties.TaskListName: "longIdleTimeTasklist",
		})
		require.Error(t, err)
		assert.Equal(t, dynamicproperties.TestGetDurationPropertyKey.DefaultDuration(), v)
	})
}

func TestFileBasedClientValidateConfig(t *testing.T) {
	t.Run("nil config returns error", func(t *testing.T) {
		_, err := NewFileBasedClient(nil, nil, nil)
		require.Error(t, err)
	})

	t.Run("non-existent file returns error", func(t *testing.T) {
		_, err := NewFileBasedClient(&FileBasedClientConfig{
			Filepath:     "file/not/exist.yaml",
			PollInterval: 10 * time.Second,
		}, nil, nil)
		require.Error(t, err)
	})

	t.Run("short poll interval falls back to minimum", func(t *testing.T) {
		doneCh := make(chan struct{})
		t.Cleanup(func() {
			close(doneCh)
		})

		cfg := &FileBasedClientConfig{
			Filepath:     testConfigPath,
			PollInterval: time.Second,
		}
		_, err := NewFileBasedClient(cfg, log.NewNoop(), doneCh)
		require.NoError(t, err)
		assert.Equal(t, minPollInterval, cfg.PollInterval)
	})
}

func TestMatch(t *testing.T) {
	tests := []struct {
		name    string
		v       *constrainedValue
		filters map[dynamicproperties.Filter]interface{}
		matched bool
	}{
		{
			name: "empty constraints match any filters",
			v: &constrainedValue{
				Constraints: map[string]interface{}{},
			},
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName: "some random domain",
			},
			matched: true,
		},
		{
			name: "more constraints than filters cannot match",
			v: &constrainedValue{
				Constraints: map[string]interface{}{"some key": "some value"},
			},
			filters: map[dynamicproperties.Filter]interface{}{},
			matched: false,
		},
		{
			name: "mismatched domain value does not match",
			v: &constrainedValue{
				Constraints: map[string]interface{}{"domainName": "samples-domain"},
			},
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName: "some random domain",
			},
			matched: false,
		},
		{
			name: "all constraint keys and values match",
			v: &constrainedValue{
				Constraints: map[string]interface{}{
					"domainName":   "samples-domain",
					"taskListName": "sample-task-list",
				},
			},
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName:   "samples-domain",
				dynamicproperties.TaskListName: "sample-task-list",
			},
			matched: true,
		},
		{
			name: "unknown constraint key does not match",
			v: &constrainedValue{
				Constraints: map[string]interface{}{
					"domainName":        "samples-domain",
					"some-other-filter": "sample-task-list",
				},
			},
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.DomainName:   "samples-domain",
				dynamicproperties.TaskListName: "sample-task-list",
			},
			matched: false,
		},
		{
			name: "missing required filter key does not match",
			v: &constrainedValue{
				Constraints: map[string]interface{}{
					"domainName": "samples-domain",
				},
			},
			filters: map[dynamicproperties.Filter]interface{}{
				dynamicproperties.TaskListName: "sample-task-list",
			},
			matched: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.matched, match(tt.v, tt.filters))
		})
	}
}

func TestFileBasedClientUpdateValue(t *testing.T) {
	srcContent, err := os.ReadFile(testConfigPath)
	require.NoError(t, err)

	tmpPath := filepath.Join(t.TempDir(), "testConfig.yaml")
	require.NoError(t, os.WriteFile(tmpPath, srcContent, 0o644))

	client := newTestFileBasedClient(t, tmpPath)
	key := dynamicproperties.TestGetMapPropertyKey

	current, err := client.GetMapValue(key, nil)
	require.NoError(t, err)
	assert.Equal(t, "1", current["key1"])
	_, hasUpdated := current["updated"]
	assert.False(t, hasUpdated)

	require.NoError(t, client.UpdateValue(key, map[string]interface{}{
		"key1":    "2",
		"updated": true,
	}))

	current, err = client.GetMapValue(key, nil)
	require.NoError(t, err)
	assert.Equal(t, "2", current["key1"])
	assert.Equal(t, true, current["updated"])
}
