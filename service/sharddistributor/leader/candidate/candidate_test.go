package candidate

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/cadence-workflow/shard-manager/common/log"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/leader/election"
)

// mockElectorRun returns a DoAndReturn function that simulates an elector:
// it returns a leaderCh and closes it when the context is cancelled.
func mockElectorRun(leaderCh chan bool) func(ctx context.Context) <-chan bool {
	return func(ctx context.Context) <-chan bool {
		go func() {
			<-ctx.Done()
			close(leaderCh)
		}()
		return (<-chan bool)(leaderCh)
	}
}

// closeDrainObserver is a test helper that simulates the close-and-recreate
// semantics of the real DrainSignalObserver. It wraps a mock and manages
// the channel lifecycle.
type closeDrainObserver struct {
	mu        sync.Mutex
	drainCh   chan struct{}
	undrainCh chan struct{}
}

func newCloseDrainObserver() *closeDrainObserver {
	return &closeDrainObserver{
		drainCh:   make(chan struct{}),
		undrainCh: make(chan struct{}),
	}
}

func (o *closeDrainObserver) Drain() <-chan struct{} {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.drainCh
}

func (o *closeDrainObserver) Undrain() <-chan struct{} {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.undrainCh
}

func (o *closeDrainObserver) SignalDrain() {
	o.mu.Lock()
	defer o.mu.Unlock()
	close(o.drainCh)
	o.undrainCh = make(chan struct{})
}

func (o *closeDrainObserver) SignalUndrain() {
	o.mu.Lock()
	defer o.mu.Unlock()
	close(o.undrainCh)
	o.drainCh = make(chan struct{})
}

func newTestCandidate(
	logger log.Logger,
	electionFactory election.Factory,
	drainObserver clientcommon.DrainSignalObserver,
) Candidate {
	namespaceCfg := config.Namespace{Name: "test-namespace"}
	return New(namespaceCfg, logger, metrics.NewNoopMetricsClient(), electionFactory, drainObserver)
}

func TestElectorError_StopsCampaign(t *testing.T) {
	ctrl := gomock.NewController(t)
	electionFactory := election.NewMockFactory(ctrl)
	electionFactory.EXPECT().
		CreateElector(gomock.Any(), config.Namespace{Name: "test-namespace"}).
		Return(nil, errors.New("elector creation failed"))

	c := newTestCandidate(testlogger.New(t), electionFactory, nil)
	c.Start()
	c.Stop()
}

func TestStop_WaitsForResign(t *testing.T) {
	ctrl := gomock.NewController(t)
	electionFactory := election.NewMockFactory(ctrl)
	elector := election.NewMockElector(ctrl)

	resigned := make(chan struct{})
	electionFactory.EXPECT().CreateElector(gomock.Any(), gomock.Any()).Return(elector, nil)
	elector.EXPECT().Run(gomock.Any()).DoAndReturn(func(ctx context.Context) <-chan bool {
		leaderCh := make(chan bool)
		go func() {
			<-ctx.Done()
			<-resigned
			close(leaderCh)
		}()
		return leaderCh
	})

	c := newTestCandidate(testlogger.New(t), electionFactory, nil)
	c.Start()

	stopped := make(chan struct{})
	go func() {
		c.Stop()
		close(stopped)
	}()

	assert.Never(t, func() bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	}, 50*time.Millisecond, 5*time.Millisecond, "Stop returned before the elector resigned")

	close(resigned)
	<-stopped
}

func TestDrainSignal_WaitsForResign(t *testing.T) {
	logger, logs := testlogger.NewObserved(t)
	ctrl := gomock.NewController(t)
	electionFactory := election.NewMockFactory(ctrl)
	elector := election.NewMockElector(ctrl)

	running, resigned := make(chan struct{}), make(chan struct{})
	electionFactory.EXPECT().CreateElector(gomock.Any(), gomock.Any()).Return(elector, nil)
	elector.EXPECT().Run(gomock.Any()).DoAndReturn(func(ctx context.Context) <-chan bool {
		close(running)
		leaderCh := make(chan bool)
		go func() {
			<-ctx.Done()
			<-resigned
			close(leaderCh)
		}()
		return leaderCh
	})

	observer := newCloseDrainObserver()
	c := newTestCandidate(logger, electionFactory, observer)
	c.Start()
	defer c.Stop()

	<-running
	observer.SignalDrain()
	idle := func() bool { return logs.FilterMessage("Entering idle state (drained)").Len() == 1 }
	assert.Never(t, idle, 50*time.Millisecond, 5*time.Millisecond, "went idle before the elector resigned")

	close(resigned)
	assert.Eventually(t, idle, time.Second, 5*time.Millisecond)
}

