package process

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"go.uber.org/fx"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/planner"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/loadbalancer"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination=process_mock.go Factory,Processor

// Module provides processor factory for fx app.
var Module = fx.Module(
	"leader-process",
	fx.Provide(NewProcessorFactory),
)

// Processor represents a process that runs when the instance is the leader
type Processor interface {
	Run(ctx context.Context) error
	Terminate(ctx context.Context) error
}

// Factory creates processor instances
type Factory interface {
	// CreateProcessor creates a new processor, it takes the generic store
	// and the election object which provides the transactional guard.
	CreateProcessor(cfg config.Namespace, storage store.Store, election store.Election) Processor
}

const (
	_defaultHeartbeatTTL = 10 * time.Second
	_defaultTimeout      = 1 * time.Second
	_defaultCooldown     = 250 * time.Millisecond
)

type processorFactory struct {
	logger        log.Logger
	timeSource    clock.TimeSource
	cfg           config.LeaderProcess
	metricsClient metrics.Client
	sdConfig      *config.Config
}

type namespaceProcessor struct {
	namespaceCfg  config.Namespace
	logger        log.Logger
	metricsClient metrics.Client
	timeSource    clock.TimeSource
	running       bool
	cancel        context.CancelFunc
	sdConfig      *config.Config
	cfg           config.LeaderProcess
	wg            sync.WaitGroup
	shardStore    store.Store
	election      store.Election
	planner       *planner.Planner
}

// executorClassification puts each executor in exactly one class. A non-assignable executor still sends
// heartbeats but may not hold shards. A stale executor has stopped sending heartbeats and gets deleted.
type executorClassification struct {
	assignable    map[string]struct{}
	nonAssignable map[string]struct{}
	stale         map[string]struct{}
}

// NewProcessorFactory creates a new processor factory
func NewProcessorFactory(
	logger log.Logger,
	metricsClient metrics.Client,
	timeSource clock.TimeSource,
	cfg config.ShardDistribution,
	sdConfig *config.Config,
) Factory {
	if cfg.Process.HeartbeatTTL <= 0 {
		cfg.Process.HeartbeatTTL = _defaultHeartbeatTTL
	}
	if cfg.Process.Timeout <= 0 {
		cfg.Process.Timeout = _defaultTimeout
	}
	if cfg.Process.RebalanceCooldown == 0 {
		cfg.Process.RebalanceCooldown = _defaultCooldown
	}

	return &processorFactory{
		logger:        logger,
		timeSource:    timeSource,
		cfg:           cfg.Process,
		metricsClient: metricsClient,
		sdConfig:      sdConfig,
	}
}

// CreateProcessor creates a new processor for the given namespace
func (f *processorFactory) CreateProcessor(cfg config.Namespace, shardStore store.Store, election store.Election) Processor {
	logger := f.logger.WithTags(tag.ComponentLeaderProcessor, tag.ShardNamespace(cfg.Name))
	return &namespaceProcessor{
		namespaceCfg:  cfg,
		logger:        logger,
		timeSource:    f.timeSource,
		cfg:           f.cfg,
		shardStore:    shardStore,
		election:      election, // Store the election object
		metricsClient: f.metricsClient,
		sdConfig:      f.sdConfig,
		planner:       planner.New(cfg.Name, cfg.ShardNum, f.sdConfig, f.timeSource, logger),
	}
}

// Run begins processing for this namespace
func (p *namespaceProcessor) Run(ctx context.Context) error {
	if p.running {
		return fmt.Errorf("processor is already running")
	}

	pCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.running = true

	p.logger.Debug("Starting")

	p.wg.Go(func() { p.runTerm(pCtx) })

	return nil
}

// Terminate halts processing for this namespace
func (p *namespaceProcessor) Terminate(ctx context.Context) error {
	if !p.running {
		return fmt.Errorf("processor has not been started")
	}

	p.logger.Debug("Stopping")

	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}

	p.running = false

	// Ensure that the process has stopped.
	p.wg.Wait()

	return nil
}

