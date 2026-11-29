package object

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/netrule"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/httppolicy"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/uri"
)

// liveOwners answers the live nouns of the endpoint rules from the view of
// the daemon, as the filters of netwarden resolve their rules: the
// addresses of the cluster nodes, and the ones the objects of each
// namespace publish, read at each check, so an address that moved is the
// one judged.
type liveOwners struct {
	nodes   map[netip.Addr]bool
	objects map[netip.Addr]map[string]bool
}

func (t liveOwners) IsNode(addr netip.Addr) bool {
	return t.nodes[addr.Unmap()]
}

func (t liveOwners) IsObjectOf(addr netip.Addr, namespace string) bool {
	namespaces := t.objects[addr.Unmap()]
	if namespace == "" {
		return len(namespaces) > 0
	}
	return namespaces[namespace]
}

// clusterNamespacesTimeout bounds the wait for the daemon to list the
// namespaces of the cluster.
const clusterNamespacesTimeout = 5 * time.Second

// clusterNamespaces returns the namespaces of the objects of the cluster, as
// the daemon of the node knows them. It is replaced by the tests.
var clusterNamespaces = func() ([]string, error) {
	c, err := client.New()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), clusterNamespacesTimeout)
	defer cancel()
	selector := "**"
	resp, err := c.GetObjectsWithResponse(ctx, &api.GetObjectsParams{Path: &selector})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("list the objects of the cluster: %s", resp.Status())
	}
	seen := make(map[string]bool)
	l := make([]string, 0)
	for _, item := range resp.JSON200.Items {
		p, err := naming.ParsePath(item.Meta.Object)
		if err != nil || seen[p.Namespace] {
			continue
		}
		seen[p.Namespace] = true
		l = append(l, p.Namespace)
	}
	return l, nil
}

// newLiveOwners returns the owners of the addresses of the cluster, as the
// daemon of the node knows them. Not knowing them is an error: the rules
// naming them refuse what they can not resolve.
var newLiveOwners = func() (httppolicy.Owners, error) {
	view, err := netrule.LocalView()
	if err != nil {
		return nil, err
	}
	owners := liveOwners{nodes: make(map[netip.Addr]bool), objects: make(map[netip.Addr]map[string]bool)}
	for _, name := range view.Nodes() {
		addrs, _ := view.Node(name)
		for _, addr := range addrs {
			owners.nodes[addr.Unmap()] = true
		}
	}
	namespaces, err := clusterNamespaces()
	if err != nil {
		return nil, fmt.Errorf("the namespaces of the cluster: %w", err)
	}
	if len(namespaces) == 0 {
		return owners, nil
	}
	objects, _, err := netrule.LookupObjects(nil, namespaces)
	if err != nil {
		return nil, fmt.Errorf("the addresses of the objects: %w", err)
	}
	for s, byRID := range objects {
		p, err := naming.ParsePath(s)
		if err != nil {
			continue
		}
		for _, addrs := range byRID {
			for _, addr := range addrs {
				addr = addr.Unmap()
				if owners.objects[addr] == nil {
					owners.objects[addr] = make(map[string]bool)
				}
				owners.objects[addr][p.Namespace] = true
			}
		}
	}
	return owners, nil
}

// namespaceEndpointRules returns the endpoint rules of the configuration of
// the namespace, root's, which the endpoints the namespace chooses are held
// to before the ones of the node.
func namespaceEndpointRules(namespace string) (httppolicy.Rules, error) {
	p := naming.Path{Namespace: namespace, Kind: naming.KindNscfg, Name: "namespace"}
	if !p.Exists() {
		return nil, nil
	}
	o, err := NewNscfg(p, WithVolatile(true))
	if err != nil {
		return nil, err
	}
	keyword := p.String() + ".endpoint_rules"
	return httppolicy.ParseEndpoints(keyword, o.Config().GetString(key.New("DEFAULT", "endpoint_rules")))
}

// CheckNamespaceEndpoint holds the addresses host resolves to to the rules
// of an endpoint the namespace of owner chose, a store or a registry of a
// namespace, connected to for use: the rules of the namespace, the
// node.endpoint_rules, then the ones ending the list, which refuse the
// nodes and the objects of the other namespaces, and allow the objects of
// the namespace, of the namespaces share names, and what the cluster does
// not know of. The tools reaching the endpoint resolve the name again: the
// check is the one of the name as it resolves now.
func CheckNamespaceEndpoint(use, host string, owner naming.Path, share []string) error {
	ips, err := net.LookupIP(host)
	if err != nil {
		return err
	}
	policy, err := uri.Policy()
	if err != nil {
		return err
	}
	rules, err := namespaceEndpointRules(owner.Namespace)
	if err != nil {
		return err
	}
	owners, err := newLiveOwners()
	if err != nil {
		return err
	}
	_, err = policy.CheckNamespaceEndpoint(use, ips, httppolicy.Requester{
		Namespace: owner.Namespace,
		Share:     share,
		Owners:    owners,
		Rules:     rules,
	})
	return err
}
