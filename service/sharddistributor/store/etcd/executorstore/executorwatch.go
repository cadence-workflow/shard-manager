package executorstore

import (
	"bytes"
	"context"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdkeys"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/executorstore/common"
)

func (s *executorStoreImpl) SubscribeToExecutorStatusChanges(ctx context.Context, namespace string) (<-chan int64, error) {
	watchChan, err := watchCreated(ctx, s.client, etcdkeys.BuildExecutorsPrefix(s.prefix, namespace),
		clientv3.WithPrefix(),
		clientv3.WithPrevKV(),
	)
	if err != nil {
		return nil, err
	}

	revisionChan := make(chan int64, 1)

	go func() {
		defer close(revisionChan)

		scope := s.metricsClient.Scope(metrics.ShardDistributorWatchScope).
			Tagged(metrics.NamespaceTag(namespace)).
			Tagged(metrics.ShardDistributorWatchTypeTag("rebalance"))

		for watchResp := range watchChan {
			if err := watchResp.Err(); err != nil {
				return
			}

			// Track watch metrics
			sw := scope.StartTimer(metrics.ShardDistributorWatchProcessingLatency)
			scope.AddCounter(metrics.ShardDistributorWatchEventsReceived, int64(len(watchResp.Events)))

			if !s.hasExecutorStatusChanged(watchResp, namespace) {
				sw.Stop()
				continue
			}

			// If the channel is full, it means the previous revision hasn't been processed yet.
			// Pop the old revision to make room for the new one, ensuring we always have the latest revision.
			select {
			case <-revisionChan:
			default:
			}

			revisionChan <- watchResp.Header.Revision
			sw.Stop()
		}
	}()

	return revisionChan, nil
}

// hasExecutorStatusChanged checks if any of the events in the watch response correspond to changes in executor status.
func (s *executorStoreImpl) hasExecutorStatusChanged(watchResp clientv3.WatchResponse, namespace string) bool {
	for _, event := range watchResp.Events {
		_, keyType, err := etcdkeys.ParseExecutorKey(s.prefix, namespace, string(event.Kv.Key))
		if err != nil {
			s.logger.Warn("Received watch event with unrecognized key format", tag.Key(string(event.Kv.Key)))
			continue
		}

		// Only consider changes to the ExecutorStatusKey as significant for triggering a revision update.
		if keyType != etcdkeys.ExecutorStatusKey {
			continue
		}

		// If the previous value holds the same status as the new value, the status didn't actually change
		if event.PrevKv != nil && sameExecutorStatus(event.PrevKv.Value, event.Kv.Value) {
			continue
		}

		return true
	}

	return false
}

// The same status is stored as different bytes depending on the encoding and compression
// of the writer, so values that differ are decoded and compared.
func sameExecutorStatus(previous, current []byte) bool {
	if bytes.Equal(previous, current) {
		return true
	}

	previousStatus, err := common.DecodeExecutorStatus(previous)
	if err != nil {
		return false
	}
	currentStatus, err := common.DecodeExecutorStatus(current)
	if err != nil {
		return false
	}
	return previousStatus == currentStatus
}
