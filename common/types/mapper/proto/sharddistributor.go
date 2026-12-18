package proto

import (
	"bytes"
	"maps"

	sharddistributorv1 "github.com/cadence-workflow/shard-manager/.gen/proto/sharddistributor/v1"
	"github.com/cadence-workflow/shard-manager/common/types"
)

// FromShardDistributorGetShardOwnerRequest converts a types.GetShardOwnerRequest to a sharddistributor.GetShardOwnerRequest
func FromShardDistributorGetShardOwnerRequest(t *types.GetShardOwnerRequest) *sharddistributorv1.GetShardOwnerRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetShardOwnerRequest{
		ShardKey:  t.GetShardKey(),
		Namespace: t.GetNamespace(),
	}
}

// ToShardDistributorGetShardOwnerRequest converts a sharddistributor.GetShardOwnerRequest to a types.GetShardOwnerRequest
func ToShardDistributorGetShardOwnerRequest(t *sharddistributorv1.GetShardOwnerRequest) *types.GetShardOwnerRequest {
	if t == nil {
		return nil
	}
	return &types.GetShardOwnerRequest{
		ShardKey:  t.GetShardKey(),
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorGetShardOwnerResponse converts a types.GetShardOwnerResponse to a sharddistributor.GetShardOwnerResponse
func FromShardDistributorGetShardOwnerResponse(t *types.GetShardOwnerResponse) *sharddistributorv1.GetShardOwnerResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetShardOwnerResponse{
		Owner:     t.GetOwner(),
		Namespace: t.GetNamespace(),
		Metadata:  t.GetMetadata(),
	}
}

// ToShardDistributorGetShardOwnerResponse converts a sharddistributor.GetShardOwnerResponse to a types.GetShardOwnerResponse
func ToShardDistributorGetShardOwnerResponse(t *sharddistributorv1.GetShardOwnerResponse) *types.GetShardOwnerResponse {
	if t == nil {
		return nil
	}
	return &types.GetShardOwnerResponse{
		Owner:     t.GetOwner(),
		Namespace: t.GetNamespace(),
		Metadata:  t.GetMetadata(),
	}
}

// ToShardDistributorInspectShardRequest converts a sharddistributor.InspectShardRequest to a types.GetShardOwnerRequest.
func ToShardDistributorInspectShardRequest(t *sharddistributorv1.InspectShardRequest) *types.GetShardOwnerRequest {
	if t == nil {
		return nil
	}
	return &types.GetShardOwnerRequest{
		ShardKey:  t.GetShardKey(),
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorInspectShardRequest converts a types.GetShardOwnerRequest to a sharddistributor.InspectShardRequest.
func FromShardDistributorInspectShardRequest(t *types.GetShardOwnerRequest) *sharddistributorv1.InspectShardRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.InspectShardRequest{
		ShardKey:  t.GetShardKey(),
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorInspectShardResponse converts a types.GetShardOwnerResponse to a sharddistributor.InspectShardResponse.
func FromShardDistributorInspectShardResponse(t *types.GetShardOwnerResponse) *sharddistributorv1.InspectShardResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.InspectShardResponse{
		Owner:     t.GetOwner(),
		Namespace: t.GetNamespace(),
		Metadata:  t.GetMetadata(),
	}
}

// ToShardDistributorInspectShardResponse converts a sharddistributor.InspectShardResponse to a types.GetShardOwnerResponse.
func ToShardDistributorInspectShardResponse(t *sharddistributorv1.InspectShardResponse) *types.GetShardOwnerResponse {
	if t == nil {
		return nil
	}
	return &types.GetShardOwnerResponse{
		Owner:     t.GetOwner(),
		Namespace: t.GetNamespace(),
		Metadata:  t.GetMetadata(),
	}
}

func FromShardDistributorExecutorHeartbeatRequest(t *types.ExecutorHeartbeatRequest) *sharddistributorv1.HeartbeatRequest {
	if t == nil {
		return nil
	}

	status := fromShardDistributorExecutorStatus(t.GetStatus())
	shardStatusReports := fromShardDistributorShardStatusReports(t.GetShardStatusReports())
	rangeLoadReports := fromShardDistributorRangeLoadReports(t.GetRangeLoadReports())

	return &sharddistributorv1.HeartbeatRequest{
		Namespace:          t.GetNamespace(),
		ExecutorId:         t.GetExecutorID(),
		Status:             status,
		ShardStatusReports: shardStatusReports,
		RangeLoadReports:   rangeLoadReports,
		Metadata:           t.GetMetadata(),
		HostMetadata:       fromShardDistributorHostMetadata(t.GetHostMetadata()),
		Tags:               fromShardDistributorTags(t.GetTags()),
	}
}

func ToShardDistributorExecutorHeartbeatRequest(t *sharddistributorv1.HeartbeatRequest) *types.ExecutorHeartbeatRequest {
	if t == nil {
		return nil
	}

	status := toShardDistributorExecutorStatus(t.GetStatus())
	shardStatusReports := toShardDistributorShardStatusReports(t.GetShardStatusReports())
	rangeLoadReports := toShardDistributorRangeLoadReports(t.GetRangeLoadReports())

	return &types.ExecutorHeartbeatRequest{
		Namespace:          t.GetNamespace(),
		ExecutorID:         t.GetExecutorId(),
		Status:             status,
		ShardStatusReports: shardStatusReports,
		RangeLoadReports:   rangeLoadReports,
		Metadata:           t.GetMetadata(),
		HostMetadata:       toShardDistributorHostMetadata(t.GetHostMetadata()),
		Tags:               toShardDistributorTags(t.GetTags()),
	}
}

func fromShardDistributorTags(t map[string][]string) map[string]*sharddistributorv1.TagValues {
	if t == nil {
		return nil
	}
	tags := make(map[string]*sharddistributorv1.TagValues, len(t))
	for key, values := range t {
		tags[key] = &sharddistributorv1.TagValues{Values: values}
	}
	return tags
}

func toShardDistributorTags(t map[string]*sharddistributorv1.TagValues) map[string][]string {
	if t == nil {
		return nil
	}
	tags := make(map[string][]string, len(t))
	for key, values := range t {
		tags[key] = values.GetValues()
	}
	return tags
}

func fromShardDistributorHostMetadata(t *types.HostMetadata) *sharddistributorv1.HostMetadata {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.HostMetadata{
		HostName: t.GetHostName(),
	}
}

func toShardDistributorHostMetadata(t *sharddistributorv1.HostMetadata) *types.HostMetadata {
	if t == nil {
		return nil
	}
	return &types.HostMetadata{
		HostName: t.GetHostName(),
	}
}

func FromShardDistributorExecutorHeartbeatResponse(t *types.ExecutorHeartbeatResponse) *sharddistributorv1.HeartbeatResponse {
	if t == nil {
		return nil
	}

	shardAssignments := fromShardDistributorShardAssignments(t.GetShardAssignments())
	rangeAssignments := fromShardDistributorRangeAssignments(t.GetRangeAssignments())
	migrationMode := fromShardDistributorMigrationMode(t.GetMigrationMode())

	return &sharddistributorv1.HeartbeatResponse{
		ShardAssignments: shardAssignments,
		RangeAssignments: rangeAssignments,
		MigrationMode:    migrationMode,
	}
}

func ToShardDistributorExecutorHeartbeatResponse(t *sharddistributorv1.HeartbeatResponse) *types.ExecutorHeartbeatResponse {
	if t == nil {
		return nil
	}

	shardAssignments := toShardDistributorShardAssignments(t.GetShardAssignments())
	rangeAssignments := toShardDistributorRangeAssignments(t.GetRangeAssignments())
	migrationMode := toShardDistributorMigrationMode(t.GetMigrationMode())

	return &types.ExecutorHeartbeatResponse{
		ShardAssignments: shardAssignments,
		RangeAssignments: rangeAssignments,
		MigrationMode:    migrationMode,
	}
}

func fromShardDistributorMigrationMode(mode types.MigrationMode) sharddistributorv1.MigrationMode {
	var result sharddistributorv1.MigrationMode
	switch mode {
	case types.MigrationModeINVALID:
		result = sharddistributorv1.MigrationMode_MIGRATION_MODE_INVALID
	case types.MigrationModeLOCALPASSTHROUGH:
		result = sharddistributorv1.MigrationMode_MIGRATION_MODE_LOCAL_PASSTHROUGH
	case types.MigrationModeONBOARDED:
		result = sharddistributorv1.MigrationMode_MIGRATION_MODE_ONBOARDED
	default:
		result = sharddistributorv1.MigrationMode_MIGRATION_MODE_INVALID
	}
	return result
}

func toShardDistributorMigrationMode(mode sharddistributorv1.MigrationMode) types.MigrationMode {
	var result types.MigrationMode
	switch mode {
	case sharddistributorv1.MigrationMode_MIGRATION_MODE_LOCAL_PASSTHROUGH:
		result = types.MigrationModeLOCALPASSTHROUGH
	case sharddistributorv1.MigrationMode_MIGRATION_MODE_ONBOARDED:
		result = types.MigrationModeONBOARDED
	default:
		result = types.MigrationModeINVALID
	}
	return result
}

func fromShardDistributorExecutorStatus(status types.ExecutorStatus) sharddistributorv1.ExecutorStatus {
	var result sharddistributorv1.ExecutorStatus
	switch status {
	case types.ExecutorStatusINVALID:
		result = sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_INVALID
	case types.ExecutorStatusACTIVE:
		result = sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_ACTIVE
	case types.ExecutorStatusDRAINING:
		result = sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_DRAINING
	case types.ExecutorStatusDRAINED:
		result = sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_DRAINED
	default:
		result = sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_INVALID
	}
	return result
}

func toShardDistributorExecutorStatus(status sharddistributorv1.ExecutorStatus) types.ExecutorStatus {
	var result types.ExecutorStatus
	switch status {
	case sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_ACTIVE:
		result = types.ExecutorStatusACTIVE
	case sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_DRAINING:
		result = types.ExecutorStatusDRAINING
	case sharddistributorv1.ExecutorStatus_EXECUTOR_STATUS_DRAINED:
		result = types.ExecutorStatusDRAINED
	default:
		result = types.ExecutorStatusINVALID
	}
	return result
}

func fromShardDistributorShardStatus(status types.ShardStatus) sharddistributorv1.ShardStatus {
	var result sharddistributorv1.ShardStatus
	switch status {
	case types.ShardStatusINVALID:
		result = sharddistributorv1.ShardStatus_SHARD_STATUS_INVALID
	case types.ShardStatusREADY:
		result = sharddistributorv1.ShardStatus_SHARD_STATUS_READY
	case types.ShardStatusDONE:
		result = sharddistributorv1.ShardStatus_SHARD_STATUS_DONE
	default:
		result = sharddistributorv1.ShardStatus_SHARD_STATUS_INVALID
	}
	return result
}

func toShardDistributorShardStatus(status sharddistributorv1.ShardStatus) types.ShardStatus {
	var result types.ShardStatus
	switch status {
	case sharddistributorv1.ShardStatus_SHARD_STATUS_READY:
		result = types.ShardStatusREADY
	case sharddistributorv1.ShardStatus_SHARD_STATUS_DONE:
		result = types.ShardStatusDONE
	default:
		result = types.ShardStatusINVALID
	}
	return result
}

func fromShardDistributorAssignmentStatus(status types.AssignmentStatus) sharddistributorv1.AssignmentStatus {
	var result sharddistributorv1.AssignmentStatus
	switch status {
	case types.AssignmentStatusINVALID:
		result = sharddistributorv1.AssignmentStatus_ASSIGNMENT_STATUS_INVALID
	case types.AssignmentStatusREADY:
		result = sharddistributorv1.AssignmentStatus_ASSIGNMENT_STATUS_READY
	default:
		result = sharddistributorv1.AssignmentStatus_ASSIGNMENT_STATUS_INVALID
	}
	return result
}

func toShardDistributorAssignmentStatus(status sharddistributorv1.AssignmentStatus) types.AssignmentStatus {
	var result types.AssignmentStatus
	switch status {
	case sharddistributorv1.AssignmentStatus_ASSIGNMENT_STATUS_READY:
		result = types.AssignmentStatusREADY
	default:
		result = types.AssignmentStatusINVALID
	}
	return result
}

func fromShardDistributorShardStatusReports(reports map[string]*types.ShardStatusReport) map[string]*sharddistributorv1.ShardStatusReport {
	if reports == nil {
		return nil
	}

	result := make(map[string]*sharddistributorv1.ShardStatusReport, len(reports))
	for shardKey, report := range reports {
		status := fromShardDistributorShardStatus(report.GetStatus())
		result[shardKey] = &sharddistributorv1.ShardStatusReport{
			Status:    status,
			ShardLoad: report.GetShardLoad(),
		}
	}
	return result
}

func toShardDistributorShardStatusReports(reports map[string]*sharddistributorv1.ShardStatusReport) map[string]*types.ShardStatusReport {
	if reports == nil {
		return nil
	}

	result := make(map[string]*types.ShardStatusReport, len(reports))
	for shardKey, report := range reports {
		status := toShardDistributorShardStatus(report.GetStatus())
		result[shardKey] = &types.ShardStatusReport{
			Status:    status,
			ShardLoad: report.GetShardLoad(),
		}
	}
	return result
}

func fromShardDistributorShardAssignments(assignments map[string]*types.ShardAssignment) map[string]*sharddistributorv1.ShardAssignment {
	if assignments == nil {
		return nil
	}

	result := make(map[string]*sharddistributorv1.ShardAssignment, len(assignments))
	for shardKey, assignment := range assignments {
		status := fromShardDistributorAssignmentStatus(assignment.GetStatus())
		result[shardKey] = &sharddistributorv1.ShardAssignment{
			Status: status,
		}
	}
	return result
}

func toShardDistributorShardAssignments(assignments map[string]*sharddistributorv1.ShardAssignment) map[string]*types.ShardAssignment {
	if assignments == nil {
		return nil
	}

	result := make(map[string]*types.ShardAssignment, len(assignments))
	for shardKey, assignment := range assignments {
		status := toShardDistributorAssignmentStatus(assignment.GetStatus())
		result[shardKey] = &types.ShardAssignment{
			Status: status,
		}
	}
	return result
}

// FromShardDistributorWatchNamespaceStateRequest converts a types.WatchNamespaceStateRequest to a sharddistributor.WatchNamespaceStateRequest
func FromShardDistributorWatchNamespaceStateRequest(t *types.WatchNamespaceStateRequest) *sharddistributorv1.WatchNamespaceStateRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.WatchNamespaceStateRequest{
		Namespace: t.GetNamespace(),
	}
}

// ToShardDistributorWatchNamespaceStateRequest converts a sharddistributor.WatchNamespaceStateRequest to a types.WatchNamespaceStateRequest
func ToShardDistributorWatchNamespaceStateRequest(t *sharddistributorv1.WatchNamespaceStateRequest) *types.WatchNamespaceStateRequest {
	if t == nil {
		return nil
	}
	return &types.WatchNamespaceStateRequest{
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorWatchNamespaceStateResponse converts a types.WatchNamespaceStateResponse to a sharddistributor.WatchNamespaceStateResponse
func FromShardDistributorWatchNamespaceStateResponse(t *types.WatchNamespaceStateResponse) *sharddistributorv1.WatchNamespaceStateResponse {
	if t == nil {
		return nil
	}

	var executors []*sharddistributorv1.ExecutorInfo

	for _, executor := range t.GetExecutors() {
		// Convert the Shards
		shards := make([]*sharddistributorv1.Shard, 0, len(executor.GetAssignedShards()))
		for _, shard := range executor.GetAssignedShards() {
			shards = append(shards, &sharddistributorv1.Shard{
				ShardKey: shard.GetShardKey(),
			})
		}
		executors = append(executors, &sharddistributorv1.ExecutorInfo{
			ExecutorId: executor.GetExecutorID(),
			Metadata:   executor.GetMetadata(),
			Shards:     shards,
		})
	}

	rangeAssignments := fromShardDistributorRangeAssignments(t.GetRangeAssignments())

	return &sharddistributorv1.WatchNamespaceStateResponse{
		Executors:          executors,
		DrainedShardKeys:   t.GetDrainedShardKeys(),
		AssignmentRevision: t.GetAssignmentRevision(),
		RangeAssignments:   rangeAssignments,
		ShardNum:           t.GetShardNum(),
	}
}

// ToShardDistributorWatchNamespaceStateResponse converts a sharddistributor.WatchNamespaceStateResponse to a types.WatchNamespaceStateResponse
func ToShardDistributorWatchNamespaceStateResponse(t *sharddistributorv1.WatchNamespaceStateResponse) *types.WatchNamespaceStateResponse {
	if t == nil {
		return nil
	}

	var executors []*types.ExecutorShardAssignment
	if t.GetExecutors() != nil {
		executors = make([]*types.ExecutorShardAssignment, 0, len(t.GetExecutors()))
		for _, executor := range t.GetExecutors() {
			// Convert the Shards
			shards := make([]*types.Shard, 0, len(executor.GetShards()))
			for _, shard := range executor.GetShards() {
				shards = append(shards, &types.Shard{
					ShardKey: shard.GetShardKey(),
				})
			}

			executors = append(executors, &types.ExecutorShardAssignment{
				ExecutorID:     executor.GetExecutorId(),
				Metadata:       executor.GetMetadata(),
				AssignedShards: shards,
			})
		}
	}

	rangeAssignments := toShardDistributorRangeAssignments(t.GetRangeAssignments())

	return &types.WatchNamespaceStateResponse{
		Executors:          executors,
		DrainedShardKeys:   t.GetDrainedShardKeys(),
		AssignmentRevision: t.GetAssignmentRevision(),
		RangeAssignments:   rangeAssignments,
		ShardNum:           t.GetShardNum(),
	}
}

// FromShardDistributorGetNamespaceStateIfNewerRequest converts a types.GetNamespaceStateIfNewerRequest to a sharddistributor GetNamespaceStateIfNewerRequest.
func FromShardDistributorGetNamespaceStateIfNewerRequest(t *types.GetNamespaceStateIfNewerRequest) *sharddistributorv1.GetNamespaceStateIfNewerRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetNamespaceStateIfNewerRequest{
		Namespace:          t.GetNamespace(),
		AssignmentRevision: t.GetAssignmentRevision(),
	}
}

// ToShardDistributorGetNamespaceStateIfNewerRequest converts a sharddistributor GetNamespaceStateIfNewerRequest to a types.GetNamespaceStateIfNewerRequest.
func ToShardDistributorGetNamespaceStateIfNewerRequest(t *sharddistributorv1.GetNamespaceStateIfNewerRequest) *types.GetNamespaceStateIfNewerRequest {
	if t == nil {
		return nil
	}
	return &types.GetNamespaceStateIfNewerRequest{
		Namespace:          t.GetNamespace(),
		AssignmentRevision: t.GetAssignmentRevision(),
	}
}

// FromShardDistributorGetNamespaceStateIfNewerResponse converts a types.GetNamespaceStateIfNewerResponse to a sharddistributor GetNamespaceStateIfNewerResponse.
func FromShardDistributorGetNamespaceStateIfNewerResponse(t *types.GetNamespaceStateIfNewerResponse) *sharddistributorv1.GetNamespaceStateIfNewerResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetNamespaceStateIfNewerResponse{
		AssignmentRevision: t.GetAssignmentRevision(),
		State:              FromShardDistributorWatchNamespaceStateResponse(t.GetState()),
	}
}

// ToShardDistributorGetNamespaceStateIfNewerResponse converts a sharddistributor GetNamespaceStateIfNewerResponse to a types.GetNamespaceStateIfNewerResponse.
func ToShardDistributorGetNamespaceStateIfNewerResponse(t *sharddistributorv1.GetNamespaceStateIfNewerResponse) *types.GetNamespaceStateIfNewerResponse {
	if t == nil {
		return nil
	}
	return &types.GetNamespaceStateIfNewerResponse{
		AssignmentRevision: t.GetAssignmentRevision(),
		State:              ToShardDistributorWatchNamespaceStateResponse(t.GetState()),
	}
}

// FromShardDistributorGetNamespaceStateRequest converts a types.GetNamespaceStateRequest to a sharddistributor GetNamespaceStateRequest.
func FromShardDistributorGetNamespaceStateRequest(t *types.GetNamespaceStateRequest) *sharddistributorv1.GetNamespaceStateRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetNamespaceStateRequest{
		Namespace: t.GetNamespace(),
	}
}

// ToShardDistributorGetNamespaceStateRequest converts a sharddistributor GetNamespaceStateRequest to a types.GetNamespaceStateRequest.
func ToShardDistributorGetNamespaceStateRequest(t *sharddistributorv1.GetNamespaceStateRequest) *types.GetNamespaceStateRequest {
	if t == nil {
		return nil
	}
	return &types.GetNamespaceStateRequest{
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorGetNamespaceStateResponse converts a types.GetNamespaceStateResponse to a sharddistributor GetNamespaceStateResponse.
func FromShardDistributorGetNamespaceStateResponse(t *types.GetNamespaceStateResponse) *sharddistributorv1.GetNamespaceStateResponse {
	if t == nil {
		return nil
	}

	var executors []*sharddistributorv1.NamespaceExecutorState
	if t.GetExecutors() != nil {
		executors = make([]*sharddistributorv1.NamespaceExecutorState, 0, len(t.GetExecutors()))
		for _, ex := range t.GetExecutors() {
			executors = append(executors, fromShardDistributorNamespaceExecutorState(ex))
		}
	}

	return &sharddistributorv1.GetNamespaceStateResponse{
		Namespace: t.GetNamespace(),
		Executors: executors,
	}
}

// fromShardDistributorNamespaceExecutorState converts a types.NamespaceExecutorState to its proto counterpart.
func fromShardDistributorNamespaceExecutorState(ex *types.NamespaceExecutorState) *sharddistributorv1.NamespaceExecutorState {
	if ex == nil {
		return nil
	}

	status := fromShardDistributorExecutorStatus(ex.GetStatus())
	var assigned []*sharddistributorv1.AssignedShardState
	if ex.GetAssignedShards() != nil {
		assigned = make([]*sharddistributorv1.AssignedShardState, 0, len(ex.GetAssignedShards()))
		for _, sh := range ex.GetAssignedShards() {
			assignmentStatus := fromShardDistributorAssignmentStatus(sh.GetAssignmentStatus())
			assigned = append(assigned, &sharddistributorv1.AssignedShardState{
				ShardKey:                 sh.GetShardKey(),
				AssignmentStatus:         assignmentStatus,
				AssignedStateModRevision: sh.GetAssignedStateModRevision(),
			})
		}
	}

	lastHB := ex.GetLastHeartbeat()
	return &sharddistributorv1.NamespaceExecutorState{
		ExecutorId:     ex.GetExecutorID(),
		Status:         status,
		LastHeartbeat:  timeToTimestamp(&lastHB),
		Metadata:       ex.GetMetadata(),
		AssignedShards: assigned,
		HostMetadata:   fromShardDistributorHostMetadata(ex.GetHostMetadata()),
	}
}

// ToShardDistributorGetNamespaceStateResponse converts a sharddistributor GetNamespaceStateResponse to a types.GetNamespaceStateResponse.
func ToShardDistributorGetNamespaceStateResponse(t *sharddistributorv1.GetNamespaceStateResponse) *types.GetNamespaceStateResponse {
	if t == nil {
		return nil
	}

	var executors []*types.NamespaceExecutorState
	if t.GetExecutors() != nil {
		executors = make([]*types.NamespaceExecutorState, 0, len(t.GetExecutors()))
		for _, ex := range t.GetExecutors() {
			executors = append(executors, toShardDistributorNamespaceExecutorState(ex))
		}
	}

	return &types.GetNamespaceStateResponse{
		Namespace: t.GetNamespace(),
		Executors: executors,
	}
}

// toShardDistributorNamespaceExecutorState converts a proto NamespaceExecutorState to its types counterpart.
func toShardDistributorNamespaceExecutorState(ex *sharddistributorv1.NamespaceExecutorState) *types.NamespaceExecutorState {
	if ex == nil {
		return nil
	}

	status := toShardDistributorExecutorStatus(ex.GetStatus())
	var assigned []*types.ExecutorAssignedShardState
	if ex.GetAssignedShards() != nil {
		assigned = make([]*types.ExecutorAssignedShardState, 0, len(ex.GetAssignedShards()))
		for _, sh := range ex.GetAssignedShards() {
			assignmentStatus := toShardDistributorAssignmentStatus(sh.GetAssignmentStatus())
			assigned = append(assigned, &types.ExecutorAssignedShardState{
				ShardKey:                 sh.GetShardKey(),
				AssignmentStatus:         assignmentStatus,
				AssignedStateModRevision: sh.GetAssignedStateModRevision(),
			})
		}
	}

	lastHB := timestampToTimeVal(ex.GetLastHeartbeat())
	return &types.NamespaceExecutorState{
		ExecutorID:     ex.GetExecutorId(),
		Status:         status,
		LastHeartbeat:  lastHB,
		Metadata:       ex.GetMetadata(),
		AssignedShards: assigned,
		HostMetadata:   toShardDistributorHostMetadata(ex.GetHostMetadata()),
	}
}

// FromShardDistributorGetFullNamespaceStateRequest converts a types.GetFullNamespaceStateRequest to a sharddistributor GetFullNamespaceStateRequest.
func FromShardDistributorGetFullNamespaceStateRequest(t *types.GetFullNamespaceStateRequest) *sharddistributorv1.GetFullNamespaceStateRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetFullNamespaceStateRequest{
		Namespace: t.GetNamespace(),
	}
}

// ToShardDistributorGetFullNamespaceStateRequest converts a sharddistributor GetFullNamespaceStateRequest to a types.GetFullNamespaceStateRequest.
func ToShardDistributorGetFullNamespaceStateRequest(t *sharddistributorv1.GetFullNamespaceStateRequest) *types.GetFullNamespaceStateRequest {
	if t == nil {
		return nil
	}
	return &types.GetFullNamespaceStateRequest{
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorGetFullNamespaceStateResponse converts a types.GetFullNamespaceStateResponse to a sharddistributor GetFullNamespaceStateResponse.
func FromShardDistributorGetFullNamespaceStateResponse(t *types.GetFullNamespaceStateResponse) *sharddistributorv1.GetFullNamespaceStateResponse {
	if t == nil {
		return nil
	}

	var executors map[string]*sharddistributorv1.HeartbeatState
	if t.GetExecutors() != nil {
		executors = make(map[string]*sharddistributorv1.HeartbeatState, len(t.GetExecutors()))
		for executorID, executor := range t.GetExecutors() {
			executors[executorID] = fromShardDistributorHeartbeatState(executor)
		}
	}

	var shardStats map[string]*sharddistributorv1.ShardStatistics
	if t.GetShardStats() != nil {
		shardStats = make(map[string]*sharddistributorv1.ShardStatistics, len(t.GetShardStats()))
		for shardKey, statistics := range t.GetShardStats() {
			shardStats[shardKey] = fromShardDistributorShardStatistics(statistics)
		}
	}

	var shardAssignments map[string]*sharddistributorv1.AssignedState
	if t.GetShardAssignments() != nil {
		shardAssignments = make(map[string]*sharddistributorv1.AssignedState, len(t.GetShardAssignments()))
		for executorID, assignment := range t.GetShardAssignments() {
			shardAssignments[executorID] = fromShardDistributorAssignedState(assignment)
		}
	}

	var drainedHosts map[string]*sharddistributorv1.DrainedHost
	if t.GetDrainedHosts() != nil {
		drainedHosts = make(map[string]*sharddistributorv1.DrainedHost, len(t.GetDrainedHosts()))
		for hostname, host := range t.GetDrainedHosts() {
			drainedHosts[hostname] = fromShardDistributorDrainedHost(host)
		}
	}

	rangeAssignments := fromShardDistributorRangeAssignments(t.GetRangeAssignments())

	return &sharddistributorv1.GetFullNamespaceStateResponse{
		Namespace:        t.GetNamespace(),
		Executors:        executors,
		ShardStats:       shardStats,
		ShardAssignments: shardAssignments,
		DrainedShards:    t.GetDrainedShards(),
		DrainedHosts:     drainedHosts,
		RangeAssignments: rangeAssignments,
	}
}

func fromShardDistributorHeartbeatState(t *types.HeartbeatState) *sharddistributorv1.HeartbeatState {
	if t == nil {
		return nil
	}

	lastHeartbeat := t.GetLastHeartbeat()
	status := fromShardDistributorExecutorStatus(t.GetStatus())
	reportedShards := fromShardDistributorShardStatusReports(t.GetReportedShards())
	return &sharddistributorv1.HeartbeatState{
		LastHeartbeat:  timeToTimestamp(&lastHeartbeat),
		Status:         status,
		ReportedShards: reportedShards,
		Metadata:       t.GetMetadata(),
	}
}

func fromShardDistributorShardStatistics(t *types.ShardStatistics) *sharddistributorv1.ShardStatistics {
	if t == nil {
		return nil
	}
	lastUpdateTime := t.GetLastUpdateTime()
	lastMoveTime := t.GetLastMoveTime()
	return &sharddistributorv1.ShardStatistics{
		SmoothedLoad:   t.GetSmoothedLoad(),
		LastUpdateTime: timeToTimestamp(&lastUpdateTime),
		LastMoveTime:   timeToTimestamp(&lastMoveTime),
	}
}

func fromShardDistributorAssignedState(t *types.AssignedState) *sharddistributorv1.AssignedState {
	if t == nil {
		return nil
	}

	assignedShards := fromShardDistributorShardAssignments(t.GetAssignedShards())
	var handoverStats map[string]*sharddistributorv1.ShardHandoverStats
	if t.GetShardHandoverStats() != nil {
		handoverStats = make(map[string]*sharddistributorv1.ShardHandoverStats, len(t.GetShardHandoverStats()))
		for shardKey, statistics := range t.GetShardHandoverStats() {
			var handoverType sharddistributorv1.HandoverType
			switch statistics.GetHandoverType() {
			case types.HandoverTypeINVALID:
				handoverType = sharddistributorv1.HandoverType_HANDOVER_TYPE_INVALID
			case types.HandoverTypeGRACEFUL:
				handoverType = sharddistributorv1.HandoverType_HANDOVER_TYPE_GRACEFUL
			case types.HandoverTypeEMERGENCY:
				handoverType = sharddistributorv1.HandoverType_HANDOVER_TYPE_EMERGENCY
			default:
				handoverType = sharddistributorv1.HandoverType_HANDOVER_TYPE_INVALID
			}
			previousHeartbeat := statistics.GetPreviousExecutorLastHeartbeatTime()
			handoverStats[shardKey] = &sharddistributorv1.ShardHandoverStats{
				PreviousExecutorLastHeartbeatTime: timeToTimestamp(&previousHeartbeat),
				HandoverType:                      handoverType,
			}
		}
	}

	lastUpdated := t.GetLastUpdated()
	return &sharddistributorv1.AssignedState{
		AssignedShards:     assignedShards,
		ShardHandoverStats: handoverStats,
		LastUpdated:        timeToTimestamp(&lastUpdated),
		ModRevision:        t.GetModRevision(),
	}
}

// ToShardDistributorGetFullNamespaceStateResponse converts a sharddistributor GetFullNamespaceStateResponse to a types.GetFullNamespaceStateResponse.
func ToShardDistributorGetFullNamespaceStateResponse(t *sharddistributorv1.GetFullNamespaceStateResponse) *types.GetFullNamespaceStateResponse {
	if t == nil {
		return nil
	}

	var executors map[string]*types.HeartbeatState
	if t.GetExecutors() != nil {
		executors = make(map[string]*types.HeartbeatState, len(t.GetExecutors()))
		for executorID, executor := range t.GetExecutors() {
			executors[executorID] = toShardDistributorHeartbeatState(executor)
		}
	}

	var shardStats map[string]*types.ShardStatistics
	if t.GetShardStats() != nil {
		shardStats = make(map[string]*types.ShardStatistics, len(t.GetShardStats()))
		for shardKey, statistics := range t.GetShardStats() {
			shardStats[shardKey] = toShardDistributorShardStatistics(statistics)
		}
	}

	var shardAssignments map[string]*types.AssignedState
	if t.GetShardAssignments() != nil {
		shardAssignments = make(map[string]*types.AssignedState, len(t.GetShardAssignments()))
		for executorID, assignment := range t.GetShardAssignments() {
			shardAssignments[executorID] = toShardDistributorAssignedState(assignment)
		}
	}

	var drainedHosts map[string]*types.DrainedHost
	if t.GetDrainedHosts() != nil {
		drainedHosts = make(map[string]*types.DrainedHost, len(t.GetDrainedHosts()))
		for hostname, host := range t.GetDrainedHosts() {
			drainedHosts[hostname] = toShardDistributorDrainedHost(host)
		}
	}

	rangeAssignments := toShardDistributorRangeAssignments(t.GetRangeAssignments())

	return &types.GetFullNamespaceStateResponse{
		Namespace:        t.GetNamespace(),
		Executors:        executors,
		ShardStats:       shardStats,
		ShardAssignments: shardAssignments,
		DrainedShards:    t.GetDrainedShards(),
		DrainedHosts:     drainedHosts,
		RangeAssignments: rangeAssignments,
	}
}

func toShardDistributorHeartbeatState(t *sharddistributorv1.HeartbeatState) *types.HeartbeatState {
	if t == nil {
		return nil
	}

	status := toShardDistributorExecutorStatus(t.GetStatus())
	reportedShards := toShardDistributorShardStatusReports(t.GetReportedShards())
	return &types.HeartbeatState{
		LastHeartbeat:  timestampToTimeVal(t.GetLastHeartbeat()),
		Status:         status,
		ReportedShards: reportedShards,
		Metadata:       t.GetMetadata(),
	}
}

func toShardDistributorShardStatistics(t *sharddistributorv1.ShardStatistics) *types.ShardStatistics {
	if t == nil {
		return nil
	}
	return &types.ShardStatistics{
		SmoothedLoad:   t.GetSmoothedLoad(),
		LastUpdateTime: timestampToTimeVal(t.GetLastUpdateTime()),
		LastMoveTime:   timestampToTimeVal(t.GetLastMoveTime()),
	}
}

func toShardDistributorAssignedState(t *sharddistributorv1.AssignedState) *types.AssignedState {
	if t == nil {
		return nil
	}

	assignedShards := toShardDistributorShardAssignments(t.GetAssignedShards())
	var handoverStats map[string]*types.ShardHandoverStats
	if t.GetShardHandoverStats() != nil {
		handoverStats = make(map[string]*types.ShardHandoverStats, len(t.GetShardHandoverStats()))
		for shardKey, statistics := range t.GetShardHandoverStats() {
			var handoverType types.HandoverType
			switch statistics.GetHandoverType() {
			case sharddistributorv1.HandoverType_HANDOVER_TYPE_INVALID:
				handoverType = types.HandoverTypeINVALID
			case sharddistributorv1.HandoverType_HANDOVER_TYPE_GRACEFUL:
				handoverType = types.HandoverTypeGRACEFUL
			case sharddistributorv1.HandoverType_HANDOVER_TYPE_EMERGENCY:
				handoverType = types.HandoverTypeEMERGENCY
			default:
				handoverType = types.HandoverTypeINVALID
			}
			handoverStats[shardKey] = &types.ShardHandoverStats{
				PreviousExecutorLastHeartbeatTime: timestampToTimeVal(statistics.GetPreviousExecutorLastHeartbeatTime()),
				HandoverType:                      handoverType,
			}
		}
	}

	return &types.AssignedState{
		AssignedShards:     assignedShards,
		ShardHandoverStats: handoverStats,
		LastUpdated:        timestampToTimeVal(t.GetLastUpdated()),
		ModRevision:        t.GetModRevision(),
	}
}

// FromShardDistributorGetExecutorStateRequest converts a types.GetExecutorStateRequest to a sharddistributor GetExecutorStateRequest.
func FromShardDistributorGetExecutorStateRequest(t *types.GetExecutorStateRequest) *sharddistributorv1.GetExecutorStateRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetExecutorStateRequest{
		Namespace:  t.GetNamespace(),
		ExecutorId: t.GetExecutorID(),
	}
}

// ToShardDistributorGetExecutorStateRequest converts a sharddistributor GetExecutorStateRequest to a types.GetExecutorStateRequest.
func ToShardDistributorGetExecutorStateRequest(t *sharddistributorv1.GetExecutorStateRequest) *types.GetExecutorStateRequest {
	if t == nil {
		return nil
	}
	return &types.GetExecutorStateRequest{
		Namespace:  t.GetNamespace(),
		ExecutorID: t.GetExecutorId(),
	}
}

// FromShardDistributorGetExecutorStateResponse converts a types.GetExecutorStateResponse to a sharddistributor GetExecutorStateResponse.
func FromShardDistributorGetExecutorStateResponse(t *types.GetExecutorStateResponse) *sharddistributorv1.GetExecutorStateResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetExecutorStateResponse{
		Namespace: t.GetNamespace(),
		Executor:  fromShardDistributorNamespaceExecutorState(t.GetExecutor()),
	}
}

// ToShardDistributorGetExecutorStateResponse converts a sharddistributor GetExecutorStateResponse to a types.GetExecutorStateResponse.
func ToShardDistributorGetExecutorStateResponse(t *sharddistributorv1.GetExecutorStateResponse) *types.GetExecutorStateResponse {
	if t == nil {
		return nil
	}
	return &types.GetExecutorStateResponse{
		Namespace: t.GetNamespace(),
		Executor:  toShardDistributorNamespaceExecutorState(t.GetExecutor()),
	}
}

// FromShardDistributorListNamespacesRequest converts a types.ListNamespacesRequest to a sharddistributor ListNamespacesRequest.
func FromShardDistributorListNamespacesRequest(t *types.ListNamespacesRequest) *sharddistributorv1.ListNamespacesRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.ListNamespacesRequest{}
}

// ToShardDistributorListNamespacesRequest converts a sharddistributor ListNamespacesRequest to a types.ListNamespacesRequest.
func ToShardDistributorListNamespacesRequest(t *sharddistributorv1.ListNamespacesRequest) *types.ListNamespacesRequest {
	if t == nil {
		return nil
	}
	return &types.ListNamespacesRequest{}
}

// FromShardDistributorListNamespacesResponse converts a types.ListNamespacesResponse to a sharddistributor ListNamespacesResponse.
func FromShardDistributorListNamespacesResponse(t *types.ListNamespacesResponse) *sharddistributorv1.ListNamespacesResponse {
	if t == nil {
		return nil
	}
	var namespaces []*sharddistributorv1.NamespaceConfig
	if t.GetNamespaces() != nil {
		namespaces = make([]*sharddistributorv1.NamespaceConfig, 0, len(t.GetNamespaces()))
		for _, ns := range t.GetNamespaces() {
			namespaces = append(namespaces, fromShardDistributorNamespaceConfig(ns))
		}
	}
	return &sharddistributorv1.ListNamespacesResponse{
		Namespaces: namespaces,
	}
}

// ToShardDistributorListNamespacesResponse converts a sharddistributor ListNamespacesResponse to a types.ListNamespacesResponse.
func ToShardDistributorListNamespacesResponse(t *sharddistributorv1.ListNamespacesResponse) *types.ListNamespacesResponse {
	if t == nil {
		return nil
	}
	var namespaces []*types.NamespaceConfig
	if t.GetNamespaces() != nil {
		namespaces = make([]*types.NamespaceConfig, 0, len(t.GetNamespaces()))
		for _, ns := range t.GetNamespaces() {
			namespaces = append(namespaces, toShardDistributorNamespaceConfig(ns))
		}
	}
	return &types.ListNamespacesResponse{
		Namespaces: namespaces,
	}
}

func fromShardDistributorNamespaceConfig(t *types.NamespaceConfig) *sharddistributorv1.NamespaceConfig {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.NamespaceConfig{
		Name:     t.GetName(),
		Type:     t.GetType(),
		Mode:     t.GetMode(),
		ShardNum: t.GetShardNum(),
	}
}

func toShardDistributorNamespaceConfig(t *sharddistributorv1.NamespaceConfig) *types.NamespaceConfig {
	if t == nil {
		return nil
	}
	return &types.NamespaceConfig{
		Name:     t.GetName(),
		Type:     t.GetType(),
		Mode:     t.GetMode(),
		ShardNum: t.GetShardNum(),
	}
}

// FromShardDistributorDrainShardsRequest converts a types.DrainShardsRequest to its proto counterpart.
func FromShardDistributorDrainShardsRequest(t *types.DrainShardsRequest) *sharddistributorv1.DrainShardsRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.DrainShardsRequest{
		Namespace: t.GetNamespace(),
		ShardKeys: t.GetShardKeys(),
	}
}