// runTerm rebalances and cleans up shard stats once, then rebalances on executor changes until the term ends.
// A failed rebalance is not retried, the next term starts with a fresh one.
func (p *namespaceProcessor) runTerm(ctx context.Context) {
	// Subscribing before the initial rebalance so we don't miss any changes.
	updateChan, subscribeErr := p.shardStore.SubscribeToExecutorStatusChanges(ctx, p.namespaceCfg.Name)

	// Perform an initial rebalance on startup, even without a subscription.
	if err := p.rebalanceShards(ctx); err != nil {
		p.logRebalanceError("initial rebalance failed", "initial rebalance version conflict", err)
	}
	// Changes that arrived during the initial rebalance are queued, so they wait for the cooldown too.
	nextRebalanceAllowedAt := p.timeSource.Now().Add(p.cfg.RebalanceCooldown)

	if subscribeErr != nil {
		p.logger.Error("Failed to subscribe to state changes, stopping rebalancing loop.", tag.Error(subscribeErr))
		return
	}

	// Once per term, after the initial rebalance so it never delays it.
	p.cleanupShardStats(ctx)

	// The channel closes when the term ends or the watch fails.
	for range updateChan {
		// If an update comes in before the cooldown has expired,
		// we wait until the cooldown has passed since the last rebalance before processing it.
		// This ensures that we don't rebalance too frequently in response to a flurry of updates
		if err := p.timeSource.SleepWithContext(ctx, nextRebalanceAllowedAt.Sub(p.timeSource.Now())); err != nil {
			return
		}
		nextRebalanceAllowedAt = p.timeSource.Now().Add(p.cfg.RebalanceCooldown)

		// A change left pending when the term ends would only fail against the cancelled context.
		if ctx.Err() != nil {
			return
		}

		p.logger.Info("Rebalancing triggered by state change")
		if err := p.rebalanceShards(ctx); err != nil {
			p.logRebalanceError("rebalance failed", "rebalance version conflict", err)
		}
	}
	if ctx.Err() == nil {
		p.logger.Info("Update channel closed, stopping rebalancing loop")
	}
}

// cleanupShardStats removes stale shard statistics.
func (p *namespaceProcessor) cleanupShardStats(ctx context.Context) {
	// Only perform shard stats cleanup in GREEDY load balancing mode
	if p.sdConfig.GetLoadBalancingMode(p.namespaceCfg.Name) != types.LoadBalancingModeGREEDY {
		return
	}

	namespaceState, err := p.shardStore.GetState(ctx, p.namespaceCfg.Name)
	if err != nil {
		if ctx.Err() == nil {
			p.logger.Error("Failed to get state for shard stats cleanup", tag.Error(err))
		}
		return
	}
	staleShardStats := p.identifyStaleShardStats(namespaceState)
	if len(staleShardStats) == 0 {
		return
	}
	if err := p.shardStore.DeleteShardStats(ctx, p.namespaceCfg.Name, staleShardStats, p.election.Guard()); err != nil && ctx.Err() == nil {
		p.logger.Error("Failed to delete stale shard stats", tag.Error(err))
	}
}

// identifyStaleExecutors returns a list of executors who have not reported a heartbeat recently.
func (p *namespaceProcessor) identifyStaleExecutors(namespaceState *store.NamespaceState) map[string]struct{} {
	expiredExecutors := make(map[string]struct{})
	now := p.timeSource.Now().UTC()

	for executorID, state := range namespaceState.Executors {
		if now.Sub(state.LastHeartbeat) > p.cfg.HeartbeatTTL {
			p.logger.Info("Executor has not reported a heartbeat recently", tag.ShardExecutor(executorID), tag.ShardNamespace(p.namespaceCfg.Name), tag.Value(state.LastHeartbeat))
			expiredExecutors[executorID] = struct{}{}
		}
	}

	return expiredExecutors
}

// identifyStaleShardStats returns a list of shard statistics that are no longer relevant.
func (p *namespaceProcessor) identifyStaleShardStats(namespaceState *store.NamespaceState) []string {
	activeShards := make(map[string]struct{})
	now := p.timeSource.Now().UTC()

	// 1. build set of active executors

	// add all assigned shards from executors that are ACTIVE and not stale
	for executorID, assignedState := range namespaceState.ShardAssignments {
		executor, exists := namespaceState.Executors[executorID]
		if !exists {
			continue
		}

		isActive := executor.Status == types.ExecutorStatusACTIVE
		isNotStale := now.Sub(executor.LastHeartbeat) <= p.cfg.HeartbeatTTL
		if isActive && isNotStale {
			for shardID := range assignedState.AssignedShards {
				activeShards[shardID] = struct{}{}
			}
		}
	}

	// add all shards in ReportedShards where the status is not DONE
	for _, heartbeatState := range namespaceState.Executors {
		for shardID, shardStatusReport := range heartbeatState.ReportedShards {
			if shardStatusReport.Status != types.ShardStatusDONE {
				activeShards[shardID] = struct{}{}
			}
		}
	}

	// 2. build set of stale shard stats

	// append all shard stats that are not in the active shards set
	var staleShardStats []string
	for shardID, stats := range namespaceState.ShardStats {
		if _, ok := activeShards[shardID]; ok {
			continue
		}
		recentUpdate := !stats.LastUpdateTime.IsZero() && now.Sub(stats.LastUpdateTime) <= p.cfg.HeartbeatTTL
		recentMove := !stats.LastMoveTime.IsZero() && now.Sub(stats.LastMoveTime) <= p.cfg.HeartbeatTTL
		if recentUpdate || recentMove {
			// Preserve stats that have been updated recently to allow cooldown/load history to
			// survive executor churn. These shards are likely awaiting reassignment,
			// so we don't want to delete them.
			continue
		}
		staleShardStats = append(staleShardStats, shardID)
	}

	return staleShardStats
}

