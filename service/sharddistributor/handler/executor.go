package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/hostname"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/loadbalancer"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/namespaces/manager"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

const (
	_maxMetadataKeys      = 32
	_maxMetadataKeyLength = 128
	_maxMetadataValueSize = 512 * 1024 // 512KB

	_maxTagValues      = 64
	_maxTagKeyLength   = 1024
	_maxTagValueLength = 1024
)

type executor struct {
	logger        log.Logger
	timeSource    clock.TimeSource
	namespaces    *manager.Manager
	storage       store.Store
	sdConfig      *config.Config
	metricsClient metrics.Client
}

func NewExecutorHandler(
	logger log.Logger,
	namespaceManager *manager.Manager,
	storage store.Store,
	timeSource clock.TimeSource,
	cfg *config.Config,
	metricsClient metrics.Client,
) Executor {
	return &executor{
		logger:        logger,
		timeSource:    timeSource,
		namespaces:    namespaceManager,
		storage:       storage,
		sdConfig:      cfg,
		metricsClient: metricsClient,
	}
}

func (h *executor) Heartbeat(ctx context.Context, request *types.ExecutorHeartbeatRequest) (*types.ExecutorHeartbeatResponse, error) {
	ns, err := h.namespaces.Get(request.Namespace)
	if err != nil {
		return nil, err
	}

	heartbeatTime := h.timeSource.Now().UTC()

	executorState, err := h.storage.GetExecutorState(ctx, request.Namespace, request.ExecutorID)
	// We ignore Executor not found errors, since it just means that this executor heartbeat the first time.
	if err != nil && !errors.Is(err, store.ErrExecutorNotFound) {
		return nil, &types.InternalServiceError{Message: fmt.Sprintf("failed to get heartbeat: %v", err)}
	}

	newHeartbeat := store.HeartbeatState{
		LastHeartbeat:  heartbeatTime,
		Status:         request.Status,
		ReportedShards: request.ShardStatusReports,
		Metadata:       request.GetMetadata(),
		HostMetadata:   normalizeHostMetadata(request.GetHostMetadata()),
		Tags:           request.GetTags(),
	}

	if err := validateMetadata(newHeartbeat.Metadata); err != nil {
		return nil, types.BadRequestError{Message: fmt.Sprintf("invalid metadata: %s", err)}
	}
	if err := validateTags(newHeartbeat.Tags); err != nil {
		return nil, types.BadRequestError{Message: fmt.Sprintf("invalid tags: %s", err)}
	}

	err = h.storage.RecordHeartbeat(ctx, request.Namespace, request.ExecutorID, newHeartbeat)
	if err != nil {
		return nil, &types.InternalServiceError{Message: fmt.Sprintf("failed to record heartbeat: %v", err)}
	}

	if ns.Config().Type == config.NamespaceTypeRange {
		return rangeHeartbeatResponse(ns.Cache().RangeCover(), request.ExecutorID)
	}

	h.recordShardStatistics(ctx, request, executorState.Assignment, executorState.Statistics, heartbeatTime)

	// emit shard assignment metrics only if shards are assigned in the background
	// shard assignment in heartbeat doesn't involve any assignment changes happening in the background
	// thus there was no shard handover and no assignment distribution latency
	// to measure, so don't need to emit metrics in that case
	h.emitShardAssignmentMetrics(request.Namespace, heartbeatTime, executorState.Heartbeat, executorState.Assignment)

	return _convertResponse(executorState.Assignment, types.MigrationModeONBOARDED), nil
}

func (h *executor) recordShardStatistics(
	ctx context.Context,
	request *types.ExecutorHeartbeatRequest,
	assignedState *store.AssignedState,
	previousStats map[string]store.ShardStatistics,
	now time.Time,
) {
	updatedStats, shouldWrite, err := loadbalancer.PrepareShardStatistics(
		h.sdConfig,
		request.Namespace,
		request.ExecutorID,
		request.ShardStatusReports,
		assignedState,
		previousStats,
		now,
		h.logger,
	)
	if err != nil {
		h.logger.Warn("failed to prepare shard statistics",
			tag.Error(err),
			tag.ShardNamespace(request.Namespace),
			tag.ShardExecutor(request.ExecutorID),
		)
		return
	}
	if !shouldWrite {
		return
	}

	err = h.storage.RecordShardStatistics(
		ctx,
		request.Namespace,
		request.ExecutorID,
		assignedState.ModRevision,
		updatedStats,
	)
	if err == nil || errors.Is(err, store.ErrVersionConflict) {
		return
	}

	h.logger.Warn("failed to record shard statistics",
		tag.Error(err),
		tag.ShardNamespace(request.Namespace),
		tag.ShardExecutor(request.ExecutorID),
	)
}

