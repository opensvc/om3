//go:build linux

package resipnetns

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/actionresdeps"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/drivers/resip"
	"github.com/opensvc/om3/v3/util/duration"
	"github.com/opensvc/om3/v3/util/getaddr"
	"github.com/opensvc/om3/v3/util/netif"
	"github.com/opensvc/om3/v3/util/ping"

	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/google/uuid"
)

const (
	tagNonRouted = "nonrouted"
	tagDedicated = "dedicated"

	maxIPAddrAge = 19 * time.Minute
)

type (
	T struct {
		resource.T
		resource.Restart

		Path          naming.Path
		ObjectID      uuid.UUID
		Topology      topology.T
		ObjectDNSFQDN string
		DNS           []string

		// config
		DNSNameSuffix string         `json:"dns_name_suffix"`
		NetNS         string         `json:"netns"`
		VLANTag       string         `json:"vlan_tag"`
		VLANMode      string         `json:"vlan_mode"`
		Mode          string         `json:"mode"`
		NSDev         string         `json:"nsdev"`
		MacAddr       string         `json:"mac_addr"`
		DelNetRoute   bool           `json:"del_net_route"`
		Name          string         `json:"name"`
		Dev           string         `json:"dev"`
		Netmask       string         `json:"netmask"`
		Gateway       string         `json:"gateway"`
		Network       string         `json:"network"`
		Addr          string         `json:"addr"`
		WaitDNS       *time.Duration `json:"wait_dns"`
		CheckCarrier  bool           `json:"check_carrier"`
		Alias         bool           `json:"alias"`
		Expose        []string       `json:"expose"`
		Publish       []string       `json:"publish"`

		// cache
		_alloc    *resip.Allocation
		_kept     *resip.Kept
		_previous net.IP

		// gatewayRank says where the gateway comes from, which decides the
		// resource setting the default route of a namespace several share.
		gatewayRank int

		// netErr says why the network the address is drawn from does not
		// fit the resource, reported when the resource is started or its
		// status read rather than failing every load of the object.
		netErr     error
		_ipaddr    net.IP
		_ipaddrAge time.Duration
		_ipmask    net.IPMask
		_ipnet     *net.IPNet
	}

	Addrs []net.Addr
)

var (
	ErrLinkInUse    = errors.New("link in use")
	ErrLinkNotFound = errors.New("link not found")
)

func New() resource.Driver {
	t := &T{}
	return t
}

func (t *T) getResourceHostname(ctx context.Context) (string, error) {
	if r := t.GetObjectDriver().ResourceByID(t.NetNS); r == nil {
		return "", fmt.Errorf("resource %s pointed by the netns keyword not found", t.NetNS)
	} else if i, ok := r.(resource.GetHostnamer); !ok {
		return "", fmt.Errorf("resource %s pointed by the netns keyword does not expose a hostname", t.NetNS)
	} else {
		return i.GetHostname(), nil
	}
}

func (t *T) getNSPID(ctx context.Context) (int, error) {
	if r := t.GetObjectDriver().ResourceByID(t.NetNS); r == nil {
		return 0, fmt.Errorf("resource %s pointed by the netns keyword not found", t.NetNS)
	} else if i, ok := r.(resource.PIDer); !ok {
		return 0, fmt.Errorf("resource %s pointed by the netns keyword does not expose a pid", t.NetNS)
	} else {
		return i.PID(ctx), nil
	}
}

func (t *T) getNS(ctx context.Context) (ns.NetNS, error) {
	if r := t.GetObjectDriver().ResourceByID(t.NetNS); r == nil {
		return nil, fmt.Errorf("resource %s pointed by the netns keyword not found", t.NetNS)
	} else if i, ok := r.(resource.NetNSPather); !ok {
		return nil, fmt.Errorf("resource %s pointed by the netns keyword does not expose a netns path", t.NetNS)
	} else if path, err := i.NetNSPath(ctx); err != nil {
		return nil, err
	} else if path == "" {
		return nil, nil
	} else {
		return ns.GetNS(path)
	}
}

// StatusInfo implements resource.StatusInfoer
func (t *T) StatusInfo(ctx context.Context) map[string]interface{} {
	data := make(map[string]interface{})
	if t.l2Only() {
		// No address, so nothing a record or a forwarding is made of.
		data["dev"] = t.Dev
		data["macaddr"] = t.macAddr()
		return data
	}
	netmask, _ := t.ipmask().Size()
	if t.publishIgnored() {
		data["publish"], data["expose"] = []string{}, resip.ExposeInfo(t.Expose)
	} else {
		data["publish"], data["expose"] = resip.PublishInfo(t.publishKey(), t.Publish, t.Expose)
	}
	data["ipaddr"] = t.ipaddr()
	data["dev"] = t.Dev
	data["netmask"] = netmask
	if hostname, _ := t.getResourceHostname(ctx); hostname != "" {
		if t.DNSNameSuffix != "" {
			hostname += t.DNSNameSuffix
		}
		data["hostname"] = hostname
	}
	return data
}

func (t *T) ActionResourceDeps() []actionresdeps.Dep {
	return []actionresdeps.Dep{
		{Action: "start", A: t.RID(), B: t.NetNS},
		{Action: "start", A: t.NetNS, B: t.RID()},
		{Action: "stop", A: t.NetNS, B: t.RID()},
	}
}

// publishKey is the key the forwardings of the published ports of the
// resource are recorded under on the node.
func (t *T) publishKey() network.PublishOwner {
	return resip.PublishOwner(t.Path, t.RID())
}

