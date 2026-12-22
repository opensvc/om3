/*
Package daemon is responsible ot other opensvc daemons start/stop

It is responsible for other sub daemons (listener, discover, scheduler, hb...)
*/
package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"os/user"
	"sync"
	"syscall"
	"time"

	"github.com/opensvc/om3/v3/util/auditstate"
	"github.com/retailnext/cannula"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/hbsecobject"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/cachesweep"
	"github.com/opensvc/om3/v3/daemon/ccfg"
	"github.com/opensvc/om3/v3/daemon/collector"
	"github.com/opensvc/om3/v3/daemon/cstat"
	"github.com/opensvc/om3/v3/daemon/ctrmon"
	"github.com/opensvc/om3/v3/daemon/daemonapi"
	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/daemondata"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/daemonsys"
	"github.com/opensvc/om3/v3/daemon/discover"
	"github.com/opensvc/om3/v3/daemon/dns"
	"github.com/opensvc/om3/v3/daemon/drbdmon"
	"github.com/opensvc/om3/v3/daemon/hb"
	"github.com/opensvc/om3/v3/daemon/hb/hbcrypto"
	"github.com/opensvc/om3/v3/daemon/hb/hbdedup"
	"github.com/opensvc/om3/v3/daemon/hbcache"
	"github.com/opensvc/om3/v3/daemon/hook"
	"github.com/opensvc/om3/v3/daemon/imon"
	"github.com/opensvc/om3/v3/daemon/ipampeers"
	"github.com/opensvc/om3/v3/daemon/istat"
	"github.com/opensvc/om3/v3/daemon/listener"
	"github.com/opensvc/om3/v3/daemon/mdmon"
	"github.com/opensvc/om3/v3/daemon/mntmon"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/netmon"
	"github.com/opensvc/om3/v3/daemon/netwarden"
	"github.com/opensvc/om3/v3/daemon/nmon"
	"github.com/opensvc/om3/v3/daemon/pgmetrics"
	"github.com/opensvc/om3/v3/daemon/prefetch"
	"github.com/opensvc/om3/v3/daemon/runner"
	"github.com/opensvc/om3/v3/daemon/scheduler"
	"github.com/opensvc/om3/v3/daemon/session"
	"github.com/opensvc/om3/v3/daemon/tombmon"
	"github.com/opensvc/om3/v3/daemon/virtmon"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/version"
)

type (
	T struct {
		ctx    context.Context
		cancel context.CancelFunc
		log    *plog.Logger

		bus       *pubsub.Bus
		publisher pubsub.Publisher

		stopFuncs []func() error
		wg        sync.WaitGroup

		// stopHeartbeats stops the heartbeats, one of the stopFuncs, which
		// Stop calls first: see stopComponents.
		stopHeartbeats func() error

		// stopMu protects starting and stopRequested, which a stop
		// requested during the startup reads and sets.
		stopMu sync.Mutex

		// starting is true while Start runs: a stop requested then is
		// done by Start, once the starting component is started.
		starting bool

		// stopRequested is true once a stop is requested, by a signal or
		// a daemon ctl message: the later requests are ignored.
		stopRequested bool

		// stopC is closed when a stop is requested, to interrupt the
		// waits of the startup.
		stopC chan struct{}
	}

	startStopper interface {
		Start(ctx context.Context) error
		Stop() error
	}

	daemonSysManager uint

	delayComponent struct {
		delay time.Duration
		desc  string
		log   *plog.Logger
		stopC <-chan struct{}
	}
)

const (
	daemonSysManagerReady daemonSysManager = iota + 1
	daemonSysManagerStopping
)

var (
	// bufferPublicationDuration is the minimum duration where pubsub buffer
	// publications during daemon startup.
	bufferPublicationDuration = 200 * time.Millisecond

	WatchdogUsecEnv     = "WATCHDOG_USEC"
	WatchdogMinInterval = 2 * time.Second

	ClusterInitialStatePropagateInterval = 1000 * time.Millisecond

	// ErrStoppedDuringStart is the error Start returns when a stop was
	// requested during the startup, and done: the daemon is stopped, as
	// asked.
	ErrStoppedDuringStart = errors.New("daemon stopped during its startup")
)

func New() *T {
	return &T{
		log: plog.NewDefaultLogger().
			Attr("pkg", "daemon/daemon").
			WithPrefix("daemon: main: "),
		stopFuncs: make([]func() error, 0),
	}
}

