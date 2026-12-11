package manager

import (
	"go.uber.org/fx"
	"go.uber.org/yarpc"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/cache"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/namespaces"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// Module provides the namespace manager to the fx application.
var Module = fx.Module("namespace-manager",
	fx.Provide(New),
)

// Manager owns every configured namespace, so the components themselves never
// track which namespaces exist.
type Manager struct {
	namespaces []Namespace
	byName     map[string]Namespace
}

// Params are the dependencies shared by all namespaces.
type Params struct {
	fx.In

	Registry        *namespaces.Registry
	Store           store.Store
	Logger          log.Logger
	MetricsClient   metrics.Client
	TimeSource      clock.TimeSource
	ElectionFactory election.Factory
	DrainObserver   clientcommon.DrainSignalObserver `optional:"true"`
	Lifecycle       fx.Lifecycle

	// DispatcherOrdering enforces lifecycle ordering so namespaces stop, and
	// release their leadership, before dispatcher.Stop. Typed as ClientConfig so
	// yarpcfx-style apps, which expose their dispatcher only as one, can satisfy it.
	DispatcherOrdering yarpc.ClientConfig
}

// New builds every namespace in the registry and ties their start and stop to
// the lifecycle.
func New(p Params) *Manager {
	var namespaces []Namespace
	for _, nsCfg := range p.Registry.List() {
		shardCache := cache.NewShardCache(nsCfg.Name, p.Store, p.Logger, p.TimeSource)
		electionHandler := election.NewHandler(nsCfg, p.Logger, p.MetricsClient, p.ElectionFactory, p.DrainObserver)
		namespaces = append(namespaces, newNamespace(nsCfg, p.Logger, shardCache, electionHandler))
	}

	m := newManager(namespaces)
	p.Lifecycle.Append(fx.StartStopHook(m.Start, m.Stop))
	return m
}

// Start starts every namespace in order. If one fails to start, the namespaces
// started before it are stopped again.
func (m *Manager) Start() error {
	for i, ns := range m.namespaces {
		if err := ns.Start(); err != nil {
			m.stopNamespaces(m.namespaces[:i])
			return err
		}
	}
	return nil
}

// Stop stops every namespace in reverse start order.
func (m *Manager) Stop() {
	m.stopNamespaces(m.namespaces)
}

func (m *Manager) stopNamespaces(nss []Namespace) {
	for i := len(nss) - 1; i >= 0; i-- {
		nss[i].Stop()
	}
}

// NewTestManager builds a Manager over already-constructed namespaces, such as
// mocks, and does not manage their lifecycle. It is meant for tests only.
func NewTestManager(nss ...Namespace) *Manager {
	return newManager(nss)
}

func newManager(nss []Namespace) *Manager {
	m := &Manager{
		namespaces: nss,
		byName:     make(map[string]Namespace, len(nss)),
	}
	for _, ns := range nss {
		m.byName[ns.Name()] = ns
	}
	return m
}

// Get returns the namespace with the given name, or a *types.NamespaceNotFoundError.
func (m *Manager) Get(name string) (Namespace, error) {
	ns, ok := m.byName[name]
	if !ok {
		return nil, &types.NamespaceNotFoundError{Namespace: name}
	}
	return ns, nil
}

// List returns all namespaces in the order the manager was built with
// (sorted by name when built by New).
func (m *Manager) List() []Namespace {
	return append([]Namespace(nil), m.namespaces...)
}