// ToShardDistributorDrainShardsRequest converts a proto DrainShardsRequest to its types counterpart.
func ToShardDistributorDrainShardsRequest(t *sharddistributorv1.DrainShardsRequest) *types.DrainShardsRequest {
	if t == nil {
		return nil
	}
	return &types.DrainShardsRequest{
		Namespace: t.GetNamespace(),
		ShardKeys: t.GetShardKeys(),
	}
}

// FromShardDistributorUndrainShardsRequest converts a types.UndrainShardsRequest to its proto counterpart.
func FromShardDistributorUndrainShardsRequest(t *types.UndrainShardsRequest) *sharddistributorv1.UndrainShardsRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.UndrainShardsRequest{
		Namespace: t.GetNamespace(),
		ShardKeys: t.GetShardKeys(),
	}
}

// ToShardDistributorUndrainShardsRequest converts a proto UndrainShardsRequest to its types counterpart.
func ToShardDistributorUndrainShardsRequest(t *sharddistributorv1.UndrainShardsRequest) *types.UndrainShardsRequest {
	if t == nil {
		return nil
	}
	return &types.UndrainShardsRequest{
		Namespace: t.GetNamespace(),
		ShardKeys: t.GetShardKeys(),
	}
}

// FromShardDistributorUndrainShardsResponse converts a types.UndrainShardsResponse to its proto counterpart.
func FromShardDistributorUndrainShardsResponse(t *types.UndrainShardsResponse) *sharddistributorv1.UndrainShardsResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.UndrainShardsResponse{
		UndrainedShardKeys: t.GetUndrainedShardKeys(),
	}
}

