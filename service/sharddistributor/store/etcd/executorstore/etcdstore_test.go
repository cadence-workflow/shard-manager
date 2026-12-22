package executorstore

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/mock/gomock"
	"gopkg.in/yaml.v2"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/dynamicconfig/dynamicproperties"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/statistics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdclient"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdkeys"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdtypes"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/executorstore/common"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/leaderstore"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/testhelper"
)

// TestRecordHeartbeat verifies that an executor's heartbeat is correctly stored.
func TestRecordHeartbeat(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()

	executorID := "executor-TestRecordHeartbeat"
	req := store.HeartbeatState{
		LastHeartbeat: now,
		Status:        types.ExecutorStatusACTIVE,
		ReportedShards: map[string]*types.ShardStatusReport{
			"shard-TestRecordHeartbeat": {Status: types.ShardStatusREADY},
		},
		Metadata: map[string]string{
			"key-1": "value-1",
			"key-2": "value-2",
		},
	}

	err := executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, req)
	require.NoError(t, err)

	// Verify directly in etcd
	heartbeatKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorHeartbeatKey)
	stateKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorStatusKey)
	reportedShardsKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorReportedShardsKey)
	metadataKey1 := etcdkeys.BuildMetadataKey(tc.EtcdPrefix, tc.Namespace, executorID, "key-1")
	metadataKey2 := etcdkeys.BuildMetadataKey(tc.EtcdPrefix, tc.Namespace, executorID, "key-2")

	resp, err := tc.Client.Get(ctx, heartbeatKey)
	require.NoError(t, err)
	assert.Equal(t, int64(1), resp.Count, "Heartbeat key should exist")
	assert.Equal(t, etcdtypes.FormatTime(now), string(resp.Kvs[0].Value))

	resp, err = tc.Client.Get(ctx, stateKey)
	require.NoError(t, err)
	require.Equal(t, int64(1), resp.Count, "State key should exist")
	storedStatus, err := common.DecodeExecutorStatus(resp.Kvs[0].Value)
	require.NoError(t, err)
	assert.Equal(t, types.ExecutorStatusACTIVE, storedStatus)

	resp, err = tc.Client.Get(ctx, reportedShardsKey)
	require.NoError(t, err)
	require.Equal(t, int64(1), resp.Count, "Reported shards key should exist")

	reportedShards, err := common.DecodeReportedShards(resp.Kvs[0].Value)
	require.NoError(t, err)
	require.Len(t, reportedShards, 1)
	assert.Equal(t, types.ShardStatusREADY, reportedShards["shard-TestRecordHeartbeat"].Status)

	resp, err = tc.Client.Get(ctx, metadataKey1)
	require.NoError(t, err)
	require.Equal(t, int64(1), resp.Count, "Metadata key 1 should exist")
	assert.Equal(t, "value-1", string(resp.Kvs[0].Value))

	resp, err = tc.Client.Get(ctx, metadataKey2)
	require.NoError(t, err)
	require.Equal(t, int64(1), resp.Count, "Metadata key 2 should exist")
	assert.Equal(t, "value-2", string(resp.Kvs[0].Value))
}

func TestRecordHeartbeat_PersistsHostMetadata(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()
	executorID := "executor-host-metadata"
	req := store.HeartbeatState{
		LastHeartbeat: now,
		Status:        types.ExecutorStatusACTIVE,
		HostMetadata:  &types.HostMetadata{HostName: "host-name"},
	}

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, req))

	hostMetadataKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorHostMetadataKey)
	resp, err := tc.Client.Get(ctx, hostMetadataKey)
	require.NoError(t, err)
	require.Equal(t, int64(1), resp.Count)
	assert.JSONEq(t, `{"host_name":"host-name"}`, string(resp.Kvs[0].Value))

	executorState, err := executorStore.GetExecutorState(ctx, tc.Namespace, executorID)
	require.NoError(t, err)
	require.NotNil(t, executorState.Heartbeat.HostMetadata)
	assert.Equal(t, "host-name", executorState.Heartbeat.HostMetadata.HostName)

	state, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	got := state.Executors[executorID]
	require.NotNil(t, got.HostMetadata)
	assert.Equal(t, "host-name", got.HostMetadata.HostName)
}

func TestRecordHeartbeat_WritesTagsAndHostMetadataOnlyWhenChanged(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()
	executorID := "executor-unchanged"
	tagsKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorTagsKey)
	hostMetadataKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorHostMetadataKey)
	modRevision := func(key string) int64 {
		resp, err := tc.Client.Get(ctx, key)
		require.NoError(t, err)
		require.Equal(t, int64(1), resp.Count)
		return resp.Kvs[0].ModRevision
	}
	// Metadata changes on the first and third heartbeats, so both branches of the heartbeat transaction run.
	heartbeat := func(offset time.Duration, tags, metadata map[string]string) store.HeartbeatState {
		return store.HeartbeatState{
			LastHeartbeat: now.Add(offset),
			Status:        types.ExecutorStatusACTIVE,
			Metadata:      metadata,
			HostMetadata:  &types.HostMetadata{HostName: "host-name"},
			Tags:          tags,
		}
	}

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, heartbeat(0, map[string]string{"zone": "ny51"}, map[string]string{"version": "1"})))
	firstTagsRevision := modRevision(tagsKey)
	firstHostMetadataRevision := modRevision(hostMetadataKey)

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, heartbeat(time.Second, map[string]string{"zone": "ny51"}, map[string]string{"version": "1"})))
	assert.Equal(t, firstTagsRevision, modRevision(tagsKey), "unchanged tags must not be rewritten")
	assert.Equal(t, firstHostMetadataRevision, modRevision(hostMetadataKey), "unchanged host metadata must not be rewritten")

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, heartbeat(2*time.Second, map[string]string{"zone": "ny52"}, map[string]string{"version": "2"})))
	changedTagsRevision := modRevision(tagsKey)
	assert.Greater(t, changedTagsRevision, firstTagsRevision, "changed tags must be rewritten")
	assert.Equal(t, firstHostMetadataRevision, modRevision(hostMetadataKey), "unchanged host metadata must not be rewritten")

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, heartbeat(3*time.Second, nil, map[string]string{"version": "2"})))
	assert.Equal(t, changedTagsRevision, modRevision(tagsKey), "a heartbeat without tags must leave the stored tags untouched")

	executorState, err := executorStore.GetExecutorState(ctx, tc.Namespace, executorID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"zone": "ny52"}, executorState.Heartbeat.Tags)
}

func TestRecordHeartbeat_NoCompression(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)

	var etcdCfg struct {
		Endpoints   []string      `yaml:"endpoints"`
		DialTimeout time.Duration `yaml:"dialTimeout"`
		Prefix      string        `yaml:"prefix"`
		Compression string        `yaml:"compression"`
	}
	require.NoError(t, tc.SDConfig.Store.StorageParams.Decode(&etcdCfg))
	etcdCfg.Compression = "none"

	encodedCfg, err := yaml.Marshal(etcdCfg)
	require.NoError(t, err)

	var yamlNode *config.YamlNode
	require.NoError(t, yaml.Unmarshal(encodedCfg, &yamlNode))
	tc.SDConfig.Store.StorageParams = yamlNode
	tc.SDConfig.LeaderStore.StorageParams = yamlNode
	tc.Compression = "none"

	executorStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	executorID := "executor-no-compression"
	req := store.HeartbeatState{
		LastHeartbeat: time.Now().UTC(),
		Status:        types.ExecutorStatusACTIVE,
		ReportedShards: map[string]*types.ShardStatusReport{
			"shard-no-compression": {Status: types.ShardStatusREADY},
		},
	}

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, req))

	stateKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorStatusKey)
	require.NoError(t, err)
	reportedShardsKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorReportedShardsKey)
	require.NoError(t, err)

	// Without compression, the stored values are exactly the protobuf encoding.
	uncompressedEncoder, err := common.NewExecutorValueEncoder("none", common.EncodingProtobuf)
	require.NoError(t, err)
	wantStatus, err := uncompressedEncoder.EncodeExecutorStatus(req.Status)
	require.NoError(t, err)
	wantReportedShards, err := uncompressedEncoder.EncodeReportedShards(req.ReportedShards)
	require.NoError(t, err)

	stateResp, err := tc.Client.Get(ctx, stateKey)
	require.NoError(t, err)
	require.Equal(t, int64(1), stateResp.Count)
	assert.Equal(t, wantStatus, stateResp.Kvs[0].Value)

	reportedResp, err := tc.Client.Get(ctx, reportedShardsKey)
	require.NoError(t, err)
	require.Equal(t, int64(1), reportedResp.Count)
	assert.Equal(t, wantReportedShards, reportedResp.Kvs[0].Value)
}

