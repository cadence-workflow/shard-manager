package election

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination=handler_mock.go Handler

import (
	"context"
	"sync"
	"time"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
)

// stateFn is a recursive function type representing a state in the election
// state machine.
// Each state function blocks until a transition occurs and returns the next state function,
// or nil to stop the machine.
type stateFn func(ctx context.Context) stateFn

// Handler takes part in the leader election of one namespace. It campaigns
// until it is stopped, and steps back while the host is drained.
type Handler interface {
	// Start begins campaigning in the background.
	Start()
	// Stop ends the campaign and waits until the elector has resigned.
	Stop()
}

type handler struct {
	logger          log.Logger
	leaderScope     metrics.Scope
	electionFactory Factory
	namespaceCfg    config.Namespace
	drainObserver   clientcommon.DrainSignalObserver
	cancel          context.CancelFunc
	cleanupWg       sync.WaitGroup
}

var _ Handler = (*handler)(nil)

// NewHandler creates the election handler of the namespace. drainObserver
// may be nil, in which case the handler never steps back from the election.
func NewHandler(
	namespaceCfg config.Namespace,
	logger log.Logger,
	metricsClient metrics.Client,
	electionFactory Factory,
	drainObserver clientcommon.DrainSignalObserver,
) Handler {
	return &handler{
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

func (h *handler) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.cleanupWg.Go(func() { h.runElection(ctx) })
}

func (h *handler) Stop() {
	h.cancel()
	h.cleanupWg.Wait()
}

// runElection drives the election state machine for a namespace.
// It starts in the campaigning state and follows state transitions
// until a state returns nil (stop).
func (h *handler) runElection(ctx context.Context) {
	for state := h.campaigning; state != nil; {
		state = state(ctx)
	}
}

func (h *handler) drainChannel() <-chan struct{} {
	if h.drainObserver != nil {
		return h.drainObserver.Drain()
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

func (h *handler) startElection(ctx context.Context) (electorRun, error) {
	electorCtx, cancel := context.WithCancel(ctx)
	elector, err := h.electionFactory.CreateElector(electorCtx, h.namespaceCfg)
	if err != nil {
		cancel()
		return electorRun{}, err
	}
	return electorRun{leaderCh: elector.Run(electorCtx), cancel: cancel}, nil
}

// campaigning creates an elector and participates in leader election.
// Transitions: h.idle on drain, h.campaigning on recoverable error, nil on stop.
func (h *handler) campaigning(ctx context.Context) stateFn {
	h.logger.Info("Entering campaigning state")

	defer h.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)

	drainCh := h.drainChannel()

	select {
	case <-drainCh:
		h.logger.Info("Drain signal detected before election start")
		return h.idle
	default:
	}

	run, err := h.startElection(ctx)
	if err != nil {
		h.logger.Error("Failed to create elector", tag.Error(err))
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
			h.logger.Info("Drain signal received, resigning from election")
			return h.idle
		case isLeader, ok = <-run.leaderCh:
			if !ok {
				// in most cases leader channel is closed among with ctx.Done()
				if ctx.Err() != nil {
					return nil
				}
				h.logger.Error("Election channel closed unexpectedly")
				return h.campaigning
			}
			if isLeader {
				h.logger.Debug("Became leader for namespace")
				h.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 1)
			} else {
				h.logger.Debug("Lost leadership for namespace")
				h.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)
			}
		case <-metricsTicker.C:
			if isLeader {
				h.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 1)
			} else {
				h.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)
			}
		}
	}
}

// idle waits for an undrain signal to resume campaigning.
// Transitions: h.campaigning on undrain, nil on stop.
func (h *handler) idle(ctx context.Context) stateFn {
	h.logger.Info("Entering idle state (drained)")

	var undrainCh <-chan struct{}
	if h.drainObserver != nil {
		undrainCh = h.drainObserver.Undrain()
	}

	metricsTicker := time.NewTicker(10 * time.Second)
	defer metricsTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-undrainCh:
			h.logger.Info("Undrain signal received, resuming election")
			return h.campaigning
		case <-metricsTicker.C:
			h.leaderScope.UpdateGauge(metrics.ShardDistributorIsLeader, 0)
		}
	}
}
