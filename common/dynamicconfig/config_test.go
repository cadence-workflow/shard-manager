package dynamicconfig

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/dynamicconfig/dynamicproperties"
	"github.com/cadence-workflow/shard-manager/common/log"
)

type configTestData struct {
	client *inMemoryClient
	cln    *Collection
}

func newConfigTestData() configTestData {
	client := NewInMemoryClient().(*inMemoryClient)
	return configTestData{
		client: client,
		cln:    NewCollection(client, log.NewNoop()),
	}
}

func TestCollectionGetters(t *testing.T) {
	t.Run("GetProperty", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetStringPropertyKey
		value := td.cln.GetProperty(key)
		assert.Equal(t, key.DefaultValue(), value())
		td.client.SetValue(key, "b")
		assert.Equal(t, "b", value())
	})

	t.Run("GetStringProperty", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetStringPropertyKey
		value := td.cln.GetStringProperty(key)
		assert.Equal(t, key.DefaultString(), value())
		td.client.SetValue(key, "b")
		assert.Equal(t, "b", value())
	})

	t.Run("GetIntProperty", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetIntPropertyKey
		value := td.cln.GetIntProperty(key)
		assert.Equal(t, key.DefaultInt(), value())
		td.client.SetValue(key, 50)
		assert.Equal(t, 50, value())
	})

	t.Run("GetFloat64Property", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetFloat64PropertyKey
		value := td.cln.GetFloat64Property(key)
		assert.Equal(t, key.DefaultFloat(), value())
		td.client.SetValue(key, 0.01)
		assert.Equal(t, 0.01, value())
	})

	t.Run("GetBoolProperty", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetBoolPropertyKey
		value := td.cln.GetBoolProperty(key)
		assert.Equal(t, key.DefaultBool(), value())
		td.client.SetValue(key, false)
		assert.False(t, value())
	})

	t.Run("GetDurationProperty", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetDurationPropertyKey
		value := td.cln.GetDurationProperty(key)
		assert.Equal(t, key.DefaultDuration(), value())
		td.client.SetValue(key, time.Minute)
		assert.Equal(t, time.Minute, value())
	})

	t.Run("GetMapProperty", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetMapPropertyKey
		val := map[string]interface{}{
			"testKey": "321",
		}
		value := td.cln.GetMapProperty(key)
		assert.Equal(t, key.DefaultMap(), value())
		td.client.SetValue(key, val)
		assert.Equal(t, val, value())
		assert.Equal(t, "321", value()["testKey"])
	})

	t.Run("GetListProperty", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetListPropertyKey
		value := td.cln.GetListProperty(key)
		assert.Equal(t, key.DefaultList(), value())
		td.client.SetValue(key, []interface{}{1})
		require.Len(t, value(), 1)
		assert.Equal(t, 1, value()[0])
	})
}

func TestCollectionNamespaceFilteredGetters(t *testing.T) {
	const namespace = "testService"

	t.Run("GetStringPropertyFilteredByNamespace", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.ShardDistributorLoadBalancingMode
		value := td.cln.GetStringPropertyFilteredByNamespace(key)
		assert.Equal(t, key.DefaultString(), value(namespace))
		td.client.SetValue(key, "efg")
		assert.Equal(t, "efg", value(namespace))
	})

	t.Run("GetFloat64PropertyFilteredByNamespace", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.ShardDistributorLoadBalancingNaiveMaxDeviation
		value := td.cln.GetFloat64PropertyFilteredByNamespace(key)
		assert.Equal(t, key.DefaultFloat(), value(namespace))
		td.client.SetValue(key, 1.5)
		assert.Equal(t, 1.5, value(namespace))
	})

	t.Run("GetDurationPropertyFilteredByNamespace", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.ShardDistributorLoadBalancingGreedyPerShardCooldown
		value := td.cln.GetDurationPropertyFilteredByNamespace(key)
		assert.Equal(t, key.DefaultDuration(), value(namespace))
		td.client.SetValue(key, 30*time.Second)
		assert.Equal(t, 30*time.Second, value(namespace))
	})
}

func TestCollectionUpdateConfig(t *testing.T) {
	td := newConfigTestData()
	key := dynamicproperties.TestGetBoolPropertyKey
	value := td.cln.GetBoolProperty(key)

	require.NoError(t, td.client.UpdateValue(key, false))
	assert.False(t, value())

	require.NoError(t, td.client.UpdateValue(key, true))
	assert.True(t, value())
}

func TestDynamicConfigKeyIsMapped(t *testing.T) {
	for i := dynamicproperties.UnknownIntKey + 1; i < dynamicproperties.LastIntKey; i++ {
		key, ok := dynamicproperties.IntKeys[i]
		require.True(t, ok, "missing IntKey: %d", i)
		require.NotEmpty(t, key, "empty IntKey: %d", i)
	}
	for i := dynamicproperties.UnknownBoolKey + 1; i < dynamicproperties.LastBoolKey; i++ {
		key, ok := dynamicproperties.BoolKeys[i]
		require.True(t, ok, "missing BoolKey: %d", i)
		require.NotEmpty(t, key, "empty BoolKey: %d", i)
	}
	for i := dynamicproperties.UnknownFloatKey + 1; i < dynamicproperties.LastFloatKey; i++ {
		key, ok := dynamicproperties.FloatKeys[i]
		require.True(t, ok, "missing FloatKey: %d", i)
		require.NotEmpty(t, key, "empty FloatKey: %d", i)
	}
	for i := dynamicproperties.UnknownStringKey + 1; i < dynamicproperties.LastStringKey; i++ {
		key, ok := dynamicproperties.StringKeys[i]
		require.True(t, ok, "missing StringKey: %d", i)
		require.NotEmpty(t, key, "empty StringKey: %d", i)
	}
	for i := dynamicproperties.UnknownDurationKey + 1; i < dynamicproperties.LastDurationKey; i++ {
		key, ok := dynamicproperties.DurationKeys[i]
		require.True(t, ok, "missing DurationKey: %d", i)
		require.NotEmpty(t, key, "empty DurationKey: %d", i)
	}
	for i := dynamicproperties.UnknownMapKey + 1; i < dynamicproperties.LastMapKey; i++ {
		key, ok := dynamicproperties.MapKeys[i]
		require.True(t, ok, "missing MapKey: %d", i)
		require.NotEmpty(t, key, "empty MapKey: %d", i)
	}
}
