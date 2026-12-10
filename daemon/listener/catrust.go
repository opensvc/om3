package listener

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/catrust"
	"github.com/opensvc/om3/v3/daemon/configannounce"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/httpclientcache"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pubsub"
)

const (
	// caTrustCheckInterval is the interval a node of a new ca decides
	// again at, besides the trust its peers say.
	caTrustCheckInterval = 10 * time.Second

	// caTrustRetryMin is the delay an attempt failed is retried after,
	// doubled at each failure up to caTrustCheckInterval, and the least
	// delay between two attempts: right after the daemons start, a peer
	// may refuse the certificate of this node a moment, not knowing it
	// yet.
	caTrustRetryMin = time.Second

	// caFetchTimeout bounds the fetch of the cluster ca from a peer.
	caFetchTimeout = 10 * time.Second

	// caTrustIssueLogInterval paces the warning of a node that can not
	// agree with a peer.
	caTrustIssueLogInterval = 10 * time.Minute
)

// localTrust returns what this node says of its cluster ca, from the
// certificate files the listener installed: new while the marker of a ca
// bootstrapped is there, readable or not, established else, pending when the files can not
// be read.
func localTrust() node.Trust {
	ca, err := catrust.FirstCertificateOfFile(daemonenv.CACertChainFile())
	if err != nil {
		return node.Trust{State: node.TrustPending}
	}
	trust := node.Trust{
		State:         node.TrustEstablished,
		CAFingerprint: catrust.Fingerprint(ca),
		CANotBefore:   ca.NotBefore,
	}
	if cert, err := catrust.FirstCertificateOfFile(daemonenv.CertChainFile()); err == nil {
		trust.CertFingerprint = catrust.Fingerprint(cert)
	}
	// A marker there but unreadable is still one: saying the ca
	// established would make the peers wait for ever on a ca of this node
	// alone.
	if marker, err := catrust.ReadMarker(); err != nil || marker != nil {
		trust.State = node.TrustNew
	}
	return trust
}

// publishTrust publishes what this node says of its cluster ca, which its
// next hb messages say, as the certificate files were installed.
func (t *T) publishTrust() {
	if t.publisher == nil {
		return
	}
	localhost := hostname.Hostname()
	trust := localTrust().Signed(localhost, cluster.ConfigData.Get().Secret())
	if prev := node.TrustData.GetByNode(localhost); prev != nil && *prev == trust {
		return
	}
	node.TrustData.Set(localhost, trust.DeepCopy())
	t.publisher.Pub(&msgbus.NodeTrustUpdated{Node: localhost, Value: trust}, pubsub.Label{"node", localhost})
}

// caAttemptPacer paces the attempts of a node of a new ca to agree with its
// peers, an adoption or a certificate issued again: an attempt failed is
// retried after caTrustRetryMin, then twice the delay at each failure up to
// caTrustCheckInterval, and two attempts are caTrustRetryMin apart at
// least, however many trusts the peers say meanwhile. Its own delay, not
// the ticker's, so an attempt between two ticks is not put off to the
// second.
type caAttemptPacer struct {
	next     time.Time
	delay    time.Duration
	failures int
}

// due says whether an attempt may run at now.
func (p *caAttemptPacer) due(now time.Time) bool {
	return !now.Before(p.next)
}

// failed records an attempt failed at now, and returns the delay to retry
// it after.
func (p *caAttemptPacer) failed(now time.Time) time.Duration {
	p.failures++
	switch {
	case p.delay == 0:
		p.delay = caTrustRetryMin
	case p.delay < caTrustCheckInterval:
		p.delay = min(2*p.delay, caTrustCheckInterval)
	}
	p.next = now.Add(p.delay)
	return p.delay
}

// succeeded records an attempt succeeded at now.
func (p *caAttemptPacer) succeeded(now time.Time) {
	p.delay = 0
	p.failures = 0
	p.next = now.Add(caTrustRetryMin)
}