// The store reads the encoding from dynamic config on every write, so changing it takes
// effect without a restart.
func TestRecordHeartbeatEncodingFollowsDynamicConfig(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	writeAsProtobuf := true
	executorStore.cfg.WriteExecutorValuesAsProtobuf = func(...dynamicproperties.FilterOption) bool { return writeAsProtobuf }

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	executorID := "executor-encoding"
	status := types.ExecutorStatusACTIVE
	statusKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorStatusKey)

	tests := []struct {
		name            string
		writeAsProtobuf bool
		wantEncoding    common.Encoding
	}{
		{name: "protobuf when enabled", writeAsProtobuf: true, wantEncoding: common.EncodingProtobuf},
		{name: "json when disabled", writeAsProtobuf: false, wantEncoding: common.EncodingJSON},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeAsProtobuf = tt.writeAsProtobuf

			err := executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, store.HeartbeatState{Status: status})
			require.NoError(t, err)

			wantEncoder, err := common.NewExecutorValueEncoder(tc.Compression, tt.wantEncoding)
			require.NoError(t, err)
			wantStatus, err := wantEncoder.EncodeExecutorStatus(status)
			require.NoError(t, err)

			resp, err := tc.Client.Get(ctx, statusKey)
			require.NoError(t, err)
			require.Len(t, resp.Kvs, 1)
			assert.Equal(t, wantStatus, resp.Kvs[0].Value)
		})
	}
}

func TestRecordShardStatisticsWritesPreparedStatistics(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	executorID := "executor-shard-stats"
	shardID := "shard-with-load"
	// Protobuf stores loads as float32 and timestamps in milliseconds, so these values
	// are read back unchanged.
	preparedSmoothedLoad := 45.5
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC).Add(123 * time.Millisecond)

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	assignShardForTest(ctx, t, executorStore, tc.Namespace, shardID, executorID)
	executorState, err := executorStore.GetExecutorState(ctx, tc.Namespace, executorID)
	require.NoError(t, err)
	assignedState := executorState.Assignment
	require.NotNil(t, assignedState)

	preparedStats := map[string]store.ShardStatistics{
		shardID: {
			SmoothedLoad:   preparedSmoothedLoad,
			LastUpdateTime: now,
			LastMoveTime:   now.Add(-time.Minute),
		},
	}
	err = executorStore.RecordShardStatistics(ctx, tc.Namespace, executorID, assignedState.ModRevision, preparedStats)
	require.NoError(t, err)

	executorState, err = executorStore.GetExecutorState(ctx, tc.Namespace, executorID)
	require.NoError(t, err)
	assert.Equal(t, preparedStats, executorState.Statistics)
}

func TestRecordShardStatisticsReturnsConflictForStaleAssignment(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	executorID := "executor-stale-snapshot"
	shardID := "shard-with-stats"
	initialSmoothedLoad := 10.0
	staleSmoothedLoad := 1000.0

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	assignShardForTest(ctx, t, executorStore, tc.Namespace, shardID, executorID)
	executorState, err := executorStore.GetExecutorState(ctx, tc.Namespace, executorID)
	require.NoError(t, err)
	staleAssignedState := executorState.Assignment
	require.NotNil(t, staleAssignedState)

	initialStats := map[string]store.ShardStatistics{shardID: {SmoothedLoad: initialSmoothedLoad}}
	err = executorStore.RecordShardStatistics(ctx, tc.Namespace, executorID, staleAssignedState.ModRevision, initialStats)
	require.NoError(t, err)

	// Changing this executor's assignment invalidates staleAssignedState.ModRevision.
	assignShardForTest(ctx, t, executorStore, tc.Namespace, "new-shard", executorID)
	staleStats := map[string]store.ShardStatistics{shardID: {SmoothedLoad: staleSmoothedLoad}}
	err = executorStore.RecordShardStatistics(ctx, tc.Namespace, executorID, staleAssignedState.ModRevision, staleStats)
	require.ErrorIs(t, err, store.ErrVersionConflict)

	executorState, err = executorStore.GetExecutorState(ctx, tc.Namespace, executorID)
	require.NoError(t, err)
	assert.Equal(t, initialStats, executorState.Statistics)
}

func TestGetExecutorState(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()

	executorID := "executor-get"
	req := store.HeartbeatState{
		Status:        types.ExecutorStatusDRAINING,
		LastHeartbeat: now,
	}

	// 1. Record a heartbeat
	err := executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, req)
	require.NoError(t, err)

	// Assign shards to one executor
	assignState := map[string]store.AssignedState{
		executorID: {
			AssignedShards: map[string]*types.ShardAssignment{
				"shard-1": {Status: types.AssignmentStatusREADY},
			},
		},
	}
	require.NoError(t, executorStore.AssignShards(ctx, tc.Namespace, store.AssignShardsRequest{
		ShardAssignments: assignState,
	}, store.NopGuard()))

	// 2. Get the heartbeat back
	executorState, err := executorStore.GetExecutorState(ctx, tc.Namespace, executorID)
	require.NoError(t, err)
	require.NotNil(t, executorState.Heartbeat)

	// 3. Verify the state
	assert.Equal(t, types.ExecutorStatusDRAINING, executorState.Heartbeat.Status)
	assert.Equal(t, now, executorState.Heartbeat.LastHeartbeat)
	require.NotNil(t, executorState.Assignment.AssignedShards)
	assert.Equal(t, map[string]*types.ShardAssignment{
		"shard-1": {Status: types.AssignmentStatusREADY, Epoch: executorState.Assignment.ModRevision},
	}, executorState.Assignment.AssignedShards)
	assert.Empty(t, executorState.Statistics)

	// 4. Test getting a non-existent executor
	_, err = executorStore.GetExecutorState(ctx, tc.Namespace, "executor-non-existent")
	require.Error(t, err)
	assert.ErrorIs(t, err, store.ErrExecutorNotFound)
}

// TestGetState verifies that the store can accurately retrieve the state of all executors.
func TestGetState(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	executorID1 := "exec-TestGetState-1"
	executorID2 := "exec-TestGetState-2"
	shardID1 := "shard-1"
	shardID2 := "shard-2"

	// Setup: Record heartbeats and assign shards.
	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID1, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID2, store.HeartbeatState{Status: types.ExecutorStatusDRAINING}))
	require.NoError(t, executorStore.AssignShards(ctx, tc.Namespace, store.AssignShardsRequest{
		ShardAssignments: map[string]store.AssignedState{
			executorID1: {AssignedShards: map[string]*types.ShardAssignment{shardID1: {}}},
			executorID2: {AssignedShards: map[string]*types.ShardAssignment{shardID2: {}}},
		},
	}, store.NopGuard()))
	storedRange := &store.RangeAssignment{
		ID:         "range-1",
		Range:      mustFinalRange(t, []byte{0, 0, 0, 0, 0, 0, 0, 0}),
		ExecutorID: executorID1,
		Status:     types.AssignmentStatusREADY,
	}
	putRangeFixture(t, tc, storedRange)
	// A malformed range must not fail the leader's read for the whole namespace.
	_, err := tc.Client.Put(ctx, etcdkeys.BuildRangeKey(tc.EtcdPrefix, tc.Namespace, "range-2"), "not-json")
	require.NoError(t, err)

	// Action: Get the state.
	namespaceState, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, []*store.RangeAssignment{storedRange}, namespaceState.Ranges)

	// Verification:
	// Check Executors
	require.Len(t, namespaceState.Executors, 2, "Should retrieve two heartbeat states")
	assert.Equal(t, types.ExecutorStatusACTIVE, namespaceState.Executors[executorID1].Status)
	assert.Equal(t, types.ExecutorStatusDRAINING, namespaceState.Executors[executorID2].Status)

	// Check ShardAssignments (from executor records)
	require.Len(t, namespaceState.ShardAssignments, 2, "Should retrieve two assignment states")
	assert.Contains(t, namespaceState.ShardAssignments[executorID1].AssignedShards, shardID1)
	assert.Contains(t, namespaceState.ShardAssignments[executorID2].AssignedShards, shardID2)
}

// The assignment read covers two etcd ranges, and the drained set comes from the second
// one, so a test that only checks assignments would not notice it going missing.
func TestGetAssignmentState(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	assignedID := "exec-TestGetAssignmentState-assigned"
	heartbeatOnlyID := "exec-TestGetAssignmentState-heartbeat-only"

	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, assignedID, store.HeartbeatState{
		Status:   types.ExecutorStatusACTIVE,
		Metadata: map[string]string{"hostname": "host-1"},
	}))
	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, heartbeatOnlyID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	require.NoError(t, executorStore.AssignShards(ctx, tc.Namespace, store.AssignShardsRequest{
		ShardAssignments: map[string]store.AssignedState{
			assignedID: {AssignedShards: map[string]*types.ShardAssignment{"shard-1": {}}},
		},
	}, store.NopGuard()))
	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-2"}))
	cover := &store.RangeAssignment{
		ID:         "range-1",
		Range:      mustFinalRange(t, []byte{0, 0, 0, 0, 0, 0, 0, 0}),
		ExecutorID: assignedID,
		Status:     types.AssignmentStatusREADY,
	}
	putRangeFixture(t, tc, cover)
	// A malformed range is dropped rather than failing the read for the whole namespace.
	_, err := tc.Client.Put(ctx, etcdkeys.BuildRangeKey(tc.EtcdPrefix, tc.Namespace, "range-2"), "not-json")
	require.NoError(t, err)

	state, err := executorStore.GetAssignmentState(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, []*store.RangeAssignment{cover}, state.Ranges)

	// An executor holding nothing still has to be visible, or the cache cannot resolve it.
	require.Len(t, state.ExecutorMetadata, 2)
	assert.Equal(t, map[string]string{"hostname": "host-1"}, state.ExecutorMetadata[assignedID])

	require.Len(t, state.ShardAssignments, 1)
	assert.Contains(t, state.ShardAssignments[assignedID].AssignedShards, "shard-1")

	assert.Contains(t, state.DrainedShards, "shard-2")
	assert.NotZero(t, state.Revision)
}

