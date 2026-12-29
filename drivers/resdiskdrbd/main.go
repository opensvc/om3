//go:build linux

package resdiskdrbd

import (
	"bytes"
	"context"
	// Necessary to use go:embed
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clusterlock"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/vpath"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/drivers/resdisk"
	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/drbd"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/sizeconv"
	"github.com/opensvc/om3/v3/util/udevadm"
)

type (
	T struct {
		resdisk.T
		Path     naming.Path `json:"path"`
		Nodes    []string    `json:"nodes"`
		Res      string      `json:"res"`
		Disk     string      `json:"disk"`
		MaxPeers int         `json:"max_peers"`
		Addr     string      `json:"addr"`
		Port     int         `json:"port"`
		Network  string      `json:"network"`
		Template string      `json:"template"`

		// MaxDelay is how long the replica of a node may miss writes
		// before it breaches its recovery point objective.
		MaxDelay *time.Duration `json:"max_delay"`

		// late is the record of the lateness of the replica of this node,
		// lateSources the peers there now having the writes it misses, and
		// latePeers the peers missing the writes of this node, as read by
		// the last status evaluation, nil when it could not.
		late        *lateRecord
		lateSources []string
		latePeers   []string
	}
	DRBDDriver interface {
		Adjust(context.Context) error
		Attach(context.Context) error
		ConfigurePeerMultiPrimary(ctx context.Context, peer string, enabled bool) error
		Connect(context.Context, string) error
		ConnStates(context.Context) (drbd.CStateM, error)
		ConnState(context.Context, string) (string, error)
		CreateMD(context.Context, int) error
		Disconnect(context.Context) error
		DiskStates(context.Context) ([]string, error)
		Down(context.Context) error
		HasMD(context.Context) (bool, error)
		IsDefined(context.Context) (bool, error)
		Primary(context.Context) error
		PrimaryForce(context.Context) error
		Role(context.Context) (string, error)
		Secondary(context.Context) error
		Up(context.Context) error
		WipeMD(context.Context) error
		WaitIsDefined(ctx context.Context, timeout time.Duration, target bool) error
		WaitCState(ctx context.Context, nodeID string, timeout time.Duration, candidates ...string) (string, error)
		WaitConnectingOrConnected(ctx context.Context, nodeID string) (string, error)
		StartConnections(context.Context, ...string) error
		Show(ctx context.Context) (drbd.DrbdShow, error)
		Status(ctx context.Context) (drbd.Status, error)
	}
	DRBDDriverResizer interface {
		Resize(context.Context) error
	}

	// ResTemplateData represents template data for a resource configuration, it is exported (public)
	// to help template designers to use it.
	//
	// It defines the available fields that template designers can use.
	// Example usage in a template:
	//     resource {{.Name}} {
	//        {{range $node := .Nodes}}
	//        on {{$node.Name}} {
	//            device    {{$node.Device}};
	//            disk      {{$node.Disk}};
	//            meta-disk internal;
	//            address   {{$node.Addr}};
	//            node-id   {{$node.NodeId}};
	//        }
	//        {{end}}
	//        connection-mesh {
	//            hosts{{range $node := .Nodes}} {{$node.Name}}{{end}};
	//        }
	//        net {
	//            rr-conflict retry-connect;
	//        }
	//    }
	ResTemplateData struct {
		Name  string
		Nodes []NodeTemplateData
	}

	// NodeTemplateData represents a structure to hold template data for individual nodes,
	// including their name, address, device, and disk information.
	// It is exported (public) to help template designers to use it.
	NodeTemplateData struct {
		Name   string
		Addr   string
		Device string
		Disk   string
		NodeId int
	}
)

var (
	// waitConnectedTimeout defines the maximum duration to wait for a connection
	// state change to connected before timing out.
	waitConnectedTimeout = time.Second * 20

	waitUpToDateInterval    = time.Second
	waitUpToDateLogInterval = 5 * time.Second

	waitDiskStatesDelay   = time.Second * 1
	waitDiskStatesTimeout = time.Second * 20

	MaxNodes = 32

	//go:embed text/template/res9
	resTemplateTextV9 string

	//go:embed text/template/res8
	resTemplateTextV8 string

	drbdCfgPath = naming.Path{Name: "drbd", Namespace: naming.NsSys, Kind: naming.KindCfg}
)

func New() resource.Driver {
	t := &T{}
	return t
}

func (t *T) Name() string {
	if t.Path.Namespace != naming.NsRoot {
		return fmt.Sprintf(
			"%s.%s.%s",
			strings.ToLower(t.Path.Namespace),
			strings.Split(t.Path.Name, ".")[0],
			strings.ReplaceAll(t.RID(), "#", "."),
		)
	} else {
		return fmt.Sprintf(
			"%s.%s",
			strings.Split(t.Path.Name, ".")[0],
			strings.ReplaceAll(t.RID(), "#", "."),
		)
	}
}

func (t *T) Info(_ context.Context) (resource.InfoKeys, error) {
	m := resource.InfoKeys{
		{Key: "res", Value: t.Res},
	}
	return m, nil
}

func (t *T) Connect(ctx context.Context, nodeID string) error {
	return t.drbd(ctx).Connect(ctx, nodeID)
}

func (t *T) Down(ctx context.Context) error {
	dev := t.drbd(ctx)
	if err := dev.Down(ctx); err != nil {
		return err
	}
	// flush devtree caches
	return nil
}

// Up function brings up the DRBD device and waits until its state is stable and
// not in a diskless configuration.
func (t *T) Up(ctx context.Context) error {
	if err := t.checkDisk(ctx); err != nil {
		return err
	}
	dev := t.drbd(ctx)
	if err := dev.Up(ctx); err != nil {
		return err
	}
	if err := t.waitForNonLocalDiskless(ctx, dev); err != nil {
		return err
	}
	// The device is exposed by the link udev makes.
	udevadm.Settle()
	// flush devtree caches
	return nil
}

func (t *T) GoSecondary(ctx context.Context) error {
	dev := t.drbd(ctx)
	role, err := dev.Role(ctx)
	if err != nil {
		return err
	}
	if role == "Secondary" {
		return nil
	}
	if err := dev.Secondary(ctx); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return dev.Primary(ctx)
	})
	return nil
}

func (t *T) isConfigured() bool {
	cf := drbd.ResConfigFile(t.Res)
	return file.Exists(cf)
}

func (t *T) StopStandby(ctx context.Context) error {
	if !t.isConfigured() {
		t.Log().Infof("skip: resource not configured")
		return nil
	}
	dev := t.drbd(ctx)
	if ok, err := dev.IsDefined(ctx); err != nil {
		return err
	} else if !ok {
		t.Log().Infof("skip: resource not defined (for this host)")
		return nil
	}
	if err := dev.StartConnections(ctx); err != nil {
		return fmt.Errorf("start connection: %s", err)
	}
	return t.GoSecondary(ctx)
}

func (t *T) StartStandby(ctx context.Context) error {
	dev := t.drbd(ctx)
	if err := t.prepareUp(ctx, dev); err != nil {
		return err
	}
	if err := dev.StartConnections(ctx); err != nil {
		return fmt.Errorf("start connection: %s", err)
	}
	role, err := dev.Role(ctx)
	if err != nil {
		return err
	}
	if role == "Primary" {
		return nil
	}
	return dev.Secondary(ctx)
}

// LatePeers implements resource.LatePeerser, as read by the last status
// evaluation.
func (t *T) LatePeers(context.Context) []string {
	return t.latePeers
}

// StartBlocker implements resource.StartBlockerer: a disk not up to date
// refuses a promotion. A resync from a peer up to date lifts it, but on a
// disk the node does not have.
func (t *T) StartBlocker(ctx context.Context) *resource.StartBlocker {
	if !t.isConfigured() {
		return nil
	}
	dev := t.drbd(ctx)
	if ok, err := dev.IsDefined(ctx); err != nil || !ok {
		return nil
	}
	st, err := dev.Status(ctx)
	if err != nil {
		// A disk whose state is unknown is not known to start: no resync
		// is known to lift it either.
		return &resource.StartBlocker{
			Reason: fmt.Sprintf("drbd %s state unknown: %s", t.Res, err),
		}
	}
	if st.Role == "Primary" {
		return nil
	}
	if st.IsUpToDate() {
		// A replica cut from its primary reads its disk up to date, and
		// drbd promotes it without the writes it misses. The resync from
		// the peer having them lifts it.
		if reason := t.lateReason(st); reason != "" {
			return &resource.StartBlocker{Reason: reason, Resync: true}
		}
		return nil
	}
	diskless := false
	for _, d := range st.Devices {
		if d.DiskState == "Diskless" {
			diskless = true
		}
	}
	return &resource.StartBlocker{
		Reason: fmt.Sprintf("drbd %s disk %s (peers: %s)", t.Res, st.DiskStates(), st.Peers()),
		Resync: !diskless,
	}
}