// rebalanceShards is the core logic for distributing shards among active executors.
func (p *namespaceProcessor) rebalanceShards(ctx context.Context) (err error) {
	metricsLoopScope := p.metricsClient.Scope(
		metrics.ShardDistributorAssignLoopScope,
		metrics.NamespaceTag(p.namespaceCfg.Name),
		metrics.NamespaceTypeTag(p.namespaceCfg.Type),
	)

	metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopAttempts, 1)
	defer func() {
		if err != nil {
			metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopFail, 1)
		} else {
			metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopSuccess, 1)
		}
	}()

	start := p.timeSource.Now()
	defer func() {
		metricsLoopScope.RecordHistogramDuration(metrics.ShardDistributorAssignLoopShardRebalanceLatency, p.timeSource.Now().Sub(start))
	}()

	ctx, cancel := context.WithTimeout(ctx, p.cfg.Timeout)
	defer cancel()

	return p.rebalanceShardsImpl(ctx, metricsLoopScope)
}

func (p *namespaceProcessor) rebalanceShardsImpl(ctx context.Context, metricsLoopScope metrics.Scope) (err error) {
	namespaceState, err := p.shardStore.GetState(ctx, p.namespaceCfg.Name)
	if err != nil {
		return fmt.Errorf("get state: %w", err)
	}
	p.emitNamespaceStateMetrics(namespaceState, metricsLoopScope)

	executors := p.classifyExecutors(namespaceState)
	if len(executors.assignable) == 0 {
		p.logger.Debug("No active executors found. Cannot assign shards.")
		metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopNoActiveExecutors, 1)
		p.deleteStaleExecutors(ctx, executors.stale)
		return nil
	}

	storedDistribution := assignment.DistributionFromAssignedStates(namespaceState.ShardAssignments)
	plan, err := p.planner.Plan(namespaceState, storedDistribution, executors.assignable, metricsLoopScope)
	if err != nil {
		return err
	}
	p.emitPlanMetrics(namespaceState, executors.assignable, plan, metricsLoopScope)
	plannedDistribution := plan.Distribution

	executorsToRewrite := findExecutorsToRewrite(namespaceState.ShardAssignments, storedDistribution, plannedDistribution, executors.stale)
	maxChangedExecutors := p.shardStore.MaxAssignShardsExecutors()
	steps, err := splitIntoSteps(storedDistribution, plannedDistribution, executorsToRewrite, executors.stale, maxChangedExecutors)
	if err != nil {
		return fmt.Errorf("split assignment into writes: %w", err)
	}
	if len(steps) == 0 {
		p.logger.Info("No changes to distribution detected. Skipping rebalance.")
		return nil
	}

	p.logger.Info("Applying new shard distribution.", tag.Dynamic("writes", len(steps)))
	assignmentTime := p.timeSource.Now().UTC()
	writtenDistribution, err := p.writeAssignmentSteps(ctx, namespaceState, storedDistribution, steps, assignmentTime)
	if err != nil {
		return err
	}

	p.recordAssignmentStatistics(ctx, storedDistribution, writtenDistribution, namespaceState.ShardStats, assignmentTime)
	return nil
}

