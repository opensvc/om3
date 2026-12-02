package daemonapi

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/key"
)

var keyCertAltNames = key.New("DEFAULT", "alt_names")

// certNames refuses a write of system/sec/cert giving it alt_names not
// naming the cluster nodes: see certAltNamesRefusal.
func (c *configCheck) certNames(body []byte) bool {
	if c.p != naming.SecCert {
		return true
	}
	current, _ := os.ReadFile(c.p.ConfigFile())
	var nodes []string
	if cfg := cluster.ConfigData.Get(); cfg != nil {
		nodes = cfg.Nodes
	}
	s := certAltNamesRefusal(current, body, nodes)
	if s == "" {
		return true
	}
	return c.refuse(configRefusal{
		status: http.StatusBadRequest,
		title:  "Update config",
		detail: fmt.Sprintf("%s: %s", keyCertAltNames, s),
		err:    fmt.Errorf("%s: %s", keyCertAltNames, s),
	}, c.alert(api.ConfigAlertKindCertNames, keyCertAltNames, s))
}

// certAltNamesRefusal says why a write changing the alt_names of
// system/sec/cert from the ones of current to the ones of body is refused,
// and "" when it is not: every node presents the certificate to its peers,
// which verify the name of the node they reach in it, so alt_names hold
// {clusternodes}, or the name of every node. A certificate issued for other
// names alone, as the one of the virtual address, stops the nodes talking
// to each other: the other names of the cluster are the ones of the secs of
// listener.tls_secs, presented to the clients asking them.
//
// The change is judged, not the configuration: alt_names left as they were,
// as an older agent wrote them, do not refuse a write of another keyword,
// and no alt_names is the {clusternodes} the cert watch sets.
func certAltNamesRefusal(current, body []byte, nodes []string) string {
	altNames := func(b []byte) (string, bool) {
		cfg, err := xconfig.NewObject("", b)
		if err != nil || !cfg.HasKey(keyCertAltNames) {
			return "", false
		}
		v, _ := cfg.GetStrict(keyCertAltNames)
		return v, true
	}
	v, ok := altNames(body)
	if !ok {
		return ""
	}
	if was, _ := altNames(current); was == v {
		return ""
	}
	// The names are the words of the value, as the keyword splits them:
	// {clusternodes} written within a word, as foo{clusternodes}, joins
	// the first or the last node to the text around, and n1,n2 is one
	// name, none of the nodes.
	names := strings.Fields(strings.ToLower(v))
	if slices.Contains(names, "{clusternodes}") {
		return ""
	}
	missing := make([]string, 0)
	for _, node := range nodes {
		if !slices.Contains(names, strings.ToLower(node)) {
			missing = append(missing, node)
		}
	}
	if len(nodes) > 0 && len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("the peers verify the names of the nodes in the certificate of %s, which names none of %s: write {clusternodes} in alt_names, and give the other names, as the one of the virtual address, a sec of listener.tls_secs", naming.SecCert, strings.Join(missing, ", "))
}