// Start initializes and starts the daemon process, setting up necessary resources and subsystems.
func (t *T) Start(ctx context.Context) error {
	var (
		qsSmall  = pubsub.WithQueueSize(daemonenv.SubQSSmall)
		qsMedium = pubsub.WithQueueSize(daemonenv.SubQSMedium)
		qsLarge  = pubsub.WithQueueSize(daemonenv.SubQSLarge)
		qsHuge   = pubsub.WithQueueSize(daemonenv.SubQSHuge)

		defaultSubscriptionQueueSize = daemonenv.SubQSSmall
	)

	t.log.Debugf("verify if already running	 ...")
	if t.Running() {
		return fmt.Errorf("can't start again, daemon is already running")
	}
	t.stopMu.Lock()
	t.starting = true
	t.stopRequested = false
	t.stopC = make(chan struct{})
	t.stopMu.Unlock()
	defer func() {
		t.stopMu.Lock()
		t.starting = false
		t.stopMu.Unlock()
	}()
	// The configurations this process writes are not asked of the daemon:
	// it is the daemon.
	object.SetDaemonProcess()
	t.logTransition("starting ...")

	// When started by the systemd unit, HOME is empty.
	// os.UserHomeDir() uses $HOME, so we want HOME initialized once and for all, early.
	if os.Getenv("HOME") == "" {
		if currentUser, err := user.Current(); err != nil {
			return err
		} else {
			os.Setenv("HOME", currentUser.HomeDir)
		}
	}

	go startProfiling()
	t.ctx, t.cancel = context.WithCancel(ctx)
	localhost := hostname.Hostname()
	labelLocalhost := pubsub.Label{"node", localhost}

	bus := pubsub.NewBus("daemon")
	bus.SetDefaultSubscriptionQueueSize(defaultSubscriptionQueueSize)
	bus.SetDrainChanDuration(3 * daemonenv.DrainChanDuration)
	// The bus never waits for a subscriber. One that takes no message
	// for 5 minutes is stuck, and the daemon is restarted rather than
	// going on without it; the messages waiting for the slow ones are
	// bounded too, as the memory they hold.
	bus.SetStallTimeout(5 * time.Minute)
	bus.SetMaxPending(500000)
	t.ctx = pubsub.ContextWithBus(t.ctx, bus)
	t.wg.Add(1)
	bus.Start(t.ctx)
	bus.EnableBufferPublication(20000)

	t.bus = bus
	t.publisher = pubsub.PubFromContext(t.ctx)
	t.publisher.Pub(&msgbus.DaemonStatusUpdated{Node: localhost, Version: version.Version(), Status: "starting"}, labelLocalhost)

	t.stopFuncs = append(t.stopFuncs, func() error {
		t.publisher.Pub(&msgbus.DaemonStatusUpdated{Node: localhost, Version: version.Version(), Status: "stopped"}, labelLocalhost)
		// give chance for DaemonStatusUpdated message to reach peers
		time.Sleep(300 * time.Millisecond)
		defer t.wg.Done()
		t.log.Infof("stopping pubsub bus")
		t.bus.Stop()
		t.log.Infof("stopped pubsub bus")
		return nil
	})

	defer func() {
		go func() {
			// give a chance for clients to reconnect to the daemon and get buffered events
			time.Sleep(bufferPublicationDuration)
			bus.DisableBufferPublication()
		}()
	}()

	// Watch the stop requests from the beginning of the startup, as soon
	// as the bus carrying the daemon ctl messages runs: a SIGTERM systemd
	// sends to stop the unit while it is activating, or a stop the api
	// receives once the listener runs, must stop the daemon, rather than
	// kill it or be lost.
	t.stopWatcher()

	pubsubWatchDogInterval := 5 * time.Second
	t.wg.Add(1)
	go func(ctx context.Context) {
		defer t.wg.Done()
		t.pubsubWatchDogLoop(ctx, pubsubWatchDogInterval, "daemon")
	}(t.ctx)

	sdWatchDogInterval := t.sdWatchDogInterval()
	pubsubWatchDogTimeout := 2*pubsubWatchDogInterval + time.Second
	if sdWatchDogInterval > 0 {
		t.wg.Add(1)
		go func(ctx context.Context) {
			defer t.wg.Done()
			t.sdWatchDog(ctx, sdWatchDogInterval, pubsubWatchDogTimeout)
		}(t.ctx)
	}

	dataCmd, dataMsgRecvQ, dataCmdCancel := daemondata.Start(t.ctx, daemonenv.DrainChanDuration, qsHuge)
	t.stopFuncs = append(t.stopFuncs, func() error {
		t.log.Tracef("stop data manager")
		dataCmdCancel()
		return nil
	})

	t.ctx = daemondata.ContextWithBus(t.ctx, dataCmd)
	t.ctx = daemonctx.WithHBRecvMsgQ(t.ctx, dataMsgRecvQ)
	t.ctx = daemonctx.WithAuditRegistry(t.ctx, &auditstate.Registry{})

	// startup ccfg
	if err := t.startComponent(t.ctx, ccfg.New(daemonenv.DrainChanDuration, qsSmall)); err != nil {
		return err
	}
	if t.isStopRequestedDuringStart() {
		return t.stopDuringStart()
	}
	initialCcfg := cluster.ConfigData.Get()
	if initialCcfg.Name == "" {
		panic("unexpected empty cluster name detected on initial cluster config")
	}
	if livePort := initialCcfg.Listener.Port; livePort != daemonenv.HTTPPort {
		// update daemonenv.HttpPort from live config value. Discover will need
		// connect to peers to fetch config...
		daemonenv.HTTPPort = initialCcfg.Listener.Port
	}

	// prepare imonFactory for discover component
	imonFactory := imon.Factory{
		DrainDuration: daemonenv.DrainChanDuration,
		DelayDuration: daemonenv.ImonDelayDuration,
		SubQS:         qsMedium,
	}

	initialHeartbeatSecret, err := hbsecobject.Get()
	if err != nil {
		return fmt.Errorf("retrieve initial heartbeat secrets %s: %w", naming.SecHb, err)
	}
	cryptoWorker := hbcrypto.T{}
	t.ctx = hbcrypto.ContextWithCrypto(t.ctx, cryptoWorker.Start(t.ctx, initialCcfg.Name, *initialHeartbeatSecret))
	t.stopFuncs = append(t.stopFuncs, cryptoWorker.Stop)

	// shared by the hb rx drivers, so that the copies of a message the peer
	// sent over the other links are not decoded again
	t.ctx = hbdedup.ContextWithCache(t.ctx, hbdedup.NewCache(hbdedup.DefaultWindow))

	t.ctx = daemonapi.WithSubQS(t.ctx, qsMedium)
	for _, s := range []startStopper{
		hbcache.New(2 * daemonenv.DrainChanDuration),

		// Prefer start `hb` before the `discover` event storm
		hb.New(t.ctx),

		// introduces a short delay before starting `discover` to give the
		// cluster state time to propagate, improving the likelihood of a fast
		// ping→full→patch transition during daemon startup.
		t.newDelay("cluster initial state propagate", ClusterInitialStatePropagateInterval),

		cstat.New(qsMedium),
		istat.New(qsLarge),
		listener.New(),
		// Before nmon: the records of the node are published before its
		// node monitor leaves the rejoin.
		tombmon.NewManager(qsHuge),
		nmon.NewManager(daemonenv.DrainChanDuration, qsMedium),
		ipampeers.New(qsMedium),
		netmon.NewManager(daemonenv.DrainChanDuration, qsSmall),
		mntmon.NewManager(daemonenv.DrainChanDuration, qsSmall),
		drbdmon.NewManager(daemonenv.DrainChanDuration, qsSmall),
		virtmon.NewManager(daemonenv.DrainChanDuration, qsSmall),
		ctrmon.NewManager(daemonenv.DrainChanDuration, qsSmall),
		mdmon.NewManager(daemonenv.DrainChanDuration, qsSmall),
		hook.NewManager(daemonenv.DrainChanDuration, qsSmall),
		dns.NewManager(daemonenv.DrainChanDuration, qsMedium),
		// It follows the configuration and the status of every
		// instance of every node, where the dns follows the statuses
		// only: twice the events, which a daemon starting publishes
		// in one go, faster than a subscription hands them over
		// whatever its reader does. The queue is sized for them.
		netwarden.NewManager(qsLarge),
		// It follows the configuration of every instance of the
		// node, which a daemon starting publishes in one go.
		prefetch.NewManager(qsLarge),
		pgmetrics.New(),
		discover.NewManager(daemonenv.DrainChanDuration, qsHuge).
			WithOmonSubQS(qsMedium).
			WithImonStarter(imonFactory),
		collector.New(t.ctx, qsHuge),
		scheduler.New(qsHuge),
		session.NewManager(qsMedium),
		cachesweep.New(),
		runner.NewDefault(qsSmall),
	} {
		if err := t.startComponent(t.ctx, s); err != nil {
			return err
		}
		if _, ok := s.(*hb.T); ok {
			t.stopHeartbeats = t.stopFuncs[len(t.stopFuncs)-1]
		}
		if t.isStopRequestedDuringStart() {
			return t.stopDuringStart()
		}
	}

	if t.endStartup() {
		return t.stopDuringStart()
	}
	t.logTransition("✅ started")
	t.publisher.Pub(&msgbus.DaemonStatusUpdated{
		Node:    localhost,
		Version: version.Version(),
		Status:  "started",
	}, labelLocalhost)

	if ok, err := t.notifyDaemonSys(t.ctx, daemonSysManagerReady); err != nil {
		t.log.Warnf("sd notify ready: %s", err)
	} else if !ok {
		t.log.Tracef("sd notify ready delivery not needed")
	} else {
		t.log.Infof("sd notify ready delivered")
	}
	return nil
}