// Values written as JSON and as protobuf can sit side by side in one namespace while
// writes move from one encoding to the other, so the reads must accept both.
func TestReadsJSONAndProtobufValues(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	jsonStore := createStore(t, tc)
	jsonStore.cfg.WriteExecutorValuesAsProtobuf = dynamicproperties.GetBoolPropertyFn(false)
	protobufStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Protobuf stores milliseconds and float32, so these values survive both encodings.
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC).Add(123 * time.Millisecond)
	shardLoad := 412.5

	writers := map[string]*executorStoreImpl{
		"exec-json":     jsonStore,
		"exec-protobuf": protobufStore,
	}

	for executorID, writer := range writers {
		shardID := "shard-" + executorID

		heartbeat := store.HeartbeatState{
			LastHeartbeat: now,
			Status:        types.ExecutorStatusACTIVE,
			ReportedShards: map[string]*types.ShardStatusReport{
				shardID: {Status: types.ShardStatusREADY, ShardLoad: shardLoad},
			},
		}
		err := writer.RecordHeartbeat(ctx, tc.Namespace, executorID, heartbeat)
		require.NoError(t, err)

		assignment := store.AssignShardsRequest{
			ShardAssignments: map[string]store.AssignedState{
				executorID: {
					AssignedShards: map[string]*types.ShardAssignment{shardID: {Status: types.AssignmentStatusREADY}},
					LastUpdated:    now,
				},
			},
		}
		err = writer.AssignShards(ctx, tc.Namespace, assignment, store.NopGuard())
		require.NoError(t, err)

		executorState, err := writer.GetExecutorState(ctx, tc.Namespace, executorID)
		require.NoError(t, err)
		require.NotNil(t, executorState.Assignment)

		statistics := map[string]store.ShardStatistics{
			shardID: {SmoothedLoad: shardLoad, LastUpdateTime: now, LastMoveTime: now},
		}
		err = writer.RecordShardStatistics(ctx, tc.Namespace, executorID, executorState.Assignment.ModRevision, statistics)
		require.NoError(t, err)
	}

	namespaceState, err := jsonStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	assignmentState, err := jsonStore.GetAssignmentState(ctx, tc.Namespace)
	require.NoError(t, err)

	for executorID := range writers {
		t.Run(executorID, func(t *testing.T) {
			shardID := "shard-" + executorID
			assignedState := namespaceState.ShardAssignments[executorID]
			wantAssignedShards := map[string]*types.ShardAssignment{
				shardID: {Status: types.AssignmentStatusREADY, Epoch: assignedState.ModRevision},
			}

			heartbeat := namespaceState.Executors[executorID]
			assert.Equal(t, types.ExecutorStatusACTIVE, heartbeat.Status)
			assert.Equal(t, map[string]*types.ShardStatusReport{
				shardID: {Status: types.ShardStatusREADY, ShardLoad: shardLoad},
			}, heartbeat.ReportedShards)

			assert.Equal(t, wantAssignedShards, assignedState.AssignedShards)
			assert.Equal(t, now, assignedState.LastUpdated)

			assert.Equal(t, store.ShardStatistics{
				SmoothedLoad:   shardLoad,
				LastUpdateTime: now,
				LastMoveTime:   now,
			}, namespaceState.ShardStats[shardID])

			assert.Equal(t, wantAssignedShards, assignmentState.ShardAssignments[executorID].AssignedShards)
		})
	}
}

func TestAssignmentRevision(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	executorID := "exec-TestAssignmentRevision"
	heartbeat := func(metadata map[string]string) func() error {
		return func() error {
			return executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE, Metadata: metadata})
		}
	}
	// Steps run in order against one namespace, each comparing with the previous revision.
	steps := []struct {
		name  string
		write func() error
		moves bool
	}{
		{
			name: "assign shards",
			write: func() error {
				return executorStore.AssignShards(ctx, tc.Namespace, store.AssignShardsRequest{
					ShardAssignments: map[string]store.AssignedState{
						executorID: {AssignedShards: map[string]*types.ShardAssignment{"shard-1": {}}},
					},
				}, store.NopGuard())
			},
			moves: true,
		},
		{name: "heartbeat without metadata", write: heartbeat(nil), moves: false},
		{name: "heartbeat with new metadata", write: heartbeat(map[string]string{"addr": "a"}), moves: true},
		{name: "heartbeat with unchanged metadata", write: heartbeat(map[string]string{"addr": "a"}), moves: false},
		{name: "heartbeat with changed metadata", write: heartbeat(map[string]string{"addr": "b"}), moves: true},
		{
			name: "drain shard",
			write: func() error {
				return executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-2"})
			},
			moves: true,
		},
		{
			name: "undrain shard",
			write: func() error {
				removed, err := executorStore.UndrainShards(ctx, tc.Namespace, []string{"shard-2"})
				assert.Equal(t, []string{"shard-2"}, removed)
				return err
			},
			moves: true,
		},
		{
			name: "delete executor",
			write: func() error {
				return executorStore.DeleteExecutors(ctx, tc.Namespace, []string{executorID}, store.NopGuard())
			},
			moves: true,
		},
		{
			name: "reset namespace",
			write: func() error {
				_, err := executorStore.ResetNamespace(ctx, tc.Namespace)
				return err
			},
			moves: true,
		},
	}

	var previous int64
	for _, step := range steps {
		require.NoError(t, step.write(), step.name)
		state, err := executorStore.GetAssignmentState(ctx, tc.Namespace)
		require.NoError(t, err, step.name)
		assert.Equal(t, step.moves, state.AssignmentRevision > previous, step.name)
		previous = state.AssignmentRevision
	}
}

func TestShardEpoch(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	leader := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const shardID = "shard-1"
	epochOf := func(s *executorStoreImpl, executorID string) int64 {
		state, err := s.GetAssignmentState(ctx, tc.Namespace)
		require.NoError(t, err)
		require.Contains(t, state.ShardAssignments[executorID].AssignedShards, shardID)
		return state.ShardAssignments[executorID].AssignedShards[shardID].Epoch
	}
	assign := func(s *executorStoreImpl, request store.AssignShardsRequest) {
		require.NoError(t, s.AssignShards(ctx, tc.Namespace, request, store.NopGuard()))
	}
	// owns gives the shard to an executor; kept rewrites it with the epoch it already has.
	owns := func() map[string]*types.ShardAssignment {
		return map[string]*types.ShardAssignment{shardID: {Status: types.AssignmentStatusREADY}}
	}
	kept := func(epoch int64) map[string]*types.ShardAssignment {
		return map[string]*types.ShardAssignment{shardID: {Status: types.AssignmentStatusREADY, Epoch: epoch}}
	}

	// Steps run in order against one namespace, each comparing with the previous epoch.
	steps := []struct {
		name  string
		write func(previous int64) (owner string)
		moves bool
	}{
		{
			name: "first assignment",
			write: func(int64) string {
				assign(leader, store.AssignShardsRequest{ShardAssignments: map[string]store.AssignedState{"exec-a": {AssignedShards: owns()}}})
				return "exec-a"
			},
			moves: true,
		},
		{
			name: "owner rewritten with another shard",
			write: func(previous int64) string {
				shards := kept(previous)
				shards["shard-2"] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
				assign(leader, store.AssignShardsRequest{ShardAssignments: map[string]store.AssignedState{"exec-a": {AssignedShards: shards}}})
				return "exec-a"
			},
			moves: false,
		},
		{
			name: "handover",
			write: func(int64) string {
				assign(leader, store.AssignShardsRequest{ShardAssignments: map[string]store.AssignedState{
					"exec-a": {AssignedShards: map[string]*types.ShardAssignment{}},
					"exec-b": {AssignedShards: owns()},
				}})
				return "exec-b"
			},
			moves: true,
		},
		{
			name: "return to previous owner under a new leader",
			write: func(int64) string {
				leader = createStore(t, tc)
				assign(leader, store.AssignShardsRequest{ShardAssignments: map[string]store.AssignedState{
					"exec-a": {AssignedShards: owns()},
					"exec-b": {AssignedShards: map[string]*types.ShardAssignment{}},
				}})
				return "exec-a"
			},
			moves: true,
		},
		{
			name: "owner removed",
			write: func(int64) string {
				assign(leader, store.AssignShardsRequest{
					ShardAssignments:  map[string]store.AssignedState{"exec-c": {AssignedShards: owns()}},
					ExecutorsToDelete: []string{"exec-a"},
				})
				return "exec-c"
			},
			moves: true,
		},
		{
			name: "namespace reset",
			write: func(int64) string {
				_, err := leader.ResetNamespace(ctx, tc.Namespace)
				require.NoError(t, err)
				assign(leader, store.AssignShardsRequest{ShardAssignments: map[string]store.AssignedState{"exec-a": {AssignedShards: owns()}}})
				return "exec-a"
			},
			moves: true,
		},
	}

	var previous int64
	for _, step := range steps {
		owner := step.write(previous)
		epoch := epochOf(leader, owner)
		if step.moves {
			assert.Greater(t, epoch, previous, step.name)
		} else {
			assert.Equal(t, previous, epoch, step.name)
		}
		previous = epoch
	}
}

