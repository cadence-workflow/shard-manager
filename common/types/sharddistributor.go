package types

import (
	"fmt"
	"time"
)

//go:generate enumer -type=ExecutorStatus,ShardStatus,AssignmentStatus,MigrationMode,HandoverType,LoadBalancingMode -json -output sharddistributor_statuses_enumer_generated.go

type GetShardOwnerRequest struct {
	ShardKey  string
	Namespace string
}

func (v *GetShardOwnerRequest) GetShardKey() (o string) {
	if v != nil {
		return v.ShardKey
	}
	return
}

func (v *GetShardOwnerRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

type GetShardOwnerResponse struct {
	Owner     string
	Namespace string
	Metadata  map[string]string
}

func (v *GetShardOwnerResponse) GetOwner() (o string) {
	if v != nil {
		return v.Owner
	}
	return
}

func (v *GetShardOwnerResponse) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetShardOwnerResponse) GetMetadata() (o map[string]string) {
	if v != nil {
		return v.Metadata
	}
	return
}

type GetNamespaceStateRequest struct {
	Namespace string
}

func (v *GetNamespaceStateRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

type GetNamespaceStateResponse struct {
	Namespace string
	Executors []*NamespaceExecutorState
}

func (v *GetNamespaceStateResponse) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetNamespaceStateResponse) GetExecutors() (o []*NamespaceExecutorState) {
	if v != nil {
		return v.Executors
	}
	return
}

type GetFullNamespaceStateRequest struct {
	Namespace string
}

func (v *GetFullNamespaceStateRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

type GetFullNamespaceStateResponse struct {
	Namespace        string
	Executors        map[string]*HeartbeatState
	ShardStats       map[string]*ShardStatistics
	ShardAssignments map[string]*AssignedState
	DrainedShards    []string
	DrainedHosts     map[string]*DrainedHost
	RangeAssignments []*RangeAssignment
}

func (v *GetFullNamespaceStateResponse) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetFullNamespaceStateResponse) GetExecutors() (o map[string]*HeartbeatState) {
	if v != nil {
		return v.Executors
	}
	return
}

func (v *GetFullNamespaceStateResponse) GetShardStats() (o map[string]*ShardStatistics) {
	if v != nil {
		return v.ShardStats
	}
	return
}

func (v *GetFullNamespaceStateResponse) GetShardAssignments() (o map[string]*AssignedState) {
	if v != nil {
		return v.ShardAssignments
	}
	return
}

func (v *GetFullNamespaceStateResponse) GetDrainedShards() (o []string) {
	if v != nil {
		return v.DrainedShards
	}
	return
}

func (v *GetFullNamespaceStateResponse) GetDrainedHosts() (o map[string]*DrainedHost) {
	if v != nil {
		return v.DrainedHosts
	}
	return
}

func (v *GetFullNamespaceStateResponse) GetRangeAssignments() (o []*RangeAssignment) {
	if v != nil {
		return v.RangeAssignments
	}
	return
}

type HeartbeatState struct {
	LastHeartbeat  time.Time
	Status         ExecutorStatus
	ReportedShards map[string]*ShardStatusReport
	Metadata       map[string]string
}

func (v *HeartbeatState) GetLastHeartbeat() (o time.Time) {
	if v != nil {
		return v.LastHeartbeat
	}
	return
}

func (v *HeartbeatState) GetStatus() (o ExecutorStatus) {
	if v != nil {
		return v.Status
	}
	return
}

func (v *HeartbeatState) GetReportedShards() (o map[string]*ShardStatusReport) {
	if v != nil {
		return v.ReportedShards
	}
	return
}

func (v *HeartbeatState) GetMetadata() (o map[string]string) {
	if v != nil {
		return v.Metadata
	}
	return
}

type ShardStatistics struct {
	SmoothedLoad   float64
	LastUpdateTime time.Time
	LastMoveTime   time.Time
}

func (v *ShardStatistics) GetSmoothedLoad() (o float64) {
	if v != nil {
		return v.SmoothedLoad
	}
	return
}

