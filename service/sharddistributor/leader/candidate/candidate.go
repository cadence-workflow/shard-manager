package candidate

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination=candidate_mock.go Candidate

import (
	"context"
	"sync"
	"time"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
)

// stateFn is a recursive function type representing a state in the election
// state machine.
// Each state function blocks until a transition occurs and returns the next state function,
// or nil to stop the machine.
type stateFn func(ctx context.Context) stateFn

// Candidate takes part in the leader election of one namespace. It campaigns
// until it is stopped, and steps back while the host is drained.
type Candidate interface {
	// Start begins campaigning in the background.
	Start()
	// Stop ends the campaign and waits until the elector has resigned.
	Stop()
}

type candidate struct {
	logger          log.Logger
	leaderScope     metrics.Scope
	electionFactory election.Factory
	namespaceCfg    config.Namespace
	drainObserver   clientcommon.DrainSignalObserver
	cancel          context.CancelFunc
	cleanupWg       sync.WaitGroup
}

var _ Candidate = (*candidate)(nil)

// New creates a candidate for the namespace. drainObserver may be nil,
// in which case the candidate never steps back from the election.
func New(
	namespaceCfg config.Namespace,
	logger log.Logger,
	metricsClient metrics.Client,
	electionFactory election.Factory,
	drainObserver clientcommon.DrainSignalObserver,
) Candidate {
	return &candidate{
		logger: logger.WithTags(tag.ComponentNamespaceManager, tag.ShardNamespace(namespaceCfg.Name)),
		leaderScope: metricsClient.Scope(
			metrics.ShardDistributorLeaderScope,
			metrics.NamespaceTag(namespaceCfg.Name),
		),
		electionFactory: electionFactory,
		namespaceCfg:    namespaceCfg,
		drainObserver:   drainObserver,
	}
}

func (c *candidate) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.cleanupWg.Add(1)
	go c.runElection(ctx)
}

func (c *candidate) Stop() {
	c.cancel()
	c.cleanupWg.Wait()
}

// runElection drives the election state machine for a namespace.
// It starts in the campaigning state and follows state transitions
// until a state returns nil (stop).
func (c *candidate) runElection(ctx context.Context) {
	defer c.cleanupWg.Done()

	for state := c.campaigning; state != nil; {
		state = state(ctx)
	}
}

func (c *candidate) drainChannel() <-chan struct{} {
	if c.drainObserver != nil {
		return c.drainObserver.Drain()
	}
	return nil
}

// electorRun is an elector running for one campaign.
type electorRun struct {
	leaderCh <-chan bool
	cancel   context.CancelFunc
}

// stop cancels the elector and waits until it has resigned. While resigning,
// the elector can still send to leaderCh, and it closes leaderCh once done, so
// leaderCh is read until it is closed: a single read could miss the resign.
func (r electorRun) stop() {
	r.cancel()
	for range r.leaderCh {
	}
}

func (c *candidate) startElection(ctx context.Context) (electorRun, error) {
	electorCtx, cancel := context.WithCancel(ctx)
	elector, err := c.electionFactory.CreateElector(electorCtx, c.namespaceCfg)
	if err != nil {
		cancel()
		return electorRun{}, err
	}
	return electorRun{leaderCh: elector.Run(electorCtx), cancel: cancel}, nil
}

// campaigning creates an elector and participates in leader election.
// Transitions: c.idle on drain, c.campaigning on recoverable error, nil on stop.
func (c *candidate) campaigning(ctx context.Context) stateFn {
	c.logger.Info("Entering campaigning state")

	defer c.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)

	drainCh := c.drainChannel()

	select {
	case <-drainCh:
		c.logger.Info("Drain signal detected before election start")
		return c.idle
	default:
	}

	run, err := c.startElection(ctx)
	if err != nil {
		c.logger.Error("Failed to create elector", tag.Error(err))
		return nil
	}
	// Every transition out of campaigning waits for the resign, so the next
	// state never runs next to an elector that is still resigning.
	defer run.stop()

	var isLeader, ok bool
	metricsTicker := time.NewTicker(10 * time.Second)
	defer metricsTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-drainCh:
			c.logger.Info("Drain signal received, resigning from election")
			return c.idle
		case isLeader, ok = <-run.leaderCh:
			if !ok {
				// in most cases leader channel is closed among with ctx.Done()
				if ctx.Err() != nil {
					return nil
				}
				c.logger.Error("Election channel closed unexpectedly")
				return c.campaigning
			}
			if isLeader {
				c.logger.Debug("Became leader for namespace")
				c.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 1)
			} else {
				c.logger.Debug("Lost leadership for namespace")
				c.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)
			}
		case <-metricsTicker.C:
			if isLeader {
				c.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 1)
			} else {
				c.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)
			}
		}
	}
}

// idle waits for an undrain signal to resume campaigning.
// Transitions: c.campaigning on undrain, nil on stop.
func (c *candidate) idle(ctx context.Context) stateFn {
	c.logger.Info("Entering idle state (drained)")

	var undrainCh <-chan struct{}
	if c.drainObserver != nil {
		undrainCh = c.drainObserver.Undrain()
	}

	metricsTicker := time.NewTicker(10 * time.Second)
	defer metricsTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-undrainCh:
			c.logger.Info("Undrain signal received, resuming election")
			return c.campaigning
		case <-metricsTicker.C:
			c.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)
		}
	}
}
