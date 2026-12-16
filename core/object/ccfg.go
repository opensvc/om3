package object

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/time/rate"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	//
	// Ccfg is the clusterwide configuration store.
	//
	// The content is the same as node.conf, and is overridden by
	// the definition found in node.conf.
	//
	Ccfg struct {
		core
	}
)

var (
	kwCcfgID = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/ccfg/id.default"),
		Option:      "id",
		Group:       nodeGroupIdentity.ID,
		Scopable:    false,
		Section:     "DEFAULT",
		Text:        keywords.NewText(fs, "text/kw/ccfg/id"),
	}

	ccfgKeywordStore = keywords.Store(append(nodeCommonKeywords, &kwCcfgID))
)

func NewCluster(opts ...funcopt.O) (*Ccfg, error) {
	return newCcfg(naming.Cluster, opts...)
}

// newCcfg allocates a ccfg kind object.
func newCcfg(path naming.Path, opts ...funcopt.O) (*Ccfg, error) {
	s := &Ccfg{}
	s.path = path
	s.path.Kind = naming.KindCcfg
	err := s.init(s, path, opts...)
	return s, err
}

func (t *Ccfg) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return keywordLookup(ccfgKeywordStore, k, t.path.Kind, sectionType)
}

func (t *Ccfg) Name() string {
	k := key.New("cluster", "name")
	return t.config.GetString(k)
}

// DNSZone returns the apex of the cluster zone, without its final dot and in
// lower case, as the names asked are compared: cluster.dns_zone, else the
// cluster name.
func (t *Ccfg) DNSZone() string {
	if s := t.config.GetString(key.New("cluster", "dns_zone")); s != "" {
		return strings.ToLower(strings.TrimSuffix(s, "."))
	}
	return strings.ToLower(t.Name())
}

// DNSUID returns listener.dns_uid, the uid of the nameserver of the node.
func (t *Ccfg) DNSUID() int {
	return t.config.GetInt(key.New("listener", "dns_uid"))
}

// DNSAddr returns listener.dns_addr, the address the daemon serves the
// cluster zones on, 127.0.0.1 when empty.
func (t *Ccfg) DNSAddr() string {
	if s := t.config.GetString(key.New("listener", "dns_addr")); s != "" {
		return s
	}
	return "127.0.0.1"
}

// DNSPort returns listener.dns_port, the port the daemon serves the cluster
// zones on, 335 when 0, as the daemon serves them. A negative port serves
// them on no port.
func (t *Ccfg) DNSPort() int {
	if port := t.config.GetInt(key.New("listener", "dns_port")); port != 0 {
		return port
	}
	return 335
}

// DNSNotifyPort returns listener.dns_notify_port, the port the nameserver
// of the node listens on, at the addresses of cluster.dns, 53 when not
// positive, as the daemon notifies it.
func (t *Ccfg) DNSNotifyPort() int {
	if port := t.config.GetInt(key.New("listener", "dns_notify_port")); port > 0 {
		return port
	}
	return 53
}

// Nodes implements Nodes() ([]string, error) to retrieve cluster nodes from config cluster.nodes
// This is required because embedded implementation from core is not valid for ccfg
func (t *Ccfg) Nodes() ([]string, error) {
	k := key.New("cluster", "nodes")
	return t.config.GetStrings(k), nil
}

// DRPNodes implements DRPNodes() ([]string, error) to retrieve cluster drpnodes from config cluster.drpnodes
// This is required because embedded implementation from core is not valid for ccfg
func (t *Ccfg) DRPNodes() ([]string, error) {
	k := key.New("cluster", "drpnodes")
	return t.config.GetStrings(k), nil
}

// SetClusterConfig refreshes the config data cache and returns the new config data.
func SetClusterConfig() (cluster.Config, error) {
	cfg, err := getClusterConfig()
	cluster.ConfigData.Set(cfg)
	return *cfg, err
}