// ToShardDistributorUndrainShardsResponse converts a proto UndrainShardsResponse to its types counterpart.
func ToShardDistributorUndrainShardsResponse(t *sharddistributorv1.UndrainShardsResponse) *types.UndrainShardsResponse {
	if t == nil {
		return nil
	}
	return &types.UndrainShardsResponse{
		UndrainedShardKeys: t.GetUndrainedShardKeys(),
	}
}

// FromShardDistributorGetDrainedShardsRequest converts a types.GetDrainedShardsRequest to its proto counterpart.
func FromShardDistributorGetDrainedShardsRequest(t *types.GetDrainedShardsRequest) *sharddistributorv1.GetDrainedShardsRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetDrainedShardsRequest{
		Namespace: t.GetNamespace(),
	}
}

// ToShardDistributorGetDrainedShardsRequest converts a proto GetDrainedShardsRequest to its types counterpart.
func ToShardDistributorGetDrainedShardsRequest(t *sharddistributorv1.GetDrainedShardsRequest) *types.GetDrainedShardsRequest {
	if t == nil {
		return nil
	}
	return &types.GetDrainedShardsRequest{
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorGetDrainedShardsResponse converts a types.GetDrainedShardsResponse to its proto counterpart.
func FromShardDistributorGetDrainedShardsResponse(t *types.GetDrainedShardsResponse) *sharddistributorv1.GetDrainedShardsResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetDrainedShardsResponse{
		Namespace: t.GetNamespace(),
		ShardKeys: t.GetShardKeys(),
	}
}

// ToShardDistributorGetDrainedShardsResponse converts a proto GetDrainedShardsResponse to its types counterpart.
func ToShardDistributorGetDrainedShardsResponse(t *sharddistributorv1.GetDrainedShardsResponse) *types.GetDrainedShardsResponse {
	if t == nil {
		return nil
	}
	return &types.GetDrainedShardsResponse{
		Namespace: t.GetNamespace(),
		ShardKeys: t.GetShardKeys(),
	}
}

func fromShardDistributorDrainedHost(t *types.DrainedHost) *sharddistributorv1.DrainedHost {
	if t == nil {
		return nil
	}
	drainedAt := t.GetDrainedAt()
	return &sharddistributorv1.DrainedHost{
		Hostname:  t.GetHostname(),
		DrainedAt: timeToTimestamp(&drainedAt),
		DrainedBy: t.GetDrainedBy(),
		Reason:    t.GetReason(),
	}
}

func toShardDistributorDrainedHost(t *sharddistributorv1.DrainedHost) *types.DrainedHost {
	if t == nil {
		return nil
	}
	return &types.DrainedHost{
		Hostname:  t.GetHostname(),
		DrainedAt: timestampToTimeVal(t.GetDrainedAt()),
		DrainedBy: t.GetDrainedBy(),
		Reason:    t.GetReason(),
	}
}

func fromShardDistributorDrainedHosts(hosts []*types.DrainedHost) []*sharddistributorv1.DrainedHost {
	if hosts == nil {
		return nil
	}
	out := make([]*sharddistributorv1.DrainedHost, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, fromShardDistributorDrainedHost(host))
	}
	return out
}

