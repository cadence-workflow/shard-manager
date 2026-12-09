package executorstore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdclient"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdkeys"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/executorstore/common"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/testhelper"
)

// TestSubscribe verifies that the subscription channel receives notifications for significant changes.
func TestSubscribeToExecutorStatusChanges(t *testing.T) {
	tc := testhelper.SetupStoreTestCluster(t)
	executorStore := createStore(t, tc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	executorID := "exec-sub"

	// Start subscription
	sub, err := executorStore.SubscribeToExecutorStatusChanges(ctx, tc.Namespace)
	require.NoError(t, err)

	// Test case #1: Update heartbeat without changing status or reported shards - should NOT trigger notification
	{
		// Manually put a heartbeat update, which is an insignificant change
		heartbeatKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, "heartbeat")
		_, err = tc.Client.Put(ctx, heartbeatKey, "timestamp")
		require.NoError(t, err)

		select {
		case <-sub:
			t.Fatal("Should not receive notification for a heartbeat-only update")
		case <-time.After(100 * time.Millisecond):
			// Expected behavior
		}
	}

	// Test case #2: Update reported shards without changing status - should NOT trigger notification
	{
		// Manually put a reported shards update, which is an insignificant change
		reportedShardsKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, "reported_shards")
		writer, err := common.NewRecordWriter(tc.Compression)
		require.NoError(t, err)
		compressedShards, err := writer.Write([]byte(`{"shard-1":{"status":"running"}}`))
		require.NoError(t, err)
		_, err = tc.Client.Put(ctx, reportedShardsKey, string(compressedShards))
		require.NoError(t, err)

		select {
		case <-sub:
			t.Fatal("Should not receive notification for a reported-shards-only update")
		case <-time.After(100 * time.Millisecond):
			// Expected behavior
		}
	}

	// Test case #3: Update status without prevKV - should trigger notification
	{
		statusKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, "status")
		_, err = tc.Client.Put(ctx, statusKey, stringStatus(types.ExecutorStatusDRAINING))
		require.NoError(t, err)

		select {
		case rev, ok := <-sub:
			require.True(t, ok, "Channel should be open")
			assert.Greater(t, rev, int64(0), "Should receive a valid revision for status change")
		case <-time.After(1 * time.Second):
			t.Fatal("Should have received a notification for a status change")
		}
	}

	// Test case #4: Update status with prevKV but the same value - should NOT trigger notification
	{
		statusKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, "status")
		_, err = tc.Client.Put(ctx, statusKey, stringStatus(types.ExecutorStatusDRAINING))
		require.NoError(t, err)

		select {
		case <-sub:
			t.Fatal("Should not receive notification")
		case <-time.After(100 * time.Millisecond):
			// Expected behavior
		}
	}

	// Test case #5: Update status with prevKV - should trigger notification
	{
		statusKey := etcdkeys.BuildExecutorKey(tc.EtcdPrefix, tc.Namespace, executorID, "status")
		_, err = tc.Client.Put(ctx, statusKey, stringStatus(types.ExecutorStatusACTIVE))
		require.NoError(t, err)

		select {
		case rev, ok := <-sub:
			require.True(t, ok, "Channel should be open")
			assert.Greater(t, rev, int64(0), "Should receive a valid revision for status change")
		case <-time.After(1 * time.Second):
			t.Fatal("Should have received a notification for a status change")
		}
	}
}

func TestSameExecutorStatus(t *testing.T) {
	encode := func(encoding common.Encoding, status types.ExecutorStatus) []byte {
		encoder, err := common.NewExecutorValueEncoder(common.CompressionSnappy, encoding)
		require.NoError(t, err)
		encoded, err := encoder.EncodeExecutorStatus(status)
		require.NoError(t, err)
		return encoded
	}

	tests := map[string]struct {
		previous []byte
		current  []byte
		want     bool
	}{
		"same status in the same encoding": {
			previous: encode(common.EncodingJSON, types.ExecutorStatusACTIVE),
			current:  encode(common.EncodingJSON, types.ExecutorStatusACTIVE),
			want:     true,
		},
		"same status in different encodings": {
			previous: encode(common.EncodingJSON, types.ExecutorStatusACTIVE),
			current:  encode(common.EncodingProtobuf, types.ExecutorStatusACTIVE),
			want:     true,
		},
		"different status in different encodings": {
			previous: encode(common.EncodingJSON, types.ExecutorStatusACTIVE),
			current:  encode(common.EncodingProtobuf, types.ExecutorStatusDRAINING),
			want:     false,
		},
		"deleted status": {
			previous: encode(common.EncodingProtobuf, types.ExecutorStatusACTIVE),
			current:  nil,
			want:     false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, sameExecutorStatus(tt.previous, tt.current))
		})
	}
}

// TestSubscribeReturnsOnceWatchIsCreated fails if the subscription returns before the watch is registered.
func TestSubscribeReturnsOnceWatchIsCreated(t *testing.T) {
	mockClient := etcdclient.NewMockClient(gomock.NewController(t))
	watchChan := make(chan clientv3.WatchResponse)
	defer close(watchChan)
	mockClient.EXPECT().Watch(gomock.Any(), gomock.Any(), gomock.Any()).Return(clientv3.WatchChan(watchChan))
	executorStore := &executorStoreImpl{client: mockClient, prefix: "test-prefix", metricsClient: metrics.NewNoopMetricsClient()}

	var sub <-chan int64
	result := make(chan error, 1)
	go func() {
		var err error
		sub, err = executorStore.SubscribeToExecutorStatusChanges(t.Context(), "test-namespace")
		result <- err
	}()

	time.Sleep(50 * time.Millisecond)
	require.Empty(t, result, "subscription should wait for the watch to be created")
	watchChan <- clientv3.WatchResponse{Created: true}
	require.NoError(t, <-result)
	assert.Empty(t, sub, "the created response is not a status change")
}