func TestGetStateRecordsETCDRoundTripLatencyOnError(t *testing.T) {
	namespace := "test_namespace"
	histogramName := "test.shard_distributor_store_get_state_etcd_round_trip_latency+namespace=test_namespace,operation=StoreGetState"
	roundTripTime := 50 * time.Millisecond
	ctrl := gomock.NewController(t)
	mockClient := etcdclient.NewMockClient(ctrl)
	timeSource := clock.NewMockedTimeSource()
	testScope := tally.NewTestScope("test", nil)
	metricsClient := metrics.NewClient(testScope, metrics.ShardDistributor, metrics.MigrationConfig{})

	txn := &trackingTxn{
		commitFn: func(_ int) (*clientv3.TxnResponse, error) {
			timeSource.Advance(roundTripTime)
			return nil, assert.AnError
		},
	}
	mockClient.EXPECT().Txn(gomock.Any()).Return(txn)

	executorStore := &executorStoreImpl{
		client:        mockClient,
		prefix:        "test-prefix",
		timeSource:    timeSource,
		metricsClient: metricsClient,
	}

	state, err := executorStore.GetState(context.Background(), namespace)
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, state)

	histograms := testScope.Snapshot().Histograms()
	require.Contains(t, histograms, histogramName)
	bucketCounts := histograms[histogramName].Durations()
	// We assert that the simulated 50 ms duration landed in the expected bucket.
	assert.Equal(t, int64(1), bucketCounts[roundTripTime])
}

func TestNamespaceReadsRecordParseLatency(t *testing.T) {
	tests := []struct {
		name      string
		operation string
		read      func(executorStore *executorStoreImpl, namespace string) error
	}{
		{
			name:      "GetState",
			operation: "StoreGetState",
			read: func(executorStore *executorStoreImpl, namespace string) error {
				_, err := executorStore.GetState(context.Background(), namespace)
				return err
			},
		},
		{
			name:      "GetAssignmentState",
			operation: "StoreGetAssignmentState",
			read: func(executorStore *executorStoreImpl, namespace string) error {
				_, err := executorStore.GetAssignmentState(context.Background(), namespace)
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			namespace := "test_namespace"
			histogramName := "test.shard_distributor_store_parse_latency+namespace=test_namespace,operation=" + tt.operation
			ctrl := gomock.NewController(t)
			mockClient := etcdclient.NewMockClient(ctrl)
			timeSource := clock.NewMockedTimeSource()
			testScope := tally.NewTestScope("test", nil)
			metricsClient := metrics.NewClient(testScope, metrics.ShardDistributor, metrics.MigrationConfig{})

			txn := &trackingTxn{
				commitFn: func(numOps int) (*clientv3.TxnResponse, error) {
					timeSource.Advance(50 * time.Millisecond)
					return emptyTxnResponse(numOps), nil
				},
			}
			mockClient.EXPECT().Txn(gomock.Any()).Return(txn)

			executorStore := &executorStoreImpl{
				client:        mockClient,
				prefix:        "test-prefix",
				timeSource:    timeSource,
				metricsClient: metricsClient,
			}

			err := tt.read(executorStore, namespace)
			require.NoError(t, err)

			histograms := testScope.Snapshot().Histograms()
			require.Contains(t, histograms, histogramName)
			durations := histograms[histogramName].Durations()
			assert.Equal(t, int64(1), durations[0], "parse latency should exclude the etcd round trip")
		})
	}
}

func emptyTxnResponse(numOps int) *clientv3.TxnResponse {
	responses := make([]*etcdserverpb.ResponseOp, 0, numOps)
	for range numOps {
		responses = append(responses, &etcdserverpb.ResponseOp{
			Response: &etcdserverpb.ResponseOp_ResponseRange{ResponseRange: &etcdserverpb.RangeResponse{}},
		})
	}
	return &clientv3.TxnResponse{
		Header:    &etcdserverpb.ResponseHeader{},
		Responses: responses,
	}
}

func TestAssignShards(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	keptExecutorID := "exec-kept"
	deletedExecutorID := "exec-deleted"

	t.Run("writes assignments and deletes executors", func(t *testing.T) {
		tc := testhelper.SetupStoreTestCluster(t)
		executorStore := createStore(t, tc)
		recordHeartbeats(ctx, t, executorStore, tc.Namespace, keptExecutorID, deletedExecutorID)
		assignShardForTest(ctx, t, executorStore, tc.Namespace, "shard-1", deletedExecutorID)

		request := store.AssignShardsRequest{
			ShardAssignments: map[string]store.AssignedState{
				keptExecutorID: {AssignedShards: map[string]*types.ShardAssignment{"shard-1": {}}},
			},
			ExecutorsToDelete: []string{deletedExecutorID},
		}
		err := executorStore.AssignShards(ctx, tc.Namespace, request, store.NopGuard())
		require.NoError(t, err)

		state, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)
		assert.Contains(t, state.ShardAssignments[keptExecutorID].AssignedShards, "shard-1")
		assert.NotContains(t, state.ShardAssignments, deletedExecutorID)
		assert.NotContains(t, state.Executors, deletedExecutorID)
	})

	t.Run("overwrites the stored assignment", func(t *testing.T) {
		tc := testhelper.SetupStoreTestCluster(t)
		executorStore := createStore(t, tc)
		recordHeartbeats(ctx, t, executorStore, tc.Namespace, keptExecutorID)
		assignShardForTest(ctx, t, executorStore, tc.Namespace, "shard-1", keptExecutorID)

		request := store.AssignShardsRequest{
			ShardAssignments: map[string]store.AssignedState{
				keptExecutorID: {AssignedShards: map[string]*types.ShardAssignment{"shard-2": {}}},
			},
		}
		err := executorStore.AssignShards(ctx, tc.Namespace, request, store.NopGuard())
		require.NoError(t, err)

		state, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)
		assignedShards := slices.Collect(maps.Keys(state.ShardAssignments[keptExecutorID].AssignedShards))
		assert.Equal(t, []string{"shard-2"}, assignedShards)
	})

	t.Run("empty request writes nothing", func(t *testing.T) {
		tc := testhelper.SetupStoreTestCluster(t)
		executorStore := createStore(t, tc)
		recordHeartbeats(ctx, t, executorStore, tc.Namespace, keptExecutorID)

		stateBefore, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)

		err = executorStore.AssignShards(ctx, tc.Namespace, store.AssignShardsRequest{}, store.NopGuard())
		require.NoError(t, err)

		stateAfter, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)
		assert.Equal(t, stateBefore.AssignmentRevision, stateAfter.AssignmentRevision)
		assert.Equal(t, stateBefore.ShardAssignments, stateAfter.ShardAssignments)
	})
}

func TestAssignShardsTxnLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("writes as many executors as the limit in one transaction", func(t *testing.T) {
		tc := testhelper.SetupStoreTestCluster(t)
		executorStore := createStore(t, tc)

		maxExecutors := executorStore.MaxAssignShardsExecutors()
		numDeletedExecutors := 20
		numAssignedExecutors := maxExecutors - numDeletedExecutors

		assignments := assignmentsForExecutors(numAssignedExecutors)
		deletedExecutorIDs := make([]string, 0, numDeletedExecutors)
		for i := range numDeletedExecutors {
			deletedExecutorIDs = append(deletedExecutorIDs, fmt.Sprintf("exec-deleted-%03d", i))
		}
		recordHeartbeats(ctx, t, executorStore, tc.Namespace, deletedExecutorIDs...)

		request := store.AssignShardsRequest{
			ShardAssignments:  assignments,
			ExecutorsToDelete: deletedExecutorIDs,
		}
		err := executorStore.AssignShards(ctx, tc.Namespace, request, store.NopGuard())
		require.NoError(t, err)

		state, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)
		require.Len(t, state.ShardAssignments, numAssignedExecutors)
		for executorID, assignedState := range assignments {
			storedShards := slices.Collect(maps.Keys(state.ShardAssignments[executorID].AssignedShards))
			expectedShards := slices.Collect(maps.Keys(assignedState.AssignedShards))
			assert.Equal(t, expectedShards, storedShards, "executor %s", executorID)
		}
		for _, executorID := range deletedExecutorIDs {
			assert.NotContains(t, state.Executors, executorID)
		}
	})

	t.Run("rejects more executors than the limit and writes nothing", func(t *testing.T) {
		tc := testhelper.SetupStoreTestCluster(t)
		executorStore := createStore(t, tc)
		recordHeartbeats(ctx, t, executorStore, tc.Namespace, "exec-existing")

		numAssignedExecutors := executorStore.MaxAssignShardsExecutors() + 1
		request := store.AssignShardsRequest{
			ShardAssignments: assignmentsForExecutors(numAssignedExecutors),
		}

		stateBefore, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)

		err = executorStore.AssignShards(ctx, tc.Namespace, request, store.NopGuard())
		require.ErrorIs(t, err, store.ErrTooManyAssignmentChanges)

		stateAfter, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)
		assert.Equal(t, stateBefore.AssignmentRevision, stateAfter.AssignmentRevision, "a rejected request should not write anything")
		assert.Equal(t, stateBefore.ShardAssignments, stateAfter.ShardAssignments)
	})
}

