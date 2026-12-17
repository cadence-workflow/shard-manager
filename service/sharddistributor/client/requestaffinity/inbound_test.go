package requestaffinity

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc"
	"go.uber.org/yarpc/api/middleware"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/encoding/raw"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/yarpc/yarpcerrors"
	"go.uber.org/zap"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/requestaffinity/metricsconstants"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
)

// The forwarding tests send requests through real YARPC dispatchers to the host that does not own the
// shard, so the request and the owner's response have to survive two gRPC hops.

func TestInboundMiddleware_ForwardsToOwner(t *testing.T) {
	owner := startHost(t, "owner", &spectatorclient.ShardOwner{ExecutorID: "owner"})
	other := startHost(t, "other", owner.asShardOwner())

	res, err := call(t, other, "hello", "")
	require.NoError(t, err)
	assert.Equal(t, received("owner", "1"), res.Headers.Items())
	assert.Equal(t, "hello", readBody(t, res))
	assert.True(t, other.counted(metricsconstants.RouteForwarded))
	assert.Equal(t, 1.0, owner.load(), "the owner counts the requests it serves")
	assert.Equal(t, 0.0, other.load())
}

// An application error is a response the handler flags as failed, like a Thrift declared exception. Call
// returns no error for it, so the forward has to keep the flag or the caller would read it as a success.
func TestInboundMiddleware_ForwardsOwnersApplicationError(t *testing.T) {
	owner := startHost(t, "owner", &spectatorclient.ShardOwner{ExecutorID: "owner"})
	other := startHost(t, "other", owner.asShardOwner())

	// The app-error body will make the handler return an application error.
	res, err := call(t, other, "app-error", "")
	require.NoError(t, err)
	assert.True(t, res.ApplicationError)
	assert.Equal(t, &transport.ApplicationErrorMeta{Name: "TestError", Details: "details"}, res.ApplicationErrorMeta)
	assert.Equal(t, received("owner", "1"), res.Headers.Items())
	assert.Equal(t, "app-error", readBody(t, res))

	// The request was processed by the owner.
	assert.Equal(t, 1.0, owner.load(), "the owner counts the requests it serves")
	assert.Equal(t, 0.0, other.load())
}

func TestInboundMiddleware_ReturnsOwnersError(t *testing.T) {
	owner := startHost(t, "owner", &spectatorclient.ShardOwner{ExecutorID: "owner"})
	other := startHost(t, "other", owner.asShardOwner())

	// The handler-error body will make the handler return an error instead of a response.
	_, err := call(t, other, "handler-error", "")
	assert.Equal(t, yarpcerrors.CodeInvalidArgument, yarpcerrors.FromError(err).Code())
	assert.Contains(t, err.Error(), "refused by owner", "a failed forward is not run here too")
	assert.Equal(t, 1.0, owner.load())
}

func TestInboundMiddleware_ServesForwardedRequestHere(t *testing.T) {
	owner := startHost(t, "owner", &spectatorclient.ShardOwner{ExecutorID: "owner"})
	other := startHost(t, "other", owner.asShardOwner())

	res, err := call(t, other, "hello", "1")
	require.NoError(t, err)
	assert.Equal(t, received("other", "1"), res.Headers.Items(), "a request is forwarded at most once")
	assert.True(t, other.counted(metricsconstants.RouteAlreadyForwarded))
	assert.Equal(t, 0.0, owner.load())
	// Only the owner counts requests, since a non-owner usually lacks the shard and asking for it heartbeats.
	assert.Equal(t, 0.0, other.load())
}