func (v *ShardStatistics) GetLastUpdateTime() (o time.Time) {
	if v != nil {
		return v.LastUpdateTime
	}
	return
}

func (v *ShardStatistics) GetLastMoveTime() (o time.Time) {
	if v != nil {
		return v.LastMoveTime
	}
	return
}

type AssignedState struct {
	AssignedShards     map[string]*ShardAssignment
	ShardHandoverStats map[string]*ShardHandoverStats
	LastUpdated        time.Time
	ModRevision        int64
}

func (v *AssignedState) GetAssignedShards() (o map[string]*ShardAssignment) {
	if v != nil {
		return v.AssignedShards
	}
	return
}

func (v *AssignedState) GetShardHandoverStats() (o map[string]*ShardHandoverStats) {
	if v != nil {
		return v.ShardHandoverStats
	}
	return
}

func (v *AssignedState) GetLastUpdated() (o time.Time) {
	if v != nil {
		return v.LastUpdated
	}
	return
}

func (v *AssignedState) GetModRevision() (o int64) {
	if v != nil {
		return v.ModRevision
	}
	return
}

type ShardHandoverStats struct {
	PreviousExecutorLastHeartbeatTime time.Time
	HandoverType                      HandoverType
}

func (v *ShardHandoverStats) GetPreviousExecutorLastHeartbeatTime() (o time.Time) {
	if v != nil {
		return v.PreviousExecutorLastHeartbeatTime
	}
	return
}

func (v *ShardHandoverStats) GetHandoverType() (o HandoverType) {
	if v != nil {
		return v.HandoverType
	}
	return
}

type GetExecutorStateRequest struct {
	Namespace  string
	ExecutorID string
}

func (v *GetExecutorStateRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetExecutorStateRequest) GetExecutorID() (o string) {
	if v != nil {
		return v.ExecutorID
	}
	return
}

type GetExecutorStateResponse struct {
	Namespace string
	Executor  *NamespaceExecutorState
}

func (v *GetExecutorStateResponse) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetExecutorStateResponse) GetExecutor() (o *NamespaceExecutorState) {
	if v != nil {
		return v.Executor
	}
	return
}

type NamespaceExecutorState struct {
	ExecutorID     string
	Status         ExecutorStatus
	LastHeartbeat  time.Time
	Metadata       map[string]string
	AssignedShards []*ExecutorAssignedShardState
	HostMetadata   *HostMetadata
}

func (v *NamespaceExecutorState) GetExecutorID() (o string) {
	if v != nil {
		return v.ExecutorID
	}
	return
}

func (v *NamespaceExecutorState) GetStatus() (o ExecutorStatus) {
	if v != nil {
		return v.Status
	}
	return
}

func (v *NamespaceExecutorState) GetLastHeartbeat() (o time.Time) {
	if v != nil {
		return v.LastHeartbeat
	}
	return
}

func (v *NamespaceExecutorState) GetMetadata() (o map[string]string) {
	if v != nil {
		return v.Metadata
	}
	return
}

func (v *NamespaceExecutorState) GetAssignedShards() (o []*ExecutorAssignedShardState) {
	if v != nil {
		return v.AssignedShards
	}
	return
}

func (v *NamespaceExecutorState) GetHostMetadata() (o *HostMetadata) {
	if v != nil {
		return v.HostMetadata
	}
	return
}

type ExecutorAssignedShardState struct {
	ShardKey                 string
	AssignmentStatus         AssignmentStatus
	AssignedStateModRevision int64
}

func (v *ExecutorAssignedShardState) GetShardKey() (o string) {
	if v != nil {
		return v.ShardKey
	}
	return
}

func (v *ExecutorAssignedShardState) GetAssignmentStatus() (o AssignmentStatus) {
	if v != nil {
		return v.AssignmentStatus
	}
	return
}

func (v *ExecutorAssignedShardState) GetAssignedStateModRevision() (o int64) {
	if v != nil {
		return v.AssignedStateModRevision
	}
	return
}

type ListNamespacesRequest struct{}

