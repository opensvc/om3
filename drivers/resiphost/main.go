package resiphost

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/actioncontext"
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
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/netif"
	"github.com/opensvc/om3/v3/util/ping"
)

const (
	tagNonRouted = "nonrouted"
	maxIPAddrAge = 19 * time.Minute
)

type (
	T struct {
		resource.T
		resource.Restart

		Path          naming.Path
		Topology      topology.T
		ObjectDNSFQDN string
		DNS           []string

		// config
		Name         string         `json:"name"`
		Dev          string         `json:"dev"`
		Netmask      string         `json:"netmask"`
		Network      string         `json:"network"`
		Addr         string         `json:"addr"`
		Gateway      string         `json:"gateway"`
		Provisioner  string         `json:"provisioner"`
		CheckCarrier bool           `json:"check_carrier"`
		Alias        bool           `json:"alias"`
		Expose       []string       `json:"expose"`
		WaitDNS      *time.Duration `json:"wait_dns"`

		// cache
		_ipaddr    net.IP
		_ipaddrAge time.Duration
		_ipmask    net.IPMask
		_ipnet     *net.IPNet
		_kept      *resip.Kept

		// netErr says why the network the address is drawn from does not
		// tell the interface or the prefix length of the address on this
		// node, reported when they are needed rather than failing every
		// load of the object.
		netErr error
	}

	Addrs []net.Addr
)

func New() resource.Driver {
	t := &T{}
	return t
}

// kept is the address this resource draws from the network its network
// keyword names, when it names no address of its own, and keeps.
func (t *T) kept() *resip.Kept {
	if t._kept == nil {
		t._kept = resip.NewKept(t.Path, t.RID(), t.Network, t.Shared, t.Topology, t.Log())
	}
	return t._kept
}

func (t *T) alloc() *resip.Allocation {
	return t.kept().Alloc()
}

func (t *T) perInstance() bool {
	return t.kept().PerInstance
}

func (t *T) addrKey() key.T {
	return t.kept().AddrKey()
}

// isAllocated says the address is drawn from an om network: the
// configuration names none, and names a network.
func (t *T) isAllocated() bool {
	return t.Name == "" && t.Network != ""
}

// Configure fills from the network what the configuration did not say: the
// interface of this node the address is configured on, and the prefix length
// it is configured with. They are the network's to know, so naming the
// network is enough, and an explicit value always wins.
func (t *T) Configure() error {
	nw, err := t.alloc().Resolve()
	if err != nil {
		return err
	}
	if nw == nil {
		return nil
	}
	if t.Addr != "" && t.perInstance() && !t.kept().HasOwnAddr(t.GetObject()) {
		// The address of all the instances, as a failover object records
		// it, read here for want of one chosen for this instance: each
		// instance of a flex resource draws its own.
		t.Addr = ""
	}
	if t.Dev == "" {
		t.Dev, t.netErr = networkDev(nw)
	}
	if t.Netmask == "" {
		if i, ok := nw.(network.Netmasker); ok {
			if n, err := i.Netmask(); err == nil {
				t.Netmask = fmt.Sprint(n)
			} else if t.netErr == nil {
				t.netErr = err
			}
		} else if i, err := t.alloc().Allocator(); err == nil && i != nil && i.Range != nil {
			ones, _ := i.Range.Mask.Size()
			t.Netmask = fmt.Sprint(ones)
		}
	}
	return nil
}

// networkDev returns the interface of this node the addresses of a network are
// configured on: the interface of the node on the segment of a lan network,
// the bridge of a bridge network.
func networkDev(nw network.Networker) (string, error) {
	switch i := nw.(type) {
	case network.HostDever:
		return i.HostDev()
	case interface{ BackendDevName() string }:
		if dev := i.BackendDevName(); dev != "" {
			return dev, nil
		}
	}
	return "", fmt.Errorf("network %s names no interface of this node to configure the address on: set dev", nw.Name())
}

