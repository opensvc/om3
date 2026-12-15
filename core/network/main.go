package network

import (
	"encoding/json"
	"fmt"
	"math/bits"
	"net"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/clusterip"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/ipam"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/netstatus"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/stringslice"
)

type (
	T struct {
		driver            string
		name              string
		network           string
		dev               string
		isImplicit        bool
		needCommit        bool
		allowEmptyNetwork bool
		kops              keyop.L

		// cfg, section and path are where the keywords of the network
		// are: the DEFAULT section of the configuration of a network
		// object at path, or, with no cfg, the network#<name> section
		// of the configuration of the noder.
		cfg     *xconfig.T
		section string
		path    naming.Path

		log   *plog.Logger
		noder Noder
	}

	Noder interface {
		MergedConfig() *xconfig.T
		Log() *plog.Logger
		Nodes() ([]string, error)
	}
	Networker interface {
		// SetDriver sets the driver name, which is obtained from the
		// "type" keyword in the network configuration.
		SetDriver(string)

		// SetName sets the network name. See Name().
		SetName(string)

		// SetImplicit sets isImplicit. See IsImplicit().
		SetImplicit(bool)

		// SetNetwork sets the network CIDR. Normally read from the
		// merged cluster configuration.
		SetNetwork(string)

		// SetNeedCommit can be called by drivers to signal network
		// configuration changes are staged and // need to be written
		// to file.
		SetNeedCommit(bool)

		// SetNoder stores the Noder
		SetNoder(Noder)

		// IsImplicit returns true if the network is a builtin with
		// no override section in the configuration.
		IsImplicit() bool

		// IsIP6 returns true if the network is a CIDR representation
		// of a IPv6 network.
		IsIP6() bool

		// Name returns the name of the network. Which is the part
		// after the dash in the configuration section name.
		Name() string

		// Kops returns the list of cluster config changes queued by the
		// driver upon Setup.
		Kops() keyop.L

		// Network returns the CIDR representation of the network.
		Network() string

		// IPNet returns the result of ParseCIDR() on the Network()
		// CIDR string, without the net.IP
		IPNet() (*net.IPNet, error)

		// NeedCommit return true if the network configuration cache
		// has staged changes. This can be used by Networks() users to
		// do one commit per action instead of one per network.
		NeedCommit() bool

		// Type return the driver name.
		Type() string

		FilterIPs(clusterip.L) clusterip.L

		AllowEmptyNetwork() bool

		// Config is a wrapper for the noder MergedConfig
		Config() *xconfig.T

		// Log returns a zerolog Logger configured to add the network
		// name to log entries.
		Log() *plog.Logger

		// Nodes is a wrapper for the noder Nodes, which returns the
		// list of cluster nodes to make the network available on.
		Nodes() ([]string, error)

		NodeSubnet(nodename string) (*net.IPNet, error)
		NodeSubnetIP(nodename string) (net.IP, error)

		// SetSource sets where the keywords of the network are: the
		// DEFAULT section of the configuration of the network object
		// at path.
		SetSource(cfg *xconfig.T, section string, path naming.Path)

		// Path returns the path of the network object the network is,
		// zero for a section of the cluster configuration.
		Path() naming.Path

		// Key returns the key of an option of the network, in the
		// section holding its keywords.
		Key(option string) key.T
	}
	Setuper interface {
		Setup() error
	}
	// IPAMer is implemented by the network drivers whose addresses om
	// allocates. A driver that does not implement it has om allocate nothing
	// in it, which is what the lo network wants.
	IPAMer interface {
		// AllocatableRange returns the addresses a node draws from in this
		// network. The gateway of that range is its first address plus one,
		// which is how both drivers derive the address of their bridge.
		AllocatableRange(nodename string) (*net.IPNet, error)
	}
	CNIer interface {
		CNIConfigData() (interface{}, error)
	}

	// ClusterWider is implemented by the network drivers whose range is
	// the same on every node, its addresses routable to whichever node
	// holds them: an address drawn there is one of the cluster, which a
	// failover object takes along to the node it moves to, rather than one
	// of a node.
	ClusterWider interface {
		IsClusterWide() bool
	}

	// Netmasker is implemented by the network drivers whose addresses are
	// configured with the prefix length of the segment they are drawn from,
	// rather than the one of a bridge.
	Netmasker interface {
		Netmask() (int, error)
	}

	// Pooler is implemented by the network drivers handing out some of the
	// addresses of their range only, which it returns.
	Pooler interface {
		Pools() ([]ipam.Pool, error)
	}

	// Gatewayer is implemented by the network drivers that name the router
	// the addresses drawn from them reach beyond the segment through, nil
	// when they name none.
	Gatewayer interface {
		Gateway() (net.IP, error)
	}

	// Moder is implemented by the network drivers saying the modes an
	// ip.netns may join their segment with, the first being the one of an
	// ip.netns naming none. None when the network says nothing of them.
	Moder interface {
		Modes() []string
	}

	// Nameserverer is implemented by the networks saying the nameservers
	// reachable from them, none when they say none.
	Nameserverer interface {
		Nameservers() []string
	}

	// VLANer is implemented by the network drivers saying the VLAN of their
	// segment, the tag and the mode of the port an ip.netns joining it with
	// openvswitch adds, empty when they say none.
	VLANer interface {
		VLAN() (tag, mode string)
	}

	// HostDever is implemented by the network drivers whose addresses are
	// configured on an interface of the node, rather than on a bridge the
	// network sets up. It returns the interface of this node.
	HostDever interface {
		HostDev() (string, error)
	}
	// Layer2er is implemented by the network drivers that are a layer 2
	// segment om neither addresses nor routes, as a l2_bridge: what joins
	// it is plugged into its bridge and given no address by om, the hosts
	// of the segment handing them out, or the configuration naming one.
	Layer2er interface {
		IsLayer2() bool
	}
	// DevNamer is implemented by the network drivers naming the interface
	// of the node in their configuration. Unlike HostDev, it returns
	// nothing found on the node, empty when the configuration names none.
	DevNamer interface {
		NamedDev() string
	}
	// NodeAddresser is implemented by the network drivers giving each node
	// a subnet of its own, whose first address is the node's: what reaches
	// a node in the network, as the drbd traffic a disk.drbd sends there.
	NodeAddresser interface {
		NodeAddr(nodename string) (net.IP, error)
	}

	// Peerer is implemented by the network drivers reaching the other nodes
	// themselves, by a route or a tunnel. It returns how this node reaches
	// each of them.
	Peerer interface {
		Peers() ([]Peer, error)
	}

	// Peer is another node of a network, as this node reaches it.
	Peer = netstatus.Peer

	// Reporter is implemented by the network drivers saying what their
	// setup made on the node beyond what every network says: the part of
	// the network the node hands out, and the peers as the setup reached
	// them, with the failure of each.
	Reporter interface {
		Report(*netstatus.Status)
	}

	logger interface {
		Log() *plog.Logger
	}
)