func (t *T) Start(ctx context.Context) error {
	if !t.isConfigured() {
		t.Log().Infof("skip: resource not configured")
		return nil
	}
	dev := t.drbd(ctx)
	if err := t.prepareUp(ctx, dev); err != nil {
		return err
	}
	if err := dev.StartConnections(ctx); err != nil {
		return fmt.Errorf("start connection: %s", err)
	}
	role, err := dev.Role(ctx)
	if err != nil {
		return err
	}
	if role == "Primary" {
		return nil
	}
	if err := t.waitUpToDate(ctx, dev); err != nil {
		return err
	}
	if err := t.waitNotLate(ctx, dev); err != nil {
		return err
	}
	if err := dev.Primary(ctx); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return dev.Secondary(ctx)
	})
	return nil
}

// waitUpToDate waits for the local disk to hold the latest data before it is
// promoted, a promotion refusing a disk Outdated or Inconsistent. A disk left
// behind while its peer ran, as the one of a node a switch moves the object
// to, is brought up to date by a resync from a peer, which the connection
// started by the start begins: the promotion waits for it to end, rather than
// fail the moment the connection is made.
//
// The peers have waitConnectedTimeout to connect and to be found holding the
// latest data, the resync then the time the start has left, its progress
// logged. A disk no peer can bring up to date fails the start saying why.
func (t *T) waitUpToDate(ctx context.Context, dev DRBDDriver) error {
	st, err := dev.Status(ctx)
	if err != nil {
		return err
	}
	if st.IsUpToDate() {
		return nil
	}
	t.Log().Infof("drbd %s local disk %s: wait for the resync from a peer before promoting", t.Res, st.DiskStates())
	// One waitConnectedTimeout for the peers to connect and for one of them
	// to be found up to date, not one for each.
	begin := time.Now()
	noSourceSince := begin
	if err := t.waitPeersConnected(ctx); err != nil {
		t.Log().Warnf("drbd %s wait for peers connected: %s", t.Res, err)
	}
	var lastLog time.Time
	for {
		st, err := dev.Status(ctx)
		if err != nil {
			return err
		}
		if st.IsUpToDate() {
			t.Log().Infof("drbd %s local disk %s after %s", t.Res, st.DiskStates(), time.Since(begin).Round(time.Second))
			return nil
		}
		if st.HasUpToDatePeer() {
			noSourceSince = time.Time{}
		} else if noSourceSince.IsZero() {
			noSourceSince = time.Now()
		} else if time.Since(noSourceSince) >= waitConnectedTimeout {
			return fmt.Errorf("drbd %s local disk %s, no connected peer holds up to date data to resync from (peers: %s)",
				t.Res, st.DiskStates(), st.Peers())
		}
		if time.Since(lastLog) >= waitUpToDateLogInterval {
			t.Log().Infof("drbd %s local disk %s, %d KiB out of sync (peers: %s)", t.Res, st.DiskStates(), st.OutOfSync(), st.Peers())
			lastLog = time.Now()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("drbd %s local disk %s, resync not done after %s, %d KiB out of sync (peers: %s)",
				t.Res, st.DiskStates(), time.Since(begin).Round(time.Second), st.OutOfSync(), st.Peers())
		case <-time.After(waitUpToDateInterval):
		}
	}
}

func (t *T) Stop(ctx context.Context) error {
	if !t.isConfigured() {
		t.Log().Infof("skip: resource not configured")
		return nil
	}
	dev := t.drbd(ctx)
	if ok, err := dev.IsDefined(ctx); err != nil {
		return err
	} else if !ok {
		t.Log().Infof("skip: resource not defined (for this host)")
		return nil
	}
	return t.Down(ctx)
}

func (t *T) Shutdown(ctx context.Context) error {
	if !t.isConfigured() {
		t.Log().Infof("skip: resource not configured")
		return nil
	}
	dev := t.drbd(ctx)
	if ok, err := dev.IsDefined(ctx); err != nil {
		return err
	} else if !ok {
		t.Log().Infof("skip: resource not defined (for this host)")
		return nil
	}
	// Take the resource down without a forced detach, as the stop does. A
	// forced detach aborts the I/O in flight, and the kernel panicked when
	// the backing device completed that I/O later (see drbd.T.Down).
	return t.Down(ctx)
}

func (t *T) removeHolders(ctx context.Context) error {
	for _, dev := range t.ExposedDevices(ctx) {
		if err := dev.RemoveHolders(ctx); err != nil {
			return nil
		}
	}
	return nil
}

func (t *T) StatusInfo(context.Context) map[string]any {
	return map[string]any{
		"res": t.Res,
	}
}

func (t *T) Status(ctx context.Context) status.T {
	t.latePeers = nil
	dev := t.drbd(ctx)
	isDefined, err := dev.IsDefined(ctx)
	if err != nil {
		t.StatusLog().Error("defined: %s", err)
		return status.Undef
	}
	if !isDefined {
		if t.isConfigured() {
			t.evalLate(ctx, nil)
		} else if err := t.saveLate(nil); err != nil {
			t.StatusLog().Error("late record: %s", err)
		}
		return status.Down
	}
	role, err := dev.Role(ctx)
	if err != nil {
		t.StatusLog().Error("role: %s", err)
		return status.Undef
	}
	t.StatusLog().Info("%s", role)

	states, err := dev.DiskStates(ctx)
	if err != nil {
		t.StatusLog().Error("dstates: %s", err)
		return status.Undef
	}
	st, statusErr := dev.Status(ctx)
	if statusErr == nil {
		t.latePeers = latePeers(st)
		t.evalLate(ctx, &st)
	}
	switch states[0] {
	case "Diskless", "DUnknown", "Unconfigured":
		return status.Down
	}

	if statusErr != nil {
		t.StatusLog().Error("status: %s", statusErr)
	} else {
		for _, s := range statusWarnings(t.Res, st) {
			t.StatusLog().Warn("%s", s)
		}
	}

	switch role {
	case "Primary":
		return status.Up
	case "Secondary":
		return status.Standby
	default:
		t.StatusLog().Warn("unexpected drbd resource %s role: %s", t.Res, role)
		return status.Warn
	}
}

// statusWarnings says which disks do not hold the latest data. The local disk
// of a secondary first: a start can not promote it before a resync from a
// peer ends, as on a standby whose initial sync, begun by the provision, still
// runs, the instance then being no failover target yet. The disks of the
// peers then, by peer name.
func statusWarnings(res string, st drbd.Status) []string {
	var l []string
	if st.Role != "Primary" && !st.IsUpToDate() {
		if st.HasUpToDatePeer() {
			l = append(l, fmt.Sprintf("drbd %s local disk %s, not promotable before the resync ends: %d KiB out of sync (peers: %s)",
				res, st.DiskStates(), st.OutOfSync(), st.Peers()))
		} else {
			l = append(l, fmt.Sprintf("drbd %s local disk %s, not promotable: no connected peer holds up to date data to resync from (peers: %s)",
				res, st.DiskStates(), st.Peers()))
		}
	}
	for _, c := range st.Connections {
		// A connection retrying, as to a peer down, says nothing its peer
		// disk DUnknown does not. A connection given up, as after a
		// handshake refused, leaves the replication broken for good while
		// both sides read up to date: the side stuck behind would be
		// promoted with stale data.
		switch c.ConnectionState {
		case drbd.ConnStateConnected, drbd.ConnStateConnecting:
		case drbd.ConnStateStandAlone:
			l = append(l, fmt.Sprintf("drbd %s peer %s connection %s, not trying to reconnect", res, c.Name, c.ConnectionState))
		default:
			l = append(l, fmt.Sprintf("drbd %s peer %s connection %s", res, c.Name, c.ConnectionState))
		}
		for _, pd := range c.PeerDevices {
			if pd.PeerDiskState != drbd.DiskStateUpToDate {
				l = append(l, fmt.Sprintf("drbd %s peer %s volume %d disk %s", res, c.Name, pd.Volume, pd.PeerDiskState))
			}
		}
	}
	return l
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return t.Res
}

