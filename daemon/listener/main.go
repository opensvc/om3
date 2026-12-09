package listener

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/object"
	daemonconsole "github.com/opensvc/om3/v3/daemon/console"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/listener/lsnracme"
	"github.com/opensvc/om3/v3/daemon/listener/lsnrhttpinet"
	"github.com/opensvc/om3/v3/daemon/listener/lsnrhttpux"
	"github.com/opensvc/om3/v3/daemon/listener/lsnrhttpvsock"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	T struct {
		log      *plog.Logger
		stopFunc []func() error
		cancel   context.CancelFunc

		// publisher publishes what this node says of its cluster ca,
		// as the certificate files are installed.
		publisher pubsub.Publisher
	}

	// authOption implements interfaces for daemonauth.Init
	authOption struct {
		*object.UsrDB
	}
)

func (a *authOption) ListenAddr(ctx context.Context) string {
	return daemonctx.ListenAddr(ctx)
}

func (a *authOption) X509CACertFile() string {
	return daemonenv.CAsCertFile()
}

// SignKey returns the key the api tokens are signed with, the private key of
// the cluster authority, read from system/sec/ca.
func (a *authOption) SignKey() ([]byte, error) {
	return object.ClusterCAPrivateKey()
}

func (a *authOption) VerifyKeyFile() string {
	return daemonenv.CAsCertFile()
}

func New(opts ...funcopt.O) *T {
	t := &T{
		log: plog.NewDefaultLogger().Attr("pkg", "daemon/listener").WithPrefix("daemon: listener: "),
	}
	if err := funcopt.Apply(t, opts...); err != nil {
		t.log.Errorf("funcopt apply: %s", err)
		return nil
	}
	return t
}

func (t *T) Start(ctx context.Context) error {
	t.log.Infof("listeners starting")
	ctx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	t.publisher = pubsub.PubFromContext(ctx)
	type startStopper interface {
		Start(context.Context) error
		Stop() error
	}

	if err := t.startCertFS(ctx); err != nil {
		t.log.Errorf("start certificates volatile fs: %s", err)
	} else {
		t.stopFunc = append(t.stopFunc, func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return t.stopCertFS(ctx)
		})
	}
	t.publishTrust()
	t.startCertWatch(ctx)
	t.startCATrust(ctx)
	if err := daemonauth.Start(ctx, &authOption{}); err != nil {
		return fmt.Errorf("can't start daemon auth: %w", err)
	} else {
		ctx = daemonauth.ContextWithJWTCreator(ctx)
	}
	clusterConfig := cluster.ConfigData.Get()
	for _, lsnr := range []startStopper{
		lsnrhttpux.New(
			ctx,
			lsnrhttpux.WithAddr(daemonenv.HTTPUnixFile()),
			// The process of a command reporting the action it
			// runs is watched, to know of its end if killed.
			lsnrhttpux.WithPeerCred(),
		),
		lsnrhttpinet.New(
			ctx,
			lsnrhttpinet.WithAddr(fmt.Sprintf("%s:%d", clusterConfig.Listener.Addr, clusterConfig.Listener.Port)),
			lsnrhttpinet.WithCertFile(daemonenv.CertChainFile()),
			lsnrhttpinet.WithKeyFile(daemonenv.KeyFile()),
			lsnrhttpinet.WithRateLimiterConfig(clusterConfig.Listener.RateLimiter),
		),
	} {
		if err := lsnr.Start(ctx); err != nil {
			return err
		}
		t.stopFunc = append(t.stopFunc, lsnr.Stop)
	}

	// The user socket is not one the daemon depends on either: a group the
	// node does not know leaves its users without the socket, not root
	// without the api.
	if group := clusterConfig.Listener.UXOwnerGroup; group != "" {
		userListener := lsnrhttpux.New(
			ctx,
			lsnrhttpux.WithAddr(daemonenv.HTTPUserUnixFile()),
			lsnrhttpux.WithPeerCred(),
			lsnrhttpux.WithOwnerGroup(func() string { return cluster.ConfigData.Get().Listener.UXOwnerGroup }),
		)
		if err := userListener.Start(ctx); err != nil {
			t.log.Errorf("start the user socket listener: %s", err)
		} else {
			t.stopFunc = append(t.stopFunc, userListener.Stop)
		}
	} else {
		t.log.Infof("serve no user socket: listener.ux_owner_group is empty")
	}

	// The vsock listener, on listener.vsock_port when set, is not one the
	// daemon depends on either: a guest with no vsock device loses the way
	// its hypervisor prefers to reach it, not the api.
	if port := clusterConfig.Listener.VsockPort; port > 0 {
		vsockListener := lsnrhttpvsock.New(uint32(port))
		if err := vsockListener.Start(ctx); err != nil {
			t.log.Warnf("serve no vsock listener: %s", err)
		} else {
			t.stopFunc = append(t.stopFunc, vsockListener.Stop)
		}
	}

	// The ACME challenge listener, on listener.acme_port when set, is not
	// one the daemon depends on either: a port that can not be listened on
	// fails the renewals proved through it, not the api.
	acmeListener := lsnracme.New()
	if err := acmeListener.Start(ctx); err != nil {
		t.log.Errorf("start acme challenge listener: %s", err)
	} else {
		t.stopFunc = append(t.stopFunc, acmeListener.Stop)
	}
	// The console listener is started last and is not one the daemon
	// depends on: a console port that can not be listened on leaves the
	// node without consoles, not without its api.
	consoleListener := daemonconsole.NewListener(net.JoinHostPort(clusterConfig.Listener.Addr, fmt.Sprint(daemonconsole.Port())))
	if err := consoleListener.Start(ctx); err != nil {
		t.log.Errorf("start console listener: %s", err)
	} else {
		t.stopFunc = append(t.stopFunc, consoleListener.Stop)
	}
	// The hypervisor of a guest has no network to the console endpoint of
	// the guest: it reaches it on the vsock port following the one of the
	// api.
	if port := clusterConfig.Listener.VsockPort; port > 0 {
		if l, err := lsnrhttpvsock.ListenHypervisor(uint32(port) + 1); err != nil {
			t.log.Warnf("serve no vsock console: %s", err)
		} else {
			vsockConsole := daemonconsole.NewListenerOn(l)
			if err := vsockConsole.Start(ctx); err != nil {
				t.log.Warnf("serve no vsock console: %s", err)
			} else {
				t.stopFunc = append(t.stopFunc, vsockConsole.Stop)
			}
		}
	}

	t.log.Infof("listeners started")
	return nil
}

func (t *T) Stop() error {
	t.log.Infof("listeners stopping")
	defer t.log.Infof("listeners stopped")
	var errs error
	t.cancel()
	for i, f := range t.stopFunc {
		if err := f(); err != nil {
			t.log.Errorf("stop listener %d: %s", i, err)
			errs = errors.Join(errs, errs)
		}
	}
	return errs
}

func (authOpt *authOption) OpenIDIssuer() string {
	if cfg := cluster.ConfigData.Get(); cfg == nil {
		return ""
	} else {
		return cfg.Listener.OpenIDIssuer
	}
}

func (authOpt *authOption) OpenIDClientID() string {
	if cfg := cluster.ConfigData.Get(); cfg == nil {
		return ""
	} else {
		return cfg.Listener.OpenIDClientID
	}
}
