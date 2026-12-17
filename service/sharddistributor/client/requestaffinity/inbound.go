package requestaffinity

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/uber-go/tally"
	"go.uber.org/yarpc/api/middleware"
	"go.uber.org/yarpc/api/transport"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/requestaffinity/metricsconstants"
)

// forwardedHeader carries how many times a request has been forwarded to its shard's owner.
const forwardedHeader = "x-shard-manager-forwarded"

// lookupTimeout bounds waiting on the spectator, which waits while it has no state, so a request is
// served here instead of blocking.
const lookupTimeout = 10 * time.Millisecond

// maxForwards bounds how often a request is forwarded, so ownership moving meanwhile cannot make it loop.
const maxForwards = 1

// InboundMiddleware serves each request that carries a shard key on the owner of its shard. The owner
// counts the request on its shard's processor, and other hosts forward the request to the owner.
type InboundMiddleware struct {
	Spectator    KeySpectator
	Executor     executorclient.Executor[*ShardProcessor]
	MetricsScope tally.Scope
	// Forwarder sends a request to the owner of its shard, through an outbound using PeerChooser.
	Forwarder transport.UnaryOutbound
	// APIs limits routing to the procedures of these services, like "foo.v1.FooAPI". Empty means all.
	APIs []string

	// ready is set while the spectator has state, so requests skip lookups that would wait for one.
	ready atomic.Bool
}

var _ middleware.UnaryInbound = (*InboundMiddleware)(nil)

func (m *InboundMiddleware) Handle(ctx context.Context, req *transport.Request, resw transport.ResponseWriter, h transport.UnaryHandler) error {
	forward, routeTag := m.route(ctx, req)
	m.MetricsScope.Tagged(map[string]string{metricsconstants.RouteTagName: routeTag}).Counter(metricsconstants.RequestAffinityRequests).Inc(1)
	if forward {
		return m.forward(ctx, req, resw)
	}
	return h.Handle(ctx, req, resw)
}

// route reports whether to forward a request to the owner of its shard, and the route tag to count it
// under. Routing is best effort, so a request that cannot be routed is served here. The owner counts the
// request on its shard's processor.
func (m *InboundMiddleware) route(ctx context.Context, req *transport.Request) (forward bool, routeTag string) {
	// Other APIs may set shard keys for their own purposes.
	if api, _, _ := strings.Cut(req.Procedure, "::"); len(m.APIs) > 0 && !slices.Contains(m.APIs, api) {
		return false, metricsconstants.RouteOtherAPI
	}
	if req.ShardKey == "" {
		return false, metricsconstants.RouteNoShardKey
	}
	if !m.ready.Load() {
		return false, metricsconstants.RouteNotReady
	}
	// Bounded too, since the spectator can lose its state before ready is cleared.
	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	owner, shardID, err := m.Spectator.GetShardOwnerByKey(lookupCtx, req.ShardKey)
	if err != nil {
		return false, metricsconstants.RouteOwnerLookupFailed
	}

	if owner.ExecutorID == m.Executor.GetExecutorID() {
		// The owner is checked first, since the executor heartbeats when asked about a shard it does not have.
		p, err := m.Executor.GetShardProcess(ctx, shardID)
		if err != nil {
			return false, metricsconstants.RouteOwnerNotCounted
		}
		p.RecordRequest()
		return false, metricsconstants.RouteOwner
	}

	n, err := forwards(req)
	if err != nil {
		return false, metricsconstants.RouteMalformedForward
	}
	if n >= maxForwards {
		return false, metricsconstants.RouteAlreadyForwarded
	}
	return true, metricsconstants.RouteForwarded
}

// forward returns the owner's response or error. A failed request is not run here too, since the owner
// may have done part of the work, and callers retry.
func (m *InboundMiddleware) forward(ctx context.Context, req *transport.Request, resw transport.ResponseWriter) error {
	n, err := forwards(req)
	if err != nil {
		return err
	}
	forwarded := *req
	forwarded.Headers = transport.HeadersFromMap(req.Headers.Items()).With(forwardedHeader, strconv.Itoa(n+1))
	res, err := m.Forwarder.Call(ctx, &forwarded)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	resw.AddHeaders(res.Headers)
	if res.ApplicationError {
		// The error's name and details are an optional writer feature, see
		// https://pkg.go.dev/go.uber.org/yarpc/api/transport#ApplicationErrorMetaSetter
		if setter, ok := resw.(transport.ApplicationErrorMetaSetter); ok {
			setter.SetApplicationErrorMeta(res.ApplicationErrorMeta)
		}
		resw.SetApplicationError()
	}
	_, err = io.Copy(resw, res.Body)
	return err
}

// forwards returns how many times a request has been forwarded.
func forwards(req *transport.Request) (int, error) {
	value, ok := req.Headers.Get(forwardedHeader)
	if !ok {
		return 0, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s header: %w", forwardedHeader, err)
	}
	if n < 0 {
		return 0, fmt.Errorf("%s header is negative: %d", forwardedHeader, n)
	}
	return n, nil
}