// UnprovisionStop is a noop to avoid calling the normal Stop before unprovision
func (t *T) UnprovisionStop(ctx context.Context, leader bool) error {
	if !leader {
		t.Log().Debugf("stop for unprovision leader")
		return t.Stop(ctx)
	}
	t.Log().Tracef("bypass stop for unprovision leader")
	return nil
}

// ProvisionStart is a noop to avoid calling the normal Start after provision
func (t *T) ProvisionStart(_ context.Context) error {
	return nil
}

// getDRBDAllocations reserves a minor and a port on each node, for a while,
// whose id is also what a peer accepts a configuration file with. The end of
// that while is told by the clock of the node, which is the one refusing an
// allocation expired: this node may have another time.
func (t *T) getDRBDAllocations(ctx context.Context, nodes []string) (map[string]api.DRBDAllocation, error) {
	c, err := client.New()
	if err != nil {
		return nil, err
	}
	return allocate(nodes, func(nodename string, use drbd.HostUse) (api.DRBDAllocation, error) {
		params := api.GetNodeDRBDAllocationParams{}
		if len(use.Minors) > 0 {
			params.ExcludeMinor = &use.Minors
		}
		if len(use.Ports) > 0 {
			params.ExcludePort = &use.Ports
		}
		resp, err := c.GetNodeDRBDAllocationWithResponse(ctx, nodename, &params)
		switch {
		case err != nil:
			return api.DRBDAllocation{}, err
		case resp.StatusCode() == 500:
			return api.DRBDAllocation{}, fmt.Errorf("get node %s drbd allocations: %s", nodename, resp.JSON500)
		case resp.StatusCode() == 200:
			return *resp.JSON200, nil
		default:
			return api.DRBDAllocation{}, fmt.Errorf("get node %s drbd allocations: unexpected status code %d", nodename, resp.StatusCode())
		}
	})
}

// allocate returns the allocation get asks each node for. A node allocates what
// its own configuration leaves free, and the one of a peer may name it in a
// resource it no longer has the configuration of, unprovisioned there or lost
// with the node, with a minor or a port it then allocates again: drbdadm would
// refuse the whole configuration of that peer. Such a node is asked again, for
// others than the ones the peers say it uses.
func allocate(nodes []string, get func(string, drbd.HostUse) (api.DRBDAllocation, error)) (map[string]api.DRBDAllocation, error) {
	allocations := make(map[string]api.DRBDAllocation)
	uses := make(map[string]drbd.HostUse)
	for _, nodename := range nodes {
		allocation, err := get(nodename, drbd.HostUse{})
		if err != nil {
			return nil, err
		}
		allocations[nodename] = allocation
		if allocation.Peers == nil {
			// The agent of the node does not say.
			continue
		}
		for _, peer := range *allocation.Peers {
			use := uses[peer.Node]
			use.Minors = append(use.Minors, peer.Minors...)
			use.Ports = append(use.Ports, peer.Ports...)
			uses[peer.Node] = use
		}
	}
	for _, nodename := range nodes {
		use := uses[nodename]
		isUsed := func(a api.DRBDAllocation) bool {
			return slices.Contains(use.Minors, a.Minor) || slices.Contains(use.Ports, a.Port)
		}
		if !isUsed(allocations[nodename]) {
			continue
		}
		slices.Sort(use.Minors)
		slices.Sort(use.Ports)
		use.Minors, use.Ports = slices.Compact(use.Minors), slices.Compact(use.Ports)
		allocation, err := get(nodename, use)
		if err != nil {
			return nil, err
		}
		if isUsed(allocation) {
			return nil, fmt.Errorf("node %s allocates the drbd minor %d and port %d, one of which its peers have in the configuration of another resource of this node: upgrade its agent", nodename, allocation.Minor, allocation.Port)
		}
		allocations[nodename] = allocation
	}
	return allocations, nil
}

// diskDevpath returns the device the disk keyword names on a node: a path,
// as written, the device of that node, or the id of a resource of the
// service, the device it exposes on this node: another node names its own, if
// it is another, as it provisions: see correctDisk.
func (t *T) diskDevpath(ctx context.Context, s string) (string, error) {
	if !vpath.IsResourceRef(s) && !strings.HasPrefix(s, "{") {
		return s, nil
	}
	return vpath.Devpath(ctx, t.RID(), s, t.Path.Namespace, vpath.ResolverOf(t.GetObject()))
}

func (t *T) formatConfig(wr io.Writer, text string, data ResTemplateData) error {
	if text == "" {
		return fmt.Errorf("empty template")
	}
	templ, err := template.New("res").Parse(text)
	if err != nil {
		return err
	}
	return templ.Execute(wr, data)
}

func (t *T) getTemplateData(ctx context.Context, allocations map[string]api.DRBDAllocation) (ResTemplateData, error) {
	nodesData := make([]NodeTemplateData, 0)
	for nodeID, nodename := range t.Nodes {
		allocation, ok := allocations[nodename]
		if !ok {
			return ResTemplateData{}, fmt.Errorf("drbd allocation for node %s not found", nodename)
		}
		nodeData, err := t.nodeTemplateData(ctx, nodeID, nodename, allocation)
		if err != nil {
			return ResTemplateData{}, err
		}
		nodesData = append(nodesData, nodeData)
	}
	return ResTemplateData{Name: t.Res, Nodes: nodesData}, nil
}

// nodeTemplateData returns what the on section of the node in the
// configuration of the resource says: its device of the minor it allocated,
// its disk, its address and port, and its node-id.
func (t *T) nodeTemplateData(ctx context.Context, nodeID int, nodename string, allocation api.DRBDAllocation) (NodeTemplateData, error) {
	var (
		disk, addr, addrDrbd string

		port int
	)
	obj := t.GetObject().(object.Configurer)
	dev := fmt.Sprintf("/dev/drbd%d", allocation.Minor)
	if s, err := obj.Config().EvalAs(key.T{Section: t.RID(), Option: "disk"}, nodename); err != nil {
		return NodeTemplateData{}, err
	} else if disk, err = t.diskDevpath(ctx, s.(string)); err != nil {
		return NodeTemplateData{}, fmt.Errorf("disk of node %s: %w", nodename, err)
	}
	if s, err := obj.Config().EvalAs(key.T{Section: t.RID(), Option: "addr"}, nodename); (err != nil) || (s == "") {
		if ip, err := t.getNodeIP(nodename); err != nil {
			return NodeTemplateData{}, err
		} else {
			addr = ip.String()
		}
	} else {
		addr = s.(string)
	}
	if i, err := obj.Config().EvalAs(key.T{Section: t.RID(), Option: "port"}, nodename); err != nil {
		// EvalAs will error because the port kw has no default
		port = allocation.Port
	} else {
		port = i.(int)
	}
	ip := net.ParseIP(addr)
	if ip.To4() == nil {
		addrDrbd = fmt.Sprintf("ipv6 [%s]:%d", ip, port)
	} else {
		addrDrbd = fmt.Sprintf("ipv4 %s:%d", ip, port)
	}
	return NodeTemplateData{
		Name:   nodename,
		Addr:   addrDrbd,
		Disk:   disk,
		Device: dev,
		NodeId: nodeID,
	}, nil
}

func (t *T) getTemplateText() (string, error) {
	if t.Template == "" {
		if capabilities.Has("drivers.resource.disk.drbd.mesh") {
			return resTemplateTextV9, nil
		} else {
			return resTemplateTextV8, nil
		}
	}
	t.Log().Infof("creating resource configuration from the %s %s template", drbdCfgPath, t.Template)
	if drbdCfg, err := object.NewCfg(drbdCfgPath, object.WithVolatile(true)); err != nil {
		return "", fmt.Errorf("retrieve template object %s: %w", drbdCfg, err)
	} else if !drbdCfg.HasKey(t.Template) {
		return "", fmt.Errorf("missing template object %s key %s", drbdCfg, t.Template)
	} else if b, err := drbdCfg.DecodeKey(t.Template); err != nil {
		return "", fmt.Errorf("decode template object %s key %s: %w", drbdCfgPath, t.Template, err)
	} else {
		return string(b), nil
	}
}

