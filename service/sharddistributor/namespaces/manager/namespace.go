package manager

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination=namespace_mock.go Namespace

import (
	"fmt"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/tag"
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

	// Start starts the cache, then the leader election. If the cache fails to
	// start, nothing is left running.
	Start() error
	// Stop stops the leader election, then the cache.
	Stop()
}

type namespace struct {
	config          config.Namespace
	logger          log.Logger
	cache           cache.ShardCache
	electionHandler election.Handler
}

var _ Namespace = (*namespace)(nil)

// newNamespace bundles the components of one namespace.
func newNamespace(
	cfg config.Namespace,
	logger log.Logger,
	shardCache cache.ShardCache,
	electionHandler election.Handler,
) *namespace {
	return &namespace{
		config:          cfg,
		logger:          logger.WithTags(tag.ShardNamespace(cfg.Name)),
		cache:           shardCache,
		electionHandler: electionHandler,
	}
}

func (n *namespace) Name() string             { return n.config.Name }
func (n *namespace) Config() config.Namespace { return n.config }
func (n *namespace) Cache() cache.ShardCache  { return n.cache }

func (n *namespace) Start() error {
	n.logger.Info("Namespace state changed", tag.LifeCycleStarting)
	if err := n.cache.Start(); err != nil {
		n.logger.Error("Namespace state changed", tag.LifeCycleStartFailed, tag.Error(err))
		return fmt.Errorf("start cache of namespace %q: %w", n.Name(), err)
	}
	n.electionHandler.Start()
	n.logger.Info("Namespace state changed", tag.LifeCycleStarted)
	return nil
}

func (n *namespace) Stop() {
	n.logger.Info("Namespace state changed", tag.LifeCycleStopping)
	n.electionHandler.Stop()
	n.cache.Stop()
	n.logger.Info("Namespace state changed", tag.LifeCycleStopped)
}