// startCATrust makes this node agree with its peers on one cluster ca when
// it bootstrapped its own: see the catrust package. It decides again when a
// node says another trust, when the cluster nodes change, on a ticker, and
// when an attempt failed is due again. A node of an established ca does
// nothing.
func (t *T) startCATrust(ctx context.Context) {
	localhost := hostname.Hostname()
	sub := pubsub.SubFromContext(ctx, "daemon.listener.catrust")
	sub.AddFilter(&msgbus.NodeTrustUpdated{})
	sub.AddFilter(&msgbus.ClusterConfigUpdated{}, pubsub.Label{"node", localhost})
	sub.Start()
	go func() {
		defer func() {
			if err := sub.Stop(); err != nil {
				t.log.Warnf("ca trust: subscription stop: %s", err)
			}
		}()
		ticker := time.NewTicker(caTrustCheckInterval)
		defer ticker.Stop()
		var (
			pacer  caAttemptPacer
			retryC <-chan time.Time

			lastIssue   string
			lastIssueAt time.Time

			warnedCertOfAnotherCA bool
		)
		decide := func() {
			local := node.TrustData.GetByNode(localhost)
			if local == nil || local.State != node.TrustNew {
				return
			}
			nodes := clusterNodes()
			peers := make(map[string]node.Trust)
			for _, n := range nodes {
				if n == localhost {
					continue
				}
				if v := node.TrustData.GetByNode(n); v != nil {
					peers[n] = *v
				}
			}
			d := catrust.Decide(localhost, *local, peers, nodes)
			if d.Action == catrust.ActionEstablish || d.Action == catrust.ActionWait {
				// A node that installed the ca it adopted but did not
				// issue its certificate again, failing or stopping in
				// between, says the ca agreed with a certificate its
				// peers refuse: issue it again before anything else.
				// A certificate of another ca, as one imported, is kept.
				if err := certSignedByCA(); errors.Is(err, errCertOfAnotherCA) {
					if !warnedCertOfAnotherCA {
						t.log.Warnf("ca trust: %s", err)
						warnedCertOfAnotherCA = true
					}
				} else if err != nil {
					if !pacer.due(time.Now()) {
						return
					}
					t.log.Infof("ca trust: issue %s again: %s", certPath, err)
					if err := reissueCert(); err != nil {
						retryC = time.After(pacer.failed(time.Now()))
						t.log.Warnf("ca trust: %s", err)
					} else {
						pacer.succeeded(time.Now())
						t.log.Infof("ca trust: issued %s again, signed by %s", certPath, caPath)
					}
					return
				}
			}
			switch d.Action {
			case catrust.ActionEstablish:
				t.log.Infof("ca trust: every cluster node says the ca %s of this node: established", local.CAFingerprint)
				if err := catrust.RemoveMarker(); err != nil {
					t.log.Warnf("ca trust: %s", err)
					return
				}
				t.publishTrust()
				// the clustercert strategy is initialized for a
				// new ca only
				daemonauth.RefreshStrategies()
			case catrust.ActionAdopt:
				if !pacer.due(time.Now()) {
					return
				}
				t.log.Infof("ca trust: adopt the ca %s of node %s, earlier than the ca %s of this node", d.CAFingerprint, d.Source, local.CAFingerprint)
				if err := t.adoptCA(ctx, d.Source, d.CAFingerprint); err != nil {
					delay := pacer.failed(time.Now())
					retryC = time.After(delay)
					if pacer.failures == 1 {
						// The daemons starting together, the node
						// may refuse the certificate of this node
						// until the hb messages of this node told it:
						// an information, retried in a second.
						t.log.Infof("ca trust: adopt the ca of node %s, again in %s, the node may not know the certificate of this node yet: %s", d.Source, delay, err)
					} else {
						t.log.Warnf("ca trust: adopt the ca of node %s, again in %s: %s", d.Source, delay, err)
					}
				} else {
					pacer.succeeded(time.Now())
				}
			case catrust.ActionWait:
				if d.Issue != "" && (d.Issue != lastIssue || time.Since(lastIssueAt) > caTrustIssueLogInterval) {
					t.log.Warnf("ca trust: %s", d.Issue)
					lastIssue, lastIssueAt = d.Issue, time.Now()
				}
			}
		}
		decide()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				decide()
			case <-retryC:
				retryC = nil
				decide()
			case i := <-sub.C:
				if _, ok := i.(*msgbus.ClusterConfigUpdated); ok {
					// the cluster secret the trust is signed with
					// may have changed
					t.publishTrust()
				}
				decide()
			}
		}
	}()
}

