//go:build linux

package resipcni

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/actionresdeps"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/drivers/resip"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/file"

	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/google/uuid"
	"github.com/vishvananda/netns"
)

type (
	T struct {
		resource.T
		resource.Restart

		Path naming.Path
		DNS  []string

		// config
		Expose        []string `json:"expose"`
		Publish       []string `json:"publish"`
		NetNS         string   `json:"netns"`
		NSDev         string   `json:"nsdev"`
		Network       string   `json:"network"`
		CNIConfig     string
		CNIPlugins    string
		ObjectID      uuid.UUID
		ObjectDNSFQDN string
		WaitDNS       *time.Duration `json:"wait_dns"`
		DNSNameSuffix string
	}

	Addrs []net.Addr

	response struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
)

const (
	// netnsRunDir is iproute2's NETNS_RUN_DIR, where "ip netns add" binds the
	// network namespaces. Use the /run canonical path, not the /var/run
	// compatibility symlink.
	netnsRunDir = "/run/netns"
)

func New() resource.Driver {
	t := &T{}
	return t
}

// Provisioned returns NotApplicable: this driver has nothing to provision.
func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	return provisioned.NotApplicable, nil
}

// pluginFile returns the path of the plugin binary of that name, or "" when
// none is installed.
//
// The name is the type of the cni configuration, and a binary it names is run
// as root: one naming a path rather than a file of the plugin directories is
// none.
func (t *T) pluginFile(plugin string) string {
	if !isFileName(plugin) {
		return ""
	}
	candidates := []string{
		t.CNIPlugins,
		"/usr/lib/cni",
		"/usr/libexec/cni",
	}
	for _, s := range candidates {
		bin := filepath.Join(s, plugin)
		if file.Exists(bin) {
			return bin
		}
	}
	return ""
}

// NetNSPath returns the value of the CNI_NETNS env var of cni commands
func (t *T) NetNSPath(ctx context.Context) (string, error) {
	if t.NetNS != "" {
		return t.getResourceNSPathCtx(ctx)
	} else {
		return t.getObjectNSPIDFile()
	}
}

// getCNINetNS returns the value of the CNI_NETNS env var of cni commands
func (t *T) getCNINetNSCtx(ctx context.Context) (string, error) {
	if t.NetNS != "" {
		return t.getResourceNSPathCtx(ctx)
	} else {
		return t.getObjectNSPIDFile()
	}
}

// getCNIContainerID returns the value of the CNI_CONTAINERID env var of cni commands
func (t *T) getCNIContainerID(ctx context.Context) (string, error) {
	if t.NetNS != "" {
		return t.getResourceNSPID(ctx)
	} else {
		return t.getObjectNSPID()
	}
}

func (t *T) objectNSPID() string {
	return t.ObjectID.String()
}

func (t *T) objectNSPIDFile() string {
	return filepath.Join(netnsRunDir, t.objectNSPID())
}

func (t *T) getObjectNSPID() (string, error) {
	return t.objectNSPID(), nil
}