func (t *T) Stop() error {
	if t.cancel == nil {
		return fmt.Errorf("can't stop not started daemon")
	}
	var errs error
	// stop goroutines without cancel context
	t.logTransition("stopping ...")
	if ok, err := t.notifyDaemonSys(t.ctx, daemonSysManagerStopping); err != nil {
		t.log.Warnf("sd notify stopping: %s", err)
	} else if !ok {
		t.log.Tracef("sd notify ready delivery not needed")
	} else {
		t.log.Infof("sd notify stopping delivered")
	}
	localhost := hostname.Hostname()
	t.publisher.Pub(&msgbus.DaemonStatusUpdated{Node: localhost, Version: version.Version(), Status: "stopping"}, pubsub.Label{"node", localhost})
	time.Sleep(300 * time.Millisecond)
	defer t.logTransition("❌ stopped")
	errs = t.stopComponents()
	t.stopFuncs = make([]func() error, 0)
	t.stopHeartbeats = nil

	t.cancel()
	t.cancel = nil

	t.wg.Wait()
	return errs
}

// stopComponents stops the heartbeats first, then the components in the
// reverse order of their start, and returns their errors.
//
// The components stopping publish the end of what they followed, as the
// node monitor deletes the node monitor of the node, and discover the
// instances of the node. The heartbeats are started early, to carry the
// startup, so they used to stop late, and send all that to the peers: a
// peer took the node in maintenance for a node without a node monitor, a
// state no longer saying maintenance, and dropped its data as soon as its
// heartbeats went stale, instead of keeping it for the maintenance grace
// period, and took its instances for gone (card 307). Stopped first, the
// heartbeats leave the peers the last data of the node, the state its stop
// announced included, as OpenSVC v2 does.
func (t *T) stopComponents() error {
	var errs error
	if t.stopHeartbeats != nil {
		// Its error is reported by the loop below, which calls it again:
		// a stop function returns the result of its first call.
		_ = t.stopHeartbeats()
	}
	for i := len(t.stopFuncs) - 1; i >= 0; i-- {
		if err := t.stopFuncs[i](); err != nil {
			t.log.Errorf("stop component %d: %s", i, err)
			errs = errors.Join(errs, err)
		}
	}
	return errs
}

