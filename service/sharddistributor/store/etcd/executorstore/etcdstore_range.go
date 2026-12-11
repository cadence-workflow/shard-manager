package executorstore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdkeys"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store/etcd/etcdtypes"
)

func (s *executorStoreImpl) ListRanges(ctx context.Context, namespace string) ([]*store.RangeAssignment, error) {
	resp, err := s.client.Get(ctx, etcdkeys.BuildRangesPrefix(s.prefix, namespace), clientv3.WithPrefix())
	if err != nil {
		return nil, fmt.Errorf("list ranges: %w", err)
	}

	assignments := make([]*store.RangeAssignment, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		assignment, err := s.parseRangeKV(namespace, kv)
		if err != nil {
			return nil, err
		}
		assignments = append(assignments, assignment)
	}

	slices.SortFunc(assignments, func(a, b *store.RangeAssignment) int {
		return bytes.Compare(a.Range.LowInclusive, b.Range.LowInclusive)
	})
	return assignments, nil
}

// parseRangeKVs skips malformed range entries. Cover validation rejects any gap a skipped entry leaves.
func (s *executorStoreImpl) parseRangeKVs(namespace string, kvs []*mvccpb.KeyValue) []*store.RangeAssignment {
	assignments := make([]*store.RangeAssignment, 0, len(kvs))
	for _, kv := range kvs {
		assignment, err := s.parseRangeKV(namespace, kv)
		if err != nil {
			s.logger.Warn("skipping malformed range",
				tag.ShardNamespace(namespace),
				tag.Key(string(kv.Key)),
				tag.Error(err),
			)
			continue
		}
		assignments = append(assignments, assignment)
	}
	return assignments
}

func (s *executorStoreImpl) parseRangeKV(namespace string, kv *mvccpb.KeyValue) (*store.RangeAssignment, error) {
	rangeID, err := etcdkeys.ParseRangeKey(s.prefix, namespace, string(kv.Key))
	if err != nil {
		return nil, fmt.Errorf("parse range key %q: %w", string(kv.Key), err)
	}

	var stored etcdtypes.RangeAssignment
	if err := json.Unmarshal(kv.Value, &stored); err != nil {
		return nil, fmt.Errorf("unmarshal range assignment for key %q: %w", string(kv.Key), err)
	}

	assignment, err := stored.ToRangeAssignment(rangeID)
	if err != nil {
		return nil, fmt.Errorf("decode range assignment for key %q: %w", string(kv.Key), err)
	}
	assignment.ModRevision = kv.ModRevision
	return assignment, nil
}

func (s *executorStoreImpl) AssignRanges(ctx context.Context, namespace string, request store.AssignRangesRequest, guard store.GuardFunc) error {
	ranges := request.Cover.Ranges()
	if limit := s.MaxAssignShardsExecutors(); len(ranges) > limit {
		return fmt.Errorf("%w: %d ranges, at most %d", store.ErrTooManyAssignmentChanges, len(ranges), limit)
	}

	ops := make([]clientv3.Op, 0, len(ranges)+1)
	for _, assignment := range ranges {
		if err := etcdkeys.ValidateRangeID(assignment.ID); err != nil {
			return fmt.Errorf("assign ranges: %w", err)
		}
		payload, err := json.Marshal(etcdtypes.FromRangeAssignment(assignment))
		if err != nil {
			return fmt.Errorf("encode range %s: %w", assignment.ID, err)
		}
		ops = append(ops, clientv3.OpPut(etcdkeys.BuildRangeKey(s.prefix, namespace, assignment.ID), string(payload)))
	}
	ops = append(ops, s.touchAssignmentVersion(namespace))

	txnResp, err := s.commitTxn(ctx, ops, guard)
	if err != nil {
		return fmt.Errorf("commit range assignments transaction: %w", err)
	}
	if !txnResp.Succeeded {
		return fmt.Errorf("%w: transaction failed, leadership may have changed", store.ErrVersionConflict)
	}
	return nil
}