// TestGuardedOperations verifies that AssignShards and DeleteExecutors respect the leader guard.
func TestGuardedOperations(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	namespace := "test-guarded-ns"
	executorID := "exec-to-delete"

	// 1. Create two potential leaders
	leaderCfg, err := etcdclient.NewLeaderStoreConfig(tc.SDConfig)
	require.NoError(t, err)
	elector, err := leaderstore.NewLeaderStore(leaderstore.StoreParams{Client: tc.Client, Cfg: leaderCfg, Logger: testlogger.New(t)})
	require.NoError(t, err)
	election1, err := elector.CreateElection(ctx, namespace)
	require.NoError(t, err)
	election2, err := elector.CreateElection(ctx, namespace)
	require.NoError(t, err)
	defer func() { _ = election2.Resign(ctx) }()

	// 2. First node becomes leader
	_, err = election1.Campaign(ctx, "host-1")
	require.NoError(t, err)
	validGuard := election1.Guard()

	// 3. Use the valid guard to assign shards - should succeed
	assignState := map[string]store.AssignedState{"exec-1": {}}
	err = executorStore.AssignShards(ctx, tc.Namespace, store.AssignShardsRequest{ShardAssignments: assignState}, validGuard)
	require.NoError(t, err, "Assigning shards with a valid leader guard should succeed")

	// 4. First node resigns, second node becomes leader
	require.NoError(t, election1.Resign(ctx))
	_, err = election2.Campaign(ctx, "host-2")
	require.NoError(t, err)

	// 5. Use the now-invalid guard from the first leader - should fail
	err = executorStore.AssignShards(ctx, tc.Namespace, store.AssignShardsRequest{ShardAssignments: assignState}, validGuard)
	require.ErrorIs(t, err, store.ErrVersionConflict, "Assigning shards with a stale leader guard should fail")

	// 6. Use the NopGuard to delete an executor - should succeed
	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	err = executorStore.DeleteExecutors(ctx, tc.Namespace, []string{executorID}, store.NopGuard())
	require.NoError(t, err, "Deleting an executor without a guard should succeed")

	// Verify deletion
	newState, err := executorStore.GetState(ctx, namespace)
	require.NoError(t, err)
	_, ok := newState.ShardAssignments[executorID]
	require.False(t, ok, "Executor should have been deleted")
}

func TestDeleteExecutors_Empty(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := executorStore.DeleteExecutors(ctx, tc.Namespace, []string{}, store.NopGuard())
	require.NoError(t, err)
}

// TestDeleteExecutors covers various scenarios for the DeleteExecutors method.
func TestDeleteExecutors(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Setup: Create two active executors for the tests.
	executorID1 := "executor-to-delete-1"
	executorID2 := "executor-to-delete-2"
	survivingExecutorID := "executor-survivor"
	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID1, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorID2, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, survivingExecutorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))

	t.Run("SucceedsForNonExistentExecutor", func(t *testing.T) {
		// Action: Delete a non-existent executor.
		err := executorStore.DeleteExecutors(ctx, tc.Namespace, []string{"non-existent-executor"}, store.NopGuard())
		// Verification: Should not return an error.
		require.NoError(t, err)
	})

	t.Run("DeletesMultipleExecutors", func(t *testing.T) {
		// Setup: Create and assign shards to multiple executors.
		execToDelete1 := "multi-delete-1"
		execToDelete2 := "multi-delete-2"
		execToKeep := "multi-keep-1"
		shardOfDeletedExecutor1 := "multi-shard-1"
		shardOfDeletedExecutor2 := "multi-shard-2"
		shardOfSurvivingExecutor := "multi-shard-keep"

		require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, execToDelete1, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
		require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, execToDelete2, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
		require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, execToKeep, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))

		assignShardForTest(ctx, t, executorStore, tc.Namespace, shardOfDeletedExecutor1, execToDelete1)
		assignShardForTest(ctx, t, executorStore, tc.Namespace, shardOfDeletedExecutor2, execToDelete2)
		assignShardForTest(ctx, t, executorStore, tc.Namespace, shardOfSurvivingExecutor, execToKeep)

		// Action: Delete two of the three executors in one call.
		err := executorStore.DeleteExecutors(ctx, tc.Namespace, []string{execToDelete1, execToDelete2}, store.NopGuard())
		require.NoError(t, err)

		// Verification:
		// 1. Check deleted executors are gone.
		_, err = executorStore.GetExecutorState(ctx, tc.Namespace, execToDelete1)
		assert.ErrorIs(t, err, store.ErrExecutorNotFound, "Executor 1 should be gone")

		_, err = executorStore.GetExecutorState(ctx, tc.Namespace, execToDelete2)
		assert.ErrorIs(t, err, store.ErrExecutorNotFound, "Executor 2 should be gone")

		// 2. Check that the surviving executor remain.
		_, err = executorStore.GetExecutorState(ctx, tc.Namespace, execToKeep)
		assert.NoError(t, err, "Surviving executor should still exist")
	})
}

func TestParseExecutorKey_Errors(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)

	_, _, err := etcdkeys.ParseExecutorKey(tc.EtcdPrefix, tc.Namespace, "/wrong/prefix/exec/heartbeat")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not have expected prefix")

	key := etcdkeys.BuildExecutorsPrefix(tc.EtcdPrefix, tc.Namespace) + "too/many/parts"
	_, _, err = etcdkeys.ParseExecutorKey(tc.EtcdPrefix, tc.Namespace, key)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected key format")
}

func TestRecordShardStatisticsBatch(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	firstExecutorID := "executor-1"
	secondExecutorID := "executor-2"
	// Protobuf stores timestamps in milliseconds, so this time is read back unchanged.
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC).Add(123 * time.Millisecond)

	// 1. Register the executors whose statistics will be recorded.
	err := executorStore.RecordHeartbeat(ctx, tc.Namespace, firstExecutorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE})
	require.NoError(t, err)
	err = executorStore.RecordHeartbeat(ctx, tc.Namespace, secondExecutorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE})
	require.NoError(t, err)

	// 2. Build the complete statistics maps. The store persists these values without
	// interpreting why a shard appears under a particular executor.
	firstStatistics := map[string]store.ShardStatistics{
		"shard-1": {SmoothedLoad: 3},
	}
	secondStatistics := map[string]store.ShardStatistics{
		"shard-2": {
			SmoothedLoad:   12.5,
			LastUpdateTime: now.Add(-time.Minute),
			LastMoveTime:   now,
		},
		"shard-3": {SmoothedLoad: 7},
	}
	updates := []store.ExecutorShardStatistics{
		{ExecutorID: firstExecutorID, Statistics: firstStatistics},
		{ExecutorID: secondExecutorID, Statistics: secondStatistics},
	}

	// 3. Record both executor maps in one batch.
	err = executorStore.RecordShardStatisticsBatch(ctx, tc.Namespace, updates)
	require.NoError(t, err)

	// 4. Verify each complete map was persisted unchanged.
	firstExecutorState, err := executorStore.GetExecutorState(ctx, tc.Namespace, firstExecutorID)
	require.NoError(t, err)
	assert.Equal(t, firstStatistics, firstExecutorState.Statistics)

	secondExecutorState, err := executorStore.GetExecutorState(ctx, tc.Namespace, secondExecutorID)
	require.NoError(t, err)
	assert.Equal(t, secondStatistics, secondExecutorState.Statistics)
}

// TestGetShardStatisticsForMissingShard verifies GetState does not report statistics for unknown shards.
func TestGetShardStatisticsForMissingShard(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// No metrics are written; GetState should not contain unknown shard
	st, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.NotContains(t, st.ShardStats, "unknown")
}

