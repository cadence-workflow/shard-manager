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

func TestCollectionFilteredGetters(t *testing.T) {
	const (
		domain       = "testDomain"
		domainID     = "testDomainID"
		workflowID   = "testWorkflowID"
		workflowType = "testWorkflowType"
		taskList     = "testTaskList"
		taskType     = 0
		shardID      = 1
		ratelimitKey = "user:testDomain"
	)

	t.Run("GetIntPropertyFilteredByDomain", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetIntPropertyFilteredByDomainKey
		value := td.cln.GetIntPropertyFilteredByDomain(key)
		assert.Equal(t, key.DefaultInt(), value(domain))
		td.client.SetValue(key, 50)
		assert.Equal(t, 50, value(domain))
	})

	t.Run("GetIntPropertyFilteredByWorkflowType", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetIntPropertyFilteredByWorkflowTypeKey
		value := td.cln.GetIntPropertyFilteredByWorkflowType(key)
		assert.Equal(t, key.DefaultInt(), value(domain, workflowType))
		td.client.SetValue(key, 50)
		assert.Equal(t, 50, value(domain, workflowType))
	})

	t.Run("GetIntPropertyFilteredByShardID", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetIntPropertyFilteredByShardIDKey
		value := td.cln.GetIntPropertyFilteredByShardID(key)
		assert.Equal(t, key.DefaultInt(), value(shardID))
		td.client.SetValue(key, 10)
		assert.Equal(t, 10, value(shardID))
	})

	t.Run("GetIntPropertyFilteredByTaskListInfo", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetIntPropertyFilteredByTaskListInfoKey
		value := td.cln.GetIntPropertyFilteredByTaskListInfo(key)
		assert.Equal(t, key.DefaultInt(), value(domain, taskList, taskType))
		td.client.SetValue(key, 50)
		assert.Equal(t, 50, value(domain, taskList, taskType))
	})

	t.Run("GetStringPropertyFilteredByDomain", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetStringPropertyKey
		value := td.cln.GetStringPropertyFilteredByDomain(key)
		assert.Equal(t, key.DefaultString(), value(domain))
		td.client.SetValue(key, "efg")
		assert.Equal(t, "efg", value(domain))
	})

	t.Run("GetStringPropertyFilteredByTaskListInfo", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetStringPropertyKey
		value := td.cln.GetStringPropertyFilteredByTaskListInfo(key)
		assert.Equal(t, key.DefaultString(), value(domain, taskList, taskType))
		td.client.SetValue(key, "round-robin")
		assert.Equal(t, "round-robin", value(domain, taskList, taskType))
	})

	t.Run("GetStringPropertyFilteredByRatelimitKey", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetStringPropertyKey
		value := td.cln.GetStringPropertyFilteredByRatelimitKey(key)
		assert.Equal(t, key.DefaultString(), value(ratelimitKey))
		td.client.SetValue(key, "fake-mode")
		assert.Equal(t, "fake-mode", value(ratelimitKey))
	})

	t.Run("GetFloat64PropertyFilteredByShardID", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetFloat64PropertyFilteredByShardIDKey
		value := td.cln.GetFloat64PropertyFilteredByShardID(key)
		assert.Equal(t, key.DefaultFloat(), value(shardID))
		td.client.SetValue(key, 0.01)
		assert.Equal(t, 0.01, value(shardID))
	})

	t.Run("GetBoolPropertyFilteredByDomainID", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetBoolPropertyFilteredByDomainIDKey
		value := td.cln.GetBoolPropertyFilteredByDomainID(key)
		assert.Equal(t, key.DefaultBool(), value(domainID))
		td.client.SetValue(key, false)
		assert.False(t, value(domainID))
	})

	t.Run("GetBoolPropertyFilteredByDomain", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetBoolPropertyFilteredByDomainKey
		value := td.cln.GetBoolPropertyFilteredByDomain(key)
		assert.Equal(t, key.DefaultBool(), value(domain))
		td.client.SetValue(key, true)
		assert.True(t, value(domain))
	})

	t.Run("GetBoolPropertyFilteredByDomainIDAndWorkflowID", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetBoolPropertyFilteredByDomainIDAndWorkflowIDKey
		value := td.cln.GetBoolPropertyFilteredByDomainIDAndWorkflowID(key)
		assert.Equal(t, key.DefaultBool(), value(domainID, workflowID))
		td.client.SetValue(key, true)
		assert.True(t, value(domainID, workflowID))
	})

	t.Run("GetBoolPropertyFilteredByTaskListInfo", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetBoolPropertyFilteredByTaskListInfoKey
		value := td.cln.GetBoolPropertyFilteredByTaskListInfo(key)
		assert.Equal(t, key.DefaultBool(), value(domain, taskList, taskType))
		td.client.SetValue(key, true)
		assert.True(t, value(domain, taskList, taskType))
	})

	t.Run("GetBoolPropertyFilteredByShardID", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetBoolPropertyFilteredByShardIDKey
		value := td.cln.GetBoolPropertyFilteredByShardID(key)
		assert.Equal(t, key.DefaultBool(), value(shardID))
		td.client.SetValue(key, true)
		assert.True(t, value(shardID))
	})

	t.Run("GetDurationPropertyFilteredByDomain", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetDurationPropertyFilteredByDomainKey
		value := td.cln.GetDurationPropertyFilteredByDomain(key)
		assert.Equal(t, key.DefaultDuration(), value(domain))
		td.client.SetValue(key, time.Minute)
		assert.Equal(t, time.Minute, value(domain))
	})

	t.Run("GetDurationPropertyFilteredByDomainID", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetDurationPropertyFilteredByDomainIDKey
		value := td.cln.GetDurationPropertyFilteredByDomainID(key)
		assert.Equal(t, key.DefaultDuration(), value(domainID))
		td.client.SetValue(key, time.Minute)
		assert.Equal(t, time.Minute, value(domainID))
	})

	t.Run("GetDurationPropertyFilteredByShardID", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetDurationPropertyFilteredByShardID
		value := td.cln.GetDurationPropertyFilteredByShardID(key)
		assert.Equal(t, key.DefaultDuration(), value(shardID))
		td.client.SetValue(key, time.Minute)
		assert.Equal(t, time.Minute, value(shardID))
	})

	t.Run("GetDurationPropertyFilteredByTaskListInfo", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetDurationPropertyFilteredByTaskListInfoKey
		value := td.cln.GetDurationPropertyFilteredByTaskListInfo(key)
		assert.Equal(t, key.DefaultDuration(), value(domain, taskList, taskType))
		td.client.SetValue(key, time.Minute)
		assert.Equal(t, time.Minute, value(domain, taskList, taskType))
	})

	t.Run("GetDurationPropertyFilteredByWorkflowType", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetDurationPropertyFilteredByWorkflowTypeKey
		value := td.cln.GetDurationPropertyFilteredByWorkflowType(key)
		assert.Equal(t, key.DefaultDuration(), value(domain, workflowType))
		td.client.SetValue(key, time.Minute)
		assert.Equal(t, time.Minute, value(domain, workflowType))
	})

	t.Run("GetMapPropertyFilteredByDomain", func(t *testing.T) {
		td := newConfigTestData()
		key := dynamicproperties.TestGetMapPropertyKey
		val := map[string]interface{}{
			"testKey": "321",
		}
		value := td.cln.GetMapPropertyFilteredByDomain(key)
		assert.Equal(t, key.DefaultMap(), value(domain))
		td.client.SetValue(key, val)
		assert.Equal(t, val, value(domain))
		assert.Equal(t, "321", value(domain)["testKey"])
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