// GetNamespace satisfies the metered-wrapper template which tags every scope
// with metrics.NamespaceTag. ListNamespaces is fleet-wide so this is always "".
func (v *ListNamespacesRequest) GetNamespace() string {
	return ""
}

type ListNamespacesResponse struct {
	Namespaces []*NamespaceConfig
}

func (v *ListNamespacesResponse) GetNamespaces() (o []*NamespaceConfig) {
	if v != nil {
		return v.Namespaces
	}
	return
}

// NamespaceConfig is the operator-visible static configuration of a namespace,
// loaded from the server's shardDistribution.namespaces YAML config at startup.
type NamespaceConfig struct {
	Name string
	// Type is the namespace type. Currently, the only supported type is "fixed".
	Type string
	// Mode is the migration mode (e.g. "onboarded", "local_pass", "distributed_pass").
	Mode string
	// ShardNum is the configured number of shards. Only for Type=="fixed".
	ShardNum int64
}

func (v *NamespaceConfig) GetName() (o string) {
	if v != nil {
		return v.Name
	}
	return
}

func (v *NamespaceConfig) GetType() (o string) {
	if v != nil {
		return v.Type
	}
	return
}

func (v *NamespaceConfig) GetMode() (o string) {
	if v != nil {
		return v.Mode
	}
	return
}

func (v *NamespaceConfig) GetShardNum() (o int64) {
	if v != nil {
		return v.ShardNum
	}
	return
}

type ForceResetNamespaceRequest struct {
	Namespace string
}