func (t *T) getNodeIP(nodename string) (net.IP, error) {
	if t.Network != "" {
		return t.getNodeIPWithNetwork(nodename)
	} else {
		return t.getNodeIPWithGetAddrInfo(nodename)
	}
}

func (t *T) getNodeIPWithNetwork(nodename string) (net.IP, error) {
	node, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return nil, err
	}
	nws := network.Networks(node)
	for _, nw := range nws {
		if nw.Name() != t.Network {
			continue
		}
		if !network.Usable(nw, t.Path.Namespace) {
			return nil, fmt.Errorf("network %s: %s %w %s", t.Network, nw.Path(), network.ErrNotShared, t.Path.Namespace)
		}
		// A network giving the nodes no subnet of their own, as a lan
		// whose addresses belong to the cluster, has no address of the
		// node to send the drbd traffic to: one carved out of its range
		// would be held by no one, or by another.
		i, ok := nw.(network.NodeAddresser)
		if !ok {
			return nil, fmt.Errorf("network %s is a %s network, which gives the nodes no address of their own: use a routed_bridge network, or set addr", t.Network, nw.Type())
		}
		return i.NodeAddr(nodename)
	}
	return nil, fmt.Errorf("node %s ip not found on network %s", nodename, t.Network)
}

func (t *T) getNodeIPWithGetAddrInfo(nodename string) (net.IP, error) {
	ips, err := net.LookupIP(nodename)
	if err != nil {
		return nil, err
	}
	n := len(ips)
	switch n {
	case 0:
		return nil, fmt.Errorf("name %s is unresolvable", nodename)
	case 1:
		// ok
	default:
		t.Log().Tracef("name %s is resolvables to %d address. Using the first.", nodename, n)
	}
	return ips[0], nil

}

// lockResWait bounds the wait for the cluster lock of a resource, which a
// node making it, or joining it, holds the while.
var lockResWait = 2 * time.Minute

// lockRes takes the cluster lock of the resource res, which serializes, across
// the nodes, the reading of its members and the writing of its
// configuration: two nodes joining at once would take the same node-id, and a
// leader would make again a resource a peer holds. It returns a context ending
// with its lease, and what releases it. A variable for the tests.
var lockRes = func(ctx context.Context, res, holder string) (context.Context, func(), error) {
	lock, err := clusterlock.Acquire(ctx, "drbd/"+res, clusterlock.Options{Holder: holder, Wait: lockResWait})
	if err != nil {
		return nil, nil, fmt.Errorf("drbd %s: cluster lock: %w", res, err)
	}
	lockCtx, cancel := lock.WithDeadline(ctx)
	return lockCtx, func() {
		cancel()
		// A release that fails leaves the lock to its lease.
		_ = lock.Release(context.Background())
	}, nil
}

// lockHolder says who holds the lock of the resource, for a listing.
func (t *T) lockHolder() string {
	return hostname.Hostname() + " " + t.Path.String() + " " + t.RID()
}

func (t *T) fetchConfigFromNode(ctx context.Context, nodename string) ([]byte, error) {
	c, err := client.New()
	if err != nil {
		return nil, err
	}
	params := api.GetNodeDRBDConfigParams{
		Name: t.Res,
	}
	resp, err := c.GetNodeDRBDConfigWithResponse(ctx, nodename, &params)
	if err != nil {
		return nil, err
	} else if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("unexpected get node drbd config status code %s", resp.Status())
	}
	return resp.JSON200.Data, nil
}

func (t *T) fetchConfig(ctx context.Context) error {
	cf := drbd.ResConfigFile(t.Res)
	if file.Exists(cf) {
		t.Log().Infof("%s already exists", cf)
		return nil
	}
	for _, nodename := range t.Nodes {
		b, err := t.fetchConfigFromNode(ctx, nodename)
		if err != nil {
			continue
		}
		err = drbd.InstallConfig(t.Res, b)
		if err != nil {
			return err
		}
		return nil
	}
	return fmt.Errorf("failed to fetch %s, tried node %s", cf, t.Nodes)
}

func (t *T) writeConfig(ctx context.Context) error {
	var templateText string
	cf := drbd.ResConfigFile(t.Res)
	if file.Exists(cf) {
		t.Log().Infof("%s already exists", cf)
		return nil
	}
	allocations, err := t.getDRBDAllocations(ctx, t.Nodes)
	if err != nil {
		return err
	}
	templateData, err := t.getTemplateData(ctx, allocations)
	if err != nil {
		return err
	}

	templateText, err = t.getTemplateText()
	if err != nil {
		return fmt.Errorf("get template text: %w", err)
	}

	var buff bytes.Buffer
	if err := t.formatConfig(&buff, templateText, templateData); err != nil {
		return err
	}
	// The max-peers every member makes its metadata with, said for the
	// nodes joining later to make theirs the same: see drbd.ResMaxPeers.
	b := drbd.ResWithMaxPeers(buff.Bytes(), t.maxPeers())
	if err := drbd.InstallConfig(t.Res, b); err != nil {
		return err
	}
	if err := t.sendConfig(ctx, b, allocations); err != nil {
		return err
	}
	return nil
}

func (t *T) sendConfig(ctx context.Context, b []byte, allocations map[string]api.DRBDAllocation) error {
	for _, nodename := range t.Nodes {
		var allocationID uuid.UUID
		if nodename == hostname.Hostname() {
			continue
		}
		if a, ok := allocations[nodename]; ok {
			allocationID = a.ID
		} else {
			return fmt.Errorf("allocation id for node %s not found", nodename)
		}
		if err := t.sendConfigToNode(ctx, nodename, allocationID, b); err != nil {
			return err
		}
	}
	return nil
}

func (t *T) sendConfigToNode(ctx context.Context, nodename string, allocationID uuid.UUID, b []byte) error {
	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.PostNodeDRBDConfigParams{
		Name: t.Res,
	}
	body := api.PostNodeDRBDConfigRequest{
		AllocationID: allocationID,
		Data:         b,
	}
	resp, err := c.PostNodeDRBDConfigWithResponse(ctx, nodename, &params, body)
	if err != nil {
		return err
	}
	switch resp.StatusCode() {
	case 200:
		return nil
	case 400:
		return fmt.Errorf("%s", resp.JSON400)
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 409:
		return fmt.Errorf("%s", resp.JSON409)
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	default:
		return fmt.Errorf("unexpected status code: %s", resp.Status())
	}
}

// connectPeers establishes connections to all peer nodes except the current host and logs the connection attempts or errors.
func (t *T) connectPeers(ctx context.Context, nodeIDs ...string) error {
	var peerNodeID string
	data, err := t.drbd(ctx).Show(ctx)
	if err != nil {
		return fmt.Errorf("drbd %s show: %w", t.Res, err)
	}
	localNodeID := fmt.Sprintf("%d", data.ThisHost.NodeID)
	var errs error
	for _, c := range data.Connections {
		peerNodeID = fmt.Sprintf("%d", c.PeerNodeID)
		if c.Cstate == drbd.ConnStateConnected {
			continue
		}
		if len(nodeIDs) == 0 || slices.Contains(nodeIDs, peerNodeID) {
			peerNode := c.Net.Name
			t.Log().Infof("resource %s connecting peer %s to localhost with node-id %s", t.Res, peerNode, localNodeID)
			if err := t.connectPeer(ctx, peerNode, localNodeID); err != nil {
				errs = errors.Join(errs, fmt.Errorf("connect peer %s to localhost node-id %s: %w", peerNode, peerNodeID, err))
			}
		}
	}
	return errs
}