func (t *T) getObjectNSPIDFile() (string, error) {
	return t.objectNSPIDFile(), nil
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

func (t *T) getResourceNSPID(ctx context.Context) (string, error) {
	if r := t.GetObjectDriver().ResourceByID(t.NetNS); r == nil {
		return "", fmt.Errorf("resource %s pointed by the netns keyword not found", t.NetNS)
	} else if i, ok := r.(resource.PIDer); !ok {
		return "", fmt.Errorf("resource %s pointed by the netns keyword does not expose a pid", t.NetNS)
	} else {
		return fmt.Sprint(i.PID(ctx)), nil
	}
}

func (t *T) getResourceNSPathCtx(ctx context.Context) (string, error) {
	if r := t.GetObjectDriver().ResourceByID(t.NetNS); r == nil {
		return "", fmt.Errorf("resource %s pointed by the netns keyword not found", t.NetNS)
	} else if o, ok := r.(resource.NetNSPather); ok {
		return o.NetNSPath(ctx)
	} else {
		return "", fmt.Errorf("resource %s pointed by the netns keyword does not expose a netns path", t.NetNS)
	}
}

func (t *T) getResourceNSPath(ctx context.Context) (string, error) {
	if r := t.GetObjectDriver().ResourceByID(t.NetNS); r == nil {
		return "", fmt.Errorf("resource %s pointed by the netns keyword not found", t.NetNS)
	} else if i, ok := r.(resource.NetNSPather); !ok {
		return "", fmt.Errorf("resource %s pointed by the netns keyword does not expose a netns path", t.NetNS)
	} else {
		return i.NetNSPath(ctx)
	}
}
func (t *T) getNS(ctx context.Context) (ns.NetNS, error) {
	if path, err := t.NetNSPath(ctx); err != nil {
		return nil, err
	} else if path == "" {
		return nil, nil
	} else {
		return ns.GetNS(path)
	}
}

func (t *T) getNSCtx(ctx context.Context) (ns.NetNS, error) {
	if path, err := t.getCNINetNSCtx(ctx); err != nil {
		return nil, err
	} else if path == "" {
		return nil, nil
	} else {
		return ns.GetNS(path)
	}
}

func (t *T) hasNetNS() bool {
	if t.NetNS != "" {
		return true
	}
	h, err := netns.GetFromPath(t.objectNSPIDFile())
	if err != nil {
		return false
	}
	_ = h.Close()
	return true
}

func (t *T) addObjectNetNS() error {
	if t.NetNS != "" {
		// the container is expected to already have a netns. don't even care to log info.
		return nil
	}
	nsPID := t.objectNSPID()
	if t.hasNetNS() {
		t.Log().Infof("netns %s already added", nsPID)
		return nil
	}
	cmd := command.New(
		command.WithName("ip"),
		command.WithVarArgs("netns", "add", nsPID),
		command.WithLogger(t.Log()),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithCommandLogLevel(zerolog.InfoLevel),
	)
	return cmd.Run()
}

func (t *T) delObjectNetNS() error {
	if t.NetNS != "" {
		// the container is expected to already have a netns. don't even care to log info.
		return nil
	}
	nsPID := t.objectNSPID()
	if !t.hasNetNS() {
		t.Log().Infof("netns %s already deleted", nsPID)
		return nil
	}
	cmd := command.New(
		command.WithName("ip"),
		command.WithVarArgs("netns", "del", nsPID),
		command.WithLogger(t.Log()),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithCommandLogLevel(zerolog.InfoLevel),
	)
	return cmd.Run()
}

// StatusInfo implements resource.StatusInfoer
func (t *T) StatusInfo(ctx context.Context) map[string]interface{} {
	data := make(map[string]interface{})
	if ip, _, err := t.ipNet(ctx); (err == nil) && (len(ip) > 0) {
		data["ipaddr"] = ip.String()
	}
	data["publish"], data["expose"] = resip.PublishInfo(t.publishKey(), t.Publish, t.Expose)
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
	// Warn is an address up with its published ports not forwarded.
	if s := t.Status(ctx); s == status.Up || s == status.Warn {
		t.Log().Infof("already up")
		// The policy routing of an address set up by a former agent,
		// or lost, is set again: a start not setting it fails. So are
		// the published ports.
		if err := t.startSourceRoute(ctx); err != nil {
			return err
		}
		return t.startPublish(ctx)
	}
	if err := t.addObjectNetNS(); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.delObjectNetNS()
	})
	if err := t.start(ctx); err != nil {
		return err
	}
	if err := t.startSourceRoute(ctx); err != nil {
		return err
	}
	if err := t.startPublish(ctx); err != nil {
		return err
	}
	if err := resip.WaitDNSRecord(ctx, t.WaitDNS, t.ObjectDNSFQDN, t.DNS, t.startedIP(ctx), t.GetObject()); err != nil {
		return err
	}
	return nil
}

// publishKey is the key the forwardings of the published ports of the
// resource are recorded under on the node.
func (t *T) publishKey() network.PublishOwner {
	return resip.PublishOwner(t.Path, t.RID())
}