func TestRunElection_LeadershipEvents(t *testing.T) {
	logger, logs := testlogger.NewObserved(t)
	ctrl := gomock.NewController(t)
	electionFactory := election.NewMockFactory(ctrl)
	elector := election.NewMockElector(ctrl)

	leaderCh := make(chan bool)
	electionFactory.EXPECT().CreateElector(gomock.Any(), gomock.Any()).Return(elector, nil)
	elector.EXPECT().Run(gomock.Any()).DoAndReturn(mockElectorRun(leaderCh))

	c := newTestCandidate(logger, electionFactory, nil)
	c.Start()

	leaderCh <- true
	leaderCh <- false
	c.Stop()

	assert.Equal(t, 1, logs.FilterMessage("Became leader for namespace").Len())
	assert.Equal(t, 1, logs.FilterMessage("Lost leadership for namespace").Len())
}

func TestDrainSignal_TriggersResign(t *testing.T) {
	logger, logs := testlogger.NewObserved(t)
	ctrl := gomock.NewController(t)
	electionFactory := election.NewMockFactory(ctrl)
	elector := election.NewMockElector(ctrl)

	leaderCh := make(chan bool)
	electionFactory.EXPECT().CreateElector(gomock.Any(), gomock.Any()).Return(elector, nil)
	elector.EXPECT().Run(gomock.Any()).DoAndReturn(mockElectorRun(leaderCh))

	observer := newCloseDrainObserver()
	c := newTestCandidate(logger, electionFactory, observer)
	c.Start()

	// Wait for the elector to be running
	leaderCh <- true

	observer.SignalDrain()
	assert.Eventually(t, func() bool {
		return logs.FilterMessage("Entering idle state (drained)").Len() == 1
	}, time.Second, 10*time.Millisecond)

	c.Stop()
}

func TestStopBeforeDrain(t *testing.T) {
	ctrl := gomock.NewController(t)
	electionFactory := election.NewMockFactory(ctrl)
	elector := election.NewMockElector(ctrl)

	leaderCh := make(chan bool)
	electionFactory.EXPECT().CreateElector(gomock.Any(), gomock.Any()).Return(elector, nil)
	elector.EXPECT().Run(gomock.Any()).DoAndReturn(mockElectorRun(leaderCh))

	c := newTestCandidate(testlogger.New(t), electionFactory, newCloseDrainObserver())
	c.Start()

	// Wait for the elector to be running
	leaderCh <- true
	c.Stop()
}

func TestDrainThenUndrain_ResumesElection(t *testing.T) {
	logger, logs := testlogger.NewObserved(t)
	ctrl := gomock.NewController(t)
	electionFactory := election.NewMockFactory(ctrl)

	elector1 := election.NewMockElector(ctrl)
	leaderCh1 := make(chan bool)
	elector2 := election.NewMockElector(ctrl)
	leaderCh2 := make(chan bool)

	gomock.InOrder(
		electionFactory.EXPECT().CreateElector(gomock.Any(), gomock.Any()).Return(elector1, nil),
		electionFactory.EXPECT().CreateElector(gomock.Any(), gomock.Any()).Return(elector2, nil),
	)
	elector1.EXPECT().Run(gomock.Any()).DoAndReturn(mockElectorRun(leaderCh1))
	elector2.EXPECT().Run(gomock.Any()).DoAndReturn(mockElectorRun(leaderCh2))

	observer := newCloseDrainObserver()
	c := newTestCandidate(logger, electionFactory, observer)
	c.Start()

	// Phase 1: elector1 running
	leaderCh1 <- true

	// Drain - elector1 resigns
	observer.SignalDrain()
	assert.Eventually(t, func() bool {
		return logs.FilterMessage("Entering idle state (drained)").Len() == 1
	}, time.Second, 10*time.Millisecond)

	// Undrain - elector2 created, campaign again
	observer.SignalUndrain()

	// Phase 2: elector2 receives leadership only if the candidate campaigns again
	leaderCh2 <- true
	c.Stop()

	assert.Equal(t, 1, logs.FilterMessage("Drain signal received, resigning from election").Len())
	assert.Equal(t, 1, logs.FilterMessage("Undrain signal received, resuming election").Len())
	assert.Equal(t, 2, logs.FilterMessage("Became leader for namespace").Len(), "expected leader elected in both phases")
}
