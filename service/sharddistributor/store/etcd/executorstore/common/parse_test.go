package common

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/mvccpb"

	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdkeys"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdtypes"
)

func TestParseExecutorKVs(t *testing.T) {
	prefix := "/test-prefix"
	namespace := "test-ns"
	executorID := "exec-1"

	heartbeatTime := time.Date(2025, 11, 18, 12, 0, 0, 0, time.UTC)
	status := types.ExecutorStatusACTIVE
	reportedShards := map[string]*types.ShardStatusReport{
		"shard-1": {Status: types.ShardStatusREADY},
	}
	assignedState := &store.AssignedState{
		AssignedShards: map[string]*types.ShardAssignment{
			"shard-1": {Status: types.AssignmentStatusREADY},
			"shard-2": {Status: types.AssignmentStatusREADY, Epoch: 7},
		},
		ShardHandoverStats: map[string]store.ShardHandoverStats{
			"shard-1": {PreviousExecutorLastHeartbeatTime: heartbeatTime, HandoverType: types.HandoverTypeGRACEFUL},
		},
		LastUpdated: heartbeatTime,
	}
	assignedStateModRevision := int64(123)
	// float32 represents this load exactly, so both encodings return it unchanged.
	smoothedLoad := 1.25
	statistics := map[string]store.ShardStatistics{
		"shard-1": {SmoothedLoad: smoothedLoad, LastUpdateTime: heartbeatTime},
	}

	encodings := map[string]Encoding{
		"json":     EncodingJSON,
		"protobuf": EncodingProtobuf,
	}

	for name, encoding := range encodings {
		t.Run(name, func(t *testing.T) {
			encoder, err := NewExecutorValueEncoder(CompressionSnappy, encoding)
			require.NoError(t, err)

			encodedStatus, err := encoder.EncodeExecutorStatus(status)
			require.NoError(t, err)
			encodedReportedShards, err := encoder.EncodeReportedShards(reportedShards)
			require.NoError(t, err)
			encodedAssignedState, err := encoder.EncodeAssignedState(assignedState)
			require.NoError(t, err)
			encodedStatistics, err := encoder.EncodeShardStatistics(statistics)
			require.NoError(t, err)

			kvs := []*mvccpb.KeyValue{
				{
					Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, executorID, etcdkeys.ExecutorHeartbeatKey)),
					Value: []byte(etcdtypes.FormatTime(heartbeatTime)),
				},
				{
					Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, executorID, etcdkeys.ExecutorStatusKey)),
					Value: encodedStatus,
				},
				{
					Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, executorID, etcdkeys.ExecutorReportedShardsKey)),
					Value: encodedReportedShards,
				},
				{
					Key:         []byte(etcdkeys.BuildExecutorKey(prefix, namespace, executorID, etcdkeys.ExecutorAssignedStateKey)),
					Value:       encodedAssignedState,
					ModRevision: assignedStateModRevision,
				},
				{
					Key:   []byte(etcdkeys.BuildMetadataKey(prefix, namespace, executorID, "k1")),
					Value: []byte("v1"),
				},
				{
					Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, executorID, etcdkeys.ExecutorShardStatisticsKey)),
					Value: encodedStatistics,
				},
				{
					Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, executorID, etcdkeys.ExecutorHostMetadataKey)),
					Value: []byte(`{"host_name":"host-name"}`),
				},
				{
					Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, executorID, etcdkeys.ExecutorTagsKey)),
					Value: []byte(`{"zone":"zone-1"}`),
				},
			}

			result, err := ParseExecutorKVs(prefix, namespace, kvs)
			require.NoError(t, err)
			require.Len(t, result, 1)

			data, ok := result[executorID]
			require.True(t, ok)
			require.NotNil(t, data)

			wantAssignedState := *assignedState
			wantAssignedState.ModRevision = assignedStateModRevision
			// A shard stored without an epoch takes the mod revision; a stored epoch is kept.
			wantAssignedState.AssignedShards = map[string]*types.ShardAssignment{
				"shard-1": {Status: types.AssignmentStatusREADY, Epoch: assignedStateModRevision},
				"shard-2": {Status: types.AssignmentStatusREADY, Epoch: 7},
			}

			assert.Equal(t, etcdtypes.Time(heartbeatTime), data.LastHeartbeat)
			assert.Equal(t, status, data.Status)
			assert.Equal(t, reportedShards, data.ReportedShards)
			assert.Equal(t, &wantAssignedState, data.AssignedState)
			assert.Equal(t, map[string]string{"k1": "v1"}, data.Metadata)
			assert.Equal(t, statistics, data.Statistics)
			require.NotNil(t, data.HostMetadata)
			assert.Equal(t, "host-name", data.HostMetadata.HostName)
			assert.Equal(t, map[string]string{"zone": "zone-1"}, data.Tags)
		})
	}
}