func TestInboundMiddleware_Route(t *testing.T) {
	foo := []string{"foo.v1.FooAPI"}
	tests := map[string]struct {
		apis          []string
		procedure     string
		shardKey      string
		awaitingState bool
		forwards      string // the forwarded header, if set
		ownerErr      error
		ownerID       string
		processErr    error
		wantForward   bool
		wantRoute     string
		wantCounted   bool
	}{
		"no shard key":                {wantRoute: metricsconstants.RouteNoShardKey},
		"owner unknown":               {shardKey: "user-1", ownerErr: assert.AnError, wantRoute: metricsconstants.RouteOwnerLookupFailed},
		"owner":                       {shardKey: "user-1", ownerID: "self", wantRoute: metricsconstants.RouteOwner, wantCounted: true},
		"owner without processor":     {shardKey: "user-1", ownerID: "self", processErr: assert.AnError, wantRoute: metricsconstants.RouteOwnerNotCounted},
		"other owner":                 {shardKey: "user-1", ownerID: "other", wantForward: true, wantRoute: metricsconstants.RouteForwarded},
		"other owner, forwarded":      {shardKey: "user-1", ownerID: "other", forwards: "1", wantRoute: metricsconstants.RouteAlreadyForwarded},
		"other owner, bad count":      {shardKey: "user-1", ownerID: "other", forwards: "x", wantRoute: metricsconstants.RouteMalformedForward},
		"other owner, negative count": {shardKey: "user-1", ownerID: "other", forwards: "-1", wantRoute: metricsconstants.RouteMalformedForward},
		"awaiting state":              {shardKey: "user-1", ownerID: "other", awaitingState: true, wantRoute: metricsconstants.RouteNotReady},
		"listed API":                  {apis: foo, procedure: "foo.v1.FooAPI::Get", shardKey: "user-1", ownerID: "other", wantForward: true, wantRoute: metricsconstants.RouteForwarded},
		"other API":                   {apis: foo, procedure: "bar.v1.BarAPI::Get", shardKey: "user-1", ownerID: "other", wantRoute: metricsconstants.RouteOtherAPI},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			timeSource := clock.NewMockedTimeSource()
			p, _ := (&ShardProcessorFactory{TimeSource: timeSource}).NewShardProcessor("12")
			spectator := spectatorclient.NewMockSpectator(ctrl)
			spectator.EXPECT().GetShardNum(gomock.Any()).Return(int64(16), nil).AnyTimes()
			spectator.EXPECT().GetShardOwner(gomock.Any(), "12").
				Return(&spectatorclient.ShardOwner{ExecutorID: tt.ownerID}, tt.ownerErr).AnyTimes()
			executor := executorWithID(ctrl, "self")
			executor.EXPECT().GetShardProcess(gomock.Any(), "12").Return(p, tt.processErr).AnyTimes()
			m := &InboundMiddleware{Spectator: KeySpectator{spectator}, Executor: executor, APIs: tt.apis}
			m.ready.Store(!tt.awaitingState)

			req := &transport.Request{Procedure: tt.procedure, ShardKey: tt.shardKey}
			if tt.forwards != "" {
				req.Headers = transport.NewHeaders().With(forwardedHeader, tt.forwards)
			}
			forward, routeTag := m.route(context.Background(), req)
			assert.Equal(t, tt.wantForward, forward)
			assert.Equal(t, tt.wantRoute, routeTag)

			timeSource.Advance(time.Second)
			assert.Equal(t, tt.wantCounted, p.GetShardReport().ShardLoad > 0)
		})
	}
}

// The spectator can lose its state before ready is cleared, and such a request is served here instead of blocking.
func TestInboundMiddleware_ServesRequestHereWhileLookupWaits(t *testing.T) {
	spectator := spectatorclient.NewMockSpectator(gomock.NewController(t))
	spectator.EXPECT().GetShardNum(gomock.Any()).DoAndReturn(func(ctx context.Context) (int64, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	})
	m := &InboundMiddleware{Spectator: KeySpectator{spectator}}
	m.ready.Store(true)

	forward, routeTag := m.route(context.Background(), &transport.Request{ShardKey: "user-1"})
	assert.False(t, forward)
	assert.Equal(t, metricsconstants.RouteOwnerLookupFailed, routeTag)
}

// spectatorWithOwner has 16 shards, and owner owns shard 12, which "user-1" hashes onto.
func spectatorWithOwner(ctrl *gomock.Controller, owner *spectatorclient.ShardOwner) spectatorclient.Spectator {
	spectator := spectatorclient.NewMockSpectator(ctrl)
	spectator.EXPECT().GetShardNum(gomock.Any()).Return(int64(16), nil).AnyTimes()
	spectator.EXPECT().GetShardOwner(gomock.Any(), "12").Return(owner, nil).AnyTimes()
	return spectator
}

func executorWithID(ctrl *gomock.Controller, executorID string) *executorclient.MockExecutor[*ShardProcessor] {
	executor := executorclient.NewMockExecutor[*ShardProcessor](ctrl)
	executor.EXPECT().GetExecutorID().Return(executorID).AnyTimes()
	return executor
}

// host is a server running the echo handler behind the middleware.
type host struct {
	name       string
	address    string
	scope      tally.TestScope
	shard      *ShardProcessor // counts the requests for shard 12 this host serves as its owner
	timeSource clock.MockedTimeSource
}

// startHost starts a host that sees owner as the owner of shard 12, which "user-1" hashes onto.
func startHost(t *testing.T, name string, owner *spectatorclient.ShardOwner) *host {
	ctrl := gomock.NewController(t)
	h := &host{name: name, scope: tally.NewTestScope("", nil), timeSource: clock.NewMockedTimeSource()}
	h.shard, _ = (&ShardProcessorFactory{TimeSource: h.timeSource}).NewShardProcessor("12")
	spectator := KeySpectator{spectatorWithOwner(ctrl, owner)}
	executor := executorWithID(ctrl, name)
	executor.EXPECT().GetShardProcess(gomock.Any(), "12").Return(h.shard, nil).AnyTimes()

	m := &InboundMiddleware{
		Spectator:    spectator,
		Executor:     executor,
		MetricsScope: h.scope,
		Forwarder:    newForwarder(t, spectator),
	}
	m.ready.Store(true)
	h.address = startEchoServer(t, name, m)
	return h
}