// RequestStop asks the daemon to stop. Only the first request counts.
//
// The daemon stops at once when started. During the startup, Start stops it
// once the starting component is started, and returns
// ErrStoppedDuringStart: stopping components Start is about to start would
// race with it.
func (t *T) RequestStop(reason string) {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()
	if t.stopRequested {
		t.log.Debugf("stop requested again on %s: already stopping", reason)
		return
	}
	t.stopRequested = true
	if t.stopC != nil {
		close(t.stopC)
	}
	if t.starting {
		t.log.Infof("stopping on %s, once the starting component is started", reason)
		return
	}
	t.log.Infof("stopping on %s", reason)
	go func() { _ = t.Stop() }()
}

// isStopRequestedDuringStart says a stop was requested during the startup,
// and makes the startup over, so a later request does not stop the daemon
// a second time.
func (t *T) isStopRequestedDuringStart() bool {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()
	if t.stopRequested {
		t.starting = false
	}
	return t.stopRequested
}

// endStartup ends the startup, and says a stop was requested during it.
//
// Both under the lock: a stop requested after it finds the startup over, and
// stops the daemon itself. Checking, then ending the startup later, left a
// window where a request was recorded for a startup that took none after.
func (t *T) endStartup() bool {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()
	t.starting = false
	return t.stopRequested
}

