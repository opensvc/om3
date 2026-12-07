package object

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/netrule"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/httppolicy"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/uri"
)

// endpointOwners is what the live nouns of the endpoint rules name: the
// addresses of the cluster nodes, and the namespaces of the objects
// publishing each address, as known at UpdatedAt.
type endpointOwners struct {
	UpdatedAt time.Time           `json:"updated_at"`
	Nodes     []netip.Addr        `json:"nodes"`
	Objects   map[string][]string `json:"object"`
	nodes     map[netip.Addr]bool
	objects   map[netip.Addr][]string
}

func (t *endpointOwners) index() {
	t.nodes = make(map[netip.Addr]bool, len(t.Nodes))
	for _, addr := range t.Nodes {
		t.nodes[addr.Unmap()] = true
	}
	t.objects = make(map[netip.Addr][]string, len(t.Objects))
	for s, namespaces := range t.Objects {
		if addr, err := netip.ParseAddr(s); err == nil {
			t.objects[addr.Unmap()] = namespaces
		}
	}
}

// lazyOwners answers the live nouns of the endpoint rules, the owners
// resolved on the first question only: an endpoint a rule decides before
// any live noun needs nothing of the daemon.
type lazyOwners struct {
	once   sync.Once
	owners *endpointOwners
	err    error
}

func (t *lazyOwners) resolve() (*endpointOwners, error) {
	t.once.Do(func() {
		t.owners, t.err = resolveEndpointOwners()
	})
	return t.owners, t.err
}

func (t *lazyOwners) IsNode(addr netip.Addr) (bool, error) {
	owners, err := t.resolve()
	if err != nil {
		return false, err
	}
	return owners.nodes[addr.Unmap()], nil
}

func (t *lazyOwners) IsObjectOf(addr netip.Addr, namespace string) (bool, error) {
	owners, err := t.resolve()
	if err != nil {
		return false, err
	}
	namespaces := owners.objects[addr.Unmap()]
	if namespace == "" {
		return len(namespaces) > 0, nil
	}
	return slices.Contains(namespaces, namespace), nil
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

// lookupNodeAddrs returns the addresses of the cluster nodes, from the
// configuration of the node and the names of the nodes: no daemon is asked.
// It is replaced by the tests.
var lookupNodeAddrs = func() ([]netip.Addr, error) {
	view, err := netrule.LocalView()
	if err != nil {
		return nil, err
	}
	l := make([]netip.Addr, 0)
	for _, name := range view.Nodes() {
		addrs, _ := view.Node(name)
		l = append(l, addrs...)
	}
	return l, nil
}

// lookupObjectOwners returns the namespaces of the objects publishing each
// address, as the daemon of the node knows them. It is replaced by the
// tests.
var lookupObjectOwners = func() (map[string][]string, error) {
	namespaces, err := clusterNamespaces()
	if err != nil {
		return nil, fmt.Errorf("the namespaces of the cluster: %w", err)
	}
	m := make(map[string][]string)
	if len(namespaces) == 0 {
		return m, nil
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
				k := addr.Unmap().String()
				if !slices.Contains(m[k], p.Namespace) {
					m[k] = append(m[k], p.Namespace)
				}
			}
		}
	}
	return m, nil
}

// endpointOwnersFile is where the node keeps the owners it last resolved,
// for the checks made while the daemon does not answer.
func endpointOwnersFile() string {
	return filepath.Join(rawconfig.NodeVarDir(), "endpoint_owners.json")
}

// endpointOwnersNotice says the owners used are the ones known from
// before. It is replaced by the tests.
var endpointOwnersNotice = func(s string) {
	plog.NewDefaultLogger().Warnf("%s", s)
}

// resolveEndpointOwners returns the owners of the addresses of the cluster:
// the nodes from the configuration, the objects from the daemon. Each
// resolution is kept on the node, readable by root alone.
//
// A daemon that does not answer leaves the objects the node last knew,
// which a notice says the age of: a sync or a pull of a namespace then goes
// on while the daemon is down, as they do with no endpoint rule. An address
// an object took since is not known as one of an object, the cost of going
// on. With nothing known from before, the owners can not be told, and the
// rules naming them refuse.
func resolveEndpointOwners() (*endpointOwners, error) {
	nodes, nodesErr := lookupNodeAddrs()
	objects, objectsErr := lookupObjectOwners()
	if nodesErr == nil && objectsErr == nil {
		owners := &endpointOwners{UpdatedAt: time.Now(), Nodes: nodes, Objects: objects}
		owners.index()
		_ = writeEndpointOwners(owners)
		return owners, nil
	}
	cached, err := readEndpointOwners()
	if err != nil {
		return nil, fmt.Errorf("%w, and none known from before", errors.Join(nodesErr, objectsErr))
	}
	if nodesErr == nil {
		// The nodes are read from the configuration: the current
		// ones beside the ones known from before.
		cached.Nodes = append(cached.Nodes, nodes...)
		cached.index()
	}
	endpointOwnersNotice(fmt.Sprintf("the addresses of the cluster are the ones known at %s: %s", cached.UpdatedAt.Format(time.RFC3339), errors.Join(nodesErr, objectsErr)))
	return cached, nil
}

func readEndpointOwners() (*endpointOwners, error) {
	b, err := os.ReadFile(endpointOwnersFile())
	if err != nil {
		return nil, err
	}
	var owners endpointOwners
	if err := json.Unmarshal(b, &owners); err != nil {
		return nil, err
	}
	if owners.Objects == nil {
		// Owners kept before the map was named in the singular say
		// the objects "objects": read them too, the next resolution
		// writing the new name.
		var old struct {
			Objects map[string][]string `json:"objects"`
		}
		if err := json.Unmarshal(b, &old); err != nil {
			return nil, err
		}
		owners.Objects = old.Objects
	}
	owners.index()
	return &owners, nil
}

func writeEndpointOwners(owners *endpointOwners) error {
	b, err := json.Marshal(owners)
	if err != nil {
		return err
	}
	path := endpointOwnersFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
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
	return checkNamespaceEndpoint(use, host, owner, share)
}

// checkNamespaceEndpoint is CheckNamespaceEndpoint, replaced by the tests.
var checkNamespaceEndpoint = func(use, host string, owner naming.Path, share []string) error {
	_, err := resolveNamespaceEndpoint(use, host, owner, share)
	return err
}

// ResolveNamespaceEndpoint returns the addresses host resolves to, every one
// held to the rules of an endpoint the namespace of owner chose, as
// CheckNamespaceEndpoint does: a tool given the addresses, and not the name,
// connects to the ones checked, as the rbd commands reaching the monitors of
// a ceph array of a namespace.
func ResolveNamespaceEndpoint(use, host string, owner naming.Path, share []string) ([]net.IP, error) {
	return resolveNamespaceEndpoint(use, host, owner, share)
}

// resolveNamespaceEndpoint is ResolveNamespaceEndpoint, replaced by the
// tests.
var resolveNamespaceEndpoint = func(use, host string, owner naming.Path, share []string) ([]net.IP, error) {
	ips, err := net.LookupIP(host)
	if err != nil {
		return nil, err
	}
	policy, err := uri.Policy()
	if err != nil {
		return nil, err
	}
	rules, err := namespaceEndpointRules(owner.Namespace)
	if err != nil {
		return nil, err
	}
	if _, err := policy.CheckNamespaceEndpoint(use, ips, httppolicy.Requester{
		Namespace: owner.Namespace,
		Share:     share,
		Owners:    &lazyOwners{},
		Rules:     rules,
	}); err != nil {
		return nil, err
	}
	return ips, nil
}