// startPublish forwards the published ports to the address the cni plugins
// gave the namespace.
func (t *T) startPublish(ctx context.Context) error {
	if len(t.Publish) == 0 {
		return nil
	}
	ip, ipnet, err := t.ipNetCtx(ctx)
	if err != nil {
		return err
	}
	if ip == nil {
		return fmt.Errorf("publish: no address of the network %s in the namespace", t.Network)
	}
	return resip.StartPublish(ctx, t.Log(), t.publishKey(), t.Publish, ip, ipnet)
}

func (t *T) Stop(ctx context.Context) error {
	// The forwardings go first, while the address they go to is still the
	// resource's, and whatever the state of the namespace.
	if err := resip.StopPublish(ctx, t.Log(), t.publishKey()); err != nil {
		return err
	}
	if t.Status(ctx) == status.Down && t.leftGuestDev(ctx) == "" {
		t.Log().Infof("already down")
		return nil
	}
	if err := t.stop(ctx); err != nil {
		return err
	}
	if err := t.delObjectNetNS(); err != nil {
		return err
	}
	// The reservation is released last: an address still configured in a
	// namespace this stop failed to clean is an address om must not hand to
	// another resource.
	return t.freeIP()
}

// ConfigError implements resource.ConfigErrorer: the cni configuration of the
// network not read, its name refused or its file gone, as the one of a
// network removed, when the namespace the address is set up in is not
// running. Its start reads that configuration before it sets anything up,
// and the address of a former start went with the namespace. A namespace
// running may hold one, which the subnet of the configuration not read does
// not tell.
func (t *T) ConfigError(ctx context.Context) error {
	_, err := t.netConf()
	if err == nil || t.nsRunning(ctx) {
		return nil
	}
	return err
}

// nsRunning says whether the namespace the address is set up in runs, and
// true when it can not tell. The namespace of the object runs while its file
// exists: it is looked for, not opened, every status.
func (t *T) nsRunning(ctx context.Context) bool {
	if t.NetNS == "" {
		_, err := os.Stat(t.objectNSPIDFile())
		return !errors.Is(err, os.ErrNotExist)
	}
	path, err := t.getResourceNSPathCtx(ctx)
	if err != nil {
		return true
	}
	return path != ""
}