// stopDuringStart stops the components Start started, on a stop requested
// during the startup.
func (t *T) stopDuringStart() error {
	t.log.Infof("stop requested during the startup: stop the started components")
	if err := t.Stop(); err != nil {
		return errors.Join(ErrStoppedDuringStart, err)
	}
	return ErrStoppedDuringStart
}

func (t *T) Running() bool {
	if t.ctx == nil {
		return false
	}
	select {
	case <-t.ctx.Done():
		return false
	default:
		return true
	}
}

func (t *T) Wait() {
	t.wg.Wait()
}

func (t *T) logTransition(state string) {
	t.log.Infof("daemon %s", state)
}

func (t *T) stopWatcher() {
	// t.ctx is replaced by Start with its children while the watcher runs:
	// they are all done when it is.
	ctx := t.ctx
	sub := pubsub.SubFromContext(ctx, "daemon.stop.watcher")
	sub.AddFilter(&msgbus.DaemonCtl{}, pubsub.Label{"node", hostname.Hostname()}, pubsub.Label{"id", "daemon"})
	sub.Start()

	// A hangup is no reason for the daemon to stop: it outlives the session
	// it was started from. The signal is caught and dropped rather than
	// ignored, because an ignored signal stays ignored in the processes
	// the daemon starts, the applications among them, through every exec:
	// a server could not be reloaded with a hangup, as the signal of an
	// install line asks, and a shell could not even trap one. A caught
	// signal is reset to its default on exec. The channel is never read:
	// a signal finding it full is dropped.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP)
	signalCtx, signalCancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)

	started := make(chan bool)
	go func() {
		defer func() {
			signalCancel()
			_ = sub.Stop()
			t.log.Tracef("stop watcher terminated")
		}()
		t.log.Tracef("stop watcher running")
		started <- true
		for {
			select {
			case <-ctx.Done():
				t.log.Tracef("stop watcher returns on context done")
				return
			case <-signalCtx.Done():
				t.RequestStop("signal")
				return
			case i := <-sub.C:
				switch m := i.(type) {
				case *msgbus.DaemonCtl:
					if m.Action == "stop" {
						t.RequestStop("daemon ctl message")
						return
					}
				}
			}
		}
	}()
	<-started
}

// startComponent startup a component and add glue to wait group.
//
// on succeed startup the wait group is updated,
// the t.stopFuncs list is updated with a.Stop + wait group update.
func (t *T) startComponent(ctx context.Context, a startStopper) error {
	if err := a.Start(ctx); err != nil {
		return err
	}
	t.wg.Add(1)
	// Once: Stop calls the stop of the heartbeats before the others, and
	// again with them.
	t.stopFuncs = append(t.stopFuncs, sync.OnceValue(func() error {
		defer t.wg.Done()
		if err := a.Stop(); err != nil {
			t.log.Errorf("stopping component: %s", err)
			return err
		}
		return nil
	}))
	return nil
}

// pubsubWatchDogLoop periodically publishes WatchDog messages to a pubsub system
// until the context is canceled.
func (t *T) pubsubWatchDogLoop(ctx context.Context, interval time.Duration, busName string) {
	defer t.log.Infof("pubsub-watchdog-loop: done")
	t.log.Infof("pubsub-watchdog-loop: started with interval %s", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	labels := []pubsub.Label{{"node", hostname.Hostname()}}
	msg := msgbus.WatchDog{Bus: busName}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			t.publisher.Pub(&msg, labels...)
		}
	}
}