func (v *ForceResetNamespaceRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

type ForceResetNamespaceResponse struct {
	// DeletedKeys is the number of etcd keys removed under the namespace prefix
	DeletedKeys int64
}

func (v *ForceResetNamespaceResponse) GetDeletedKeys() (o int64) {
	if v != nil {
		return v.DeletedKeys
	}
	return
}

type NamespaceNotFoundError struct {
	Namespace string
}

func (n *NamespaceNotFoundError) Error() (o string) {
	if n != nil {
		return fmt.Sprintf("namespace %q not found", n.Namespace)
	}
	return
}

type ShardNotFoundError struct {
	Namespace string
	ShardKey  string
}

func (n *ShardNotFoundError) Error() (o string) {
	if n != nil {
		return fmt.Sprintf("shard not found %v:%v", n.Namespace, n.ShardKey)
	}
	return
}

// ShardDrainedError is returned when an operation is attempted on a shard
// that is currently in the drained list for its namespace.
type ShardDrainedError struct {
	Namespace string
	ShardKey  string
}

func (n *ShardDrainedError) Error() (o string) {
	if n != nil {
		return fmt.Sprintf("shard drained %v:%v", n.Namespace, n.ShardKey)
	}
	return
}

type ExecutorHeartbeatRequest struct {
	Namespace          string
	ExecutorID         string
	Status             ExecutorStatus
	ShardStatusReports map[string]*ShardStatusReport
	// RangeLoadReports is keyed by range ID and replaces ShardStatusReports in range mode.
	RangeLoadReports map[string]*RangeLoadReport
	Metadata         map[string]string
	HostMetadata     *HostMetadata
	// Tags are identifying attributes of the executor, such as its zone.
	Tags map[string]string
}

// HostMetadata carries host-level attributes reported on each heartbeat
type HostMetadata struct {
	HostName string `json:"host_name,omitempty"`
}

func (v *ExecutorHeartbeatRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *ExecutorHeartbeatRequest) GetExecutorID() (o string) {
	if v != nil {
		return v.ExecutorID
	}
	return
}

func (v *ExecutorHeartbeatRequest) GetStatus() (o ExecutorStatus) {
	if v != nil {
		return v.Status
	}
	return
}

func (v *ExecutorHeartbeatRequest) GetShardStatusReports() (o map[string]*ShardStatusReport) {
	if v != nil {
		return v.ShardStatusReports
	}
	return
}

func (v *ExecutorHeartbeatRequest) GetRangeLoadReports() (o map[string]*RangeLoadReport) {
	if v != nil {
		return v.RangeLoadReports
	}
	return
}

func (v *ExecutorHeartbeatRequest) GetMetadata() (o map[string]string) {
	if v != nil {
		return v.Metadata
	}
	return
}

func (v *ExecutorHeartbeatRequest) GetHostMetadata() (o *HostMetadata) {
	if v != nil {
		return v.HostMetadata
	}
	return
}

func (v *ExecutorHeartbeatRequest) GetTags() (o map[string]string) {
	if v != nil {
		return v.Tags
	}
	return
}

func (v *HostMetadata) GetHostName() (o string) {
	if v != nil {
		return v.HostName
	}
	return
}

// ExecutorStatus is persisted to the DB with a string value mapping.
// Beware - if we want to change the name - it should be backward compatible and should be done in two steps.
type ExecutorStatus int32

const (
	ExecutorStatusINVALID  ExecutorStatus = 0
	ExecutorStatusACTIVE   ExecutorStatus = 1
	ExecutorStatusDRAINING ExecutorStatus = 2
	ExecutorStatusDRAINED  ExecutorStatus = 3
)

type ShardStatusReport struct {
	Status    ShardStatus
	ShardLoad float64
}

func (v *ShardStatusReport) GetStatus() (o ShardStatus) {
	if v != nil {
		return v.Status
	}
	return
}

func (v *ShardStatusReport) GetShardLoad() (o float64) {
	if v != nil {
		return v.ShardLoad
	}
	return
}

// ShardStatus is persisted to the DB with a string value mapping.
// Beware - if we want to change the name - it should be backward compatible and should be done in two steps.
type ShardStatus int32

const (
	ShardStatusINVALID ShardStatus = 0
	ShardStatusREADY   ShardStatus = 1
	ShardStatusDONE    ShardStatus = 2
)

type ExecutorHeartbeatResponse struct {
	ShardAssignments map[string]*ShardAssignment
	RangeAssignments []*RangeAssignment
	MigrationMode    MigrationMode
}

func (v *ExecutorHeartbeatResponse) GetShardAssignments() (o map[string]*ShardAssignment) {
	if v != nil {
		return v.ShardAssignments
	}
	return
}

func (v *ExecutorHeartbeatResponse) GetRangeAssignments() (o []*RangeAssignment) {
	if v != nil {
		return v.RangeAssignments
	}
	return
}

func (v *ExecutorHeartbeatResponse) GetMigrationMode() (o MigrationMode) {
	if v != nil {
		return v.MigrationMode
	}
	return
}

type ShardAssignment struct {
	// Status indicates the current assignment status of the shard.
	Status AssignmentStatus `json:"status"`
	// Epoch increases whenever the shard changes owner. It is the store revision
	// of the write that gave the shard to its current owner.
	Epoch int64 `json:"epoch,omitempty"`
}

func (v *ShardAssignment) GetStatus() (o AssignmentStatus) {
	if v != nil {
		return v.Status
	}
	return
}

func (v *ShardAssignment) GetEpoch() (o int64) {
	if v != nil {
		return v.Epoch
	}
	return
}

// AssignmentStatus is persisted to the DB with a string value mapping.
// Beware - if we want to change the name - it should be backward compatible and should be done in two steps.
type AssignmentStatus int32

const (
	AssignmentStatusINVALID AssignmentStatus = 0
	AssignmentStatusREADY   AssignmentStatus = 1
)

// HandoverType is used to indicate the type of handover that occurred during shard reassignment.
// Type is persisted to the DB with a string value mapping.
// Beware - if we want to change the name - it should be backward compatible and should be done in two steps.
type HandoverType int32

const (
	HandoverTypeINVALID HandoverType = 0

	// HandoverTypeGRACEFUL
	// Graceful handover indicates that the shard was transferred in a way that allowed
	// the previous owner had a chance to finish processing before the shard was reassigned.
	HandoverTypeGRACEFUL HandoverType = 1

	// HandoverTypeEMERGENCY
	// Emergency handover indicates that the shard was transferred abruptly without
	// allowing the previous owner to finish processing.
	HandoverTypeEMERGENCY HandoverType = 2
)

// Ptr returns a pointer to the HandoverType value.
func (t HandoverType) Ptr() *HandoverType {
	return &t
}

type MigrationMode int32

const (
	MigrationModeINVALID          MigrationMode = 0
	MigrationModeLOCALPASSTHROUGH MigrationMode = 1
	MigrationModeONBOARDED        MigrationMode = 2
)

type LoadBalancingMode int32

const (
	LoadBalancingModeINVALID LoadBalancingMode = 0
	LoadBalancingModeNAIVE   LoadBalancingMode = 1
	LoadBalancingModeGREEDY  LoadBalancingMode = 2
)

type WatchNamespaceStateRequest struct {
	Namespace string
}

func (v *WatchNamespaceStateRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

type WatchNamespaceStateResponse struct {
	Executors []*ExecutorShardAssignment
	// DrainedShardKeys are the shards drained for this namespace
	DrainedShardKeys []string
	// AssignmentRevision is the store revision of the latest change to assignments, drained shards or
	// executor metadata, including a namespace reset
	AssignmentRevision int64
	RangeAssignments   []*RangeAssignment
	// ShardNum is the number of shards in the namespace
	ShardNum int64
}

func (v *WatchNamespaceStateResponse) GetExecutors() (o []*ExecutorShardAssignment) {
	if v != nil {
		return v.Executors
	}
	return
}

func (v *WatchNamespaceStateResponse) GetDrainedShardKeys() (o []string) {
	if v != nil {
		return v.DrainedShardKeys
	}
	return
}

func (v *WatchNamespaceStateResponse) GetAssignmentRevision() (o int64) {
	if v != nil {
		return v.AssignmentRevision
	}
	return
}

func (v *WatchNamespaceStateResponse) GetRangeAssignments() (o []*RangeAssignment) {
	if v != nil {
		return v.RangeAssignments
	}
	return
}

func (v *WatchNamespaceStateResponse) GetShardNum() (o int64) {
	if v != nil {
		return v.ShardNum
	}
	return
}

type GetNamespaceStateIfNewerRequest struct {
	Namespace string
	// AssignmentRevision is the assignment revision of the state the caller holds
	AssignmentRevision int64
}

func (v *GetNamespaceStateIfNewerRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetNamespaceStateIfNewerRequest) GetAssignmentRevision() (o int64) {
	if v != nil {
		return v.AssignmentRevision
	}
	return
}

type GetNamespaceStateIfNewerResponse struct {
	AssignmentRevision int64
	// State is set only when AssignmentRevision is newer than the request's
	State *WatchNamespaceStateResponse
}

func (v *GetNamespaceStateIfNewerResponse) GetAssignmentRevision() (o int64) {
	if v != nil {
		return v.AssignmentRevision
	}
	return
}

func (v *GetNamespaceStateIfNewerResponse) GetState() (o *WatchNamespaceStateResponse) {
	if v != nil {
		return v.State
	}
	return
}

type ExecutorShardAssignment struct {
	ExecutorID     string
	AssignedShards []*Shard
	Metadata       map[string]string
}

func (v *ExecutorShardAssignment) GetExecutorID() (o string) {
	if v != nil {
		return v.ExecutorID
	}
	return
}

func (v *ExecutorShardAssignment) GetAssignedShards() (o []*Shard) {
	if v != nil {
		return v.AssignedShards
	}
	return
}

func (v *ExecutorShardAssignment) GetMetadata() (o map[string]string) {
	if v != nil {
		return v.Metadata
	}
	return
}

type Shard struct {
	ShardKey string
}

func (v *Shard) GetShardKey() (o string) {
	if v != nil {
		return v.ShardKey
	}
	return
}

type DrainShardsRequest struct {
	Namespace string
	ShardKeys []string
}

func (v *DrainShardsRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *DrainShardsRequest) GetShardKeys() (o []string) {
	if v != nil {
		return v.ShardKeys
	}
	return
}

type UndrainShardsRequest struct {
	Namespace string
	ShardKeys []string
}

func (v *UndrainShardsRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *UndrainShardsRequest) GetShardKeys() (o []string) {
	if v != nil {
		return v.ShardKeys
	}
	return
}

type UndrainShardsResponse struct {
	// UndrainedShardKeys are the request shard keys, none of which are drained after the call.
	UndrainedShardKeys []string
}

func (v *UndrainShardsResponse) GetUndrainedShardKeys() (o []string) {
	if v != nil {
		return v.UndrainedShardKeys
	}
	return
}

type GetDrainedShardsRequest struct {
	Namespace string
}

func (v *GetDrainedShardsRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

type GetDrainedShardsResponse struct {
	Namespace string
	ShardKeys []string
}

func (v *GetDrainedShardsResponse) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetDrainedShardsResponse) GetShardKeys() (o []string) {
	if v != nil {
		return v.ShardKeys
	}
	return
}

type DrainedHost struct {
	Hostname  string
	DrainedAt time.Time
	DrainedBy string
	Reason    string
}

func (v *DrainedHost) GetHostname() (o string) {
	if v != nil {
		return v.Hostname
	}
	return
}

func (v *DrainedHost) GetDrainedAt() (o time.Time) {
	if v != nil {
		return v.DrainedAt
	}
	return
}

func (v *DrainedHost) GetDrainedBy() (o string) {
	if v != nil {
		return v.DrainedBy
	}
	return
}

func (v *DrainedHost) GetReason() (o string) {
	if v != nil {
		return v.Reason
	}
	return
}

type DrainHostsRequest struct {
	Namespace string
	Hosts     []*DrainedHost
}

func (v *DrainHostsRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *DrainHostsRequest) GetHosts() (o []*DrainedHost) {
	if v != nil {
		return v.Hosts
	}
	return
}

type UndrainHostsRequest struct {
	Namespace string
	Hostnames []string
}

func (v *UndrainHostsRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *UndrainHostsRequest) GetHostnames() (o []string) {
	if v != nil {
		return v.Hostnames
	}
	return
}

type UndrainHostsResponse struct {
	// UndrainedHostnames are the request hostnames, none of which are drained after the call.
	UndrainedHostnames []string
}

func (v *UndrainHostsResponse) GetUndrainedHostnames() (o []string) {
	if v != nil {
		return v.UndrainedHostnames
	}
	return
}

type GetDrainedHostsRequest struct {
	Namespace string
}

func (v *GetDrainedHostsRequest) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

type GetDrainedHostsResponse struct {
	Namespace string
	Hosts     []*DrainedHost
}

func (v *GetDrainedHostsResponse) GetNamespace() (o string) {
	if v != nil {
		return v.Namespace
	}
	return
}

func (v *GetDrainedHostsResponse) GetHosts() (o []*DrainedHost) {
	if v != nil {
		return v.Hosts
	}
	return
}

type RangeAssignment struct {
	ID         string
	Range      Range
	ExecutorID string
	Status     AssignmentStatus
}

func (v *RangeAssignment) GetID() (o string) {
	if v != nil {
		return v.ID
	}
	return
}

func (v *RangeAssignment) GetRange() (o Range) {
	if v != nil {
		return v.Range
	}
	return
}

func (v *RangeAssignment) GetExecutorID() (o string) {
	if v != nil {
		return v.ExecutorID
	}
	return
}

func (v *RangeAssignment) GetStatus() (o AssignmentStatus) {
	if v != nil {
		return v.Status
	}
	return
}

type RangeLoadReport struct {
	RangeLoad float64
	// The N highest-load shard keys; ties at the bound are broken by key.
	TopShardKeys map[string]float64
}

func (v *RangeLoadReport) GetRangeLoad() (o float64) {
	if v != nil {
		return v.RangeLoad
	}
	return
}

func (v *RangeLoadReport) GetTopShardKeys() (o map[string]float64) {
	if v != nil {
		return v.TopShardKeys
	}
	return
}