// TestDeleteShardStatsDeletesAllStats verifies that shard statistics are correctly deleted.
func TestDeleteShardStatsDeletesAllStats(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	setLoadBalancingMode(executorStore, config.LoadBalancingModeGREEDY)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	totalShardStats := 135 // number of stats to add and make stale
	shardIDs := make([]string, 0, totalShardStats)
	executorID := "exec-delete-stats"

	// ensure executor exists
	ctxHeartbeat, cancelHb := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelHb()
	require.NoError(t, executorStore.RecordHeartbeat(ctxHeartbeat, tc.Namespace, executorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))

	// Create stale stats
	executorStats := make(map[string]etcdtypes.ShardStatistics)
	for i := 0; i < totalShardStats; i++ {
		shardID := "stale-stats-" + strconv.Itoa(i)
		shardIDs = append(shardIDs, shardID)

		stats := store.ShardStatistics{
			SmoothedLoad:   float64(i),
			LastUpdateTime: time.Unix(int64(i), 0).UTC(),
			LastMoveTime:   time.Unix(int64(i), 0).UTC(),
		}
		executorStats[shardID] = *etcdtypes.FromShardStatistics(&stats)
	}

	statsKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, etcdkeys.ExecutorShardStatisticsKey)
	payload, err := json.Marshal(executorStats)
	require.NoError(t, err)
	writer, err := common.NewRecordWriter(tc.Compression)
	require.NoError(t, err)
	compressedPayload, err := writer.Write(payload)
	require.NoError(t, err)
	_, err = tc.Client.Put(ctx, statsKey, string(compressedPayload))
	require.NoError(t, err)

	require.NoError(t, executorStore.DeleteShardStats(ctx, tc.Namespace, shardIDs, store.NopGuard()))

	nsState, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	// All stats should be deleted
	assert.Empty(t, nsState.ShardStats)
}

// --- Test Setup ---

func stringStatus(s types.ExecutorStatus) string {
	res, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(res)
}

func assignShardForTest(ctx context.Context, t *testing.T, executorStore *executorStoreImpl, namespace, shardID, executorID string) {
	t.Helper()

	namespaceState, err := executorStore.GetState(ctx, namespace)
	require.NoError(t, err)

	assignedState := namespaceState.ShardAssignments[executorID]
	if assignedState.AssignedShards == nil {
		assignedState.AssignedShards = make(map[string]*types.ShardAssignment)
	}
	assignedState.AssignedShards[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
	assignedState.LastUpdated = executorStore.timeSource.Now().UTC()

	request := store.AssignShardsRequest{
		ShardAssignments: map[string]store.AssignedState{executorID: assignedState},
	}
	err = executorStore.AssignShards(ctx, namespace, request, store.NopGuard())
	require.NoError(t, err)
}

func recordHeartbeats(ctx context.Context, t *testing.T, executorStore *executorStoreImpl, namespace string, executorIDs ...string) {
	t.Helper()

	for _, executorID := range executorIDs {
		require.NoError(t, executorStore.RecordHeartbeat(ctx, namespace, executorID, store.HeartbeatState{Status: types.ExecutorStatusACTIVE}))
	}
}

func setLoadBalancingMode(executorStore *executorStoreImpl, mode string) {
	if executorStore.cfg == nil {
		executorStore.cfg = &config.Config{}
	}
	executorStore.cfg.LoadBalancingMode = func(string) string { return mode }
}

// trackingTxn implements clientv3.Txn to record operations per batch for testing.
type trackingTxn struct {
	opsCount int
	commitFn func(numOps int) (*clientv3.TxnResponse, error)
}

func (t *trackingTxn) If(_ ...clientv3.Cmp) clientv3.Txn    { return t }
func (t *trackingTxn) Else(_ ...clientv3.Op) clientv3.Txn   { return t }
func (t *trackingTxn) Then(ops ...clientv3.Op) clientv3.Txn { t.opsCount += len(ops); return t }
func (t *trackingTxn) Commit() (*clientv3.TxnResponse, error) {
	return t.commitFn(t.opsCount)
}

func TestCommitInBatches_Batching(t *testing.T) {
	const testMaxTxnOps = 128
	const testMaxOpsPerBatch = testMaxTxnOps - guardOpOverhead

	tests := []struct {
		name            string
		numOps          int
		expectedBatches int
	}{
		{
			name:            "ZeroOps",
			numOps:          0,
			expectedBatches: 0,
		},
		{
			name:            "SingleOp",
			numOps:          1,
			expectedBatches: 1,
		},
		{
			name:            "BelowLimit",
			numOps:          50,
			expectedBatches: 1,
		},
		{
			name:            "ExactlyAtLimit",
			numOps:          testMaxOpsPerBatch,
			expectedBatches: 1,
		},
		{
			name:            "OneOverLimit",
			numOps:          testMaxOpsPerBatch + 1,
			expectedBatches: 2,
		},
		{
			name:            "ExactlyTwoBatches",
			numOps:          testMaxOpsPerBatch * 2,
			expectedBatches: 2,
		},
		{
			name:            "MultipleBatches",
			numOps:          testMaxOpsPerBatch*3 + 10,
			expectedBatches: 4,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockClient := etcdclient.NewMockClient(ctrl)

			var batchSizes []int

			ops := make([]clientv3.Op, tt.numOps)
			for i := range ops {
				ops[i] = clientv3.OpDelete(fmt.Sprintf("/test/key/%d", i))
			}

			for range tt.expectedBatches {
				txn := &trackingTxn{
					commitFn: func(numOps int) (*clientv3.TxnResponse, error) {
						batchSizes = append(batchSizes, numOps)
						return &clientv3.TxnResponse{Succeeded: true}, nil
					},
				}
				mockClient.EXPECT().Txn(gomock.Any()).Return(txn)
			}

			s := &executorStoreImpl{
				client: mockClient,
				cfg:    &config.Config{MaxEtcdTxnOps: dynamicproperties.GetIntPropertyFn(testMaxTxnOps)},
			}
			responses, err := s.commitInBatches(context.Background(), ops, store.NopGuard())
			require.NoError(t, err)
			assert.Len(t, responses, tt.expectedBatches, "one response per committed batch")

			require.Len(t, batchSizes, tt.expectedBatches)

			totalOps := 0
			for _, size := range batchSizes {
				assert.LessOrEqual(t, size, testMaxOpsPerBatch)
				totalOps += size
			}
			assert.Equal(t, tt.numOps, totalOps)
		})
	}
}

func TestCommitInBatches_CommitError_StopsEarly(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := etcdclient.NewMockClient(ctrl)

	commitCount := 0
	makeTxn := func(err error) *trackingTxn {
		return &trackingTxn{
			commitFn: func(numOps int) (*clientv3.TxnResponse, error) {
				commitCount++
				if err != nil {
					return nil, err
				}
				return &clientv3.TxnResponse{Succeeded: true}, nil
			},
		}
	}

	// Use a small limit so we get multiple batches with fewer ops
	const testMaxTxnOps = 10
	ops := make([]clientv3.Op, testMaxTxnOps+5)
	for i := range ops {
		ops[i] = clientv3.OpDelete(fmt.Sprintf("/test/key/%d", i))
	}

	mockClient.EXPECT().Txn(gomock.Any()).Return(makeTxn(fmt.Errorf("etcd unavailable")))

	s := &executorStoreImpl{
		client: mockClient,
		cfg:    &config.Config{MaxEtcdTxnOps: dynamicproperties.GetIntPropertyFn(testMaxTxnOps)},
	}
	_, err := s.commitInBatches(context.Background(), ops, store.NopGuard())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "commit batch")
	assert.Equal(t, 1, commitCount, "should stop after first failing batch")
}

func TestCommitInBatches_LeadershipLost_StopsEarly(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := etcdclient.NewMockClient(ctrl)

	commitCount := 0
	makeTxn := func(succeeded bool) *trackingTxn {
		return &trackingTxn{
			commitFn: func(numOps int) (*clientv3.TxnResponse, error) {
				commitCount++
				return &clientv3.TxnResponse{Succeeded: succeeded}, nil
			},
		}
	}

	const testMaxTxnOps = 10
	ops := make([]clientv3.Op, testMaxTxnOps+5)
	for i := range ops {
		ops[i] = clientv3.OpDelete(fmt.Sprintf("/test/key/%d", i))
	}

	mockClient.EXPECT().Txn(gomock.Any()).Return(makeTxn(false))

	s := &executorStoreImpl{
		client: mockClient,
		cfg:    &config.Config{MaxEtcdTxnOps: dynamicproperties.GetIntPropertyFn(testMaxTxnOps)},
	}
	_, err := s.commitInBatches(context.Background(), ops, store.NopGuard())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "leadership may have changed")
	assert.Equal(t, 1, commitCount, "should stop after first leadership failure")
}

func TestCommitInBatches_GuardError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := etcdclient.NewMockClient(ctrl)

	txn := &trackingTxn{
		commitFn: func(numOps int) (*clientv3.TxnResponse, error) {
			t.Fatal("should not reach commit")
			return nil, nil
		},
	}
	mockClient.EXPECT().Txn(gomock.Any()).Return(txn)

	failingGuard := func(txn store.Txn) (store.Txn, error) {
		return nil, fmt.Errorf("guard failure")
	}

	ops := []clientv3.Op{clientv3.OpDelete("/test/key")}
	s := &executorStoreImpl{
		client: mockClient,
		cfg:    &config.Config{MaxEtcdTxnOps: dynamicproperties.GetIntPropertyFn(128)},
	}
	_, err := s.commitInBatches(context.Background(), ops, failingGuard)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "apply transaction guard")
}

