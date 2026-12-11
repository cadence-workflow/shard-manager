package loadbalancer

import (
	"fmt"
	"time"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/assignment"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/loadbalancer/strategy/greedy"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/loadbalancer/strategy/naive"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// This module provides simulated dynamic dispatch based on the value of the
// dynamic config, which can change at any time. A regular strategy pattern
// would still need to switch implementations dynamically based on the current
// value of the dynamic config.

// PlanRebalance returns shard moves that balance the load of the distribution. It does not change the
// distribution.
func PlanRebalance(
	cfg *config.Config,
	namespace string,
	state *store.NamespaceState,
	distribution *assignment.Distribution,
	now time.Time,
	logger log.Logger,
	metricsScope metrics.Scope,
) ([]assignment.Move, error) {
	mode := cfg.GetLoadBalancingMode(namespace)
	switch mode {
	case types.LoadBalancingModeNAIVE:
		return naive.PlanRebalance(cfg.LoadBalancingNaive, namespace, state, distribution, logger, metricsScope)
	case types.LoadBalancingModeGREEDY:
		return greedy.PlanRebalance(cfg.LoadBalancingGreedy, namespace, state, distribution, now, logger, metricsScope)
	default:
		return nil, fmt.Errorf("unsupported load balancing mode: %s", mode)
	}
}

// PrepareShardStatistics prepares a heartbeat statistics update for the
// namespace's active load-balancing mode. The bool reports whether the caller
// should persist the returned statistics.
func PrepareShardStatistics(
	cfg *config.Config,
	namespace string,
	executorID string,
	reportedShards map[string]*types.ShardStatusReport,
	assignedState *store.AssignedState,
	previousStats map[string]store.ShardStatistics,
	now time.Time,
	logger log.Logger,
) (map[string]store.ShardStatistics, bool, error) {
	switch mode := cfg.GetLoadBalancingMode(namespace); mode {
	case types.LoadBalancingModeGREEDY:
		if assignedState == nil || len(reportedShards) == 0 {
			return nil, false, nil
		}

		statistics, shouldWrite := greedy.PrepareShardStatistics(
			cfg.LoadBalancingGreedy,
			namespace,
			executorID,
			reportedShards,
			assignedState,
			previousStats,
			now,
			logger,
		)
		return statistics, shouldWrite, nil
	case types.LoadBalancingModeNAIVE:
		return nil, false, nil
	default:
		return nil, false, fmt.Errorf("unsupported load balancing mode: %s", mode)
	}
}

// PrepareAssignmentStatistics prepares statistics updates for an assignment change.
func PrepareAssignmentStatistics(
	cfg *config.Config,
	namespace string,
	previousDistribution *assignment.Distribution,
	newDistribution *assignment.Distribution,
	previousStatistics map[string]store.ShardStatistics,
	assignmentTime time.Time,
) ([]store.ExecutorShardStatistics, error) {
	switch mode := cfg.GetLoadBalancingMode(namespace); mode {
	case types.LoadBalancingModeGREEDY:
		return greedy.PrepareAssignmentStatistics(
			previousDistribution,
			newDistribution,
			previousStatistics,
			assignmentTime,
		), nil
	case types.LoadBalancingModeNAIVE:
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported load balancing mode: %s", mode)
	}
}