// adoptCA fetches the cluster ca from the node source, checks it is the one
// of the fingerprint the node says, and installs it. The cert watch then
// installs its files and initializes the authentication strategies again;
// the certificate of system/sec/cert is issued again here, signed by it, as
// the speaker of a split cluster may be a node of another ca.
func (t *T) adoptCA(ctx context.Context, source, caFingerprint string) error {
	peer := node.TrustData.GetByNode(source)
	if peer == nil || peer.CertFingerprint == "" {
		return fmt.Errorf("node %s says no certificate", source)
	}
	b, updated, err := fetchCA(ctx, source, peer.CertFingerprint)
	if err != nil {
		return err
	}
	tmp, err := writeCATemp(b, updated)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := checkCA(tmp, caFingerprint); err != nil {
		return fmt.Errorf("the ca fetched from node %s: %w", source, err)
	}
	if err := xconfig.InstallSyncedFile(tmp, caPath.ConfigFile()); err != nil {
		return fmt.Errorf("install %s: %w", caPath, err)
	}
	t.log.Infof("ca trust: installed %s fetched from node %s", caPath, source)
	configannounce.Written(t.publisher, caPath)

	if err := reissueCert(); errors.Is(err, errCertOfAnotherCA) {
		// the ca is adopted all the same: the certificate is kept
		t.log.Warnf("ca trust: %s", err)
		return nil
	} else if err != nil {
		return err
	}
	t.log.Infof("ca trust: issued %s again, signed by the ca of node %s", certPath, source)
	return nil
}

// errCertOfAnotherCA is the error of a system/sec/cert whose ca is not
// system/sec/ca, as one imported or signed by another ca: it is kept, not
// issued again.
var errCertOfAnotherCA = fmt.Errorf("%s is not issued by %s, kept: issue it again from its ca", certPath, caPath)

// certOfAnotherCA returns errCertOfAnotherCA when the ca keyword of the sec
// of system/sec/cert is not system/sec/ca.
func certOfAnotherCA(sec object.Sec) error {
	if sec.Config().GetString(key.New("DEFAULT", "ca")) != caPath.String() {
		return errCertOfAnotherCA
	}
	return nil
}

// reissueCert issues the certificate of system/sec/cert again, signed by
// system/sec/ca, unless it is one of another ca.
func reissueCert() error {
	certSec, err := object.NewSec(certPath, object.WithVolatile(false))
	if err != nil {
		return fmt.Errorf("issue %s again: %w", certPath, err)
	}
	if err := certOfAnotherCA(certSec); err != nil {
		return err
	}
	if err := certSec.GenCert(); err != nil {
		return fmt.Errorf("issue %s again: %w", certPath, err)
	}
	return nil
}

// certSignedByCA returns an error when the certificate of system/sec/cert
// is not signed by the one of system/sec/ca, errCertOfAnotherCA when it is
// not meant to be. It reads the objects, not the
// certificate files, which the cert watch installs some time after.
func certSignedByCA() error {
	first := func(p naming.Path) (*x509.Certificate, error) {
		sec, err := object.NewSec(p, object.WithVolatile(true))
		if err != nil {
			return nil, err
		}
		chain, err := sec.DecodeKey("certificate_chain")
		if err != nil {
			return nil, fmt.Errorf("%s: decode certificate_chain: %w", p, err)
		}
		c, err := catrust.FirstCertificate(chain)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		return c, nil
	}
	if certSec, err := object.NewSec(certPath, object.WithVolatile(true)); err != nil {
		return err
	} else if err := certOfAnotherCA(certSec); err != nil {
		return err
	}
	ca, err := first(caPath)
	if err != nil {
		return err
	}
	cert, err := first(certPath)
	if err != nil {
		return err
	}
	if err := cert.CheckSignatureFrom(ca); err != nil {
		return fmt.Errorf("its certificate is not signed by the one of %s: %w", caPath, err)
	}
	return nil
}