// asShardOwner is how a spectator describes the host as a shard owner.
func (h *host) asShardOwner() *spectatorclient.ShardOwner {
	return &spectatorclient.ShardOwner{
		ExecutorID: h.name,
		Metadata:   map[string]string{clientcommon.GrpcAddressMetadataKey: h.address},
	}
}

// counted reports whether the host counted a request under route.
func (h *host) counted(route string) bool {
	_, ok := h.scope.Snapshot().Counters()[metricsconstants.RequestAffinityRequests+"+"+metricsconstants.RouteTagName+"="+route]
	return ok
}

// load returns the requests per second the host's shard reports a second after the requests.
func (h *host) load() float64 {
	h.timeSource.Advance(time.Second)
	return h.shard.GetShardReport().ShardLoad
}

// call sends a request for "user-1" to the host, with the forwarded header set to forwards unless it is empty.
func call(t *testing.T, to *host, body, forwards string) (*transport.Response, error) {
	// Stands in for headers like tenancy and auth, which the owner must receive too.
	headers := transport.NewHeaders().With("x-test", "kept")
	if forwards != "" {
		headers = headers.With(forwardedHeader, forwards)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return newOutbound(t, to.address).Call(ctx, &transport.Request{
		Caller:          "client",
		CallerProcedure: "caller-procedure",
		Service:         "server",
		Procedure:       "echo",
		Encoding:        raw.Encoding,
		ShardKey:        "user-1",
		Headers:         headers,
		Body:            bytes.NewReader([]byte(body)),
	})
}

// received is what the echo handler of host saw of a request sent by call.
func received(host, forwards string) map[string]string {
	return map[string]string{
		"served-by":        host,
		"x-test":           "kept",
		forwardedHeader:    forwards,
		"caller":           "client",
		"caller-procedure": "caller-procedure",
		"shard-key":        "user-1",
		"has-deadline":     "true",
	}
}

func readBody(t *testing.T, res *transport.Response) string {
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return string(body)
}

// echoHandler echoes the request body, and returns the request's headers and fields as response headers,
// with served-by naming the server. The bodies "app-error" and "handler-error" make it fail.
type echoHandler struct{ name string }

func (h echoHandler) Handle(ctx context.Context, req *transport.Request, resw transport.ResponseWriter) error {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return err
	}
	if string(body) == "handler-error" {
		return yarpcerrors.InvalidArgumentErrorf("refused by %s", h.name)
	}
	_, hasDeadline := ctx.Deadline()
	resw.AddHeaders(transport.HeadersFromMap(req.Headers.Items()).
		With("served-by", h.name).
		With("caller", req.Caller).
		With("caller-procedure", req.CallerProcedure).
		With("shard-key", req.ShardKey).
		With("has-deadline", strconv.FormatBool(hasDeadline)))
	if string(body) == "app-error" {
		resw.(transport.ApplicationErrorMetaSetter).SetApplicationErrorMeta(&transport.ApplicationErrorMeta{Name: "TestError", Details: "details"})
		resw.SetApplicationError()
	}
	_, err = resw.Write(body)
	return err
}

// startEchoServer serves the echo handler over gRPC behind the middleware and returns its address.
func startEchoServer(t *testing.T, name string, m middleware.UnaryInbound) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := yarpc.NewDispatcher(yarpc.Config{
		Name:              "server",
		Inbounds:          yarpc.Inbounds{grpc.NewTransport().NewInbound(listener)},
		InboundMiddleware: yarpc.InboundMiddleware{Unary: m},
	})
	server.Register([]transport.Procedure{{
		Name:        "echo",
		Encoding:    raw.Encoding,
		HandlerSpec: transport.NewUnaryHandlerSpec(echoHandler{name: name}),
	}})
	require.NoError(t, server.Start())
	t.Cleanup(func() { assert.NoError(t, server.Stop()) })
	return listener.Addr().String()
}

func newOutbound(t *testing.T, address string) transport.UnaryOutbound {
	grpcTransport := grpc.NewTransport()
	outbound := grpcTransport.NewSingleOutbound(address)
	require.NoError(t, grpcTransport.Start())
	require.NoError(t, outbound.Start())
	t.Cleanup(func() {
		assert.NoError(t, outbound.Stop())
		assert.NoError(t, grpcTransport.Stop())
	})
	return outbound
}

// newForwarder returns an outbound that routes requests to the owners the spectator names.
func newForwarder(t *testing.T, spectator KeySpectator) transport.UnaryOutbound {
	grpcTransport := grpc.NewTransport()
	chooser := NewPeerChooser(grpcTransport, clock.NewMockedTimeSource(), time.Minute, zap.NewNop())
	chooser.Spectator = spectator
	outbound := grpcTransport.NewOutbound(chooser)
	require.NoError(t, grpcTransport.Start())
	require.NoError(t, outbound.Start())
	t.Cleanup(func() {
		assert.NoError(t, outbound.Stop())
		assert.NoError(t, grpcTransport.Stop())
	})
	return outbound
}