func toShardDistributorDrainedHosts(hosts []*sharddistributorv1.DrainedHost) []*types.DrainedHost {
	if hosts == nil {
		return nil
	}
	out := make([]*types.DrainedHost, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, toShardDistributorDrainedHost(host))
	}
	return out
}

// FromShardDistributorDrainHostsRequest converts a types.DrainHostsRequest to its proto counterpart.
func FromShardDistributorDrainHostsRequest(t *types.DrainHostsRequest) *sharddistributorv1.DrainHostsRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.DrainHostsRequest{
		Namespace: t.GetNamespace(),
		Hosts:     fromShardDistributorDrainedHosts(t.GetHosts()),
	}
}

// ToShardDistributorDrainHostsRequest converts a proto DrainHostsRequest to its types counterpart.
func ToShardDistributorDrainHostsRequest(t *sharddistributorv1.DrainHostsRequest) *types.DrainHostsRequest {
	if t == nil {
		return nil
	}
	return &types.DrainHostsRequest{
		Namespace: t.GetNamespace(),
		Hosts:     toShardDistributorDrainedHosts(t.GetHosts()),
	}
}

// FromShardDistributorUndrainHostsRequest converts a types.UndrainHostsRequest to its proto counterpart.
func FromShardDistributorUndrainHostsRequest(t *types.UndrainHostsRequest) *sharddistributorv1.UndrainHostsRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.UndrainHostsRequest{
		Namespace: t.GetNamespace(),
		Hostnames: t.GetHostnames(),
	}
}