func (t *T) Log() *plog.Logger {
	if t.log == nil {
		t.log = t.noder.Log().
			Attr("netName", t.name).
			Attr("netDriver", t.driver).
			Attr("netNetwork", t.network).
			Attr("netImplicit", t.isImplicit).
			AddPrefix("network: " + t.name + ": ")
	}
	return t.log
}

func (t *T) Nodes() ([]string, error) {
	return t.noder.Nodes()
}

func NewTyped(name, networkType, networkNetwork string, noder Noder) Networker {
	fn := Driver(networkType)
	if fn == nil {
		return nil
	}
	t := fn()
	t.SetName(name)
	t.SetDriver(networkType)
	t.SetNetwork(networkNetwork)
	t.SetNoder(noder)
	return t.(Networker)
}

func NewFromNoder(name string, noder Noder) Networker {
	config := noder.MergedConfig()
	networkType := cString(config, name, "type")
	networkNetwork := cString(config, name, "network")
	return NewTyped(name, networkType, networkNetwork, noder)
}

func Driver(t string) func() Networker {
	drvID := driver.NewID(driver.GroupNetwork, t)
	drv, ok := driver.Get(drvID)
	if !ok {
		return nil
	}
	if a, ok := drv.Allocator.(func() Networker); ok {
		return a
	}
	return nil
}