// emitShardAssignmentMetrics emits the following metrics for newly assigned shards:
// - ShardAssignmentDistributionLatency: time taken since the shard was assigned to heartbeat time
// - ShardHandoverLatency: time taken since the previous executor's last heartbeat to heartbeat time
func (h *executor) emitShardAssignmentMetrics(namespace string, heartbeatTime time.Time, previousHeartbeat *store.HeartbeatState, assignedState *store.AssignedState) {
	// find newly assigned shards, if there are none, no handovers happened
	newAssignedShardIDs := filterNewlyAssignedShardIDs(previousHeartbeat, assignedState)
	if len(newAssignedShardIDs) == 0 {
		// no need to emit ShardDistributorShardAssignmentDistributionLatency due to no handovers
		return
	}

	// handovers are only observed on the first heartbeat after an assignment change,
	// i.e. when the previous heartbeat happened before the assignment was written
	firstHeartbeatSinceAssignment := previousHeartbeat == nil || previousHeartbeat.LastHeartbeat.Before(assignedState.LastUpdated)
	if !firstHeartbeatSinceAssignment {
		return
	}

	metricsScope := h.metricsClient.Scope(metrics.ShardDistributorHeartbeatScope).
		Tagged(metrics.NamespaceTag(namespace))

	distributionLatency := heartbeatTime.Sub(assignedState.LastUpdated)
	metricsScope.RecordHistogramDuration(metrics.ShardDistributorShardAssignmentDistributionLatency, distributionLatency)

	for _, shardID := range newAssignedShardIDs {
		handoverStats, ok := assignedState.ShardHandoverStats[shardID]
		if !ok {
			// no handover stats for this shard, means it was never handed over before
			// so no handover latency metric to emit
			continue
		}

		handoverLatency := heartbeatTime.Sub(handoverStats.PreviousExecutorLastHeartbeatTime)
		metricsScope.Tagged(metrics.HandoverTypeTag(handoverStats.HandoverType.String())).
			RecordHistogramDuration(metrics.ShardDistributorShardHandoverLatency, handoverLatency)

	}
}

func _convertResponse(shards *store.AssignedState, mode types.MigrationMode) *types.ExecutorHeartbeatResponse {
	res := &types.ExecutorHeartbeatResponse{}
	res.MigrationMode = mode
	if shards == nil {
		return res
	}
	res.ShardAssignments = shards.AssignedShards
	return res
}

func rangeHeartbeatResponse(cover *store.RangeCover, executorID string) (*types.ExecutorHeartbeatResponse, error) {
	if cover == nil {
		// An empty response makes the executor drop all its ranges, so a missing cover is an error.
		return nil, &types.InternalServiceError{Message: "no range cover: none is stored yet, or this host has not loaded it"}
	}
	return &types.ExecutorHeartbeatResponse{
		RangeAssignments: toTypesRangeAssignmentsFromSlice(ownedRanges(cover, executorID)),
		MigrationMode:    types.MigrationModeONBOARDED,
	}, nil
}

func validateMetadata(metadata map[string]string) error {
	if len(metadata) > _maxMetadataKeys {
		return fmt.Errorf("metadata has %d keys, which exceeds the maximum of %d", len(metadata), _maxMetadataKeys)
	}

	for key, value := range metadata {
		if len(key) > _maxMetadataKeyLength {
			return fmt.Errorf("metadata key %q has length %d, which exceeds the maximum of %d", key, len(key), _maxMetadataKeyLength)
		}

		if len(value) > _maxMetadataValueSize {
			return fmt.Errorf("metadata value for key %q has size %d bytes, which exceeds the maximum of %d bytes", key, len(value), _maxMetadataValueSize)
		}
	}

	return nil
}

func validateTags(tags map[string][]string) error {
	valueCount := 0
	for _, values := range tags {
		valueCount += len(values)
	}
	if valueCount > _maxTagValues {
		return fmt.Errorf("heartbeat has %d tag values, which exceeds the maximum of %d", valueCount, _maxTagValues)
	}

	for key, values := range tags {
		if len(key) > _maxTagKeyLength {
			return fmt.Errorf("a tag key has length %d, which exceeds the maximum of %d", len(key), _maxTagKeyLength)
		}
		if key == "" {
			return fmt.Errorf("tag %q: keys must not be empty", key)
		}
		if strings.Contains(key, "/") || strings.Contains(key, "=") {
			return fmt.Errorf("tag %q: keys must not contain '/' or '='", key)
		}
		if len(values) == 0 {
			return fmt.Errorf("tag %q: must have at least one value", key)
		}
		for _, value := range values {
			if err := validateTagValue(value); err != nil {
				return fmt.Errorf("tag %q: %w", key, err)
			}
		}
	}

	return nil
}

func validateTagValue(value string) error {
	if len(value) > _maxTagValueLength {
		return fmt.Errorf("a value has length %d, which exceeds the maximum of %d", len(value), _maxTagValueLength)
	}
	if value == "" {
		return errors.New("values must not be empty")
	}
	if strings.Contains(value, "/") {
		return fmt.Errorf("value %q must not contain '/'", value)
	}
	return nil
}

func normalizeHostMetadata(metadata *types.HostMetadata) *types.HostMetadata {
	if metadata == nil {
		return nil
	}
	return &types.HostMetadata{HostName: hostname.Normalize(metadata.HostName)}
}

func filterNewlyAssignedShardIDs(previousHeartbeat *store.HeartbeatState, assignedState *store.AssignedState) []string {
	// if assignedState is nil, no shards are assigned
	if assignedState == nil {
		return nil
	}

	var newAssignedShardIDs []string
	for assignedShardID := range assignedState.AssignedShards {
		if previousHeartbeat == nil || !shardInReportedShards(previousHeartbeat.ReportedShards, assignedShardID) {
			newAssignedShardIDs = append(newAssignedShardIDs, assignedShardID)
		}
	}

	return newAssignedShardIDs
}

// ownedRanges returns the executor's ranges in cover order.
func ownedRanges(cover *store.RangeCover, executorID string) []*store.RangeAssignment {
	var owned []*store.RangeAssignment
	for _, r := range cover.Ranges() {
		if r.ExecutorID == executorID {
			owned = append(owned, r)
		}
	}
	return owned
}

func shardInReportedShards(reportedShards map[string]*types.ShardStatusReport, shardID string) bool {
	_, ok := reportedShards[shardID]
	return ok
}