// waitPeerInSync waits, before a live move, for the peer to hold all the writes
// of this node: the guest goes on there on the replica of the peer. This node is
// the one writing, so its own drbd tells, with no status of the peer to trust.
//
// A peer cut has waitConnectedTimeout to come back, and a resync the time the
// move has left. A connection given up, as in a split brain, does not come back
// alone. The move can not be forced: the guest would find other data under it.
//
// A peer connected and up to date may still have blocks that differ, found by a
// verify, which only a new connection resyncs.
func (t *T) waitPeerInSync(ctx context.Context, dev DRBDDriver, peer string) error {
	var lastLog time.Time
	idleSince := time.Now()
	for {
		st, err := dev.Status(ctx)
		if err != nil {
			return err
		}
		c := st.Connection(peer)
		isUpToDate := c != nil && c.IsInSync()
		if isUpToDate && c.OutOfSync() == 0 {
			return nil
		}
		reason := fmt.Sprintf("the replica of %s does not hold the writes of this node (peers: %s)", peer, st.Peers())
		if isUpToDate {
			reason = fmt.Sprintf("the replica of %s differs from the one of this node by %d KiB (peers: %s)", peer, c.OutOfSync(), st.Peers())
		}
		if c == nil || c.ConnectionState == drbd.ConnStateStandAlone {
			return fmt.Errorf("%s, and is not connected to receive them", reason)
		}
		if c.IsResyncing() {
			idleSince = time.Now()
		} else if time.Since(idleSince) >= waitConnectedTimeout {
			err := fmt.Errorf("%s, and no resync began in %s", reason, waitConnectedTimeout)
			if isUpToDate {
				err = fmt.Errorf("%w: run drbdadm disconnect %s:%s, then drbdadm connect %s:%s, to resync it", err, t.Res, peer, t.Res, peer)
			}
			return err
		}
		if time.Since(lastLog) >= waitUpToDateLogInterval {
			t.Log().Infof("drbd %s: %s: wait for the resync before the move, %d KiB out of sync", t.Res, reason, st.OutOfSync())
			lastLog = time.Now()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", reason, ctx.Err())
		case <-time.After(waitUpToDateInterval):
		}
	}
}

// PreMove prepares the peer connection and promotes it to primary for multi-primary mode during resource operations.
func (t *T) PreMove(ctx context.Context, peer string) error {
	if err := t.waitPeerInSync(ctx, t.drbd(ctx), peer); err != nil {
		return fmt.Errorf("drbd %s: %w", t.Res, err)
	}
	t.Log().Infof("enabling multi-primary mode on peer connection %s:%s", t.Res, peer)
	if err := t.drbd(ctx).ConfigurePeerMultiPrimary(ctx, peer, true); err != nil {
		return fmt.Errorf("enable multi-primary mode on peer connection %s:%s: %w", t.Res, peer, err)
	}
	t.Log().Infof("promoting primary %s on peer %s", t.Res, peer)
	if err := t.primaryPeer(ctx, peer); err != nil {
		t.Log().Warnf("promote primary %s on peer %s: %s", t.Res, peer, err)
		t.Log().Infof("rollback: disabling multi-primary mode on peer connection %s:%s", t.Res, peer)
		if err := t.drbd(ctx).ConfigurePeerMultiPrimary(ctx, peer, false); err != nil {
			t.Log().Warnf("rollback: disable multi-primary mode on peer connection %s:%s: %s", t.Res, peer, err)
		}
		return fmt.Errorf("promote primary %s on peer %s: %w", t.Res, peer, err)
	}
	return nil
}

// PreMoveRollback ensures a rollback of a pre-move operation, promoting peer as secondary and
// disabling multi-primary mode to the peer connection.
func (t *T) PreMoveRollback(ctx context.Context, peer string) error {
	t.Log().Infof("rollback promoting secondary %s on peer %s", t.Res, peer)
	if err := t.secondaryPeer(ctx, peer); err != nil {
		return fmt.Errorf("promote secondary %s on peer %s: %s", t.Res, peer, err)
	}
	t.Log().Infof("rollback disabling multi-primary mode on the peer connection")
	if err := t.drbd(ctx).ConfigurePeerMultiPrimary(ctx, peer, false); err != nil {
		return fmt.Errorf("disable multi-primary mode on the peer connection %s:%s: %w", t.Res, peer, err)
	}
	return nil
}

// PostMove moves the local res to secondary and disables the
// multiple primaries on the peer connection name.
func (t *T) PostMove(ctx context.Context, peer string) error {
	t.Log().Infof("promoting secondary %s on localhost", t.Res)
	r := t.drbd(ctx)
	if err := r.Secondary(ctx); err != nil {
		return fmt.Errorf("promote secondary %s on localhost: %w", t.Res, err)
	}

	t.Log().Infof("disabling multi-primary mode for peer connection %s:%s", t.Res, peer)
	if err := r.ConfigurePeerMultiPrimary(ctx, peer, false); err != nil {
		return fmt.Errorf("disable multi-primary mode for peer connection %s:%s: %w", t.Res, peer, err)
	}
	return nil
}

func (t *T) primaryPeer(ctx context.Context, nodename string) error {
	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.PostNodeDRBDPrimaryParams{
		Name: t.Res,
	}
	resp, err := c.PostNodeDRBDPrimaryWithResponse(ctx, nodename, &params)
	if err != nil {
		return err
	}
	switch resp.StatusCode() {
	case 204:
		return nil
	case 400:
		return fmt.Errorf("%s", resp.JSON400)
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 404:
		return fmt.Errorf("%s", resp.Status())
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	default:
		return fmt.Errorf("unexpected status code: %s", resp.Status())
	}
}

func (t *T) secondaryPeer(ctx context.Context, nodename string) error {
	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.PostNodeDRBDSecondaryParams{
		Name: t.Res,
	}
	resp, err := c.PostNodeDRBDSecondaryWithResponse(ctx, nodename, &params)
	if err != nil {
		return err
	}
	switch resp.StatusCode() {
	case 204:
		return nil
	case 400:
		return fmt.Errorf("%s", resp.JSON400)
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 404:
		return nil
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	default:
		return fmt.Errorf("unexpected status code: %s", resp.Status())
	}
}

func (t *T) connectPeer(ctx context.Context, nodename, peerNodeID string) error {
	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.PostNodeDRBDConnectParams{
		Name:   t.Res,
		NodeId: &peerNodeID,
	}
	resp, err := c.PostNodeDRBDConnectWithResponse(ctx, nodename, &params)
	if err != nil {
		return err
	}
	switch resp.StatusCode() {
	case 204:
		return nil
	case 400:
		return fmt.Errorf("%s", resp.JSON400)
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 404:
		return nil
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	default:
		return fmt.Errorf("unexpected status code: %s", resp.Status())
	}
}

// ProvisionAsFollower makes the resource on this node from the configuration
// of a peer, adding this node to it when it is not a member yet, as a node
// added to the volume: see join.
func (t *T) ProvisionAsFollower(ctx context.Context) error {
	resource.RegisterProvisionUndo(ctx, t, func(ctx context.Context) error {
		return t.UnprovisionAsFollower(ctx)
	})
	if err := t.lockedJoin(ctx, nil); err != nil {
		return err
	}
	return t.provisionJoined(ctx)
}

// ProvisionAsLeader makes the resource, its configuration written for every
// node, the data of this node made primary. A resource a peer holds already,
// as when this node, added to the volume, sorts first, is joined instead: made
// again, its configuration would replace the one of the members, and the
// empty disk of this node be made primary over their data.
func (t *T) ProvisionAsLeader(ctx context.Context) error {
	lockCtx, unlock, err := lockRes(ctx, t.Res, t.lockHolder())
	if err != nil {
		return err
	}
	if !file.Exists(drbd.ResConfigFile(t.Res)) {
		if peer, b := t.peerConfig(lockCtx); b != nil {
			t.Log().Infof("drbd %s is a resource of node %s already: join it", t.Res, peer)
			resource.RegisterProvisionUndo(ctx, t, func(ctx context.Context) error {
				return t.UnprovisionAsFollower(ctx)
			})
			err := t.lockedJoin(lockCtx, b)
			unlock()
			if err != nil {
				return err
			}
			return t.provisionJoined(ctx)
		}
	}
	resource.RegisterProvisionUndo(ctx, t, func(ctx context.Context) error {
		return t.UnprovisionAsLeader(ctx)
	})
	if err = t.writeConfig(lockCtx); err == nil {
		// The file may be one found there.
		err = t.correctDisk(lockCtx)
	}
	unlock()
	if err != nil {
		return err
	}
	if err := t.provisionCommon(ctx); err != nil {
		return err
	}
	if err := t.drbd(ctx).PrimaryForce(ctx); err != nil {
		return err
	}
	return t.drbd(ctx).StartConnections(ctx)
}