func (t *T) Status(ctx context.Context) status.T {
	netConf, err := t.netConf()
	if err != nil {
		t.StatusLog().Warn("%s", err)
		return status.Undef
	}
	netns, err := t.getNSCtx(ctx)
	if err != nil {
		return status.Down
	}
	if netns == nil {
		return status.Down
	}
	dev, err := t.currentGuestDev(netConf.IPAM.Subnet, netns)
	if err != nil {
		t.StatusLog().Warn("%s", err)
		return status.Undef
	}
	if dev != "" {
		// A rule missing, as on an address set up by a former agent, is
		// said and set again by the next start, the status left as it is.
		if r, ok := t.sourceRoute(netns, dev); ok {
			if err := r.Check(netns); err != nil {
				t.StatusLog().Warn("%s", err)
			}
		}
		if len(t.Publish) > 0 {
			ip, _, _ := t.nsIPNet(netns)
			return resip.StatusPublish(t.StatusLog(), t.publishKey(), t.Publish, ip, status.Up)
		}
		return status.Up
	}
	if left := t.leftGuestDevIn(netns); left != "" {
		t.StatusLog().Warn("%s holds no address of the network %s", left, t.Network)
	}
	return status.Down
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(ctx context.Context) string {
	var s string
	if ip, ipnet, _ := t.ipNet(ctx); ipnet != nil {
		ones, _ := ipnet.Mask.Size()
		s = fmt.Sprintf("%s %s/%d in %s", t.Network, ip, ones, t.NetNS)
	} else {
		s = fmt.Sprintf("%s in %s", t.Network, t.NetNS)
	}
	return s
}

func (t *T) LinkTo() string {
	return t.NetNS
}

func (t *T) ipNet(ctx context.Context) (net.IP, *net.IPNet, error) {
	var (
		ipnet *net.IPNet
		netip net.IP
	)
	netns, err := t.getNS(ctx)
	if err != nil {
		return netip, ipnet, err
	}
	return t.nsIPNet(netns)
}

func (t *T) ipNetCtx(ctx context.Context) (net.IP, *net.IPNet, error) {
	var (
		ipnet *net.IPNet
		netip net.IP
	)
	netns, err := t.getNSCtx(ctx)
	if err != nil {
		return netip, ipnet, err
	}
	return t.nsIPNet(netns)
}

// startedIP returns the address of the resource in the network namespace,
// nil when it can not tell.
func (t *T) startedIP(ctx context.Context) net.IP {
	netns, err := t.getNS(ctx)
	if err != nil || netns == nil {
		return nil
	}
	ip, _, err := t.nsIPNet(netns)
	if err != nil {
		return nil
	}
	return ip
}

func (t *T) nsIPNet(netns ns.NetNS) (net.IP, *net.IPNet, error) {
	var (
		ipnet *net.IPNet
		ip    net.IP
	)
	if netns == nil {
		return ip, ipnet, nil
	}
	netConf, err := t.netConf()
	if err != nil {
		return ip, ipnet, err
	}
	_, ref, err := net.ParseCIDR(netConf.IPAM.Subnet)
	if err != nil {
		return ip, ipnet, err
	}
	if err := netns.Do(func(_ ns.NetNS) error {
		ifaces, err := net.Interfaces()
		if err != nil {
			return err
		}
		for _, iface := range ifaces {
			if t.NSDev != "" && iface.Name == t.NSDev {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				return err
			}
			if len(addrs) == 0 {
				continue
			}
			for _, addr := range addrs {
				candidateIP, candidateIPNet, err := net.ParseCIDR(addr.String())
				if err != nil {
					return err
				}
				if ref.Contains(candidateIP) {
					ip = candidateIP
					ipnet = candidateIPNet
					return nil
				}
			}

		}
		return nil
	}); err != nil {
		return ip, ipnet, err
	}
	return ip, ipnet, nil
}

func (t *T) netConfFile() string {
	return filepath.Join(t.CNIConfig, t.Network+".conf")
}

// checkNetwork refuses a network keyword naming a path rather than a network.
//
// The keyword is the namespace administrator's to set, and names the cni
// configuration read, whose type names the plugin run as root: it has to stay
// a file of the cni configuration directory.
func (t *T) checkNetwork() error {
	if !isFileName(t.Network) {
		return fmt.Errorf("invalid network %q: a network is named, not a path", t.Network)
	}
	return nil
}

func (t *T) netConfBytes() ([]byte, error) {
	if err := t.checkNetwork(); err != nil {
		return nil, err
	}
	s := t.netConfFile()
	return os.ReadFile(s)
}

// isFileName reports whether s is the name of a file in a directory, and not a
// path leading elsewhere.
func isFileName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\`)
}

type (
	NetConf struct {
		Type string
		IPAM IPAM
	}
	IPAM struct {
		Subnet string
	}
)

func (t *T) netConf() (NetConf, error) {
	data := NetConf{}
	b, err := t.netConfBytes()
	if err != nil {
		return data, err
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return data, err
	}
	return data, nil
}

func (t *T) stop(ctx context.Context) error {
	if ctx == nil {
		// TODO: introduce t.StopTimeout and use context.WithTimeout ?
		ctx = context.Background()
	}
	netConf, err := t.netConf()
	if err != nil {
		return err
	}
	netns, err := t.getNS(ctx)
	if err != nil {
		return err
	}

	containerID, err := t.getCNIContainerID(ctx)
	if err != nil {
		return err
	}

	dev, err := t.currentGuestDev(netConf.IPAM.Subnet, netns)
	if err != nil {
		return err
	}
	if dev == "" {
		// The card of the start lost its address: delete it by its name.
		dev = t.leftGuestDevIn(netns)
	} else if r, ok := t.sourceRoute(netns, dev); ok {
		if err := r.Remove(netns, t.Log()); err != nil {
			t.Log().Warnf("remove the policy routing of %s: %s", r.Addr.IP, err)
		}
	}
	if err := t.cniDel(netConf, netns.Path(), containerID, dev); err != nil {
		return err
	}
	t.forgetGuestDev()
	return nil
}

// cniDel deletes the card dev of the netns at netnsPath, by the cni plugin
// of the network.
func (t *T) cniDel(netConf NetConf, netnsPath, containerID, dev string) error {
	plugin := t.pluginFile(netConf.Type)
	if plugin == "" {
		return fmt.Errorf("plugin %s not found", netConf.Type)
	}
	bin := plugin
	env := []string{
		"CNI_COMMAND=DEL",
		fmt.Sprintf("CNI_CONTAINERID=%s", containerID),
		fmt.Sprintf("CNI_NETNS=%s", netnsPath),
		fmt.Sprintf("CNI_IFNAME=%s", dev),
		fmt.Sprintf("CNI_PATH=%s", filepath.Dir(plugin)),
	}

	cmd := command.New(
		command.WithName(bin),
		command.WithEnv(env),
		command.WithLogger(t.Log()),
		command.WithBufferedStdout(),
		command.WithBufferedStderr(),
	)

	reserved, err := t.allocatedIP()
	if err != nil {
		return err
	}

	// {"name": "noop-test", "cniVersion": "0.3.1", ...}
	stdinData, err := t.netConfBytesFor(reserved)
	if err != nil {
		return err
	}
	cmd.Cmd().Stdin = bytes.NewReader(stdinData)
	t.Log().
		Attr("input", string(stdinData)).
		Infof("%s %s <%s", strings.Join(env, " "), bin, t.netConfFile())
	err = cmd.Run()
	if outB := cmd.Stdout(); len(outB) > 0 {
		var resp response
		if err := json.Unmarshal(outB, &resp); err == nil && resp.Code != 0 {
			err = fmt.Errorf("cni error code %d: %s", resp.Code, resp.Msg)
			t.Log().Errorf("%s", err)
			return err
		} else {
			t.Log().Infof(string(outB))
		}
	}
	if errB := cmd.Stderr(); len(errB) > 0 {
		t.Log().Infof(string(errB))
	}
	if err != nil {
		return err
	}
	return nil
}

func (t *T) start(ctx context.Context) error {
	netConf, err := t.netConf()
	if err != nil {
		return err
	}
	plugin := t.pluginFile(netConf.Type)
	if plugin == "" {
		return fmt.Errorf("plugin %s not found", netConf.Type)
	}
	bin := t.pluginFile(netConf.Type)

	cniNetNS, err := t.NetNSPath(ctx)
	if err != nil {
		return err
	}

	containerID, err := t.getCNIContainerID(ctx)
	if err != nil {
		return err
	}

	// The card of a former start, its address lost, is deleted to be added
	// again: one card per address, its name kept for the apps. Left in
	// place, a second card would hold the address, and the replies would
	// leave by the one the requests do not come in by.
	dev := ""
	if netns, err := ns.GetNS(cniNetNS); err == nil {
		dev = t.leftGuestDevIn(netns)
		_ = netns.Close()
	}
	if dev != "" {
		t.Log().Infof("delete the card %s of a former start, holding no address", dev)
		if err := t.cniDel(netConf, cniNetNS, containerID, dev); err != nil {
			return err
		}
	} else if dev, err = t.newGuestDev(cniNetNS); err != nil {
		return err
	}

	env := []string{
		"CNI_COMMAND=ADD",
		fmt.Sprintf("CNI_CONTAINERID=%s", containerID),
		fmt.Sprintf("CNI_NETNS=%s", cniNetNS),
		fmt.Sprintf("CNI_IFNAME=%s", dev),
		fmt.Sprintf("CNI_PATH=%s", filepath.Dir(plugin)),
	}

	ip, err := t.allocateIP(ctx)
	if err != nil {
		return err
	}
	if ip != nil {
		// A start that fails past this point rolls back, and the address goes
		// with it. Without this an object whose start failed holds an address
		// while it is down, and deleting it without a stop leaves a
		// reservation nothing will ever release.
		actionrollback.Register(ctx, func(ctx context.Context) error {
			return t.freeIP()
		})
	}

	// {"name": "noop-test", "cniVersion": "0.3.1", ...}
	stdinData, err := t.netConfBytesFor(ip)
	if err != nil {
		return err
	}
	stdinData = t.keepHeldRoutes(cniNetNS, stdinData)
	var outB []byte
	run := func() error {
		var errB []byte
		cmd := command.New(
			command.WithName(bin),
			command.WithEnv(env),
			command.WithLogger(t.Log()),
			command.WithBufferedStdout(),
			command.WithBufferedStderr(),
		)
		t.Log().
			Attr("input", string(stdinData)).
			Infof("%s %s <%s", strings.Join(env, " "), bin, t.netConfFile())

		cmd.Cmd().Stdin = bytes.NewReader(stdinData)
		err := cmd.Run()
		outB = cmd.Stdout()
		errB = cmd.Stderr()

		if len(outB) > 0 {
			t.Log().Infof(string(outB))
		}
		if len(errB) > 0 {
			t.Log().Infof(string(errB))
		}

		var resp response
		if err := json.Unmarshal(outB, &resp); err != nil {
			return err
		}
		if resp.Code == 0 {
			return nil
		}
		return fmt.Errorf("cni error code %d msg %s: %w", resp.Code, resp.Msg, err)
	}

	if err := run(); err != nil {
		t.Log().Errorf("%s", err)
		return err
	}
	// A start failing past this point removes the card the plugin added.
	actionrollback.Register(ctx, func(ctx context.Context) error {
		// Don't use start context to stop (it may be already deadlined)
		return t.stop(nil)
	})
	if err := t.recordGuestDev(dev); err != nil {
		t.Log().Warnf("record the card name %s: %s", dev, err)
	}
	// A restart reusing the address puts it on a new card, with a new mac:
	// the neighbors learn it now, rather than send to the mac of the card
	// the restart removed until their cache entry expires.
	return t.announce(cniNetNS, dev, addResultIPs(outB, dev))
}

// announce sends the gratuitous arp and the unsolicited neighbor
// advertisements of the addresses the plugin set on dev, in the network
// namespace at nsPath.
func (t *T) announce(nsPath, dev string, ips []net.IP) error {
	if len(ips) == 0 {
		return nil
	}
	netns, err := ns.GetNS(nsPath)
	if err != nil {
		return fmt.Errorf("announce %v: %w", ips, err)
	}
	defer func() { _ = netns.Close() }()
	return resip.Announce{
		Log:      t.Log(),
		Dev:      dev,
		IPs:      ips,
		Count:    resip.AnnounceCount,
		Interval: resip.AnnounceInterval,
		In: func(f func() error) error {
			return netns.Do(func(_ ns.NetNS) error {
				return f()
			})
		},
	}.Send()
}

// addResultIPs returns the addresses a CNI ADD result names on dev, the card
// the plugin added in the container, CNI_IFNAME: the "ips" list since the
// 0.3.0 spec, the "ip4" and "ip6" sections before. An address of the "ips"
// list naming, by its index in "interfaces", another card, as the veth end
// on the host or a second card of a chained plugin, is on another link and
// is not announced over dev. One naming no card is on dev, as the addresses
// of the results before. A result not read names none.
func addResultIPs(b []byte, dev string) []net.IP {
	var result struct {
		Interfaces []struct {
			Name string `json:"name"`
		} `json:"interfaces"`
		IPs []struct {
			Address   string `json:"address"`
			Interface *int   `json:"interface"`
		} `json:"ips"`
		IP4 *struct {
			IP string `json:"ip"`
		} `json:"ip4"`
		IP6 *struct {
			IP string `json:"ip"`
		} `json:"ip6"`
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return nil
	}
	cidrs := make([]string, 0, len(result.IPs)+2)
	for _, e := range result.IPs {
		if i := e.Interface; i != nil && (*i < 0 || *i >= len(result.Interfaces) || result.Interfaces[*i].Name != dev) {
			continue
		}
		cidrs = append(cidrs, e.Address)
	}
	if result.IP4 != nil {
		cidrs = append(cidrs, result.IP4.IP)
	}
	if result.IP6 != nil {
		cidrs = append(cidrs, result.IP6.IP)
	}
	ips := make([]net.IP, 0, len(cidrs))
	for _, cidr := range cidrs {
		if ip, _, err := net.ParseCIDR(cidr); err == nil {
			ips = append(ips, ip)
		}
	}
	return ips
}

// keepHeldRoutes removes from the plugin configuration the routes the
// network namespace holds already: see dropHeldRoutes. A namespace or a
// configuration that can not be read leaves the configuration as it is.
func (t *T) keepHeldRoutes(nsPath string, conf []byte) []byte {
	netns, err := ns.GetNS(nsPath)
	if err != nil {
		return conf
	}
	held, err := heldRoutesIn(netns)
	_ = netns.Close()
	if err != nil {
		t.Log().Warnf("read the routes of %s: %s", nsPath, err)
		return conf
	}
	b, dropped, err := dropHeldRoutes(conf, held)
	if err != nil {
		t.Log().Warnf("keep the routes of %s: %s", nsPath, err)
		return conf
	}
	if len(dropped) > 0 {
		t.Log().Infof("keep the routes the namespace has to %v", dropped)
	}
	return b
}

// guestDevFile is the file recording the name of the card the resource
// added in the netns, to find it again once its address is gone.
func (t *T) guestDevFile() string {
	return filepath.Join(t.VarDir(), "guest_dev")
}

func (t *T) recordGuestDev(dev string) error {
	if err := os.MkdirAll(t.VarDir(), 0700); err != nil {
		return err
	}
	return os.WriteFile(t.guestDevFile(), []byte(dev+"\n"), 0600)
}

func (t *T) forgetGuestDev() {
	if err := os.Remove(t.guestDevFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Log().Warnf("forget the card name: %s", err)
	}
}

func (t *T) recordedGuestDev() string {
	b, err := os.ReadFile(t.guestDevFile())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// leftGuestDev returns the name of the card the resource added in its netns
// and left without its address, "" when there is none.
func (t *T) leftGuestDev(ctx context.Context) string {
	netns, err := t.getNSCtx(ctx)
	if err != nil || netns == nil {
		return ""
	}
	return t.leftGuestDevIn(netns)
}

// leftGuestDevIn returns the name of the card the resource recorded adding
// in netns when it is there holding no global address: the card of the
// resource, its address lost. A card holding one is not it, but the card of
// another resource given the name in a new netns.
func (t *T) leftGuestDevIn(netns ns.NetNS) string {
	dev := t.recordedGuestDev()
	if dev == "" || netns == nil {
		return ""
	}
	left := false
	_ = netns.Do(func(_ ns.NetNS) error {
		iface, err := net.InterfaceByName(dev)
		if err != nil {
			return nil
		}
		addrs, err := iface.Addrs()
		if err != nil {
			return nil
		}
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.IsGlobalUnicast() {
				return nil
			}
		}
		left = true
		return nil
	})
	if !left {
		return ""
	}
	return dev
}

func getInterfaceAndAddr(ref *net.IPNet) (net.Interface, net.Addr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return net.Interface{}, nil, err
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			return net.Interface{}, nil, err
		}
		for _, addr := range addrs {
			ip := net.ParseIP(strings.Split(addr.String(), "/")[0])
			if ref.Contains(ip) {
				return iface, addr, nil
			}
		}
	}
	return net.Interface{}, nil, nil
}

func (t *T) currentGuestDev(cidr string, netns ns.NetNS) (string, error) {
	if netns == nil {
		return "", fmt.Errorf("can't get current guest dev from nil netns")
	}
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", err
	}
	var s string
	if err := netns.Do(func(_ ns.NetNS) error {
		if iface, _, err := getInterfaceAndAddr(ipNet); err != nil {
			return err
		} else {
			s = iface.Name
		}
		return nil
	}); err != nil {
		return "", err
	}
	return s, nil
}

func (t *T) newGuestDev(path string) (string, error) {
	if t.NSDev != "" {
		return t.NSDev, nil
	}
	devs, err := getLinkStringsIn(path)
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

func getLinkStringsIn(path string) ([]string, error) {
	l := make([]string, 0)
	buff, err := linkListIn(path)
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

func linkListIn(path string) (string, error) {
	args := []string{"nsenter", "--net=" + path, "ip", "link", "list"}
	cmd := command.New(
		command.WithName(args[0]),
		command.WithArgs(args[1:]),
		command.WithBufferedStdout(),
	)
	err := cmd.Run()
	return string(cmd.Stdout()), err
}