// addrName is how the messages name the address: the configured name, or the
// address drawn from the network.
func (t *T) addrName() string {
	if t.Name != "" {
		return t.Name
	}
	if ip := t.ipaddr(); ip != nil {
		return ip.String()
	}
	return "the address of network " + t.Network
}

// checkDev returns why the address has no interface, or no prefix length, to
// be configured with.
func (t *T) checkDev() error {
	if t.netErr != nil {
		return t.netErr
	}
	if t.Dev == "" {
		return fmt.Errorf("dev is not set")
	}
	return nil
}

// StatusInfo implements resource.StatusInfoer
func (t *T) StatusInfo(_ context.Context) map[string]interface{} {
	netmask, _ := t.ipmask().Size()
	data := make(map[string]interface{})
	data["expose"] = resip.ExposeInfo(t.Expose)
	data["ipaddr"] = t.ipaddr()
	data["dev"] = t.Dev
	data["netmask"] = netmask
	return data
}

func (t *T) getDevAndLabel() (string, string, error) {
	dev, idx := resip.SplitDevLabel(t.Dev)
	label := ""
	if idx == "" {
		if !t.Alias {
			// ip#0.dev = eth0
			// ip#0.alias = false
			// => allocate a label
			if s, err := resip.AllocateDevLabel(dev); err != nil {
				return "", "", err
			} else {
				label = s
			}
		}
	} else {
		// ip#0.dev = eth0:0
		label = t.Dev
	}
	return dev, label, nil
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
	if err := t.checkDev(); err != nil {
		return err
	}
	if t.isAllocated() {
		ip, previous, err := t.kept().Reserve(ctx, t.Addr)
		if err != nil {
			return err
		}
		if t.Addr == "" && !t.perInstance() {
			// Recorded in the configuration as it was drawn.
			t.Addr = ip.String()
		}
		t._ipaddr, t._ipnet, t._ipmask = ip, nil, nil
		if err := t.dropPrevious(previous); err != nil {
			if rerr := t.kept().Restore(ctx, previous, ip); rerr != nil {
				return fmt.Errorf("%w, and %w", err, rerr)
			}
			return fmt.Errorf("%w: the resource keeps %s, the address it could not give up", err, previous)
		}
	}
	if initialStatus := t.statusWithIPAddrCacheTrust(ctx); initialStatus == status.Up {
		t.Log().Infof("%s is already up on %s", t.addrName(), t.Dev)
		return nil
	}
	if t._ipaddrAge > maxIPAddrAge {
		return fmt.Errorf("ip %s lookup issue, cache expired (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	} else if t._ipaddrAge > 0 {
		t.Log().Warnf("ip %s lookup issue, cache valid (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	}
	dev, label, err := t.getDevAndLabel()
	if err != nil {
		return err
	}
	if err := t.start(dev, label); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.stopAddr(ctx, dev)
	})
	if err := t.arpAnnounce(dev); err != nil {
		return err
	}
	if err := resip.WaitDNSRecord(ctx, t.WaitDNS, t.ObjectDNSFQDN, t.DNS, t.ipaddr(), t.GetObject()); err != nil {
		return err
	}
	return nil
}

func (t *T) Stop(ctx context.Context) error {
	if t._ipaddrAge > maxIPAddrAge {
		return fmt.Errorf("ip %s lookup issue, cache expired (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	} else if t._ipaddrAge > 0 {
		t.Log().Warnf("ip %s lookup issue, cache valid (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	}
	dev, _ := resip.SplitDevLabel(t.Dev)
	if err := t.stopAddr(ctx, dev); err != nil {
		return err
	}
	return nil
}

func (t *T) Status(ctx context.Context) status.T {
	s := t.statusWithIPAddrCacheTrust(ctx)
	if s == status.Up && t._ipaddrAge > 0 {
		return status.Warn
	}
	if dups := t.kept().Duplicates(t.ipaddr()); len(dups) > 0 {
		t.StatusLog().Warn("%s is also held by %s: one of them is to be given another address", t.ipaddr(), strings.Join(dups, ", "))
		if s == status.Up {
			return status.Warn
		}
	}
	return s
}

func (t *T) statusWithIPAddrCacheTrust(ctx context.Context) status.T {
	switch {
	case t.isAllocated():
		if t.ipaddr() == nil {
			t.StatusLog().Info("no address drawn from network %s yet: a start draws one", t.Network)
			return status.Down
		}
	case t.Name == "":
		t.StatusLog().Warn("name not set")
		return status.NotApplicable
	}
	if err := t.checkDev(); err != nil {
		t.StatusLog().Warn("%s", err)
		return status.NotApplicable
	}
	dev, _ := resip.SplitDevLabel(t.Dev)
	if t.statusOfCarrier(ctx, dev) == status.Down {
		return status.Down
	}
	return t.statusOfAddr(ctx, dev)
}

func (t *T) statusOfCarrier(ctx context.Context, dev string) status.T {
	if !t.CheckCarrier {
		return status.NotApplicable
	}
	if carrier, err := t.hasCarrier(); err == nil && carrier == false {
		t.StatusLog().Error("interface %s no-carrier.", dev)
		return status.Down
	} else if err != nil {
		t.StatusLog().Warn("carrier: %s", err)
		return status.Undef
	}
	return status.Up
}

func (t *T) statusOfAddr(ctx context.Context, dev string) status.T {
	var (
		i     *net.Interface
		err   error
		addrs Addrs
	)
	if t.Name == "" && !t.isAllocated() {
		return status.NotApplicable
	}
	ip := t.ipaddr()
	if ip == nil && t.isAllocated() {
		return status.Down
	} else if ip == nil {
		t.StatusLog().Error("ip %s lookup issue, cache miss", t.Name)
		return status.Undef
	} else if t._ipaddrAge > maxIPAddrAge {
		t.StatusLog().Error("ip %s lookup issue, cache expired (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
		return status.Warn
	} else if t._ipaddrAge > 0 {
		t.StatusLog().Warn("ip %s lookup issue, cache valid (%s old)", t.Name, duration.FmtShortDuration(t._ipaddrAge))
	}
	if i, err = net.InterfaceByName(dev); err != nil {
		if fmt.Sprint(err.(*net.OpError).Unwrap()) == "no such network interface" {
			t.StatusLog().Warn("interface %s not found", dev)
		} else {
			t.StatusLog().Error("%s", err)
		}
		return status.Down
	}
	if addrs, err = i.Addrs(); err != nil {
		t.StatusLog().Error("%s", err)
		return status.Down
	}
	if !addrs.Has(ip) {
		t.Log().Tracef("ip not found on intf")
		return status.Down
	}
	return t.statusOfMask(ip, dev)
}

// statusOfMask warns when the address up has no prefix length of the mask
// its netmask says, or when it has none, as v2: a restart adds it with the
// one expected.
func (t *T) statusOfMask(ip net.IP, dev string) status.T {
	m, err := t.ipmaskE()
	if err != nil {
		t.StatusLog().Warn("%s", err)
		return status.Warn
	}
	expected, _ := m.Size()
	found, err := prefixLensOf(ip, dev)
	if err != nil {
		t.StatusLog().Warn("%s", err)
		return status.Warn
	}
	if !slices.Contains(found, expected) {
		t.StatusLog().Warn("%s is on %s as %s, expected %s/%d", ip, dev, prefixesString(ip, found), ip, expected)
		return status.Warn
	}
	return status.Up
}

func (t *T) Provision(ctx context.Context) error {
	return nil
}

func (t *T) Unprovision(ctx context.Context) error {
	return nil
}

// UnprovisionStop stops the resource, and releases the address drawn from
// the network, which a stop keeps: the address is the service's, which its
// clients know it by, until the service is unprovisioned. Every node releases
// its reservation, and the leader removes the address from the configuration,
// once for all of them.
func (t *T) UnprovisionStop(ctx context.Context, leader bool) error {
	if err := t.Stop(ctx); err != nil {
		return err
	}
	if t.Network == "" || t.IsUnprovisionDisabled() {
		// A resource set to keep what it was given at unprovision keeps
		// its address too.
		return nil
	}
	if t.Name != "" {
		return t.alloc().Free()
	}
	if err := t.kept().Release(ctx, t.Addr, leader); err != nil {
		return err
	}
	if leader && !t.perInstance() {
		t.Addr = ""
	}
	return nil
}

// dropPrevious removes from the interface the address the resource gave up,
// when it is still there: the resource was started with it, and nothing else
// would ever remove it, the resource answering for its new address only.
func (t *T) dropPrevious(previous net.IP) error {
	if previous == nil || previous.Equal(t._ipaddr) {
		return nil
	}
	dev, _ := resip.SplitDevLabel(t.Dev)
	i, err := net.InterfaceByName(dev)
	if err != nil {
		return nil
	}
	addrs, err := i.Addrs()
	if err != nil {
		return err
	}
	if !Addrs(addrs).Has(previous) {
		return nil
	}
	t.Log().Infof("remove %s from %s, the address given up for %s", previous, dev, t._ipaddr)
	return t.removeOwn(previous, dev)
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	return provisioned.NotApplicable, nil
}

func (t *T) Abort(ctx context.Context) bool {
	if t.Tags.Has(tagNonRouted) || t.IsActionDisabled() {
		return false // let start fail with an explicit error message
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
	if t.CheckCarrier {
		if carrier, err := t.hasCarrier(); err == nil && carrier == false && !actioncontext.IsForce(ctx) {
			t.Log().Errorf("abort! interface %s no-carrier.", t.Dev)
			return true
		}
	}
	if t.abortPing() {
		return true
	}
	return false
}

func (t *T) hasCarrier() (bool, error) {
	return netif.HasCarrier(t.Dev)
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
	if t.isAllocated() && t.Addr != "" {
		// The address the resource drew, the same on every node.
		t._ipaddr = net.ParseIP(t.Addr)
		return t._ipaddr
	}
	if t.isAllocated() {
		// Reading it never draws one: only a start does.
		ip, err := t.alloc().Allocated()
		if err != nil {
			t.StatusLog().Warn("%s", err)
		}
		t._ipaddr = ip
		return ip
	}
	ip, age, err := getaddr.Lookup(t.Name)
	if getaddr.IsErrManyAddr(err) {
		t.StatusLog().Warn("%s", err)
	}
	t._ipaddr = ip
	t._ipaddrAge = age
	return ip
}

// ipmask returns the mask of the address, and caches it only once the
// address is known: the mask of no address is not the mask of the address a
// start draws, and a status read before the draw would leave it cached.
func (t *T) ipmask() net.IPMask {
	m, _ := t.ipmaskE()
	return m
}

// ipmaskE returns the mask of the address, or why it has none: no address
// yet, a netmask keyword that is no mask of the address, or no netmask set
// and no address of its family on the interface to take the mask from.
func (t *T) ipmaskE() (net.IPMask, error) {
	if t._ipmask != nil {
		return t._ipmask, nil
	}
	if t.ipaddr() == nil {
		return nil, fmt.Errorf("no address")
	}
	m, err := t.getIPMask()
	if err != nil {
		return nil, err
	}
	t._ipmask = m
	return m, nil
}

func (t *T) getIPNet() *net.IPNet {
	return &net.IPNet{
		IP:   t.ipaddr(),
		Mask: t.ipmask(),
	}
}

// getIPMask returns the mask the netmask keyword says, or, unset, the mask
// of the first address of the family of the address on the interface, as v2.
// A netmask set and refused is not replaced by the one of the interface.
func (t *T) getIPMask() (net.IPMask, error) {
	bits := getIPBits(t.ipaddr())
	if t.Netmask != "" {
		return parseMask(t.Netmask, bits)
	}
	return t.defaultMask(bits)
}

// defaultMask returns the mask of the first address of the interface in the
// family of the address, of bits bits: the mask of an ipv4 address of the
// interface is no mask for an ipv6 one. The interface is the one of the dev
// keyword without its label: eth0 for eth0:1.
func (t *T) defaultMask(bits int) (net.IPMask, error) {
	dev, _ := resip.SplitDevLabel(t.Dev)
	intf, err := net.InterfaceByName(dev)
	if err != nil {
		return nil, fmt.Errorf("netmask not set, and %w to take it from", err)
	}
	addrs, err := intf.Addrs()
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		ip, ipnet, err := net.ParseCIDR(addr.String())
		if err != nil || getIPBits(ip) != bits {
			continue
		}
		return ipnet.Mask, nil
	}
	return nil, fmt.Errorf("netmask not set, and no ipv%d address on %s to take it from", ipVersion(bits), dev)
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

// parseMask returns the mask s says for an address of bits bits: a prefix
// length, of 1 to bits, or, for an ipv4 address, a contiguous dotted mask.
func parseMask(s string, bits int) (net.IPMask, error) {
	if i, err := strconv.Atoi(s); err == nil {
		if i < 1 || i > bits {
			return nil, fmt.Errorf("netmask %s is no prefix length of an ipv%d address: 1 to %d", s, ipVersion(bits), bits)
		}
		return net.CIDRMask(i, bits), nil
	}
	if bits != 32 {
		return nil, fmt.Errorf("netmask %s is no prefix length of an ipv%d address: 1 to %d", s, ipVersion(bits), bits)
	}
	return parseDottedMask(s)
}

// parseDottedMask returns the ipv4 mask s says in dotted form, refusing one
// that is not contiguous, as 255.0.255.0, or empty, as 0.0.0.0.
func parseDottedMask(s string) (net.IPMask, error) {
	ip := net.ParseIP(s).To4()
	if ip == nil || strings.Count(s, ".") != 3 {
		return nil, fmt.Errorf("netmask %s is no prefix length, nor a dotted ipv4 mask", s)
	}
	m := net.IPMask(ip)
	if ones, bits := m.Size(); bits == 0 || ones == 0 {
		return nil, fmt.Errorf("netmask %s is no contiguous ipv4 mask", s)
	}
	return m, nil
}

// validateNetmask refuses a netmask keyword value no address takes: a
// prefix length of 1 to 128, or a contiguous dotted ipv4 mask. Whether a
// prefix length fits the family of the address is known once the address
// is, at the start.
func validateNetmask(s string) error {
	if i, err := strconv.Atoi(s); err == nil {
		if i < 1 || i > 128 {
			return fmt.Errorf("netmask %s is no prefix length: 1 to 32 for an ipv4 address, 1 to 128 for an ipv6 one", s)
		}
		return nil
	}
	_, err := parseDottedMask(s)
	return err
}

func ipVersion(bits int) int {
	if bits == 32 {
		return 4
	}
	return 6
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

// arpAnnounce tells the neighbors of the segment the address moved, rather
// than let them send to the node it left until their cache expires.
func (t *T) arpAnnounce(dev string) error {
	return resip.Announce{
		Log: t.Log(),
		Dev: dev,
		IPs: []net.IP{t.ipaddr()},
	}.Send()
}

func (t *T) ipmaskOnes() int {
	ones, _ := t.ipmask().Size()
	return ones
}

// start adds the address to the interface with the prefix length of its
// mask, refusing to without one, as v2: an address added in /0 answers for
// no network, and its stop never finds it again. The address added is
// recorded, the one the stop removes.
func (t *T) start(dev, label string) error {
	m, err := t.ipmaskE()
	if err != nil {
		return err
	}
	ones, _ := m.Size()
	addr := fmt.Sprintf("%s/%d", t.ipaddr(), ones)
	if err := t.addrAdd(addr, dev, label); err != nil {
		return err
	}
	if err := t.recordAdded(addr); err != nil {
		t.Log().Warnf("record the address added, %s: %s: its stop removes the address with the prefix length its netmask says then", addr, err)
	}
	return nil
}

func (t *T) stopAddr(ctx context.Context, dev string) error {
	if t.statusOfAddr(ctx, dev) == status.Down {
		t.Log().Infof("%s is already down on %s", t.addrName(), dev)
		t.forgetAdded()
		return nil
	}
	return t.removeOwn(t.ipaddr(), dev)
}

// removeOwn removes the address ip from the interface dev with the prefix
// length the resource added it with: the one recorded at its start, or, for
// an address added by an agent recording none, the one its netmask says.
// The address on the interface with another prefix length is not the one
// the resource added, and is left there.
func (t *T) removeOwn(ip net.IP, dev string) error {
	if ip == nil {
		return fmt.Errorf("no address to remove from %s", dev)
	}
	ones, err := t.ownPrefixLen(ip)
	if err != nil {
		return fmt.Errorf("%s is on %s, with no record of the prefix length it was added with: %w", ip, dev, err)
	}
	found, err := prefixLensOf(ip, dev)
	if err != nil {
		return err
	}
	if !slices.Contains(found, ones) {
		return fmt.Errorf("%s is on %s as %s, not as the %s/%d this resource added: it is left there", ip, dev, prefixesString(ip, found), ip, ones)
	}
	if err := t.addrDel(fmt.Sprintf("%s/%d", ip, ones), dev); err != nil {
		return err
	}
	t.forgetAdded()
	return nil
}

// ownPrefixLen returns the prefix length the resource added ip with: the
// one recorded, or the one of its mask.
func (t *T) ownPrefixLen(ip net.IP) (int, error) {
	if ones, ok := t.addedPrefixLen(ip); ok {
		return ones, nil
	}
	m, err := t.ipmaskE()
	if err != nil {
		return 0, err
	}
	ones, _ := m.Size()
	return ones, nil
}

// prefixLensOf returns the prefix lengths the address ip has on the
// interface dev, none when it is not there.
func prefixLensOf(ip net.IP, dev string) ([]int, error) {
	i, err := net.InterfaceByName(dev)
	if err != nil {
		return nil, err
	}
	addrs, err := i.Addrs()
	if err != nil {
		return nil, err
	}
	l := make([]int, 0)
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok || !ipnet.IP.Equal(ip) {
			continue
		}
		ones, _ := ipnet.Mask.Size()
		l = append(l, ones)
	}
	return l, nil
}

func prefixesString(ip net.IP, l []int) string {
	s := make([]string, len(l))
	for i, ones := range l {
		s[i] = fmt.Sprintf("%s/%d", ip, ones)
	}
	return strings.Join(s, ", ")
}

// addedFile is the record of the address the start added, as ip/prefix
// length, the one the stop removes.
func (t *T) addedFile() string {
	return filepath.Join(t.VarDir(), "added")
}

func (t *T) recordAdded(addr string) error {
	p := t.addedFile()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(addr+"\n"), 0o644)
}

// addedPrefixLen returns the prefix length recorded for ip, if the address
// recorded is ip.
func (t *T) addedPrefixLen(ip net.IP) (int, bool) {
	b, err := os.ReadFile(t.addedFile())
	if err != nil {
		return 0, false
	}
	return parseAdded(string(b), ip)
}

func parseAdded(s string, ip net.IP) (int, bool) {
	recorded, ipnet, err := net.ParseCIDR(strings.TrimSpace(s))
	if err != nil || !recorded.Equal(ip) {
		return 0, false
	}
	ones, _ := ipnet.Mask.Size()
	return ones, true
}

func (t *T) forgetAdded() {
	if err := os.Remove(t.addedFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Log().Warnf("forget the address added: %s", err)
	}
}