// sdWatchDog manages the systemd watchdog notification service.
//
// It periodically publishes watchdog messages to systemd at the specified interval,
// preventing the service from timing out.
//
// The function also monitors the pubsub system to dynamically enable or disable
// systemd notifications based on pubsub health checks. These health checks are
// performed through a subscription to periodic pubsub watchdog messages.
//
// The systemd watchdog notification service is automatically disabled when
// the provided context is canceled.
func (t *T) sdWatchDog(ctx context.Context, interval, pubsubTimeout time.Duration) (err error) {
	sd, err := daemonsys.New(ctx)
	if err != nil {
		return
	} else if sd == nil {
		return
	} else {
		defer func() {
			_ = sd.Close()
			t.log.Infof("sd-watchdog: stopped")
		}()
	}

	sdNotify := func() {
		if ok, err := sd.NotifyWatchdog(); err != nil {
			t.log.Warnf("sd-watchdog: %s", err)
		} else if !ok {
			t.log.Tracef("sd-watchdog: delivery not needed")
		} else {
			t.log.Debugf("sd-watchdog: delivered")
		}
	}

	sub := t.bus.Sub("sd-watchdog")
	sub.AddFilter(&msgbus.WatchDog{}, pubsub.Label{"node", hostname.Hostname()})
	sub.Start()
	defer func() {
		go func() {
			if err := sub.Stop(); err != nil && !errors.Is(err, context.Canceled) {
				t.log.Warnf("sd-watchdog: subcription stop: %s", err)
			}
		}()
	}()
	pingTicker := time.NewTicker(interval)
	defer pingTicker.Stop()

	pubsubTicker := time.NewTicker(pubsubTimeout)
	defer pubsubTicker.Stop()

	pingEnabled := true
	t.log.Tracef("sd-watchdog: started")
	defer t.log.Tracef("sd-watchdog: stopped")
	for {
		select {
		case <-ctx.Done():
			return
		case <-pingTicker.C:
			if pingEnabled {
				sdNotify()
			}
		case <-pubsubTicker.C:
			if pingEnabled {
				pingEnabled = false
				t.log.Infof("sd-watchdog: suspend ping (pubsub is stale)")
				sdNotify()
			}
		case <-sub.C:
			if !pingEnabled {
				pingEnabled = true
				t.log.Infof("sd-watchdog: resume ping (pubsub is alive)")
				sdNotify()
			}
			pubsubTicker.Reset(pubsubTimeout)
		}
	}
}

// sdWatchDogInterval determines the systemd watchdog interval based on the WATCHDOG_USEC environment variable.
// The returned interval is half of the WATCHDOG_USEC to avoid false positive alerts.
// Logs warnings for invalid or below-minimum values and disables the watchdog if WATCHDOG_USEC is empty.
func (t *T) sdWatchDogInterval() (interval time.Duration) {
	s := os.Getenv(WatchdogUsecEnv)
	if s == "" {
		return
	}
	if i, err := converters.Duration.Convert(s + "us"); err != nil {
		t.log.Warnf("sd-watchdog: disable due to invalid %s value: %s", WatchdogUsecEnv, s)
		return
	} else {
		interval = *i.(*time.Duration)
		interval = interval / 2
	}
	if interval < WatchdogMinInterval {
		t.log.Warnf("sd-watchdog: %s timeout %s is below the allowed minimum %s, adjust to %s",
			WatchdogUsecEnv, interval, WatchdogMinInterval, WatchdogMinInterval)
		interval = WatchdogMinInterval
	}
	return
}

// notifyDaemonSys manages the communication with the systemd daemon using the given context and state.
// Supported states are daemonSysManagerReady and daemonSysManagerStopping, invoking corresponding systemd notifications.
func (t *T) notifyDaemonSys(ctx context.Context, state daemonSysManager) (bool, error) {
	sd, err := daemonsys.New(ctx)
	if err != nil {
		return false, nil
	}
	defer func() {
		_ = sd.Close()
	}()
	switch state {
	case daemonSysManagerReady:
		return sd.NotifyReady()
	case daemonSysManagerStopping:
		return sd.NotifyStopping()
	}
	return false, nil
}

func startProfiling() {
	// Starts pprof listener on lsnr/profile.sock to allow profiling without auth
	// for local root user on node
	//
	// Usage example from client node:
	//    $ nohup ssh -L 9090:/var/lib/opensvc/lsnr/profile.sock node1 'sleep 35' >/dev/null 2>&1 </dev/null &
	//    $ pprof -http=: opensvc http://localhost:9090/debug/pprof/profile
	//
	// Usage example from cluster node1:
	//    $ curl -o profile.out --unix-socket /var/lib/opensvc/lsnr/profile.sock http://localhost/debug/pprof/profile
	//    $ pprof opensvc profile.out
	cannula.Start(daemonenv.ProfileUnixFile())
}

func GetBufferPublicationDuration() time.Duration {
	return bufferPublicationDuration
}

func (t *T) newDelay(desc string, delay time.Duration) *delayComponent {
	return &delayComponent{
		log:   t.log,
		desc:  desc,
		delay: delay,
		stopC: t.stopC,
	}
}

// Start waits for the delay, or for a stop requested meanwhile.
func (d *delayComponent) Start(_ context.Context) error {
	d.log.Infof("%s: delay %s", d.desc, d.delay)
	timer := time.NewTimer(d.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-d.stopC:
		d.log.Infof("%s: delay interrupted by a stop request", d.desc)
	}
	return nil
}

func (d *delayComponent) Stop() error {
	return nil
}