func (t *T) Kops() keyop.L {
	return t.kops
}

func (t *T) Name() string {
	return t.name
}

func (t *T) SetName(name string) {
	t.name = name
}

func (t *T) SetDriver(name string) {
	t.driver = name
}

func (t *T) NeedCommit() bool {
	return t.needCommit
}

func (t *T) SetNeedCommit(v bool) {
	t.needCommit = v
}

func (t *T) Type() string {
	return t.driver
}

func (t *T) Config() *xconfig.T {
	if t.cfg != nil {
		return t.cfg
	}
	return t.noder.MergedConfig()
}

func (t *T) SetSource(cfg *xconfig.T, section string, path naming.Path) {
	t.cfg = cfg
	t.section = section
	t.path = path
}

func (t *T) Path() naming.Path {
	return t.path
}

func (t *T) Key(option string) key.T {
	return t.key(option)
}

func (t *T) SetNoder(noder Noder) {
	t.noder = noder
}

func (t *T) FilterIPs(ips clusterip.L) clusterip.L {
	l := make(clusterip.L, 0)
	if ipnet, err := t.IPNet(); err != nil {
		return l
	} else {
		return ips.ByNetwork(ipnet)
	}
}

func (t *T) key(option string) key.T {
	if t.section != "" {
		return key.New(t.section, option)
	}
	return key.New("network#"+t.name, option)
}

func (t *T) GetInt(s string) int {
	k := t.key(s)
	return t.Config().GetInt(k)
}

func (t *T) GetString(s string) string {
	k := t.key(s)
	return t.Config().GetString(k)
}

func (t *T) GetStringAs(s, nodename string) string {
	k := t.key(s)
	return t.Config().GetStringAs(k, nodename)
}

func (t *T) GetBool(s string) bool {
	k := t.key(s)
	return t.Config().GetBool(k)
}

func (t *T) Set(option, value string) error {
	k := t.key(option)
	kop := keyop.T{
		Key:   k,
		Op:    keyop.Set,
		Value: value,
	}
	t.kops = append(t.kops, kop)
	t.needCommit = true
	return nil
}

func (t *T) GetStrings(s string) []string {
	k := t.key(s)
	return t.Config().GetStrings(k)
}

// Nameservers returns the nameservers reachable from the network, which the
// dns keyword lists.
func (t *T) Nameservers() []string {
	return t.GetStrings("dns")
}

func (t *T) Tables() []string {
	return t.GetStrings("tables")
}

// AllowEmptyNetwork returns true if the driver supports
// empty "network" keyword value.
// For one, the loopback driver does support that.
func (t *T) AllowEmptyNetwork() bool {
	return t.allowEmptyNetwork
}

func (t *T) SetAllowEmptyNetwork(v bool) {
	t.allowEmptyNetwork = v
}

func (t *T) IsIP6() bool {
	ip, _, err := net.ParseCIDR(t.Network())
	if err != nil {
		return false
	}
	return ip.To4() == nil
}

func (t *T) Network() string {
	return t.network
}

func (t *T) IPsPerNode() (int, error) {
	i, err := t.Config().Eval(t.key("ips_per_node"))
	if err != nil {
		return 0, err
	}
	return i.(int), nil
}

func (t *T) SetNetwork(s string) {
	t.network = s
}

func (t *T) SetImplicit(v bool) {
	t.isImplicit = v
}

func (t *T) IsImplicit() bool {
	return t.isImplicit
}

func namesInConfig(noder Noder) []string {
	l := make([]string, 0)
	for _, s := range noder.MergedConfig().SectionStrings() {
		if !strings.HasPrefix(s, "network#") {
			continue
		}
		l = append(l, s[8:])
	}
	return l
}