// The guard is applied to every batch, not just the first.
// A leadership change part-way through a large write must stop the remaining batches.
func TestCommitInBatches_GuardAppliedPerBatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := etcdclient.NewMockClient(ctrl)

	const testMaxTxnOps = 10
	ops := make([]clientv3.Op, testMaxTxnOps+5)
	for i := range ops {
		ops[i] = clientv3.OpDelete(fmt.Sprintf("/test/key/%d", i))
	}

	for range 2 {
		txn := &trackingTxn{
			commitFn: func(numOps int) (*clientv3.TxnResponse, error) {
				return &clientv3.TxnResponse{Succeeded: true}, nil
			},
		}
		mockClient.EXPECT().Txn(gomock.Any()).Return(txn)
	}

	guardCalls := 0
	countingGuard := func(txn store.Txn) (store.Txn, error) {
		guardCalls++
		return txn, nil
	}

	s := &executorStoreImpl{
		client: mockClient,
		cfg:    &config.Config{MaxEtcdTxnOps: dynamicproperties.GetIntPropertyFn(testMaxTxnOps)},
	}
	responses, err := s.commitInBatches(context.Background(), ops, countingGuard)

	require.NoError(t, err)
	assert.Len(t, responses, 2)
	assert.Equal(t, 2, guardCalls, "each batch gets its own guarded transaction")
}

// UndrainShards maps per-op delete counts back to its input by walking the returned
// responses in order, so the responses must line up with how the ops were submitted.
func TestCommitInBatches_ResponsesFollowSubmissionOrder(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := etcdclient.NewMockClient(ctrl)

	const testMaxTxnOps = 4
	ops := make([]clientv3.Op, 7)
	for i := range ops {
		ops[i] = clientv3.OpDelete(fmt.Sprintf("/test/key/%d", i))
	}

	// Each batch reports its own op count as a delete count, so the flattened
	// sequence of responses reveals the order the batches were committed in.
	for range 3 {
		txn := &trackingTxn{
			commitFn: func(numOps int) (*clientv3.TxnResponse, error) {
				batch := make([]*etcdserverpb.ResponseOp, 0, numOps)
				for i := range numOps {
					batch = append(batch, &etcdserverpb.ResponseOp{
						Response: &etcdserverpb.ResponseOp_ResponseDeleteRange{
							ResponseDeleteRange: &etcdserverpb.DeleteRangeResponse{Deleted: int64(i)},
						},
					})
				}
				return &clientv3.TxnResponse{Succeeded: true, Responses: batch}, nil
			},
		}
		mockClient.EXPECT().Txn(gomock.Any()).Return(txn)
	}

	s := &executorStoreImpl{
		client: mockClient,
		cfg:    &config.Config{MaxEtcdTxnOps: dynamicproperties.GetIntPropertyFn(testMaxTxnOps)},
	}
	responses, err := s.commitInBatches(context.Background(), ops, store.NopGuard())
	require.NoError(t, err)

	var deleted []int64
	for _, resp := range responses {
		for _, opResp := range resp.Responses {
			deleted = append(deleted, opResp.GetResponseDeleteRange().Deleted)
		}
	}
	assert.Equal(t, []int64{0, 1, 2, 0, 1, 2, 0}, deleted,
		"every submitted op has exactly one response, in submission order")
}

// TestResetNamespace verifies that ResetNamespace removes every key under the
// namespace prefix in a single etcd op, regardless of the executor topology.
func TestResetNamespace(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Run("EmptyNamespace_NoError_NoDeletions", func(t *testing.T) {
		emptyNs := tc.Namespace + "-empty"
		deleted, err := executorStore.ResetNamespace(ctx, emptyNs)
		require.NoError(t, err)
		assert.Equal(t, int64(0), deleted)
	})

	t.Run("DeletesAllExecutorKeys_LeavesOtherNamespacesIntact", func(t *testing.T) {
		// Seed two executors in the target namespace plus assignments.
		executorA := "reset-exec-a"
		executorB := "reset-exec-b"
		require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorA, store.HeartbeatState{
			Status:   types.ExecutorStatusACTIVE,
			Metadata: map[string]string{"zone": "dca1"},
		}))
		require.NoError(t, executorStore.RecordHeartbeat(ctx, tc.Namespace, executorB, store.HeartbeatState{
			Status: types.ExecutorStatusACTIVE,
		}))
		assignShardForTest(ctx, t, executorStore, tc.Namespace, "shard-1", executorA)
		assignShardForTest(ctx, t, executorStore, tc.Namespace, "shard-2", executorB)

		// Seed an executor in a sibling namespace that must not be touched.
		siblingNs := tc.Namespace + "-sibling"
		siblingExec := "sibling-exec"
		require.NoError(t, executorStore.RecordHeartbeat(ctx, siblingNs, siblingExec, store.HeartbeatState{
			Status: types.ExecutorStatusACTIVE,
		}))

		// Sanity-check the seed.
		state, err := executorStore.GetState(ctx, tc.Namespace)
		require.NoError(t, err)
		require.Len(t, state.Executors, 2)

		deleted, err := executorStore.ResetNamespace(ctx, tc.Namespace)
		require.NoError(t, err)
		assert.Greater(t, deleted, int64(0), "should report a positive delete count")

		// Target namespace is empty. Trailing slash mirrors the delete-side
		// convention so we don't accidentally count sibling-namespace keys
		// when one namespace name is a prefix substring of another.
		afterPrefix := etcdkeys.BuildNamespacePrefix(tc.EtcdPrefix, tc.Namespace)
		resp, err := tc.Client.Get(ctx, afterPrefix, clientv3.WithPrefix())
		require.NoError(t, err)
		assert.Equal(t, int64(0), resp.Count, "no keys should remain under namespace prefix")

		// Sibling namespace is untouched.
		siblingPrefix := etcdkeys.BuildNamespacePrefix(tc.EtcdPrefix, siblingNs)
		respSibling, err := tc.Client.Get(ctx, siblingPrefix, clientv3.WithPrefix())
		require.NoError(t, err)
		assert.Greater(t, respSibling.Count, int64(0), "sibling namespace must not be wiped")
	})
}

// TestDrainShardsLifecycle walks the drain/undrain lifecycle through the etcd-backed
// store: reading an empty set, draining, reading back via both GetDrainedShards and
// GetState, draining idempotently, and undraining.
func TestDrainShardsLifecycle(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	drained, err := executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Empty(t, drained, "no shards are drained before the first DrainShards call")

	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-B", "shard-A"}))

	drained, err = executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, []string{"shard-A", "shard-B"}, drained, "the drained set reads back sorted")

	// Draining an already-drained shard alongside a new one is idempotent: the
	// existing shard stays drained instead of erroring.
	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-A", "shard-C"}))

	drained, err = executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, []string{"shard-A", "shard-B", "shard-C"}, drained)

	state, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, map[string]struct{}{
		"shard-A": {},
		"shard-B": {},
		"shard-C": {},
	}, state.DrainedShards, "GetState exposes the same set to the rebalance loop")

	removed, err := executorStore.UndrainShards(ctx, tc.Namespace, []string{"shard-A", "shard-B"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"shard-A", "shard-B"}, removed)

	drained, err = executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, []string{"shard-C"}, drained)
}

// UndrainShards reports only the shards it actually removed. A shard that was never
// drained, or that a previous call already removed, is excluded — that is what makes
// the result meaningful to an operator rather than an echo of the request.
func TestUndrainShardsReportsOnlyActualRemovals(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-A"}))

	removed, err := executorStore.UndrainShards(ctx, tc.Namespace, []string{"shard-A", "never-drained"})
	require.NoError(t, err)
	assert.Equal(t, []string{"shard-A"}, removed, "never-drained was absent, so it is not reported")

	removed, err = executorStore.UndrainShards(ctx, tc.Namespace, []string{"shard-A", "never-drained"})
	require.NoError(t, err)
	assert.Empty(t, removed, "repeating the same undrain removes nothing further")
}

// Draining must not leak across namespaces: the drained keyspace is per-namespace and
// a prefix scan for one namespace must not observe another's keys.
func TestDrainShardsIsolatedPerNamespace(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	otherNamespace := tc.Namespace + "-other"

	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-A"}))
	require.NoError(t, executorStore.DrainShards(ctx, otherNamespace, []string{"shard-Z"}))

	drained, err := executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, []string{"shard-A"}, drained)

	drained, err = executorStore.GetDrainedShards(ctx, otherNamespace)
	require.NoError(t, err)
	assert.Equal(t, []string{"shard-Z"}, drained)
}

// Draining more shards than MaxEtcdTxnOps must transparently chunk the transactions
// rather than fail with "etcdserver: too many operations in txn request". Undrain has
// to map per-op delete counts back to inputs correctly across those chunk boundaries.
func TestDrainShardsChunksOverTxnLimit(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const numShards = 300 // more than 2x the configured MaxEtcdTxnOps of 128
	shardIDs := make([]string, 0, numShards)
	for i := 0; i < numShards; i++ {
		shardIDs = append(shardIDs, fmt.Sprintf("bulk-shard-%04d", i))
	}

	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, shardIDs))

	drained, err := executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.ElementsMatch(t, shardIDs, drained)

	removed, err := executorStore.UndrainShards(ctx, tc.Namespace, shardIDs)
	require.NoError(t, err)
	assert.ElementsMatch(t, shardIDs, removed, "every shard is attributed to the right op across chunks")

	drained, err = executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Empty(t, drained)
}

