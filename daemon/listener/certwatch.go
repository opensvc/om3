package listener

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/listener/tlssecs"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// certRenewInterval is the interval the speaker checks the expiry of the
// certificates of system/sec/ca, system/sec/cert and the secs of
// listener.tls_secs at, besides the events.
const certRenewInterval = 24 * time.Hour

// startCertWatch keeps the certificates of system/sec/ca and system/sec/cert
// valid, the one of system/sec/cert naming the cluster nodes, and the
// listeners presenting the current one.
//
// The speaker renews the certificate of system/sec/cert when the cluster
// nodes change, when system/sec/cert changes, as when alt_names is set, when
// system/sec/ca changes, as when it is renewed, when it becomes the speaker,
// as on its start, and daily for its expiry: it is issued for the names of
// alt_names, {clusternodes} by default, so a node joining is named in it,
// and a node leaving is not anymore. It renews the certificate of
// system/sec/ca before, with the same key, so the certificates it signed
// are verified by the renewed one. A single node renews, as the
// certificates are the ones of all the nodes, and the others receive them
// as any configuration.
//
// The speaker renews the same way the certificates the secs of
// listener.tls_secs generate, self-signed or signed by a ca of their own
// namespace, when one changes, when the list changes, and daily: the
// listener presents them to the clients asking one of their names. The ones
// a ca of another namespace signs, which only an admin of that namespace
// issues, and the acme ones, are renewed by om <sec> certificate renew.
//
// Every node installs the certificate files again when system/sec/cert
// changes, renewed here or anywhere else: the inet listener presents them,
// read again when they change, and the clients of the daemon read them.
// Every node installs the files of the cluster authorities again when one
// of them changes, or the cluster ca keyword does, and initializes the
// authentication strategies again, which verify with them.
func (t *T) startCertWatch(ctx context.Context) {
	localhost := hostname.Hostname()
	labelLocalhost := pubsub.Label{"node", localhost}
	sub := pubsub.SubFromContext(ctx, "daemon.listener.cert")
	sub.AddFilter(&msgbus.InstanceConfigUpdated{}, labelLocalhost)
	sub.AddFilter(&msgbus.ClusterConfigUpdated{}, labelLocalhost)
	sub.AddFilter(&msgbus.NodeStatusUpdated{}, labelLocalhost)
	sub.AddFilter(&msgbus.NodeMonitorUpdated{}, labelLocalhost)
	sub.Start()
	go func() {
		defer func() {
			if err := sub.Stop(); err != nil {
				t.log.Warnf("cert watch: subscription stop: %s", err)
			}
		}()
		ticker := time.NewTicker(certRenewInterval)
		defer ticker.Stop()
		isLeader := func() bool {
			status := node.StatusData.GetByNode(localhost)
			return status != nil && status.IsLeader
		}
		// A daemon starting is alone in its live peers until it hears
		// them, and elects itself the speaker for that moment: a node
		// just joined then reissued the certificate the cluster then took
		// over the one of the speaker. The speaker renews once its node
		// rejoined its peers, the renewals asked meanwhile left pending.
		rejoined := func() bool {
			mon := node.MonitorData.GetByNode(localhost)
			return mon != nil && !mon.State.IsOneOf(node.MonitorStateInit, node.MonitorStateRejoin)
		}
		renewPending := false
		speaker := func() bool {
			if !isLeader() {
				return false
			}
			if !rejoined() {
				renewPending = true
				return false
			}
			return true
		}
		caSecPaths := clusterCASecPaths()
		tlsSecs := clusterTLSSecs()
		// The speaker may have been elected before the subscription.
		isSpeaker := false
		if isLeader() {
			isSpeaker = true
			if speaker() {
				t.renewCA(ctx)
				t.renewCert(ctx)
				t.renewTLSSecs(ctx)
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if speaker() {
					t.renewCA(ctx)
					t.renewCert(ctx)
					t.renewTLSSecs(ctx)
				}
			case i := <-sub.C:
				switch m := i.(type) {
				case *msgbus.InstanceConfigUpdated:
					switch {
					case m.Path == certPath:
						t.reinstallCertFiles(ctx)
						// alt_names may have changed: a renewal
						// rewrites the sec too, and comes back here
						// with a certificate naming them, which is
						// not due.
						if speaker() {
							t.renewCert(ctx)
						}
					case m.Path == caPath:
						t.reinstallCaFiles()
						// The chain of the certificate holds the
						// certificate of the ca.
						if speaker() {
							t.renewCert(ctx)
							t.renewTLSSecs(ctx)
						}
					case slices.Contains(caSecPaths, m.Path.String()):
						t.reinstallCaFiles()
						// A sec may be an authority and a
						// certificate of listener.tls_secs both.
						if slices.Contains(tlssecs.Paths(), m.Path) && speaker() {
							t.renewTLSSec(ctx, m.Path)
						}
					case slices.Contains(tlssecs.Paths(), m.Path):
						// alt_names may have changed, as for
						// system/sec/cert.
						if speaker() {
							t.renewTLSSec(ctx, m.Path)
						}
					}
				case *msgbus.ClusterConfigUpdated:
					if l := m.Value.CASecPaths; !slices.Equal(l, caSecPaths) {
						caSecPaths = slices.Clone(l)
						t.reinstallCaFiles()
					}
					if l := m.Value.Listener.TLSSecs; !slices.Equal(l, tlsSecs) {
						// A sec listed, as om cluster config
						// migrate lists the listener certificate
						// of v2, is renewed when due.
						tlsSecs = slices.Clone(l)
						if speaker() {
							t.renewTLSSecs(ctx)
						}
					}
					if len(m.NodesAdded) == 0 && len(m.NodesRemoved) == 0 {
						continue
					}
					if speaker() {
						t.renewCert(ctx)
					}
				case *msgbus.NodeStatusUpdated:
					if m.Value.IsLeader && !isSpeaker && speaker() {
						t.renewCA(ctx)
						t.renewCert(ctx)
						t.renewTLSSecs(ctx)
					}
					isSpeaker = m.Value.IsLeader
					if !isSpeaker {
						renewPending = false
					}
				case *msgbus.NodeMonitorUpdated:
					if renewPending && speaker() {
						renewPending = false
						t.renewCA(ctx)
						t.renewCert(ctx)
						t.renewTLSSecs(ctx)
					}
				}
			}
		}
	}()
}