func (t *T) IPNet() (*net.IPNet, error) {
	_, ipnet, err := net.ParseCIDR(t.Network())
	return ipnet, err
}

func (t *T) NodeSubnetIP(nodename string) (net.IP, error) {
	subnet, err := t.NodeSubnet(nodename)
	if err != nil {
		return nil, err
	}
	ip := subnet.IP
	IncIPN(ip, 1)
	return ip, nil
}

// NodeSubnet returns the network subnet assigned to a cluster node, as a *net.IPNet.
// This subnet is usually found in the network configuration, as a subnet@<nodename>
// option. If not found there, allocate and write one.
//
// The subnet allocator uses ips_per_node to compute a netmask (narrower than the
// network mask).
// The subnet first ip is computed using the position of the node in the cluster
// nodes list.
//
// Example:
// With
//
//	cluster.nodes = n1 n2 n3
//	net1.network = 10.0.0.0/24
//	net1.ips_per_node = 64
//
// =>
//
//	subnet@n1 = 10.0.0.0/26
//	subnet@n2 = 10.0.0.64/26
//	subnet@n3 = 10.0.0.128/26
func (t *T) NodeSubnet(nodename string) (*net.IPNet, error) {
	if nodename == "" {
		return nil, fmt.Errorf("empty nodename")
	}
	if subnet := t.GetSubnetAs(nodename); subnet == "" {
		// no configured subnet yet => allocate one
	} else if _, ipnet, err := net.ParseCIDR(subnet); err != nil {
		return nil, err
	} else if ipnet != nil {
		t.Log().Tracef("node %s subnet %s read from config", nodename, ipnet)
		return ipnet, nil
	}

	nodes, err := t.Nodes()
	if err != nil {
		return nil, err
	}
	idx := stringslice.Index(nodename, nodes)
	ipsPerNode, err := t.IPsPerNode()
	if err != nil {
		return nil, err
	}
	ipsPerNode = 1 << bits.Len(uint(ipsPerNode)-1)
	ipnet, err := t.IPNet()
	if err != nil {
		return nil, err
	}
	if ipnet == nil {
		return nil, fmt.Errorf("node %s subnet: empty network", nodename)
	}
	ip := ipnet.IP
	IncIPN(ip, ipsPerNode*idx)
	_, ipnetBits := ipnet.Mask.Size()
	subnetOnes := ipnetBits - bits.Len(uint(ipsPerNode)-1)
	mask := net.CIDRMask(subnetOnes, ipnetBits)
	subnetIPNet := &net.IPNet{
		IP:   ip,
		Mask: mask,
	}
	if err := t.Set("subnet@"+nodename, subnetIPNet.String()); err != nil {
		t.Log().Warnf("assign subnet %s to node %s: %s", subnetIPNet, nodename, err)
	} else {
		t.Log().Infof("assign subnet %s to node %s", subnetIPNet, nodename)
	}
	return subnetIPNet, nil
}

func (t *T) GetSubnetAs(nodename string) string {
	k := t.key("subnet")
	i, err := t.Config().EvalAs(k, nodename)
	if err != nil {
		return ""
	}
	if subnet, ok := i.(string); ok {
		return subnet
	}
	return ""
}

func getClusterIPList(c *client.T, selector string) (clusterip.L, error) {
	var (
		err           error
		b             []byte
		clusterStatus clusterdump.Data
	)
	b, err = c.NewGetClusterStatus().
		SetSelector(selector).
		Get()
	if err != nil {
		return clusterip.L{}, err
	}
	err = json.Unmarshal(b, &clusterStatus)
	if err != nil {
		return clusterip.L{}, err
	}
	return clusterip.NewL().Load(clusterStatus), nil
}

// sectionsOnly is implemented by the noders whose networks are the sections
// of their configuration alone, as the cluster configuration a validation
// checks: the network objects are checked as objects.
type sectionsOnly interface {
	sectionsOnly()
}