func TestDrainShardsEmptyInput(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, nil))

	removed, err := executorStore.UndrainShards(ctx, tc.Namespace, nil)
	require.NoError(t, err)
	assert.Empty(t, removed)

	drained, err := executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Empty(t, drained)
}

// A shard ID that cannot round-trip through a key must be rejected at write time.
// Writing it would succeed but every read would skip it, leaving a drained shard
// that no API can report or undrain.
func TestDrainUndrainRejectUnrepresentableShardIDs(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for name, shardID := range map[string]string{
		"empty":          "",
		"slash":          "shard/A",
		"trailing slash": "shard-A/",
		"nested path":    "a/b/c",
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, executorStore.DrainShards(ctx, tc.Namespace, []string{shardID}))
			_, err := executorStore.UndrainShards(ctx, tc.Namespace, []string{shardID})
			require.Error(t, err)
		})
	}

	// The rejection happens before any write, so a bad ID alongside a good one
	// leaves nothing drained rather than partially applying.
	require.Error(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-A", "bad/id"}))

	drained, err := executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Empty(t, drained, "a rejected batch must not write its valid shards")
}

// ResetNamespace wipes the whole namespace prefix, so drained-shard keys must go with
// it. Otherwise a reset namespace would come back with stale shards still blocked.
func TestResetNamespaceClearsDrainedShards(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-A", "shard-B"}))

	_, err := executorStore.ResetNamespace(ctx, tc.Namespace)
	require.NoError(t, err)

	drained, err := executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Empty(t, drained)
}

// A key that does not parse as a drained-shard key is skipped rather than failing the
// read, so one malformed key cannot stall GetState and with it the rebalance loop.
func TestLoadDrainedShardSetSkipsMalformedKeys(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	require.NoError(t, executorStore.DrainShards(ctx, tc.Namespace, []string{"shard-A"}))

	// Nested key: within the drained prefix but not a valid single-segment shard ID.
	// Only reachable by writing directly to etcd now that DrainShards validates input.
	malformed := etcdkeys.BuildDrainedShardKey(tc.EtcdPrefix, tc.Namespace, "shard-B") + "/nested"
	_, err := tc.Client.Put(ctx, malformed, "")
	require.NoError(t, err)

	drained, err := executorStore.GetDrainedShards(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, []string{"shard-A"}, drained)

	// GetState reads the same keyspace through the transaction path, so it must
	// tolerate the malformed key too.
	state, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, map[string]struct{}{"shard-A": {}}, state.DrainedShards)
}

func TestDeletedIDs(t *testing.T) {
	deleteOp := func(deleted int64) *etcdserverpb.ResponseOp {
		return &etcdserverpb.ResponseOp{
			Response: &etcdserverpb.ResponseOp_ResponseDeleteRange{
				ResponseDeleteRange: &etcdserverpb.DeleteRangeResponse{Deleted: deleted},
			},
		}
	}

	tests := []struct {
		name      string
		responses []*clientv3.TxnResponse
		ids       []string
		want      []string
		wantErr   string
	}{
		{
			name: "keeps ids whose delete removed a key",
			responses: []*clientv3.TxnResponse{
				{Responses: []*etcdserverpb.ResponseOp{deleteOp(1), deleteOp(0)}},
				{Responses: []*etcdserverpb.ResponseOp{deleteOp(2)}},
			},
			ids:  []string{"a", "b", "c"},
			want: []string{"a", "c"},
		},
		{
			name: "errors when there are more responses than ids",
			responses: []*clientv3.TxnResponse{
				{Responses: []*etcdserverpb.ResponseOp{deleteOp(1), deleteOp(1)}},
			},
			ids:     []string{"a"},
			wantErr: "got more op responses than the 1 ops submitted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := deletedIDs(tt.responses, tt.ids)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDrainHostsLifecycle(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	firstDrain := time.Date(2026, 8, 25, 7, 40, 0, 0, time.UTC)
	require.NoError(t, executorStore.DrainHosts(ctx, tc.Namespace, []store.DrainedHost{
		{Hostname: "host-a", DrainedAt: firstDrain, DrainedBy: "gaziza", Reason: "test"},
		{Hostname: "host-b", DrainedAt: firstDrain, DrainedBy: "gaziza", Reason: "test"},
	}))

	hosts, err := executorStore.GetDrainedHosts(ctx, tc.Namespace)
	require.NoError(t, err)
	require.Equal(t, []string{"host-a", "host-b"}, hostnames(hosts))

	// Re-draining an already drained host keeps the original metadata.
	require.NoError(t, executorStore.DrainHosts(ctx, tc.Namespace, []store.DrainedHost{
		{Hostname: "host-a", DrainedAt: firstDrain.Add(time.Hour), DrainedBy: "other", Reason: "changed"},
	}))

	state, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.Equal(t, firstDrain, state.DrainedHosts["host-a"].DrainedAt.UTC())
	assert.Equal(t, "test", state.DrainedHosts["host-a"].Reason)

	removed, err := executorStore.UndrainHosts(ctx, tc.Namespace, []string{"host-a", "never-drained"})
	require.NoError(t, err)
	assert.Equal(t, []string{"host-a"}, removed)

	hosts, err = executorStore.GetDrainedHosts(ctx, tc.Namespace)
	require.NoError(t, err)
	require.Equal(t, []string{"host-b"}, hostnames(hosts))
}

func TestDrainHostsRejectsUnusableHostnames(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tests := []struct {
		name     string
		hostname string
	}{
		{name: "contains @", hostname: "host@uuid"},
		{name: "contains /", hostname: "host/name"},
		{name: "empty", hostname: ""},
		{name: "too long", hostname: strings.Repeat("a", 129)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Error(t, executorStore.DrainHosts(ctx, tc.Namespace, []store.DrainedHost{
				{Hostname: tt.hostname},
			}))
			_, err := executorStore.UndrainHosts(ctx, tc.Namespace, []string{tt.hostname})
			require.Error(t, err)
		})
	}
}

func TestDrainHostsDefaultsDrainedAt(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	require.NoError(t, executorStore.DrainHosts(ctx, tc.Namespace, []store.DrainedHost{
		{Hostname: "host-a"},
	}))

	hosts, err := executorStore.GetDrainedHosts(ctx, tc.Namespace)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.False(t, hosts[0].DrainedAt.IsZero())
}

func TestGetStateSkipsMalformedDrainedHosts(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	require.NoError(t, executorStore.DrainHosts(ctx, tc.Namespace, []store.DrainedHost{
		{Hostname: "host-a", DrainedAt: time.Now().UTC()},
	}))

	malformed := etcdkeys.BuildDrainedHostKey(tc.EtcdPrefix, tc.Namespace, "host-b") + "/nested"
	_, err := tc.Client.Put(ctx, malformed, "{}")
	require.NoError(t, err)
	_, err = tc.Client.Put(ctx, etcdkeys.BuildDrainedHostKey(tc.EtcdPrefix, tc.Namespace, "host-c"), "not-json")
	require.NoError(t, err)

	state, err := executorStore.GetState(ctx, tc.Namespace)
	require.NoError(t, err)
	assert.True(t, state.IsHostDrained("host-a"))
	assert.False(t, state.IsHostDrained("host-b"))
	assert.True(t, state.IsHostDrained("host-c"))
}

func hostnames(hosts []store.DrainedHost) []string {
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, host.Hostname)
	}
	return out
}

// assignmentsForExecutors assigns one shard to each of numExecutors executors.
func assignmentsForExecutors(numExecutors int) map[string]store.AssignedState {
	assignments := make(map[string]store.AssignedState, numExecutors)
	for i := range numExecutors {
		executorID := fmt.Sprintf("exec-assigned-%03d", i)
		shardID := strconv.Itoa(i)
		assignments[executorID] = store.AssignedState{
			AssignedShards: map[string]*types.ShardAssignment{shardID: {Status: types.AssignmentStatusREADY}},
		}
	}
	return assignments
}

func createStore(t *testing.T, tc *testhelper.StoreTestCluster) *executorStoreImpl {
	t.Helper()

	etcdConfig, err := etcdclient.NewExecutorStoreConfig(tc.SDConfig)
	require.NoError(t, err)

	timeSource := clock.NewMockedTimeSourceAt(time.Now())
	impl, err := newExecutorStoreImpl(tc.Client, etcdConfig, testlogger.New(t), timeSource, &config.Config{
		LoadBalancingMode:             func(namespace string) string { return config.LoadBalancingModeNAIVE },
		MaxEtcdTxnOps:                 dynamicproperties.GetIntPropertyFn(128),
		WriteExecutorValuesAsProtobuf: dynamicproperties.GetBoolPropertyFn(true),
		LoadBalancingGreedy: config.LoadBalancingGreedyConfig{
			LoadSmoothingTimeConstant: func(string) time.Duration { return statistics.DefaultLoadSmoothingTimeConstant },
		},
	}, metrics.NewNoopMetricsClient())
	require.NoError(t, err)

	return impl
}
