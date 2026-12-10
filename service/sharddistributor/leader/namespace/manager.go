package namespace

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.uber.org/fx"
	"go.uber.org/yarpc"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
)

// Module provides namespace manager component for an fx app.
var Module = fx.Module(
	"namespace-manager",
	fx.Invoke(NewManager),
)

// stateFn is a recursive function type representing a state in the election
// state machine.
// Each state function blocks until a transition occurs and returns the next state function,
// or nil to stop the machine.
type stateFn func(ctx context.Context) stateFn

// ElectionHandler takes part in the leader election of one namespace. It
// campaigns until it is stopped, and steps back while the host is drained.
type ElectionHandler interface {
	// Start begins campaigning in the background.
	Start()
	// Stop ends the campaign and waits until the elector has resigned.
	Stop()
}

type Manager struct {
	cfg             config.ShardDistribution
	logger          log.Logger
	metricsClient   metrics.Client
	electionFactory election.Factory
	drainObserver   clientcommon.DrainSignalObserver
	namespaces      map[string]ElectionHandler
}

type namespaceHandler struct {
	logger          log.Logger
	leaderScope     metrics.Scope
	electionFactory election.Factory
	namespaceCfg    config.Namespace
	drainObserver   clientcommon.DrainSignalObserver
	cancel          context.CancelFunc
	cleanupWg       sync.WaitGroup
}

var _ ElectionHandler = (*namespaceHandler)(nil)

type ManagerParams struct {
	fx.In

	Cfg             config.ShardDistribution
	Logger          log.Logger
	MetricsClient   metrics.Client
	ElectionFactory election.Factory
	// DispatcherOrdering enforces lifecycle ordering so manager.Stop runs before
	// dispatcher.Stop. Typed as ClientConfig so yarpcfx-style apps, which expose
	// their dispatcher only as one, can satisfy it.
	DispatcherOrdering yarpc.ClientConfig
	Lifecycle          fx.Lifecycle
	DrainObserver      clientcommon.DrainSignalObserver `optional:"true"`
}

// NewManager creates a new namespace manager
func NewManager(p ManagerParams) *Manager {
	manager := &Manager{
		cfg:             p.Cfg,
		logger:          p.Logger.WithTags(tag.ComponentNamespaceManager),
		metricsClient:   p.MetricsClient,
		electionFactory: p.ElectionFactory,
		drainObserver:   p.DrainObserver,
		namespaces:      make(map[string]ElectionHandler),
	}

	p.Lifecycle.Append(fx.StartStopHook(manager.Start, manager.Stop))

	return manager
}

// Start initializes the namespace manager and starts handling all namespaces
func (m *Manager) Start() error {
	for _, ns := range m.cfg.Namespaces {
		m.logger.Info("Starting namespace handler", tag.ShardNamespace(ns.Name))
		if err := m.handleNamespace(ns); err != nil {
			return err
		}
	}

	return nil
}

// Stop stops all namespace handlers and waits until their electors have resigned.
func (m *Manager) Stop() {
	for ns, handler := range m.namespaces {
		m.logger.Info("Waiting for namespace handler to stop", tag.ShardNamespace(ns))
		handler.Stop()
	}
}

// handleNamespace sets up a namespace handler and starts its election goroutine.
func (m *Manager) handleNamespace(namespaceCfg config.Namespace) error {
	if _, exists := m.namespaces[namespaceCfg.Name]; exists {
		return fmt.Errorf("namespace %s already running", namespaceCfg.Name)
	}

	handler := NewElectionHandler(namespaceCfg, m.logger, m.metricsClient, m.electionFactory, m.drainObserver)
	m.namespaces[namespaceCfg.Name] = handler
	handler.Start()

	return nil
}

// NewElectionHandler creates the election handler of the namespace. drainObserver
// may be nil, in which case the handler never steps back from the election.
func NewElectionHandler(
	namespaceCfg config.Namespace,
	logger log.Logger,
	metricsClient metrics.Client,
	electionFactory election.Factory,
	drainObserver clientcommon.DrainSignalObserver,
) ElectionHandler {
	return &namespaceHandler{
		logger: logger.WithTags(tag.ShardNamespace(namespaceCfg.Name)),
		leaderScope: metricsClient.Scope(
			metrics.ShardDistributorLeaderScope,
			metrics.NamespaceTag(namespaceCfg.Name),
		),
		electionFactory: electionFactory,
		namespaceCfg:    namespaceCfg,
		drainObserver:   drainObserver,
	}
}

func (h *namespaceHandler) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.cleanupWg.Go(func() { h.runElection(ctx) })
}

func (h *namespaceHandler) Stop() {
	h.cancel()
	h.cleanupWg.Wait()
}

// runElection drives the election state machine for a namespace.
// It starts in the campaigning state and follows state transitions
// until a state returns nil (stop).
func (h *namespaceHandler) runElection(ctx context.Context) {
	for state := h.campaigning; state != nil; {
		state = state(ctx)
	}
}

func (h *namespaceHandler) drainChannel() <-chan struct{} {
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

func (h *namespaceHandler) startElection(ctx context.Context) (electorRun, error) {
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
func (h *namespaceHandler) campaigning(ctx context.Context) stateFn {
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
func (h *namespaceHandler) idle(ctx context.Context) stateFn {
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
