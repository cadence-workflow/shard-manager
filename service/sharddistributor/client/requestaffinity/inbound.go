package requestaffinity

import (
	"context"

	"go.uber.org/yarpc/api/middleware"
	"go.uber.org/yarpc/api/transport"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
)

// InboundMiddleware counts each request that carries a shard key on the processor of its shard.
type InboundMiddleware struct {
	Spectator KeySpectator
	Executor  executorclient.Executor[*ShardProcessor]
}

var _ middleware.UnaryInbound = (*InboundMiddleware)(nil)

func (m *InboundMiddleware) Handle(ctx context.Context, req *transport.Request, resw transport.ResponseWriter, h transport.UnaryHandler) error {
	// Counting is best effort, so errors are ignored. The owner is checked first, since the executor
	// heartbeats when asked about a shard it does not have.
	if req.ShardKey != "" {
		owner, shardID, err := m.Spectator.GetShardOwnerByKey(ctx, req.ShardKey)
		// TODO(CDNC-21343) forward requests for shards owned by another host to their owner.
		if err == nil && owner.ExecutorID == m.Executor.GetExecutorID() {
			if p, err := m.Executor.GetShardProcess(ctx, shardID); err == nil {
				p.RecordRequest()
			}
		}
	}
	return h.Handle(ctx, req, resw)
}