func (p *namespaceProcessor) emitNamespaceStateMetrics(namespaceState *store.NamespaceState, metricsLoopScope metrics.Scope) {
	p.emitActiveShardMetric(namespaceState.ShardAssignments, metricsLoopScope)
	p.emitMaxOwnersPerShardMetric(namespaceState.ShardAssignments, metricsLoopScope)
	p.emitOldestExecutorHeartbeatLag(namespaceState, metricsLoopScope)
	p.emitExecutorMetric(namespaceState, metricsLoopScope)
	metricsLoopScope.UpdateGauge(metrics.ShardDistributorDrainedHosts, float64(len(namespaceState.DrainedHosts)))
	metricsLoopScope.UpdateGauge(metrics.ShardDistributorDrainedShards, float64(len(namespaceState.DrainedShards)))
}

func (p *namespaceProcessor) classifyExecutors(namespaceState *store.NamespaceState) executorClassification {
	executors := executorClassification{
		assignable:    make(map[string]struct{}),
		nonAssignable: make(map[string]struct{}),
		stale:         p.identifyStaleExecutors(namespaceState),
	}
	for executorID := range namespaceState.Executors {
		if _, isStale := executors.stale[executorID]; isStale {
			continue
		}
		executor, _ := namespaceState.Executor(executorID)
		if executor.IsAssignable(nil) {
			executors.assignable[executorID] = struct{}{}
		} else {
			executors.nonAssignable[executorID] = struct{}{}
		}
	}

	if len(executors.stale) > 0 {
		p.logger.Info("Identified stale executors for removal", tag.ShardExecutors(slices.Collect(maps.Keys(executors.stale))))
	}
	if len(executors.assignable) > 0 {
		p.logger.Info("Active executors", tag.ShardExecutors(slices.Collect(maps.Keys(executors.assignable))))
	}
	if len(executors.nonAssignable) > 0 {
		p.logger.Info("Non-assignable executors", tag.ShardExecutors(slices.Collect(maps.Keys(executors.nonAssignable))))
	}
	return executors
}

// A failed delete is logged, and the next round tries again.
func (p *namespaceProcessor) deleteStaleExecutors(ctx context.Context, staleExecutors map[string]struct{}) {
	if len(staleExecutors) == 0 {
		return
	}
	staleExecutorIDs := slices.Collect(maps.Keys(staleExecutors))
	p.logger.Info("Cleaning up stale executors (no active executors)", tag.ShardExecutors(staleExecutorIDs))
	if err := p.shardStore.DeleteExecutors(ctx, p.namespaceCfg.Name, staleExecutorIDs, p.election.Guard()); err != nil {
		p.logger.Error("Failed to delete stale executors", tag.Error(err))
	}
}

func (p *namespaceProcessor) emitPlanMetrics(
	namespaceState *store.NamespaceState,
	assignableExecutors map[string]struct{},
	plan planner.Plan,
	metricsLoopScope metrics.Scope,
) {
	metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopNumRebalancedShards, int64(len(plan.ShardsThatHadNoOwner)))

	drainedAssignedShards := findDrainedAssignedShards(namespaceState, assignableExecutors)
	if len(drainedAssignedShards) > 0 {
		p.logger.Info("Dropping drained shards from executors", tag.Dynamic("drained-shards", drainedAssignedShards))
	}
	metricsLoopScope.AddCounter(metrics.ShardDistributorAssignLoopDroppedDrainedShards, int64(len(drainedAssignedShards)))

	loadbalancer.EmitAssignmentImbalanceMetrics(p.sdConfig, p.namespaceCfg.Name, metricsLoopScope, plan.Distribution, namespaceState)
}

// writeAssignmentSteps writes the steps in order and returns the distribution they wrote. It stops at the
// first failed write, and the writes before it stay.
func (p *namespaceProcessor) writeAssignmentSteps(
	ctx context.Context,
	namespaceState *store.NamespaceState,
	storedDistribution *assignment.Distribution,
	steps []assignmentStep,
	assignmentTime time.Time,
) (*assignment.Distribution, error) {
	writtenDistribution := storedDistribution
	for _, step := range steps {
		assignShardsRequest := p.buildAssignShardsRequest(namespaceState, storedDistribution, step, assignmentTime)
		err := p.shardStore.AssignShards(ctx, p.namespaceCfg.Name, assignShardsRequest, p.election.Guard())
		if err != nil {
			return nil, fmt.Errorf("assign shards: %w", err)
		}
		writtenDistribution = step.distribution
	}
	return writtenDistribution, nil
}