// reinstallCaFiles installs the files of the cluster authorities again, and
// initializes the authentication strategies again with them.
func (t *T) reinstallCaFiles() {
	clusterName, err := getClusterName()
	if err != nil {
		t.log.Warnf("cert watch: install %s files: %s", caPath, err)
		return
	}
	if err := t.installCaFiles(clusterName); err != nil {
		t.log.Warnf("cert watch: install %s files: %s", caPath, err)
		return
	}
	// the trust first: the clustercert strategy is initialized from it
	t.publishTrust()
	daemonauth.RefreshStrategies()
}

// renewCA renews the certificate of system/sec/ca with the same key, within
// the renewal window of its validity. A certificate it did not issue, as one
// installed from elsewhere, is kept.
//
// A system/sec/ca without validity, as one bootstrapped before it was set,
// has it set first: its certificate was issued for the 1 year default.
func (t *T) renewCA(ctx context.Context) {
	sec, err := object.NewSec(caPath, object.WithVolatile(false))
	if err != nil {
		t.log.Warnf("cert watch: %s: %s", caPath, err)
		return
	}
	if sec.Config().GetString(key.Parse("acme.directory")) != "" {
		return
	}
	validityKey := key.New("DEFAULT", "validity")
	if !sec.Config().HasKey(validityKey) {
		t.log.Infof("cert watch: %s: set validity = %s", caPath, caValidity)
		if err := sec.Config().Set(*keyop.New(validityKey, keyop.Set, caValidity, 0)); err != nil {
			t.log.Warnf("cert watch: %s: set validity: %s", caPath, err)
			return
		}
	}
	var opts object.CertificateRenewOptions
	if validity := sec.Config().GetDuration(validityKey); validity != nil {
		opts.RenewBefore = caRenewBefore(*validity)
	}
	result, err := sec.RenewCertificate(ctx, opts)
	switch {
	case errors.Is(err, object.ErrCertificateNotIssued):
		t.log.Infof("cert watch: %s: %s", caPath, err)
	case err != nil:
		t.log.Warnf("cert watch: %s: renew: %s", caPath, err)
	case result.Renewed:
		t.log.Infof("cert watch: %s: renewed until %s: %s", caPath, result.NotAfter.Local().Format(time.RFC3339), result.Reason)
	default:
		t.log.Debugf("cert watch: %s: not renewed: %s", caPath, result.Reason)
	}
}

