package manager

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination=namespace_mock.go Namespace

import (
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/cache"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
)

// Namespace is one configured namespace: its configuration and the components
// that serve it.
type Namespace interface {
	Name() string
	Config() config.Namespace
	Cache() cache.ShardCache
	ElectionHandler() election.Handler
}

type namespace struct {
	config          config.Namespace
	cache           cache.ShardCache
	electionHandler election.Handler
}

var _ Namespace = (*namespace)(nil)

// newNamespace bundles the components of one namespace.
func newNamespace(cfg config.Namespace, shardCache cache.ShardCache, electionHandler election.Handler) *namespace {
	return &namespace{
		config:          cfg,
		cache:           shardCache,
		electionHandler: electionHandler,
	}
}

func (n *namespace) Name() string                      { return n.config.Name }
func (n *namespace) Config() config.Namespace          { return n.config }
func (n *namespace) Cache() cache.ShardCache           { return n.cache }
func (n *namespace) ElectionHandler() election.Handler { return n.electionHandler }