// ToShardDistributorUndrainHostsRequest converts a proto UndrainHostsRequest to its types counterpart.
func ToShardDistributorUndrainHostsRequest(t *sharddistributorv1.UndrainHostsRequest) *types.UndrainHostsRequest {
	if t == nil {
		return nil
	}
	return &types.UndrainHostsRequest{
		Namespace: t.GetNamespace(),
		Hostnames: t.GetHostnames(),
	}
}

// FromShardDistributorUndrainHostsResponse converts a types.UndrainHostsResponse to its proto counterpart.
func FromShardDistributorUndrainHostsResponse(t *types.UndrainHostsResponse) *sharddistributorv1.UndrainHostsResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.UndrainHostsResponse{
		UndrainedHostnames: t.GetUndrainedHostnames(),
	}
}

// ToShardDistributorUndrainHostsResponse converts a proto UndrainHostsResponse to its types counterpart.
func ToShardDistributorUndrainHostsResponse(t *sharddistributorv1.UndrainHostsResponse) *types.UndrainHostsResponse {
	if t == nil {
		return nil
	}
	return &types.UndrainHostsResponse{
		UndrainedHostnames: t.GetUndrainedHostnames(),
	}
}

// FromShardDistributorGetDrainedHostsRequest converts a types.GetDrainedHostsRequest to its proto counterpart.
func FromShardDistributorGetDrainedHostsRequest(t *types.GetDrainedHostsRequest) *sharddistributorv1.GetDrainedHostsRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetDrainedHostsRequest{
		Namespace: t.GetNamespace(),
	}
}