// peerConfig returns the configuration of the resource a peer holds, and the
// peer, nil when none does: a peer whose instance says the resource is
// provisioned there. A configuration a peer keeps of a provision that failed,
// which the leader could not take back, is not a resource to join: the leader
// makes it again.
func (t *T) peerConfig(ctx context.Context) (string, []byte) {
	c, err := client.New()
	if err != nil {
		return "", nil
	}
	for _, nodename := range t.Nodes {
		if nodename == hostname.Hostname() || !t.provisionedOn(ctx, c, nodename) {
			continue
		}
		if b, err := t.fetchConfigFromNode(ctx, nodename); err == nil && len(b) > 0 {
			return nodename, b
		}
	}
	return "", nil
}

// provisionedOn says whether the instance of the object on the node says the
// resource is provisioned there.
func (t *T) provisionedOn(ctx context.Context, c *client.T, nodename string) bool {
	resp, err := c.GetInstanceWithResponse(ctx, nodename, t.Path.Namespace, t.Path.Kind, t.Path.Name)
	if err != nil || resp.JSON200 == nil || resp.JSON200.Data.Status == nil {
		return false
	}
	rstat, ok := resp.JSON200.Data.Status.Resources[t.RID()]
	return ok && rstat.IsProvisioned.State == provisioned.True
}

// lockedJoin installs the configuration of the resource, b, or the one of a
// peer when nil, and adds this node to it when it is not a member: see join.
// The cluster lock of the resource is taken unless ctx holds it.
func (t *T) lockedJoin(ctx context.Context, b []byte) error {
	if b == nil {
		lockCtx, unlock, err := lockRes(ctx, t.Res, t.lockHolder())
		if err != nil {
			return err
		}
		defer unlock()
		ctx = lockCtx
		if err := t.fetchConfig(ctx); err != nil {
			return err
		}
	} else if err := drbd.InstallConfig(t.Res, b); err != nil {
		return err
	}
	if err := t.join(ctx); err != nil {
		return err
	}
	return t.correctDisk(ctx)
}

// onSectionText is the on section of a member joining a resource, as the
// default template writes it.
const onSectionText = `    on {{.Name}} {
        device    {{.Device}};
        disk      {{.Disk}};
        meta-disk internal;
        address   {{.Addr}};
        node-id   {{.NodeId}};
    }

`

// join adds this node to the configuration of the resource when it is not a
// member, as v2 did: the least node-id the members do not hold, the minor and
// the port this node allocates, its section and its name in the mesh. The
// members receive the configuration and adjust their resource, which then
// connects to this node: its metadata, made new, resyncs from them.
//
// The members keep their node-ids, the slots of their peers in their
// metadata: the configuration is not made again from the template, which
// numbers the nodes in their order. A configuration made from a template of
// the cluster, which om does not know the shape of, is not extended.
func (t *T) join(ctx context.Context) error {
	cf := drbd.ResConfigFile(t.Res)
	b, err := os.ReadFile(cf)
	if err != nil {
		return err
	}
	me := hostname.Hostname()
	others := slices.DeleteFunc(drbd.ResHosts(b), func(s string) bool { return s == me })
	maxPeers, ok := drbd.ResMaxPeers(b)
	if !ok {
		// A resource made before om said it: its members made their
		// metadata for the nodes it was made for, the ones other than
		// this node.
		maxPeers = t.maxPeers()
		if t.MaxPeers == 0 {
			maxPeers = maxPeersFor(len(others))
		}
	}
	if drbd.ResHasHost(b, me) {
		if !ok {
			return drbd.InstallConfig(t.Res, drbd.ResWithMaxPeers(b, maxPeers))
		}
		return nil
	}
	if len(others)+1 > maxPeers+1 {
		return fmt.Errorf("drbd %s: the metadata of the members has %d peer slots, all taken by %s: node %s can not join", t.Res, maxPeers, strings.Join(others, " "), me)
	}
	if t.Template != "" {
		return fmt.Errorf("drbd %s: the configuration has no section of node %s, and one made from the template %s is not extended by om: add the node to it", t.Res, me, t.Template)
	}
	members := drbd.ResHosts(b)
	allocations, err := t.getDRBDAllocations(ctx, append(slices.Clone(members), me))
	if err != nil {
		return err
	}
	nodeData, err := t.nodeTemplateData(ctx, drbd.ResNextNodeID(b), me, allocations[me])
	if err != nil {
		return err
	}
	var section strings.Builder
	if templ, err := template.New("on").Parse(onSectionText); err != nil {
		return err
	} else if err := templ.Execute(&section, nodeData); err != nil {
		return err
	}
	nb, err := drbd.ResAddHost(b, me, section.String())
	if err != nil {
		return fmt.Errorf("drbd %s: add node %s: %w", t.Res, me, err)
	}
	nb = drbd.ResWithMaxPeers(nb, maxPeers)
	t.Log().Infof("drbd %s: join the members %s as node-id %d", t.Res, strings.Join(members, " "), nodeData.NodeId)
	if err := drbd.InstallConfig(t.Res, nb); err != nil {
		return err
	}
	for _, nodename := range members {
		if nodename == me {
			continue
		}
		if err := t.sendConfigToNode(ctx, nodename, allocations[nodename].ID, nb); err != nil {
			return fmt.Errorf("drbd %s: send the configuration naming node %s to %s: %w", t.Res, me, nodename, err)
		}
	}
	return nil
}

// provisionJoined makes the metadata of the resource, brings it up and
// connects it to the members, which resync it.
func (t *T) provisionJoined(ctx context.Context) error {
	if err := t.provisionCommon(ctx); err != nil {
		return err
	}
	if err := t.drbd(ctx).StartConnections(ctx); err != nil {
		return err
	}
	if err := t.waitPeersConnected(ctx); err != nil {
		t.Log().Warnf("drbd %s wait for peer connected: %s", t.Res, err)
		t.Log().Infof("drbd %s try reconnect peers", t.Res)
		if err := t.connectPeers(ctx); err != nil {
			return fmt.Errorf("drbd %s connect peers: %w", t.Res, err)
		}
		if err := t.waitPeersConnected(ctx); err != nil {
			return fmt.Errorf("drbd %s wait for peer connected failed after retry: %w", t.Res, err)
		}
	}
	return nil
}

func (t *T) provisionCommon(ctx context.Context) error {
	if err := t.CreateMD(ctx); err != nil {
		return err
	}
	dev := t.drbd(ctx)
	if isDefined, err := dev.IsDefined(ctx); err != nil {
		return err
	} else if !isDefined {
		if err := dev.Up(ctx); err != nil {
			return err
		}
		udevadm.Settle()
	}
	return nil
}

func (t *T) WipeMD(ctx context.Context) error {
	if v, err := t.drbd(ctx).HasMD(ctx); err != nil {
		return err
	} else if !v {
		t.Log().Infof("resource %s already has no metadata", t.Res)
		return nil
	}
	return t.drbd(ctx).WipeMD(ctx)
}

// wipeUndefinedMD wipes the metadata of a resource configured but not
// defined, as one a provision failed to bring up: drbdadm reads its backing
// device from the configuration file. Metadata left there would be adopted by
// the next resource made on the same extents, and handshake with generations
// its peers never had: metadata found and not wiped fails the unprovision,
// the configuration kept to wipe it again. Metadata that can not be read, as
// on a backing device gone, is no concern of the unprovision, which goes on.
// Neither is the metadata of another device than the disk of this node, as the
// configuration of the leader may name until this node corrected it.
func (t *T) wipeUndefinedMD(ctx context.Context) error {
	if !t.isConfigured() || !t.isDiskToWipe(ctx) {
		return nil
	}
	dev := t.drbd(ctx)
	has, err := dev.HasMD(ctx)
	if err != nil {
		t.Log().Warnf("read the metadata of the resource not defined: %s", err)
		return nil
	}
	if !has {
		return nil
	}
	if err := dev.WipeMD(ctx); err != nil {
		return fmt.Errorf("wipe the metadata of the resource not defined: %w", err)
	}
	return nil
}