// NetNSResource returns the resource the address is configured in the
// network namespace of, as a container.
func (t *T) NetNSResource() string {
	return t.NetNS
}

// NetworkNameservers returns the nameservers reachable from the network the
// address is on: the containers of the namespace are given them.
func (t *T) NetworkNameservers() []string {
	return resip.NetworkNameservers(t.Network)
}

// ProvisionStart starts the address at the end of its provision on the
// placement leader only: see resip.ProvisionStarts.
func (t *T) ProvisionStart(ctx context.Context) error {
	if !resip.ProvisionStarts(ctx, t.IsStandby()) {
		t.Log().Tracef("skip the start of the provision off the placement leader")
		return nil
	}
	return t.Start(ctx)
}

func (t *T) Start(ctx context.Context) error {
	if t._ipaddrAge > maxIPAddrAge {
		return fmt.Errorf("ip %s lookup issue, cache expired (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	} else if t._ipaddrAge > 0 {
		t.Log().Warnf("ip %s lookup issue, cache valid (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	}
	// An address is drawn from the network only when the configuration names
	// none: a resource setting its name uses that address, and a reservation
	// taken all the same would be an address nobody uses, counted against the
	// network claim of the namespace.
	if t.netErr != nil {
		return t.netErr
	}
	if err := t.startRefusal(); err != nil {
		return err
	}
	if t.l2Only() {
		return t.startL2Only(ctx)
	}
	var allocated net.IP
	switch {
	case t.keeps():
		ip, previous, err := t.kept().Reserve(ctx, t.Addr)
		if err != nil {
			return err
		}
		if t.Addr == "" && !t.kept().PerInstance {
			// Recorded in the configuration as it was drawn.
			t.Addr = ip.String()
		}
		t._ipaddr, t._ipnet, t._ipmask, t._previous = ip, nil, nil, previous
	case t.Name == "":
		var err error
		if allocated, err = t.allocateIP(ctx); err != nil {
			return err
		}
	}
	if allocated != nil {
		// A start that fails past this point rolls back, and the address goes
		// with it. Without this an object whose start failed holds an address
		// while it is down, and deleting it without a stop leaves a
		// reservation nothing will ever release.
		actionrollback.Register(ctx, func(ctx context.Context) error {
			return t.freeIP()
		})
	}
	if err := t.dropPrevious(ctx); err != nil {
		if t.keeps() {
			if rerr := t.kept().Restore(ctx, t._previous, t._ipaddr); rerr != nil {
				return fmt.Errorf("%w, and %w", err, rerr)
			}
			return fmt.Errorf("%w: the resource keeps %s, the address it could not give up", err, t._previous)
		}
		return err
	}
	if err := t.startMode(ctx); err != nil {
		return err
	}
	if t.publishIgnored() {
		t.Log().Infof("publish: ignored on lan network %s", t.Network)
	} else if err := resip.StartPublish(ctx, t.Log(), t.publishKey(), t.Publish, t.ipaddr(), t.ipnet()); err != nil {
		return err
	}
	if err := resip.WaitDNSRecord(ctx, t.WaitDNS, t.ObjectDNSFQDN, t.DNS, t.ipaddr(), t.GetObject()); err != nil {
		return err
	}
	return nil
}

func (t *T) startMode(ctx context.Context) error {
	if t.Tags.Has(tagDedicated) {
		return t.startDedicated(ctx)
	}
	switch t.Mode {
	case "bridge":
		return t.startBridge(ctx)
	case "dedicated":
		return t.startDedicated(ctx)
	case "ipvlan-l2", "ipvlan-l3", "ipvlan-l3s":
		return t.startIPVLAN(ctx)
	case "macvlan":
		return t.startMACVLAN(ctx)
	case "ovs":
		return t.startOVS(ctx)
	default:
		return fmt.Errorf("unsupported mode: %s", t.Mode)
	}
}

func formatHostDevName(guestDev string, pid int) string {
	return fmt.Sprintf("v%spl%d", guestDev, pid)
}

func (t *T) startIP(ctx context.Context, netns ns.NetNS, guestDev string) error {
	var (
		ipnet *net.IPNet
		err   error
		isUp  bool
	)
	if err := netns.Do(func(_ ns.NetNS) error {
		ipnet, err = t.ipnetStrict()
		if err != nil {
			return err
		}
		if iface, err := net.InterfaceByName(guestDev); err != nil {
			return err
		} else if addrs, err := iface.Addrs(); err != nil {
			return err
		} else if Addrs(addrs).Has(ipnet.IP) {
			t.Log().Infof("%s is already up (on %s)", ipnet, guestDev)
			isUp = true
		}
		return nil
	}); err != nil {
		return err
	}
	if isUp {
		return nil
	}
	if ipnet != nil && ipnet.IP != nil && ipnet.IP.To4() == nil {
		if err := t.sysctlEnableIPV6In(guestDev, netns.Path()); err != nil {
			return err
		}
		if err := t.sysctlEnableIPV6NdiscNotifyIn(guestDev, netns.Path()); err != nil {
			return err
		}
	}
	if err := t.addrAddIn(ipnet.String(), guestDev, netns.Path()); err != nil {
		return err
	}
	// The rollback opens the namespace again: the caller closes netns when
	// its start returns, and the policy routing is removed in it.
	actionrollback.Register(ctx, func(ctx context.Context) error {
		netns, err := t.getNS(ctx)
		if err != nil {
			return err
		} else if netns == nil {
			// No namespace left: the address went with it.
			return nil
		}
		defer func() { _ = netns.Close() }()
		return t.stopIP(netns, guestDev)
	})
	return nil
}

// startRoutes gives the network namespace a default route through the
// address, unless it has one already.
//
// This is the rule of v2. The namespace is often shared with another ip
// resource, as an ip.cni one of the same container, which installs the
// default route of its network through its own interface: replacing it sent
// the traffic the container routes through that network out of this
// interface, and broke it. So a default route through a gateway is kept,
// whatever the gateway keyword says, and a default route through an
// interface is kept unless the gateway keyword asks for one through a
// gateway. The default route of the family of the address is the one looked
// at, and set.
func (t *T) startRoutes(ctx context.Context, netns ns.NetNS, guestDev string) error {
	if err := t.startNetworkRoute(netns, guestDev); err != nil {
		return err
	}
	if t.setsNoDefaultRoute() {
		t.Log().Infof("set no default route: network %s is a layer 2 segment, and no gateway is set", t.Network)
		return nil
	}
	if owner := t.routeOwner(ctx); owner != t {
		t.Log().Infof("leave the default route of the namespace to %s", owner.RID())
		return nil
	}
	v6 := t.isIPv6()
	defaults, err := t.listDefaultRoutesIn(netns.Path(), v6)
	if err != nil {
		return err
	}
	route := defaultRouteToSet(defaults, t.Gateway, guestDev)
	if route == nil {
		t.Log().Infof("keep the default route: %s", firstLine(defaults))
		return nil
	}
	return t.routeReplaceIn(netns.Path(), v6, route...)
}

// startNetworkRoute routes the whole network the address is drawn from
// through the gateway, when the route the kernel adds along with the address
// covers a part of it only: a routed_bridge network gives each node a range
// of its own, and the ranges of the other nodes are reached through the
// gateway of this one. A resource not setting the default route of the
// namespace, as the one of a backend network beside a public address, had
// them follow the default route out of another interface.
//
// A route to the network the namespace has already is kept, as the default
// route is: another resource of the namespace on the network, as an ip.cni
// one of the same container, set it through its own interface.
func (t *T) startNetworkRoute(netns ns.NetNS, guestDev string) error {
	nw, err := t.resolveNetwork()
	if err != nil || nw == nil {
		return nil
	}
	segment, err := nw.IPNet()
	if err != nil || segment == nil {
		return nil
	}
	route := networkRoute(segment, t.ipnet(), t.Gateway, guestDev)
	if route == nil {
		return nil
	}
	existing, err := t.listRoutesIn(netns.Path(), t.isIPv6(), segment.String())
	if err != nil {
		return err
	}
	if line := firstLine(existing); line != "" {
		t.Log().Infof("keep the route to the network: %s", line)
		return nil
	}
	t.Log().Infof("route the network %s through %s", segment, t.Gateway)
	return t.routeReplaceIn(netns.Path(), t.isIPv6(), route...)
}

// networkRoute returns the route to the segment of the network, as the
// arguments of "ip route replace", or nil when the namespace needs none: the
// connected route of the address covers the segment, as on a bridge or a lan
// network, or no gateway in that connected route forwards to the rest of it.
// A route through the interface alone would have the namespace look for the
// addresses of the other nodes on the link, where nothing answers for them.
func networkRoute(segment, connected *net.IPNet, gateway, dev string) []string {
	gw := net.ParseIP(gateway)
	if !resip.NetworkRouteNeeded(segment, connected, gw) {
		return nil
	}
	return []string{segment.String(), "via", gw.String(), "dev", dev}
}

// defaultRouteToSet returns the default route to set, as the arguments of
// "ip route replace", given the default routes the namespace lists, or nil
// when the namespace keeps the one it has. See startRoutes.
func defaultRouteToSet(defaults, gateway, guestDev string) []string {
	current := firstLine(defaults)
	switch {
	case strings.HasPrefix(current, "default via"):
		return nil
	case strings.HasPrefix(current, "default dev") && gateway == "":
		return nil
	case gateway != "":
		return []string{"default", "via", gateway}
	default:
		return []string{"default", "dev", guestDev}
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// isIPv6 says whether the address is an ipv6 one, which is the family of the
// routes set for it.
func (t *T) isIPv6() bool {
	if ip := t.ipaddr(); ip != nil {
		return ip.To4() == nil
	}
	// No address drawn yet: the one the network will hand out.
	if i, err := t.ipam(); err == nil && i != nil && i.Range != nil {
		return i.Range.IP.To4() == nil
	}
	return false
}

func (t *T) startRoutesDel(ctx context.Context, netns ns.NetNS, guestDev string) error {
	if !t.DelNetRoute {
		return nil
	}
	if v, err := t.hasLinkIn(guestDev, netns.Path()); err != nil {
		return err
	} else if !v {
		return nil
	}
	// The route the kernel adds along with the address is the address
	// masked, so that is the one to remove. The network keyword used to hold
	// its base, which could name no other route: the length has always come
	// from the netmask.
	ipnet := t.ipnet()
	if ipnet == nil {
		return nil
	}
	dest := (&net.IPNet{IP: ipnet.IP.Mask(ipnet.Mask), Mask: ipnet.Mask}).String()
	if err := t.routeDelDevIn(dest, guestDev, netns.Path()); err != nil {
		return err
	}
	return nil
}

// startARP sends the gratuitous arp of the ipv4 address in the namespace,
// over the guest card. An ipv6 address is announced by the kernel: the start
// sets ndisc_notify on the guest card before it adds the address, so the
// kernel sends an unsolicited neighbor advertisement once the duplicate
// address detection completes.
func (t *T) startARP(netns ns.NetNS, guestDev string) error {
	ip := t.ipaddr()
	if ip.To4() == nil {
		t.Log().Tracef("skip arp announce on non-ip4 address %s", ip)
		return nil
	}
	return resip.Announce{
		Log:      t.Log(),
		Dev:      guestDev,
		IPs:      []net.IP{ip},
		Count:    resip.AnnounceCount,
		Interval: resip.AnnounceInterval,
		In: func(f func() error) error {
			return netns.Do(func(_ ns.NetNS) error {
				return f()
			})
		},
	}.Send()
}

func (t *T) Stop(ctx context.Context) error {
	if t._ipaddrAge > maxIPAddrAge {
		return fmt.Errorf("ip %s lookup issue, cache expired (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	} else if t._ipaddrAge > 0 {
		t.Log().Warnf("ip %s lookup issue, cache valid (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	}
	// The forwardings go first, while the address they go to is still the
	// resource's.
	if err := resip.StopPublish(ctx, t.Log(), t.publishKey()); err != nil {
		return err
	}
	if t.l2Only() {
		return t.stopL2Only(ctx)
	}
	if err := t.stopMode(ctx); err != nil {
		return err
	}
	if t.keeps() {
		// The address is the service's until it is unprovisioned.
		return nil
	}
	// The reservation is released last: an address still configured in a
	// namespace this stop failed to clean is an address om must not hand to
	// another resource. It is released whether or not the configuration
	// names the address, so the reservation an earlier start took by
	// mistake, when a named address still drew one, goes too.
	return t.freeIP()
}

// UnprovisionStop stops the resource, and releases the address it keeps on a
// lan network, which a stop does not: every node releases its reservation,
// and the leader removes the address from the configuration, once for all of
// them.
func (t *T) UnprovisionStop(ctx context.Context, leader bool) error {
	if err := t.Stop(ctx); err != nil {
		return err
	}
	if !t.keeps() || t.IsUnprovisionDisabled() {
		// A resource set to keep what it was given at unprovision keeps
		// its address too.
		return nil
	}
	if err := t.kept().Release(ctx, t.Addr, leader); err != nil {
		return err
	}
	if leader && !t.kept().PerInstance {
		t.Addr = ""
	}
	return nil
}

// dropPrevious stops the link of the address the resource gave up for the
// one it starts with, when the namespace still has it: the resource was
// started with it, and nothing else would ever remove it, the resource
// answering for its new address only. The link is found by its address, so
// the new one would be brought up on a link of its own beside it.
func (t *T) dropPrevious(ctx context.Context) error {
	previous := t._previous
	if previous == nil || previous.Equal(t._ipaddr) {
		return nil
	}
	ip := t._ipaddr
	t._ipaddr, t._ipnet = previous, nil
	defer func() {
		t._ipaddr, t._ipnet = ip, nil
	}()
	t.Log().Infof("stop %s, the address given up for %s", previous, ip)
	return t.stopMode(ctx)
}

func (t *T) stopMode(ctx context.Context) error {
	if t.Tags.Has(tagDedicated) {
		return t.stopDedicated(ctx)
	}
	switch t.Mode {
	case "bridge":
		return t.stopBridge(ctx)
	case "dedicated":
		return t.stopDedicated(ctx)
	case "ipvlan-l2", "ipvlan-l3", "ipvlan-l3s":
		return t.stopIPVLAN(ctx)
	case "macvlan":
		return t.stopMACVLAN(ctx)
	case "ovs":
		return t.stopOVS(ctx)
	default:
		return fmt.Errorf("unsupported mode: %s", t.Mode)
	}
}

func (t *T) devMTU() (int, error) {
	iface, err := net.InterfaceByName(t.Dev)
	if err != nil {
		return 0, fmt.Errorf("%s mtu: %w", t.Dev, err)
	}
	return iface.MTU, nil
}

// ConfigError implements resource.ConfigErrorer: the configuration refused
// by the network the address is drawn from, or the network not found, as one
// removed, when the namespace holds no address of the resource. Its start
// refuses that configuration before it sets anything up, so only a start made
// with a former configuration could have, and its address would be in the
// namespace.
func (t *T) ConfigError(ctx context.Context) error {
	err := t.netErr
	if err == nil {
		_, err = t.resolveNetwork()
	}
	if err == nil {
		return nil
	}
	if held, herr := t.holdsAddr(ctx); herr != nil || held {
		return nil
	}
	return err
}

// holdsAddr says whether the namespace holds the address of the resource,
// and true when it can not tell: an address not known, as one drawn at a
// start and released at the stop, may be any the namespace holds. A
// namespace not running holds none. A resource holding no address on a layer
// 2 network holds its interface, or nothing.
func (t *T) holdsAddr(ctx context.Context) (bool, error) {
	netns, err := t.getNS(ctx)
	if err != nil {
		return true, err
	}
	if netns == nil {
		return false, nil
	}
	defer netns.Close()
	if t.l2Only() {
		// No address to look for: the interface of the resource is
		// found by its hardware address.
		link, _, err := t.l2LinkOf(netns)
		if err != nil {
			return true, err
		}
		return link != nil, nil
	}
	ip := t.ipaddr()
	if ip == nil {
		return true, nil
	}
	held := false
	err = netns.Do(func(_ ns.NetNS) error {
		ifaces, err := net.Interfaces()
		if err != nil {
			return err
		}
		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				return err
			}
			for _, addr := range addrs {
				// The address alone: its mask is the
				// configuration's, which may be the one in error.
				if ipnet, ok := addr.(*net.IPNet); ok && ipnet.IP.Equal(ip) {
					held = true
					return nil
				}
			}
		}
		return nil
	})
	if err != nil {
		return true, err
	}
	return held, nil
}

func (t *T) Status(ctx context.Context) status.T {
	if t.netErr != nil {
		// The namespace holds the address, set up with a former
		// configuration, or the resource can not tell.
		t.StatusLog().Error("%s", t.netErr)
		return status.Undef
	}
	if t.l2Only() {
		return t.statusL2Only(ctx)
	}
	s := t.statusWithIPAddrCacheTrust(ctx)
	if t.publishIgnored() {
		t.StatusLog().Info("publish: ignored on lan network %s", t.Network)
	} else {
		s = resip.StatusPublish(t.StatusLog(), t.publishKey(), t.Publish, t.ipaddr(), s)
	}
	if s == status.Up && t._ipaddrAge > 0 {
		return status.Warn
	}
	if owner := t.routeOwner(ctx); owner != t && t.gatewayRank == gatewayOwn && owner.Gateway != t.Gateway {
		t.StatusLog().Warn("gateway %s is not used: %s sets the default route of the namespace, through %s", t.Gateway, owner.RID(), owner.Gateway)
	}
	if t.keeps() {
		if dups := t.kept().Duplicates(t.ipaddr()); len(dups) > 0 {
			t.StatusLog().Warn("%s is also held by %s: one of them is to be given another address", t.ipaddr(), strings.Join(dups, ", "))
			if s == status.Up {
				return status.Warn
			}
		}
	}
	return s
}

// startRefusal says why the configuration gives a start nothing to build,
// as the status says it: no address and no network to draw one from, or no
// device of the node to plumb it on. The start would otherwise go on, and
// fail on the device of an empty name, as "mtu: route ip+net: invalid network
// interface name", which says nothing of the keyword missing.
func (t *T) startRefusal() error {
	if t.Name == "" {
		if nw, _ := t.resolveNetwork(); nw == nil {
			return errors.New("no name, and no network to draw an address from: set the name of the address, or the network om draws one from")
		}
	}
	if t.Dev == "" {
		return errors.New("dev not set: set the device of the node the address is plumbed on, or a network providing one")
	}
	return nil
}

func (t *T) statusWithIPAddrCacheTrust(ctx context.Context) status.T {
	var err error
	// An empty name is how a resource says its address is the network's to
	// choose. Saying nothing at all is the mistake: no address, and no
	// network to draw one from. The network is the resolved one, so a
	// keyword still holding the address of a network, which is obsolete and
	// ignored, reads here as the absence it is.
	if t.Name == "" {
		if nw, _ := t.resolveNetwork(); nw == nil {
			t.StatusLog().Warn("no name, and no network to draw an address from")
			return status.NotApplicable
		}
	}
	if t.Dev == "" {
		t.StatusLog().Warn("dev not set")
		return status.NotApplicable
	}
	if t.onL2() {
		if err := t.checkL2Bridge(); err != nil {
			t.StatusLog().Error("%s", err)
			return status.Down
		}
	}
	if _, err := t.netInterface(); err != nil {
		if t.Mode != "dedicated" {
			t.StatusLog().Error("%s", err)
			return status.Down
		}
	} else {
		if t.Mode == "dedicated" {
			return status.Down
		}
	}
	ip := t.ipaddr()
	if ip == nil {
		if t.Name == "" {
			// The allocation happens on start, so no address here means
			// the resource has not been started rather than that a lookup
			// failed.
			return status.Down
		}
		t.StatusLog().Error("ip %s lookup issue, cache miss", t.Name)
		return status.Undef
	} else if t._ipaddrAge > maxIPAddrAge {
		t.StatusLog().Error("ip %s lookup issue, cache expired (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
		return status.Undef
	} else if t._ipaddrAge > 0 {
		t.StatusLog().Warn("ip %s lookup issue, cache valid (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	}

	netns, err := t.getNS(ctx)
	if err != nil {
		t.StatusLog().Error("netns: %s", err)
		return status.Down
	}
	if netns == nil {
		return status.Down
	}
	defer netns.Close()

	guestDev, err := t.curGuestDev(netns)
	if err != nil {
		t.StatusLog().Error("guest dev: %s", err)
		return status.Down
	}
	if guestDev == "" {
		return status.Down
	}
	if t.onL2() {
		// The address is on the segment only while the other end of its
		// pair is a port of the bridge.
		if link, err := l2GuestLinkByName(netns, guestDev); err == nil && link != nil && link.peer != "" && link.master != t.Dev {
			t.StatusLog().Error("%s is in the namespace, and its peer %s is not a port of %s, the bridge of network %s", guestDev, link.peer, t.Dev, t.Network)
			return status.Down
		}
		// An ipv6 address another host of the segment holds, found so
		// after the start returned: the kernel never uses it. Warn, not
		// down: the address, the pair and the port are still held, which
		// a down would let the configuration change from under, and a
		// start repairs nothing; a stop deletes them.
		if ip := t.ipaddr(); ip != nil && ip.To4() == nil {
			if flags, found, err := addrFlags(netns, guestDev, ip); err == nil && found {
				switch dadState(flags) {
				case dadFailed:
					t.StatusLog().Error("%s is already held on the segment of network %s: its duplicate address detection failed", ip, t.Network)
					return status.Warn
				case dadTentative:
					t.StatusLog().Warn("%s is still tentative on %s: its duplicate address detection did not end", ip, guestDev)
				}
			}
		}
	}

	// The carrier is consulted last, and only for a resource that is
	// otherwise up, which is what v2 does: a stopped resource is stopped, and
	// whether the host device has a carrier says nothing about that. Reading
	// it first turned every stopped instance into a fault, because the device
	// a netns address is bridged onto carries nothing until the container
	// that is its only port exists.
	if t.CheckCarrier && !t.devIsBridge() {
		if carrier, err := t.hasCarrier(); err == nil && !carrier {
			t.StatusLog().Error("interface %s no-carrier.", t.Dev)
			return status.Down
		}
	}
	// A rule missing, as on an address set up by a former agent, is said
	// and repaired by the next start, the status left as it is.
	if !t.sourceRouteSkipped() {
		if err := t.sourceRoute(guestDev).Check(netns); err != nil {
			t.StatusLog().Warn("%s", err)
		}
	}
	return status.Up
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	// Name the network the address was drawn from, as the cni label does. The
	// address alone does not say where it came from, and a reader comparing
	// the instances of an object wants to see it. A keyword still holding the
	// address of a network resolves to none, so it does not reach the label.
	var nwName string
	if nw, _ := t.resolveNetwork(); nw != nil {
		nwName = nw.Name()
	}
	ip := t.ipaddr()
	var ones int
	if ip != nil {
		ones, _ = t.ipmask().Size()
	}
	return label(nwName, t.Name, ip, ones, t.NSDev, t.NetNS)
}

// label is the label of an address of the network nwName, or of the name
// ipName, of ones bits of mask, on the card nsDev of the netns.
//
// An address drawn from a network is taken by a start only, so the node not
// running the instance holds none, nor does a name not resolving: the label
// then says where the address comes from, as the cni one, rather than an
// address <nil> with the mask of the network.
func label(nwName, ipName string, ip net.IP, ones int, nsDev, netns string) string {
	var dev string
	if nsDev != "" {
		dev = "@" + nsDev
	}
	if ip == nil {
		from := nwName
		if from == "" {
			from = ipName
		}
		return strings.TrimSpace(fmt.Sprintf("%s%s in %s", from, dev, netns))
	}
	s := fmt.Sprintf("%s/%d%s in %s", ip, ones, dev, netns)
	if nwName != "" {
		s = nwName + " " + s
	}
	return s
}

func (t *T) Provision(ctx context.Context) error {
	return nil
}

func (t *T) Unprovision(ctx context.Context) error {
	return nil
}

// HasProvisionedState says the resource has a provisioned state when it keeps
// its address on a lan network until unprovisioned: the orchestration of an
// unprovision then runs on every instance, each releasing its reservation,
// and the leader removing the address from the configuration. A resource set
// to keep what it was given at unprovision keeps its address, and has no
// provisioned state.
func (t *T) HasProvisionedState() bool {
	return t.keeps() && !t.IsUnprovisionDisabled()
}

// Provisioned says whether the resource keeps an address on this node, when
// it keeps one from a start to the next, read when the resource has no
// provisioned state cached yet. An address drawn at each start is released at
// each stop, and has nothing to unprovision.
func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	if !t.keeps() {
		return provisioned.NotApplicable, nil
	}
	return t.kept().Provisioned(t.Addr)
}

func (t *T) Abort(ctx context.Context) bool {
	if t.Tags.Has(tagNonRouted) || t.IsActionDisabled() {
		return false // let start fail with an explicit error message
	}
	if t.onL2() {
		// The node has no address on the segment: its ping would ask
		// another network. The start asks the segment: see
		// checkL2Duplicate.
		return false
	}
	if t.ipaddr() == nil {
		return false // let start fail with an explicit error message
	}
	if t._ipaddrAge > maxIPAddrAge {
		return false // let start fail with an explicit error message
	}
	if initialStatus := t.statusWithIPAddrCacheTrust(ctx); initialStatus == status.Up {
		return false // let start fail with an explicit error message
	}
	if t.abortPing() {
		return true
	}
	return false
}

func (t *T) hasCarrier() (bool, error) {
	return netif.HasCarrier(t.Dev)
}

// devIsBridge reports whether the address is added to a bridge, in which case
// the carrier is not this resource's to read.
//
// A bridge carries only what its ports carry, and the port this resource puts
// there is the container's veth, which exists only while the object runs. So
// a backend bridge reports no-carrier exactly when nothing is using it on this
// node, and the check turns the object being stopped into a fault. Worse, it
// passes as soon as any unrelated object starts on the same network: the
// reading answers a question about the neighbours, never about this address.
//
// The device is asked rather than the mode keyword, because a bridge reaches
// this resource two ways - named by dev, or drawn from the network the address
// comes from - and only one of them is spelled "bridge" in the configuration.
func (t *T) devIsBridge() bool {
	v, err := netif.IsBridge(t.Dev)
	if err != nil {
		return false
	}
	return v
}

func (t *T) abortPing() bool {
	timeout := 5 * time.Second
	ip := t.ipaddr().String()
	t.Log().Infof("abort? checking %s availability with ping (%s)", ip, timeout)
	isAlive, err := ping.Ping(ip, timeout)
	if err != nil {
		t.Log().Errorf("abort? ping failed: %s", err)
		return true
	}
	if isAlive {
		t.Log().Errorf("abort! %s is alive", ip)
		return true
	} else {
		t.Log().Tracef("abort? %s is not alive", ip)
		return false
	}
}

func (t *T) ipnet() *net.IPNet {
	if t._ipnet != nil {
		return t._ipnet
	}
	t._ipnet = t.getIPNet()
	return t._ipnet
}

func (t *T) ipaddr() net.IP {
	if t._ipaddr != nil {
		return t._ipaddr
	}
	if t.l2Only() {
		// No address named, and none to draw.
		return nil
	}
	if t.Name == "" && t.Addr != "" && t.keeps() {
		// The address the resource drew, the same on every node.
		t._ipaddr = net.ParseIP(t.Addr)
		return t._ipaddr
	}
	if t.Name == "" {
		// The address is drawn from a network, so it is the one the
		// allocator holds. Reading it never takes one: only a start does.
		ip, err := t.allocatedIP()
		if err != nil {
			t.StatusLog().Warn("%s", err)
		}
		t._ipaddr = ip
		return t._ipaddr
	}
	ip, age, err := getaddr.Lookup(t.Name)
	if getaddr.IsErrManyAddr(err) {
		t.StatusLog().Warn("%s", err)
	}
	t._ipaddr = ip
	t._ipaddrAge = age
	return ip
}

func (t *T) ipmask() net.IPMask {
	if t._ipmask != nil {
		return t._ipmask
	}
	t._ipmask = t.getIPMask()
	return t._ipmask
}

func (t *T) getIPNet() *net.IPNet {
	return &net.IPNet{
		IP:   t.ipaddr(),
		Mask: t.ipmask(),
	}
}

func (t *T) getIPMask() net.IPMask {
	ip := t.ipaddr()
	bits := getIPBits(ip)
	if m, err := parseCIDRMask(t.Netmask, bits); err == nil {
		return m
	}
	if m, err := parseDottedMask(t.Netmask); err == nil {
		return m
	}
	// the mask of the range the address is drawn from
	if i, err := t.ipam(); err == nil && i != nil && i.Range != nil {
		return i.Range.Mask
	}
	// fallback to the mask of the first found ip on the intf
	if m, err := t.defaultMask(); err == nil {
		return m
	}
	return nil
}

func (t *T) defaultMask() (net.IPMask, error) {
	intf, err := t.netInterface()
	if err != nil {
		return nil, err
	}
	addrs, err := intf.Addrs()
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no addr to guess mask from")
	}
	_, net, err := net.ParseCIDR(addrs[0].String())
	if err != nil {
		return nil, err
	}
	return net.Mask, nil
}

func (t *T) netInterface() (*net.Interface, error) {
	return net.InterfaceByName(t.Dev)
}

func (t Addrs) Has(ip net.IP) bool {
	for _, addr := range t {
		listIP, _, _ := net.ParseCIDR(addr.String())
		if ip.Equal(listIP) {
			return true
		}
	}
	return false
}

func parseCIDRMask(s string, bits int) (net.IPMask, error) {
	if bits == 0 {
		return nil, fmt.Errorf("invalid bits: 0")
	}
	i, err := strconv.Atoi(s)
	if err != nil {
		return nil, fmt.Errorf("invalid element in dotted mask: %s", err)
	}
	return net.CIDRMask(i, bits), nil
}

func parseDottedMask(s string) (net.IPMask, error) {
	m := []byte{}
	l := strings.Split(s, ".")
	if len(l) != 4 {
		return nil, fmt.Errorf("invalid number of elements in dotted mask")
	}
	for _, e := range l {
		i, err := strconv.Atoi(e)
		if err != nil {
			return nil, fmt.Errorf("invalid element in dotted mask: %s", err)
		}
		m = append(m, byte(i))
	}
	return m, nil
}

func ipv4MaskString(m []byte) string {
	if len(m) != 4 {
		panic("ipv4Mask: len must be 4 bytes")
	}

	return fmt.Sprintf("%d.%d.%d.%d", m[0], m[1], m[2], m[3])
}

func getIPBits(ip net.IP) (bits int) {
	switch {
	case ip.To4() != nil:
		bits = 32
	case ip.To16() != nil:
		bits = 128
	}
	return
}

func (t *T) LinkTo() string {
	return t.NetNS
}

func (t *T) getLinkStringsIn(netns ns.NetNS) ([]string, error) {
	l := make([]string, 0)
	buff, err := t.linkListIn(netns.Path())
	if err != nil {
		return l, err
	}
	for _, line := range strings.Split(buff, "\n") {
		words := strings.Fields(line)
		if len(words) < 2 {
			continue
		}
		if !strings.HasSuffix(words[1], ":") {
			continue
		}
		dev := strings.TrimRight(words[1], ":")
		dev = strings.Split(dev, "@")[0]
		l = append(l, dev)
	}
	return l, nil
}

func (t *T) getAddrStringsIn(dev string, netns ns.NetNS) ([]string, error) {
	l := make([]string, 0)
	buff, err := t.addrListIn(dev, netns.Path())
	if err != nil {
		return l, err
	}
	for _, line := range strings.Split(buff, "\n") {
		words := strings.Fields(line)
		if len(words) < 2 {
			continue
		}
		if (words[0] != "inet") && (words[0] != "inet6") {
			continue
		}
		if slices.Contains(words, "mngtmpaddr") {
			// Discard addrs having the flag "mngtmpaddr" as they are autoconfigured.
			// See Privacy Extensions for SLAAC (RFC 4941)
			continue
		}
		if strings.HasPrefix(words[1], "fe80") {
			continue
		}
		l = append(l, words[1])
	}
	return l, nil
}

func (t *T) stopLinkIn(netns ns.NetNS, guestDev string) error {
	if guestDev == "" {
		// ip not found on any netns dev
		if t.NSDev != "" {
			guestDev = t.NSDev
		} else {
			return nil
		}
	}
	if v, err := t.hasLinkIn(guestDev, netns.Path()); err != nil {
		return err
	} else if !v {
		return ErrLinkNotFound
	}
	if addrs, err := t.getAddrStringsIn(guestDev, netns); err != nil {
		return err
	} else if len(addrs) > 0 {
		t.Log().Infof("preserve nsdev %s, in use by %s", guestDev, strings.Join(addrs, " "))
		return ErrLinkInUse
	}
	return t.linkDelIn(guestDev, netns.Path())
}

func (t *T) stopLink(dev string) error {
	if v, err := t.hasLink(dev); err != nil {
		return err
	} else if !v {
		return ErrLinkNotFound
	}
	return t.linkDel(dev)
}

func (t *T) stopIP(netns ns.NetNS, guestDev string) error {
	ipnet, err := t.ipnetStrict()
	if err != nil {
		return err
	}
	if guestDev == "" {
		t.Log().Infof("%s is already down (not found on any netns dev)", ipnet)
		return nil
	}
	if err := t.sourceRoute(guestDev).Remove(netns, t.Log()); err != nil {
		t.Log().Warnf("remove the policy routing of %s: %s", ipnet.IP, err)
	}
	return t.addrDelIn(ipnet.String(), guestDev, netns.Path())
}

// sourceRoute is the policy routing of the address on the card guestDev of
// the namespace: the address answers by the gateway of its network.
func (t *T) sourceRoute(guestDev string) resip.SourceRoute {
	r := resip.SourceRoute{
		Addr:    t.ipnet(),
		Dev:     guestDev,
		Gateway: net.ParseIP(t.Gateway),
		OnLink:  t.DelNetRoute,
	}
	if r.Addr != nil && (r.Addr.IP == nil || r.Addr.Mask == nil) {
		r.Addr = nil
	}
	if nw, err := t.resolveNetwork(); err == nil && nw != nil {
		if segment, err := nw.IPNet(); err == nil {
			r.Network = segment
		}
	}
	return r
}

// startSourceRoute sets the policy routing of the address, once its routes
// in the main table are set: see resip.SourceRoute.
func (t *T) startSourceRoute(netns ns.NetNS, guestDev string) error {
	if t.sourceRouteSkipped() {
		return nil
	}
	return t.sourceRoute(guestDev).Apply(netns, t.Log())
}

// sourceRouteSkipped says the address is given no policy routing: on a layer
// 2 network with no gateway set, its table would hold the connected route
// alone, which the main table holds too, and the rule would change nothing.
func (t *T) sourceRouteSkipped() bool {
	return t.setsNoDefaultRoute()
}

func (t *T) ipnetStrict() (*net.IPNet, error) {
	ipnet := t.ipnet()
	if ipnet.Mask == nil {
		return nil, fmt.Errorf("ipnet definition error: %s/%s", t.ipaddr(), t.ipmask())
	}
	return ipnet, nil
}

func (t *T) curGuestDev(netns ns.NetNS) (string, error) {
	ref := t.ipnet()
	s := ""
	if netns == nil {
		return "", fmt.Errorf("can't get current guest dev from nil netns")
	}
	if err := netns.Do(func(_ ns.NetNS) error {
		var err error
		s, err = netif.InterfaceNameByIP(ref)
		if err != nil {
			return err
		}
		return nil
	}); err != nil {
		return "", err
	}
	return s, nil
}

func (t *T) newGuestDev(netns ns.NetNS) (string, error) {
	if t.NSDev != "" {
		return t.NSDev, nil
	}
	devs, err := t.getLinkStringsIn(netns)
	if err != nil {
		return "", err
	}
	i := 0
	for {
		name := fmt.Sprintf("eth%d", i)
		if !slices.Contains(devs, name) {
			return name, nil
		}
		i = i + 1
		if i > math.MaxUint16 {
			break
		}
	}
	return "", fmt.Errorf("can't find a free link name")
}

func (t *T) hasNSDev(netns ns.NetNS) bool {
	if t.NSDev == "" {
		return false
	}
	if v, err := t.hasLinkIn(t.NSDev, netns.Path()); err != nil {
		return false
	} else {
		return v
	}
}

func (t *T) guestDev(netns ns.NetNS) (string, error) {
	dev, _, err := t.guestDevOrigin(netns)
	return dev, err
}

func (t *T) guestDevOrigin(netns ns.NetNS) (string, bool, error) {
	if dev, err := t.curGuestDev(netns); err != nil {
		return "", false, err
	} else if dev != "" {
		return dev, true, nil
	}
	dev, err := t.newGuestDev(netns)
	return dev, false, err
}