// ToShardDistributorGetDrainedHostsRequest converts a proto GetDrainedHostsRequest to its types counterpart.
func ToShardDistributorGetDrainedHostsRequest(t *sharddistributorv1.GetDrainedHostsRequest) *types.GetDrainedHostsRequest {
	if t == nil {
		return nil
	}
	return &types.GetDrainedHostsRequest{
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorGetDrainedHostsResponse converts a types.GetDrainedHostsResponse to its proto counterpart.
func FromShardDistributorGetDrainedHostsResponse(t *types.GetDrainedHostsResponse) *sharddistributorv1.GetDrainedHostsResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.GetDrainedHostsResponse{
		Namespace: t.GetNamespace(),
		Hosts:     fromShardDistributorDrainedHosts(t.GetHosts()),
	}
}

// ToShardDistributorGetDrainedHostsResponse converts a proto GetDrainedHostsResponse to its types counterpart.
func ToShardDistributorGetDrainedHostsResponse(t *sharddistributorv1.GetDrainedHostsResponse) *types.GetDrainedHostsResponse {
	if t == nil {
		return nil
	}
	return &types.GetDrainedHostsResponse{
		Namespace: t.GetNamespace(),
		Hosts:     toShardDistributorDrainedHosts(t.GetHosts()),
	}
}

// FromShardDistributorForceResetNamespaceRequest converts a types.ForceResetNamespaceRequest to a sharddistributor ForceResetNamespaceRequest.
func FromShardDistributorForceResetNamespaceRequest(t *types.ForceResetNamespaceRequest) *sharddistributorv1.ForceResetNamespaceRequest {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.ForceResetNamespaceRequest{
		Namespace: t.GetNamespace(),
	}
}

// ToShardDistributorForceResetNamespaceRequest converts a sharddistributor ForceResetNamespaceRequest to a types.ForceResetNamespaceRequest.
func ToShardDistributorForceResetNamespaceRequest(t *sharddistributorv1.ForceResetNamespaceRequest) *types.ForceResetNamespaceRequest {
	if t == nil {
		return nil
	}
	return &types.ForceResetNamespaceRequest{
		Namespace: t.GetNamespace(),
	}
}

// FromShardDistributorForceResetNamespaceResponse converts a types.ForceResetNamespaceResponse to a sharddistributor ForceResetNamespaceResponse.
func FromShardDistributorForceResetNamespaceResponse(t *types.ForceResetNamespaceResponse) *sharddistributorv1.ForceResetNamespaceResponse {
	if t == nil {
		return nil
	}
	return &sharddistributorv1.ForceResetNamespaceResponse{
		DeletedKeys: t.GetDeletedKeys(),
	}
}

// ToShardDistributorForceResetNamespaceResponse converts a sharddistributor ForceResetNamespaceResponse to a types.ForceResetNamespaceResponse.
func ToShardDistributorForceResetNamespaceResponse(t *sharddistributorv1.ForceResetNamespaceResponse) *types.ForceResetNamespaceResponse {
	if t == nil {
		return nil
	}
	return &types.ForceResetNamespaceResponse{
		DeletedKeys: t.GetDeletedKeys(),
	}
}

// fromShardDistributorRange encodes an unbounded upper bound as an empty high_exclusive.
func fromShardDistributorRange(t types.Range) *sharddistributorv1.Range {
	r := &sharddistributorv1.Range{LowInclusive: bytes.Clone(t.LowInclusive)}
	if !t.IsFinalRange() {
		r.HighExclusive = bytes.Clone(t.HighExclusive)
	}
	return r
}

// toShardDistributorRange decodes an empty high_exclusive as an unbounded range.
func toShardDistributorRange(t *sharddistributorv1.Range) types.Range {
	r := types.Range{LowInclusive: bytes.Clone(t.GetLowInclusive())}
	if len(t.GetHighExclusive()) != 0 {
		r.HighExclusive = bytes.Clone(t.GetHighExclusive())
	}
	return r
}

func fromShardDistributorRangeAssignments(assignments []*types.RangeAssignment) []*sharddistributorv1.RangeAssignment {
	if assignments == nil {
		return nil
	}
	out := make([]*sharddistributorv1.RangeAssignment, 0, len(assignments))
	for _, a := range assignments {
		out = append(out, &sharddistributorv1.RangeAssignment{
			Id:         a.GetID(),
			Range:      fromShardDistributorRange(a.GetRange()),
			ExecutorId: a.GetExecutorID(),
			Status:     fromShardDistributorAssignmentStatus(a.GetStatus()),
		})
	}
	return out
}

func toShardDistributorRangeAssignments(assignments []*sharddistributorv1.RangeAssignment) []*types.RangeAssignment {
	if assignments == nil {
		return nil
	}
	out := make([]*types.RangeAssignment, 0, len(assignments))
	for _, a := range assignments {
		out = append(out, &types.RangeAssignment{
			ID:         a.GetId(),
			Range:      toShardDistributorRange(a.GetRange()),
			ExecutorID: a.GetExecutorId(),
			Status:     toShardDistributorAssignmentStatus(a.GetStatus()),
		})
	}
	return out
}

func fromShardDistributorRangeLoadReports(reports map[string]*types.RangeLoadReport) map[string]*sharddistributorv1.RangeLoadReport {
	if reports == nil {
		return nil
	}
	out := make(map[string]*sharddistributorv1.RangeLoadReport, len(reports))
	for id, report := range reports {
		out[id] = &sharddistributorv1.RangeLoadReport{
			RangeLoad:    report.GetRangeLoad(),
			TopShardKeys: maps.Clone(report.GetTopShardKeys()),
		}
	}
	return out
}

func toShardDistributorRangeLoadReports(reports map[string]*sharddistributorv1.RangeLoadReport) map[string]*types.RangeLoadReport {
	if reports == nil {
		return nil
	}
	out := make(map[string]*types.RangeLoadReport, len(reports))
	for id, report := range reports {
		out[id] = &types.RangeLoadReport{
			RangeLoad:    report.GetRangeLoad(),
			TopShardKeys: maps.Clone(report.GetTopShardKeys()),
		}
	}
	return out
}