func (t *T) maxPeers() int {
	return t.maxPeersOf(len(t.Nodes))
}

// maxPeersFor returns the max-peers a resource of nNodes nodes is made with,
// max_peers unset.
func maxPeersFor(nNodes int) int {
	return (&T{}).maxPeersOf(nNodes)
}

func (t *T) maxPeersOf(nNodes int) int {
	v := t.MaxPeers

	// minValue could be nNodes-1, but we want to add a slot to allow a server
	// swap.
	minValue := nNodes
	if minValue < 1 {
		minValue = 1
	}
	maxValue := MaxNodes - 1
	if v == 0 {
		v = (nNodes * 2) - 1
	}
	if v < minValue {
		v = minValue
	}
	if v > maxValue {
		v = maxValue
	}
	return v
}

// CreateMD makes the metadata of the resource, with the max-peers of its
// members when its configuration says it, as a node joining reads it.
func (t *T) CreateMD(ctx context.Context) error {
	if v, err := t.drbd(ctx).HasMD(ctx); err != nil {
		return err
	} else if v {
		t.Log().Infof("resource %s already has metadata", t.Res)
		return nil
	}
	b, _ := os.ReadFile(drbd.ResConfigFile(t.Res))
	return t.drbd(ctx).CreateMD(ctx, t.mdMaxPeers(b))
}

// mdMaxPeers returns the max-peers of the metadata of the resource whose
// configuration is b: the one the configuration says, which the members
// were made with, else the one of the keywords.
func (t *T) mdMaxPeers(b []byte) int {
	if v, ok := drbd.ResMaxPeers(b); ok {
		return v
	}
	return t.maxPeers()
}

// resizePeers returns the peers a resize of the resource whose
// configuration is b counts the bitmaps of: the max-peers of its metadata,
// or the one of the keywords when larger, as after a node added. A count
// too large asks a little more room than needed, one too small leaves the
// device short.
func (t *T) resizePeers(b []byte) int64 {
	return int64(max(t.mdMaxPeers(b), t.maxPeers()))
}

func (t *T) deleteConfig() error {
	cf := drbd.ResConfigFile(t.Res)
	err := os.Remove(cf)
	if os.IsNotExist(err) {
		t.Log().Infof("%s already deleted", cf)
		return nil
	} else if err != nil {
		return err
	} else {
		t.Log().Infof("deleted %s", cf)
		return nil
	}
}

func (t *T) UnprovisionAsLeader(ctx context.Context) error {
	if err := t.unprovisionCommon(ctx); err != nil {
		return err
	}
	t.takeBackConfigs(ctx)
	return nil
}

// takeBackConfigs asks the peers to remove the configuration file the
// provision of the leader sent them. A peer whose resource never
// provisioned, as when the provision failed before reaching it, has nothing
// to unprovision, so nothing else removes it there. A peer whose resource is
// provisioned or up keeps its file and says so. The unprovision of the
// leader does not fail on a peer it can not reach: what is left there is a
// file the next provision overwrites.
func (t *T) takeBackConfigs(ctx context.Context) {
	c, err := client.New()
	if err != nil {
		t.Log().Warnf("take back the drbd configuration from the peers: %s", err)
		return
	}
	params := api.DeleteNodeDRBDConfigParams{
		Name: t.Res,
		Path: t.Path.String(),
		Rid:  t.RID(),
	}
	for _, nodename := range t.Nodes {
		if nodename == hostname.Hostname() {
			continue
		}
		resp, err := c.DeleteNodeDRBDConfigWithResponse(ctx, nodename, &params)
		switch {
		case err != nil:
			t.Log().Warnf("take back the drbd configuration from %s: %s", nodename, err)
		case resp.StatusCode() == 200:
			t.Log().Debugf("%s has no drbd configuration of %s left", nodename, t.Res)
		case resp.StatusCode() == 409 && resp.JSON409 != nil:
			t.Log().Infof("%s keeps its drbd configuration: %s", nodename, resp.JSON409.Detail)
		default:
			t.Log().Warnf("take back the drbd configuration from %s: unexpected status %s", nodename, resp.Status())
		}
	}
}

func (t *T) UnprovisionAsFollower(ctx context.Context) error {
	return t.unprovisionCommon(ctx)
}

func (t *T) unprovisionCommon(ctx context.Context) error {
	dev := t.drbd(ctx)
	isDefined, err := dev.IsDefined(ctx)
	if err != nil {
		return err
	}
	if isDefined {
		// Take the resource down without a forced detach. While a process
		// holds the device, the kernel refuses the down and the unprovision
		// fails: it keeps the metadata and the configuration, so a next
		// unprovision can try again. A forced detach made the kernel panic
		// when a udev probe still read a device that an undone provision
		// had just brought up (see drbd.T.Down).
		if err := t.Down(ctx); err != nil {
			return err
		}
		if err := dev.WaitIsDefined(ctx, 5*time.Second, false); err != nil {
			return err
		}
		if err := t.WipeMD(ctx); err != nil {
			return err
		}
	} else {
		t.Log().Infof("resource already not defined")
		if err := t.wipeUndefinedMD(ctx); err != nil {
			return err
		}
	}
	if err := t.deleteConfig(); err != nil {
		return err
	}
	return nil
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	if !t.isConfigured() {
		return provisioned.False, nil
	}
	// A resource holding a disk state has metadata, and asking drbdadm to
	// dump it would answer wrongly: dump-md cannot open the backing device of
	// a live resource, and says "No valid meta data found" on its way out,
	// exiting 0. Reading that as unprovisioned hides the resource from
	// anything looking up which resource exposes a device, for as long as it
	// is in use.
	if states, err := t.drbd(ctx).DiskStates(ctx); err == nil {
		for _, state := range states {
			switch state {
			case "", "Diskless", "Unconfigured", "DUnknown":
			default:
				return provisioned.True, nil
			}
		}
	}
	hasMD, err := t.drbd(ctx).HasMD(ctx)
	if err != nil {
		t.Log().Tracef("drbd res is not configured")
		return provisioned.Undef, err
	}
	if !hasMD {
		t.Log().Tracef("drbd disk has no metadata")
		return provisioned.False, nil
	}
	return provisioned.True, nil
}

// ResizeIsReplicated implements resource.ResizeIsReplicated.
//
// A drbd resource offers what its smallest replica holds, so it can only be
// grown once every node has grown the device behind it.
func (t *T) ResizeIsReplicated() bool {
	return true
}

// ResizeSpansBelow implements resource.ResizeSpansBelow.
//
// A drbd resource takes up the device it was given, keeping a cut of it for
// its metadata: it is not told a size, it is told to look again.
func (t *T) ResizeSpansBelow() bool {
	return true
}

// CurrentSize implements resource.Sizer.
//
// It is the size of the replicated device, which is less than the device
// behind it: drbd keeps its metadata there.
func (t *T) CurrentSize(ctx context.Context) (int64, error) {
	devs := t.ExposedDevices(ctx)
	if len(devs) == 0 {
		return 0, fmt.Errorf("drbd resource %s exposes no device, so its size cannot be read", t.Res)
	}
	return devs[0].Size()
}

// ResizePlan implements resource.Resizer.
//
// What drbd asks of the device below is the size wanted plus room for its
// metadata: a dirty bitmap holding one bit per 4k of data for each peer it was
// given room for, and a superblock and an activity log on top of that.
//
// It is computed from the size asked for rather than measured as the gap
// between the device below and the replicated device. That gap is not the
// metadata while a resize is in flight: every node grows the device below
// first, and only then is the replicated device grown to match, so measuring
// then reads the growth itself as metadata and asks for it a second time.
// Asking for a little too much costs nothing. Asking for too little leaves the
// filesystem above short of what it was promised.
func (t *T) ResizePlan(ctx context.Context, to int64) (int64, error) {
	if _, ok := t.drbd(ctx).(DRBDDriverResizer); !ok {
		return 0, fmt.Errorf("this drbd driver cannot resize")
	}
	b, _ := os.ReadFile(drbd.ResConfigFile(t.Res))
	return drbdAsks(to, t.resizePeers(b)), nil
}