// objectNetworkPaths returns the network objects of the system namespace on
// the node, where the networks are root's.
//
// Only the directory of these objects is read: listing every object installed
// to keep the networks reads the directory of every namespace and kind, on
// each listing of the networks.
var objectNetworkPaths = func() naming.Paths {
	if ns := env.Namespace(); ns != "" && ns != naming.NsSys {
		return nil
	}
	if kind := naming.ParseKind(env.Kind()); kind != naming.KindInvalid && kind != naming.KindNetwork {
		return nil
	}
	pattern := filepath.Join(rawconfig.Paths.EtcNs, naming.NsSys, naming.KindNetwork.String(), "*.conf")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	l := make(naming.Paths, 0, len(matches))
	for _, match := range matches {
		p, err := naming.ConfigFilePath(match)
		if err != nil {
			continue
		}
		if p.Kind == naming.KindNetwork && p.Namespace == naming.NsSys {
			l = append(l, p)
		}
	}
	return l
}

// NewFromObject returns the network the network object at path describes,
// nil when its type names no driver.
func NewFromObject(path naming.Path, noder Noder) Networker {
	o, err := object.NewNetwork(path, object.WithVolatile(true))
	if err != nil {
		noder.Log().Warnf("network %s: %s", path, err)
		return nil
	}
	cfg := o.Config()
	networkType := cfg.GetString(key.New("DEFAULT", "type"))
	networkNetwork := cfg.GetString(key.New("DEFAULT", "network"))
	nw := NewTyped(path.Name, networkType, networkNetwork, noder)
	if nw == nil {
		return nil
	}
	nw.SetSource(cfg, "DEFAULT", path)
	return nw
}

// Networks returns the networks of the node: the system/network/<name>
// objects, and the network#<name> sections of the cluster configuration of
// no such object, a network object being the one its name names, and the
// implicit lo and default networks unless configured.
func Networks(noder Noder, names ...string) []Networker {
	l := make([]Networker, 0)
	hasLO := false
	hasDefault := false

	type source struct {
		name string
		path naming.Path
	}
	// The sections keep the order of the configuration, a network
	// declared first keeping working on an overlap, an object taking the
	// place of the section of its name, and the other objects follow, by
	// name.
	objects := make(map[string]naming.Path)
	if _, ok := noder.(sectionsOnly); !ok {
		for _, p := range objectNetworkPaths() {
			objects[p.Name] = p
		}
	}
	sources := make([]source, 0)
	for _, name := range namesInConfig(noder) {
		sources = append(sources, source{name: name, path: objects[name]})
		delete(objects, name)
	}
	rest := make([]string, 0, len(objects))
	for name := range objects {
		rest = append(rest, name)
	}
	slices.Sort(rest)
	for _, name := range rest {
		sources = append(sources, source{name: name, path: objects[name]})
	}

	for _, src := range sources {
		name := src.name
		if len(names) > 0 && !slices.Contains(names, name) {
			continue
		}
		var p Networker
		if src.path.IsZero() {
			p = NewFromNoder(name, noder)
		} else {
			p = NewFromObject(src.path, noder)
		}
		if p == nil {
			continue
		}
		if p.Type() == "lo" {
			hasLO = true
		}
		if p.Name() == "default" {
			hasDefault = true
		}
		switch p.Network() {
		case "none", "None":
			// used to disable the default network
			p.Log().Infof("skip, disabled by network=none")
			continue
		}
		l = append(l, p)
	}
	// The implicit networks are of a driver a binary may not hold, as a test
	// one: a network of no driver is none.
	if !hasLO {
		if p := NewTyped("lo", "lo", "127.0.0.1/32", noder); p != nil {
			p.SetImplicit(true)
			l = append(l, p)
		}
	}
	if !hasDefault {
		if p := NewTyped("default", "bridge", "10.22.0.0/16", noder); p != nil {
			p.SetImplicit(true)
			l = append(l, p)
		}
	}
	return l
}