func (p *namespaceProcessor) buildAssignShardsRequest(
	namespaceState *store.NamespaceState,
	storedDistribution *assignment.Distribution,
	step assignmentStep,
	assignmentTime time.Time,
) store.AssignShardsRequest {
	assignedStates := make(map[string]store.AssignedState, len(step.executorsToWrite))
	for _, executorID := range step.executorsToWrite {
		shardsToWrite := step.distribution.ShardsOf(executorID)
		assignedShardsMap := make(map[string]*types.ShardAssignment, len(shardsToWrite))
		for _, shardID := range shardsToWrite {
			assignedShardsMap[shardID] = &types.ShardAssignment{Status: types.AssignmentStatusREADY}
		}

		handoverStats := p.buildHandoverStats(namespaceState, storedDistribution, executorID, shardsToWrite)
		assignedStates[executorID] = store.AssignedState{
			AssignedShards:     assignedShardsMap,
			LastUpdated:        assignmentTime,
			ShardHandoverStats: handoverStats,
		}
	}

	assignShardsRequest := store.AssignShardsRequest{
		ShardAssignments:  assignedStates,
		ExecutorsToDelete: step.executorsToDelete,
	}
	return assignShardsRequest
}

// The statistics are telemetry, so a failure is logged and the round still succeeds.
func (p *namespaceProcessor) recordAssignmentStatistics(
	ctx context.Context,
	storedDistribution *assignment.Distribution,
	plannedDistribution *assignment.Distribution,
	previousStatistics map[string]store.ShardStatistics,
	assignmentTime time.Time,
) {
	statisticsUpdates, err := loadbalancer.PrepareAssignmentStatistics(
		p.sdConfig,
		p.namespaceCfg.Name,
		storedDistribution,
		plannedDistribution,
		previousStatistics,
		assignmentTime,
	)
	if err != nil {
		p.logger.Warn("failed to prepare shard statistics after assignment", tag.Error(err))
		return
	}
	if len(statisticsUpdates) == 0 {
		return
	}
	if err := p.shardStore.RecordShardStatisticsBatch(ctx, p.namespaceCfg.Name, statisticsUpdates); err != nil {
		p.logger.Warn("failed to record shard statistics after assignment", tag.Error(err))
	}
}

func (p *namespaceProcessor) emitActiveShardMetric(shardAssignments map[string]store.AssignedState, metricsLoopScope metrics.Scope) {
	totalActiveShards := 0
	for _, assignedState := range shardAssignments {
		totalActiveShards += len(assignedState.AssignedShards)
	}
	metricsLoopScope.UpdateGauge(metrics.ShardDistributorActiveShards, float64(totalActiveShards))
}

func (p *namespaceProcessor) emitExecutorMetric(namespaceState *store.NamespaceState, metricsLoopScope metrics.Scope) {
	for status, count := range namespaceState.CountExecutorsByStatus() {
		metricsLoopScope.Tagged(metrics.ExecutorStatusTag(status.String())).UpdateGauge(metrics.ShardDistributorTotalExecutors, float64(count))
	}
}

func (p *namespaceProcessor) emitMaxOwnersPerShardMetric(shardAssignments map[string]store.AssignedState, metricsLoopScope metrics.Scope) {
	shardToExecutors := make(map[string][]string)
	maxOwners := 0
	errorShards := make([]string, 0)
	for executorID, assignedState := range shardAssignments {
		for shardID := range assignedState.AssignedShards {
			shardToExecutors[shardID] = append(shardToExecutors[shardID], executorID)

			count := len(shardToExecutors[shardID])
			if count > maxOwners {
				maxOwners = count
			}
			// Each multi-owned shard crosses count 2 exactly once.
			if count == 2 {
				errorShards = append(errorShards, shardID)
			}
		}
	}

	metricsLoopScope.UpdateGauge(metrics.ShardDistributorMaxExecutorsPerShard, float64(maxOwners))

	for _, shardID := range errorShards {
		executors := shardToExecutors[shardID]
		sort.Strings(executors)
		p.logger.Error("shard owned by multiple executors",
			tag.ShardKey(shardID),
			tag.ShardExecutors(executors),
			tag.ShardNamespace(p.namespaceCfg.Name))
	}
}

func (p *namespaceProcessor) emitOldestExecutorHeartbeatLag(namespaceState *store.NamespaceState, metricsLoopScope metrics.Scope) {
	if len(namespaceState.Executors) == 0 {
		return
	}

	var oldestHeartbeat time.Time
	for _, executor := range namespaceState.Executors {
		if oldestHeartbeat.IsZero() || executor.LastHeartbeat.Before(oldestHeartbeat) {
			oldestHeartbeat = executor.LastHeartbeat
		}
	}

	lag := p.timeSource.Now().Sub(oldestHeartbeat)
	metricsLoopScope.UpdateGauge(metrics.ShardDistributorOldestExecutorHeartbeatLag, float64(lag.Milliseconds()))
}