// clusterCASecPaths returns the secs of the cluster ca keyword, as the
// cluster config cache says.
func clusterCASecPaths() []string {
	if cfg := cluster.ConfigData.Get(); cfg != nil {
		return slices.Clone(cfg.CASecPaths)
	}
	return nil
}

// clusterTLSSecs returns the listener.tls_secs, as the cluster config cache
// says.
func clusterTLSSecs() []string {
	if cfg := cluster.ConfigData.Get(); cfg != nil {
		return slices.Clone(cfg.Listener.TLSSecs)
	}
	return nil
}

// renewTLSSecs renews the certificates the secs of listener.tls_secs
// generate, as renewCert does the one of system/sec/cert: see renewTLSSec.
func (t *T) renewTLSSecs(ctx context.Context) {
	for _, p := range tlssecs.Paths() {
		t.renewTLSSec(ctx, p)
	}
}

// renewTLSSec renews the certificate of the sec p of listener.tls_secs when
// it expires or its names are not the ones its alt_names evaluates to, as
// the listener certificate of a v2 cluster, issued naming none of them. A
// certificate the sec did not issue, as one installed from elsewhere, is
// kept. The acme ones are renewed by om <sec> certificate renew, through the
// listener, which a node renewing them on its own would race.
//
// A certificate signed by a ca of another namespace is renewed by om <sec>
// certificate renew too, which asks the requester to be admin of the
// namespace of the ca, as an issue: the speaker, renewing with no
// requester, would sign for the admin of the namespace of the sec, who
// sets its ca and its alt_names, a certificate of a ca they may not use,
// as the cluster ca naming a node.
func (t *T) renewTLSSec(ctx context.Context, p naming.Path) {
	if p == certPath || !p.Exists() {
		return
	}
	sec, err := object.NewSec(p, object.WithVolatile(false))
	if err != nil {
		t.log.Warnf("cert watch: %s: %s", p, err)
		return
	}
	if sec.Config().GetString(key.Parse("acme.directory")) != "" {
		return
	}
	if s := sec.Config().GetString(key.Parse("ca")); s != "" {
		if caPath, err := naming.ParsePath(s); err != nil || caPath.Namespace != p.Namespace {
			t.log.Infof("cert watch: %s: signed by %s, of another namespace: renewed by om %s certificate renew", p, s, p)
			return
		}
	}
	result, err := sec.RenewCertificate(ctx, object.CertificateRenewOptions{})
	switch {
	case errors.Is(err, object.ErrCertificateNotIssued):
		t.log.Infof("cert watch: %s: %s", p, err)
	case err != nil:
		t.log.Warnf("cert watch: %s: renew: %s", p, err)
	case result.Renewed:
		t.log.Infof("cert watch: %s: renewed for %v: %s", p, result.Domains, result.Reason)
	default:
		t.log.Debugf("cert watch: %s: not renewed: %s", p, result.Reason)
	}
}