// fetchCA fetches the configuration file of system/sec/ca from the node
// source, whose listener presents the certificate of the fingerprint
// certFingerprint, as its hb messages say: its ca is not one this node
// trusts. This node presents its own certificate, which the peer verifies
// the same way.
func fetchCA(ctx context.Context, source, certFingerprint string) ([]byte, time.Time, error) {
	cert, err := tls.LoadX509KeyPair(daemonenv.CertChainFile(), daemonenv.KeyFile())
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("load the certificate of this node: %w", err)
	}
	config := &tls.Config{
		// The certificate of the peer is pinned by VerifyConnection to
		// the one its hb messages say: its ca is not trusted here.
		InsecureSkipVerify: true, // #nosec G402
		Certificates:       []tls.Certificate{cert},
		MinVersion:         tls.VersionTLS13,
		VerifyConnection:   pinCertificate(certFingerprint),
	}
	cli := &http.Client{Transport: httpclientcache.NewTransport(config), Timeout: caFetchTimeout}
	defer cli.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, caFetchTimeout)
	defer cancel()
	url := daemonsubsystem.PeerURL(source) + daemonauth.ClusterCertRoute(source)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("get %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, time.Time{}, err
	}
	updated := time.Now()
	if s := resp.Header.Get(api.HeaderLastModified); s != "" {
		if v, err := time.Parse(time.RFC3339Nano, s); err == nil {
			updated = v
		}
	}
	return b, updated, nil
}

// pinCertificate returns a tls connection verifier accepting a server
// presenting the certificate of the fingerprint alone.
func pinCertificate(fingerprint string) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("the server presents no certificate")
		}
		if got := catrust.Fingerprint(cs.PeerCertificates[0]); got != fingerprint {
			return fmt.Errorf("the server certificate %s is not the one its hb messages say, %s", got, fingerprint)
		}
		return nil
	}
}

// writeCATemp writes the configuration fetched beside the one of
// system/sec/ca, for its install to be a rename, of the mtime of the peer.
func writeCATemp(b []byte, updated time.Time) (string, error) {
	dir := filepath.Dir(caPath.ConfigFile())
	f, err := os.CreateTemp(dir, caPath.Name+".conf.*.tmp")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0o600)
	}
	if err == nil {
		err = os.Chtimes(name, updated, updated)
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// checkCA checks the configuration file of system/sec/ca at p before it is
// installed: its keys decrypt with the cluster secret of this node, its
// certificate is the one of the fingerprint the peer says, and its private
// key is the one of the certificate.
func checkCA(p, caFingerprint string) error {
	sec, err := object.NewSec(caPath, object.WithConfigFile(p), object.WithVolatile(true))
	if err != nil {
		return err
	}
	chain, err := sec.DecodeKey("certificate_chain")
	if err != nil {
		return fmt.Errorf("decode certificate_chain: %w", err)
	}
	key, err := sec.DecodeKey("private_key")
	if err != nil {
		return fmt.Errorf("decode private_key: %w", err)
	}
	ca, err := catrust.FirstCertificate(chain)
	if err != nil {
		return err
	}
	if got := catrust.Fingerprint(ca); got != caFingerprint {
		return fmt.Errorf("its certificate %s is not the one the node says, %s", got, caFingerprint)
	}
	if !ca.IsCA || ca.KeyUsage&x509.KeyUsageCertSign == 0 {
		return errors.New("its certificate is not one of a ca")
	}
	if _, err := tls.X509KeyPair(chain, key); err != nil {
		return fmt.Errorf("its certificate and private key are not a pair: %w", err)
	}
	return nil
}