func (p *namespaceProcessor) buildHandoverStats(
	namespaceState *store.NamespaceState,
	storedDistribution *assignment.Distribution,
	executorID string,
	shardIDs []string,
) map[string]store.ShardHandoverStats {
	stats := make(map[string]store.ShardHandoverStats)
	for _, shardID := range shardIDs {
		previousOwner, hasPreviousOwner := storedDistribution.OwnerOf(shardID)
		// If there is no previous owner, this is the first assignment of the shard,
		// so skip updating handover stats.
		if !hasPreviousOwner {
			continue
		}

		// If the owner is unchanged, no handover occurred.
		if previousOwner == executorID {
			continue
		}

		// Drained shards do not produce handover statistics.
		if namespaceState.IsShardDrained(shardID) {
			continue
		}
		// previous executor heartbeat is not found in namespace state
		// meaning the executor has already been cleaned up
		// skip updating handover stats
		previousExecutor, exists := namespaceState.Executor(previousOwner)
		if !exists {
			p.logger.WithTags(
				tag.ShardNamespace(p.namespaceCfg.Name),
				tag.ShardKey(shardID),
				tag.ShardExecutor(executorID),
			).Info("previous executor heartbeat not found, skipping handover stats")
			continue
		}

		handoverType := types.HandoverTypeEMERGENCY
		// Consider it a graceful handover if the previous executor was in DRAINING
		// or DRAINED status, or its host is drained.
		if previousExecutor.IsDraining() {
			handoverType = types.HandoverTypeGRACEFUL
		}
		stats[shardID] = store.ShardHandoverStats{
			HandoverType:                      handoverType,
			PreviousExecutorLastHeartbeatTime: previousExecutor.Heartbeat.LastHeartbeat,
		}
	}
	return stats
}

func (p *namespaceProcessor) logRebalanceError(failureMessage, conflictMessage string, err error) {
	if errors.Is(err, store.ErrVersionConflict) {
		p.logger.Info(conflictMessage, tag.Error(err))
		return
	}
	p.logger.Error(failureMessage, tag.Error(err))
}

func findDrainedAssignedShards(namespaceState *store.NamespaceState, assignableExecutors map[string]struct{}) []string {
	if len(namespaceState.DrainedShards) == 0 {
		return nil
	}

	drainedAssignedShards := make(map[string]struct{})
	for executorID := range assignableExecutors {
		for shardID := range namespaceState.ShardAssignments[executorID].AssignedShards {
			if namespaceState.IsShardDrained(shardID) {
				drainedAssignedShards[shardID] = struct{}{}
			}
		}
	}
	return slices.Collect(maps.Keys(drainedAssignedShards))
}

// findExecutorsToRewrite returns the executors whose assigned state needs a write even when none of their
// shards move, because it is missing, holds a shard that is not READY, or holds a shard the stored
// distribution gives to another executor.
func findExecutorsToRewrite(
	storedAssignedStates map[string]store.AssignedState,
	storedDistribution *assignment.Distribution,
	plannedDistribution *assignment.Distribution,
	staleExecutors map[string]struct{},
) map[string]struct{} {
	executorsToRewrite := make(map[string]struct{})
	for _, executorID := range plannedDistribution.Executors() {
		if _, hasAssignedState := storedAssignedStates[executorID]; !hasAssignedState {
			executorsToRewrite[executorID] = struct{}{}
		}
	}

	for executorID, assignedState := range storedAssignedStates {
		// Stale executors are deleted once empty, which removes every shard they hold.
		if _, isStale := staleExecutors[executorID]; isStale {
			continue
		}
		// The stored distribution is built from these assigned states, so equal counts mean the same shards.
		holdsShardOfAnotherExecutor := len(assignedState.AssignedShards) != storedDistribution.ShardCountOf(executorID)
		if holdsShardOfAnotherExecutor || !allShardsReady(assignedState.AssignedShards) {
			executorsToRewrite[executorID] = struct{}{}
		}
	}
	return executorsToRewrite
}

// allShardsReady reports whether every shard has status READY, so the executor runs it.
func allShardsReady(storedShards map[string]*types.ShardAssignment) bool {
	for _, shardAssignment := range storedShards {
		if shardAssignment.GetStatus() != types.AssignmentStatusREADY {
			return false
		}
	}
	return true
}