func TestParseExecutorKVs_RejectsMalformedTags(t *testing.T) {
	prefix := "/test-prefix"
	namespace := "test-ns"

	kvs := []*mvccpb.KeyValue{
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, "exec-1", etcdkeys.ExecutorTagsKey)),
			Value: []byte("not json"),
		},
	}

	_, err := ParseExecutorKVs(prefix, namespace, kvs)
	require.ErrorContains(t, err, "parse tags for exec-1")
}

func TestParseExecutorKVs_SkipsUnknownKeyTypes(t *testing.T) {
	prefix := "/test-prefix"
	namespace := "test-ns"
	knownExecutorID := "exec-1"
	unknownOnlyExecutorID := "exec-2"
	heartbeatTime := time.Date(2025, 11, 18, 12, 0, 0, 0, time.UTC)

	kvs := []*mvccpb.KeyValue{
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, knownExecutorID, etcdkeys.ExecutorHeartbeatKey)),
			Value: []byte(etcdtypes.FormatTime(heartbeatTime)),
		},
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, knownExecutorID, "future_field")),
			Value: []byte("ignored"),
		},
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, unknownOnlyExecutorID, "future_field")),
			Value: []byte("ignored"),
		},
	}

	result, err := ParseExecutorKVs(prefix, namespace, kvs)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, etcdtypes.Time(heartbeatTime), result[knownExecutorID].LastHeartbeat)
	_, found := result[unknownOnlyExecutorID]
	assert.False(t, found)
}

// The point of the lean parse is what it does not decode, so the statistics and
// reported shards here hold bytes that would fail to decompress if it did.
func TestParseExecutorAssignmentKVs(t *testing.T) {
	prefix := "/test-prefix"
	namespace := "test-ns"
	assignedID := "exec-assigned"
	heartbeatOnlyID := "exec-heartbeat-only"
	unknownOnlyID := "exec-unknown-only"

	writer, err := NewRecordWriter(CompressionSnappy)
	require.NoError(t, err)
	assigned, err := json.Marshal(&etcdtypes.AssignedState{
		AssignedShards: map[string]*types.ShardAssignment{
			"shard-1": {Status: types.AssignmentStatusREADY},
			"shard-2": {Status: types.AssignmentStatusREADY, Epoch: 7},
		},
	})
	require.NoError(t, err)
	assignedValue, err := writer.Write(assigned)
	require.NoError(t, err)

	kvs := []*mvccpb.KeyValue{
		{
			Key:         []byte(etcdkeys.BuildExecutorKey(prefix, namespace, assignedID, etcdkeys.ExecutorAssignedStateKey)),
			Value:       assignedValue,
			ModRevision: 123,
		},
		{
			Key:   []byte(etcdkeys.BuildMetadataKey(prefix, namespace, assignedID, "k1")),
			Value: []byte("v1"),
		},
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, assignedID, etcdkeys.ExecutorShardStatisticsKey)),
			Value: []byte("not compressed json"),
		},
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, assignedID, etcdkeys.ExecutorReportedShardsKey)),
			Value: []byte("not compressed json"),
		},
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, heartbeatOnlyID, etcdkeys.ExecutorHeartbeatKey)),
			Value: []byte(etcdtypes.FormatTime(time.Now())),
		},
		{
			Key:   []byte(etcdkeys.BuildExecutorKey(prefix, namespace, unknownOnlyID, "future_field")),
			Value: []byte("ignored"),
		},
	}

	metadata, assignments, err := ParseExecutorAssignmentKVs(prefix, namespace, kvs)
	require.NoError(t, err)

	require.Len(t, metadata, 2)
	assert.Equal(t, map[string]string{"k1": "v1"}, metadata[assignedID])
	// An executor with no assignment record still has to be visible, but one known only
	// by a key a newer binary writes must not be invented.
	assert.Empty(t, metadata[heartbeatOnlyID])
	assert.NotContains(t, metadata, unknownOnlyID)

	require.Len(t, assignments, 1)
	assert.Equal(t, map[string]*types.ShardAssignment{
		"shard-1": {Status: types.AssignmentStatusREADY, Epoch: 123},
		"shard-2": {Status: types.AssignmentStatusREADY, Epoch: 7},
	}, assignments[assignedID].AssignedShards)
	assert.Equal(t, int64(123), assignments[assignedID].ModRevision)
}