// getClusterConfig create the config data from the merged cluster and node configuration files.
func getClusterConfig() (*cluster.Config, error) {
	var (
		keyID         = key.New("cluster", "id")
		keySecret     = key.New("cluster", "secret")
		keyName       = key.New("cluster", "name")
		keyNodes      = key.New("cluster", "nodes")
		keyDNS        = key.New("cluster", "dns")
		keyDNSReverse = key.New("cluster", "dns_reverse")
		keyDNSExpire  = key.New("cluster", "dns_expire")
		keyDNSContact = key.New("cluster", "dns_contact")
		keyDNSZone    = key.New("cluster", "dns_zone")
		keyCASecPaths = key.New("cluster", "ca")
		keyQuorum     = key.New("cluster", "quorum")

		keyListenerCRL            = key.New("listener", "crl")
		keyListenerAddr           = key.New("listener", "addr")
		keyListenerPort           = key.New("listener", "port")
		keyListenerOpenIDIssuer   = key.New("listener", "openid_issuer")
		keyListenerOpenIDClientID = key.New("listener", "openid_client_id")
		keyListenerDNSAddr        = key.New("listener", "dns_addr")
		keyListenerDNSPort        = key.New("listener", "dns_port")
		keyListenerDNSUID         = key.New("listener", "dns_uid")
		keyListenerDNSNotifyPort  = key.New("listener", "dns_notify_port")
		keyListenerUXOwnerGroup   = key.New("listener", "ux_owner_group")
		keyListenerPublicMetrics  = key.New("listener", "public_metrics")
		keyListenerUI             = key.New("listener", "ui")
		keyListenerVsockPort      = key.New("listener", "vsock_port")

		keyListenerThrottleRate    = key.New("listener", "throttle_rate")
		keyListenerThrottleBurst   = key.New("listener", "throttle_burst")
		keyListenerThrottleExpires = key.New("listener", "throttle_expires")
		keyListenerTLSSecs         = key.New("listener", "tls_secs")
		keyListenerACMEPort        = key.New("listener", "acme_port")

		keyAIAgentURL = key.New("ai", "agent_url")

		keyNodeSSHKey = key.New("node", "sshkey")
	)

	cfg := &cluster.Config{}
	t, err := NewCluster(WithVolatile(true))
	if err != nil {
		return cfg, err
	}
	c := t.Config()
	cfg.ID = c.GetString(keyID)
	cfg.DNS = c.GetStrings(keyDNS)
	cfg.DNSReverse = c.GetBool(keyDNSReverse)
	if d := c.GetDuration(keyDNSExpire); d != nil {
		cfg.DNSExpire = *d
	}
	cfg.DNSContact = c.GetString(keyDNSContact)
	cfg.DNSZone = c.GetString(keyDNSZone)
	cfg.Nodes = c.GetStrings(keyNodes)
	cfg.Name = c.GetString(keyName)
	cfg.CASecPaths = c.GetStrings(keyCASecPaths)
	cfg.SetSecret(c.GetString(keySecret))

	cfg.Quorum = c.GetBool(keyQuorum)
	cfg.Listener.CRL = c.GetString(keyListenerCRL)
	if v, err := c.Eval(keyListenerAddr); err != nil {
		cfg.Issues = append(cfg.Issues, fmt.Sprintf("eval listener addr: %s", err))
	} else {
		cfg.Listener.Addr = v.(string)
	}
	if v, err := c.Eval(keyListenerPort); err != nil {
		cfg.Issues = append(cfg.Issues, fmt.Sprintf("eval listener port: %s", err))
	} else {
		cfg.Listener.Port = v.(int)
	}
	cfg.Listener.OpenIDIssuer = c.GetString(keyListenerOpenIDIssuer)
	cfg.Listener.OpenIDClientID = c.GetString(keyListenerOpenIDClientID)
	cfg.Listener.DNSAddr = c.GetString(keyListenerDNSAddr)
	cfg.Listener.DNSPort = c.GetInt(keyListenerDNSPort)
	cfg.Listener.DNSNotifyPort = c.GetInt(keyListenerDNSNotifyPort)
	cfg.Listener.DNSUID = c.GetInt(keyListenerDNSUID)
	cfg.Listener.UXOwnerGroup = c.GetString(keyListenerUXOwnerGroup)
	cfg.Listener.PublicMetrics = c.GetBool(keyListenerPublicMetrics)
	cfg.Listener.UI = c.GetBool(keyListenerUI)
	cfg.Listener.VsockPort = c.GetInt(keyListenerVsockPort)
	cfg.UXGroups = make(map[string][]string)
	for _, section := range c.SectionStrings() {
		group, ok := strings.CutPrefix(section, "uxgroup#")
		if !ok || group == "" {
			continue
		}
		cfg.UXGroups[group] = c.GetStrings(key.New(section, "grant"))
	}

	cfg.Listener.RateLimiter = cluster.RateLimiterConfig{
		Rate:  rate.Limit(c.GetInt(keyListenerThrottleRate)),
		Burst: c.GetInt(keyListenerThrottleBurst),
	}
	if expires := c.GetDuration(keyListenerThrottleExpires); expires != nil {
		cfg.Listener.RateLimiter.Expires = *expires
	}
	cfg.Listener.TLSSecs = c.GetStrings(keyListenerTLSSecs)
	cfg.Listener.ACMEPort = c.GetInt(keyListenerACMEPort)
	cfg.AI.AgentURL = c.GetString(keyAIAgentURL)
	if cfg.AI.AgentURL != "" {
		// A file changed by hand is not validated as written: an invalid
		// url is reported, and no agent published.
		if _, err := cluster.ParseAIAgentURL(cfg.AI.AgentURL); err != nil {
			cfg.Issues = append(cfg.Issues, fmt.Sprintf("ai agent_url: %s", err))
			cfg.AI.AgentURL = ""
		}
	}

	if homedir, err := os.UserHomeDir(); err != nil {
		cfg.Issues = append(cfg.Issues, fmt.Sprintf("user home dir: %s", err))
	} else {
		cfg.SetSSHKeyFile(filepath.Join(homedir, ".ssh", c.GetString(keyNodeSSHKey)))
	}
	return cfg, nil
}

// clusterConfigChecks are the checks of the sections of the cluster
// configuration against one another, which the packages knowing what the
// sections are register: the networks one another's addresses, by the
// network package, which imports this one.
var clusterConfigChecks []func(*xconfig.T) xconfig.Alerts

// RegisterClusterConfigCheck adds a check of the sections of the cluster
// configuration against one another, which its validation runs, so that a
// write making it fail is refused.
func RegisterClusterConfigCheck(f func(*xconfig.T) xconfig.Alerts) {
	clusterConfigChecks = append(clusterConfigChecks, f)
}

// ValidateSections runs the checks of the sections of the cluster
// configuration against one another.
func (t *Ccfg) ValidateSections(cfg *xconfig.T) xconfig.Alerts {
	var alerts xconfig.Alerts
	for _, f := range clusterConfigChecks {
		alerts = append(alerts, f(cfg)...)
	}
	return alerts
}