// reinstallCertFiles installs the certificate files of system/sec/cert again,
// which the inet listener presents from the next connection, and says it:
// the peers whose fetches from this node failed, as on a certificate not
// naming it, try it again.
func (t *T) reinstallCertFiles(ctx context.Context) {
	clusterName, err := getClusterName()
	if err != nil {
		t.log.Warnf("cert watch: install %s files: %s", certPath, err)
		return
	}
	if err := t.installCertFiles(clusterName); err != nil {
		t.log.Warnf("cert watch: install %s files: %s", certPath, err)
		return
	}
	t.publishTrust()
	localhost := hostname.Hostname()
	pubsub.PubFromContext(ctx).Pub(&msgbus.DaemonListenerCertificateUpdated{
		Node:        localhost,
		Names:       certFileNames(daemonenv.CertChainFile()),
		InstalledAt: time.Now(),
	}, pubsub.Label{"node", localhost})
}

// certFileNames returns the names the first certificate of the pem file is
// issued for, and nil when it can not be read.
func certFileNames(filename string) []string {
	b, err := os.ReadFile(filename)
	if err != nil {
		return nil
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return cert.DNSNames
}

// renewCert renews the certificate of system/sec/cert when its names are not
// the ones alt_names evaluates to. A certificate it did not issue, as one
// installed from elsewhere, is kept: its names are what the operator chose.
//
// A system/sec/cert without alt_names, as one migrated from a v2 cluster, or
// with the alt_names the bootstrap set before {clusternodes}, the hostname of
// the node bootstrapping it, has it set first.
func (t *T) renewCert(ctx context.Context) {
	sec, err := object.NewSec(certPath, object.WithVolatile(false))
	if err != nil {
		t.log.Warnf("cert watch: %s: %s", certPath, err)
		return
	}
	if sec.Config().GetString(key.Parse("acme.directory")) != "" {
		// Renewed from its directory, by the acme tasks.
		return
	}
	altNames := key.New("DEFAULT", "alt_names")
	hasAltNames := sec.Config().HasKey(altNames)
	if was := sec.Config().Get(altNames); !hasAltNames || isLegacyCertAltNames(was, clusterNodes()) {
		if hasAltNames {
			// Said, for an operator who chose this name to set it back.
			t.log.Infof("cert watch: %s: set alt_names = %s, was %s", certPath, certAltNames, was)
		} else {
			t.log.Infof("cert watch: %s: set alt_names = %s", certPath, certAltNames)
		}
		if err := sec.Config().Set(*keyop.New(altNames, keyop.Set, certAltNames, 0)); err != nil {
			t.log.Warnf("cert watch: %s: set alt_names: %s", certPath, err)
			return
		}
	}
	result, err := sec.RenewCertificate(ctx, object.CertificateRenewOptions{})
	switch {
	case errors.Is(err, object.ErrCertificateNotIssued):
		t.log.Infof("cert watch: %s: %s", certPath, err)
	case err != nil:
		t.log.Warnf("cert watch: %s: renew: %s", certPath, err)
	case result.Renewed:
		t.log.Infof("cert watch: %s: renewed for %v: %s", certPath, result.Domains, result.Reason)
	default:
		t.log.Debugf("cert watch: %s: not renewed: %s", certPath, result.Reason)
	}
}

// isLegacyCertAltNames says whether s, the alt_names of system/sec/cert, is
// the one its bootstrap set before {clusternodes}: the hostname of the node
// bootstrapping it, a cluster node. A certificate naming that node alone is
// never due when the cluster nodes change.
func isLegacyCertAltNames(s string, nodes []string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t,{") {
		return false
	}
	return slices.ContainsFunc(nodes, func(node string) bool {
		return strings.EqualFold(node, s)
	})
}

// clusterNodes returns the cluster nodes, as the cluster config cache says.
func clusterNodes() []string {
	if cfg := cluster.ConfigData.Get(); cfg != nil {
		return cfg.Nodes
	}
	return nil
}