// ResizeHandsOut implements resource.ResizeHandsOuter.
//
// A drbd resource given a device of below hands out below less room for its
// metadata, as ResizePlan counts it: the largest size its plan asks no more
// than below for. drbd keeps less than that, so the replicated device holds a
// little more than this says, which is the side to err on: a size a resource
// hands out is a size the links above are asked to reach.
func (t *T) ResizeHandsOut(ctx context.Context) (func(below int64) int64, error) {
	if _, ok := t.drbd(ctx).(DRBDDriverResizer); !ok {
		return nil, fmt.Errorf("this drbd driver cannot resize")
	}
	b, _ := os.ReadFile(drbd.ResConfigFile(t.Res))
	peers := t.resizePeers(b)
	return func(below int64) int64 { return drbdHandsOut(below, peers) }, nil
}

// drbdAsks is the size of the device a drbd resource of peers peers asks for
// to hand out to: room for a superblock and an activity log, and a dirty
// bitmap of one bit per 4k of data for each peer.
func drbdAsks(to, peers int64) int64 {
	metadata := 4*1024*1024 + peers*to/32768
	// A block device holds whole sectors, so that is what it asks for.
	return sizeconv.RoundUp(to+metadata, 512)
}

// drbdHandsOut is the largest size a drbd resource of peers peers asks no more
// than below for: the inverse of drbdAsks, which grows with the size asked, so
// it is searched for rather than worked out through the roundings it adds.
func drbdHandsOut(below, peers int64) int64 {
	if below <= 0 || drbdAsks(0, peers) > below {
		return 0
	}
	lo, hi := int64(0), below
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if drbdAsks(mid, peers) <= below {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// Resize implements resource.Resizer.
//
// The device behind drbd has to have been grown on every node first: a replica
// can only offer what the smallest of them holds.
func (t *T) Resize(ctx context.Context, _ int64) error {
	dev, ok := t.drbd(ctx).(DRBDDriverResizer)
	if !ok {
		return fmt.Errorf("this drbd driver cannot resize")
	}
	return dev.Resize(ctx)
}

// ExposedDevices returns the devices of the resource by their name in
// /dev/drbd/by-res, the same on every node, while the resource is up: each node
// gives the resource the /dev/drbdN it has free, and what records one, as the
// definition of a guest the nodes share, opens the drbd of another object on
// the next node.
func (t *T) ExposedDevices(ctx context.Context) device.L {
	l := make(device.L, 0)
	dump, err := drbd.GetConfig()
	if err != nil {
		return l
	}
	r, ok := dump.GetResource(t.Res)
	if !ok {
		return l
	}
	host, ok := r.GetHost(hostname.Hostname())
	if !ok {
		return l
	}
	for _, volume := range host.Volumes {
		l = append(l, device.New(drbd.StablePath(t.Res, volume.Name, volume.Device.Path)))
	}
	return l
}

func (t *T) SubDevices(ctx context.Context) device.L {
	l := make(device.L, 0)
	dump, err := drbd.GetConfig()
	if err != nil {
		return l
	}
	r, ok := dump.GetResource(t.Res)
	if !ok {
		return l
	}
	host, ok := r.GetHost(hostname.Hostname())
	if !ok {
		return l
	}
	for _, volume := range host.Volumes {
		l = append(l, device.New(volume.Disk))
	}
	return l
}

func (t *T) ReservableDevices(ctx context.Context) device.L {
	return t.SubDevices(ctx)
}

func (t *T) ClaimedDevices(ctx context.Context) device.L {
	return t.SubDevices(ctx)
}

func (t *T) connectAndWaitConnectingOrConnected(ctx context.Context, nodeID string) (string, error) {
	if err := t.Connect(ctx, nodeID); err != nil {
		return "", fmt.Errorf("drbd resource %s node-id %s: connect: %w", t.Res, nodeID, err)
	}
	if err := t.connectPeers(ctx, nodeID); err != nil {
		t.Log().Warnf("drbd resource %s node-id %s: connect peers: %s", t.Res, nodeID, err)
	}
	return t.drbd(ctx).WaitConnectingOrConnected(ctx, nodeID)
}

func (t *T) prepareUp(ctx context.Context, dev DRBDDriver) error {
	if ok, err := dev.IsDefined(ctx); err != nil {
		return err
	} else if !ok {
		if err := t.Up(ctx); err != nil {
			return err
		}
	}
	if err := t.waitForNonLocalDiskless(ctx, dev); err != nil {
		return err
	}
	return nil
}

// waitPeersConnected ensures all the DRBD resource peer connections transition
// to the "Connected" state, attempting reconnection if in "StandAlone".
func (t *T) waitPeersConnected(ctx context.Context) error {
	t.Log().Infof("drbd %s wait for peer cstate Connected", t.Res)
	dev := t.drbd(ctx)
	states, err := dev.ConnStates(ctx)
	if err != nil {
		return err
	}
	errC := make(chan error, len(states))
	for nodeID, state := range states {
		if state == drbd.ConnStateConnected {
			t.Log().Infof("drbd %s node-id %s is in Connected state", t.Res, nodeID)
			errC <- nil
			continue
		}
		go func(c chan error) {
			if err := t.waitConnected(ctx, nodeID); err != nil {
				c <- fmt.Errorf("node-id %s: %w", nodeID, err)
			} else {
				t.Log().Infof("drbd %s node-id %s is in Connected state", t.Res, nodeID)
				c <- nil
			}
		}(errC)
	}
	for range states {
		err = errors.Join(<-errC)
	}
	return err
}

// waitConnected ensures the DRBD resource transitions to the "Connected" state,
// attempting reconnection if in "StandAlone".
func (t *T) waitConnected(ctx context.Context, nodeID string) error {
	dev := t.drbd(ctx)
	state, err := dev.WaitCState(ctx, nodeID, waitConnectedTimeout, drbd.ConnStateStandAlone, drbd.ConnStateConnected)
	if err != nil {
		return err
	} else if state == drbd.ConnStateConnected {
		return nil
	}

	// state is StandAlone
	t.Log().Infof("drbd %s node-id %s is in StandAlone state, trying to connect", t.Res, nodeID)
	state, err = t.connectAndWaitConnectingOrConnected(ctx, nodeID)
	if err != nil {
		return err
	} else if state == drbd.ConnStateConnected {
		return nil
	}

	state, err = dev.WaitCState(ctx, nodeID, waitConnectedTimeout, drbd.ConnStateConnected)
	if err != nil {
		return err
	} else if state == drbd.ConnStateConnected {
		return nil
	}
	return fmt.Errorf("cstate %s is not %s", state, drbd.ConnStateConnected)
}

func (t *T) waitForNonLocalDiskless(ctx context.Context, dev DRBDDriver) error {
	check := func() (bool, error) {
		states, err := dev.DiskStates(ctx)
		if err != nil {
			return false, err
		}
		if len(states) == 0 {
			t.Log().Infof("waiting for drbd %s disk local dstate", t.Res)
			return false, nil
		}
		state := states[0]
		if state == "Diskless" || state == "DUnknown" {
			t.Log().Infof("drbd %s disk local dstate %s (%s) is not yet valid", t.Res, state, states)
			return false, nil
		}
		t.Log().Infof("drbd %s found local dstate %s from states: %s", t.Res, state, states)
		return true, nil
	}
	limit := time.Now().Add(waitDiskStatesTimeout)
	for {
		ok, err := check()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if time.Now().Add(waitDiskStatesDelay).After(limit) {
			return fmt.Errorf("timeout waiting for localhost to have a known dstate")
		}
		time.Sleep(waitDiskStatesDelay)
	}
}

/*
func (t Path) Boot(ctx context.Context) error {
	return t.Stop(ctx)
}

func (t Path) PostSync() error {
	return nil
}

func (t Path) PreSync() error {
	return t.dumpCacheFile()
}

func (t Path) ToSync(ctx context.Context) []string {
	return []string{}
}

func (t Path) Resync(ctx context.Context) error {
	return t.drbd().Resync()
}
*/

// StatusDependsOnPeers says the status of a drbd resource reads the disk
// states of its peers, which change when a peer instance takes its drbd
// resource down or up, as a shutdown and a start of the standby resources do.
func (t *T) StatusDependsOnPeers() bool {
	return true
}
