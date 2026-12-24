/*
Package resvol is the volume resource driver

A volume resource is linked to a volume object named <name> in the
namespace of the service.

The volume object contains disk and fs resources configured by the
<pool> that created it, so the service doesn't have to embed
driver keywords that would prevent the service from being run on
another cluster with different capabilities.

Access:
* rwo  Read Write Once
* rwx  Read Write Many
* roo  Read Only Once
* rox  Read Only Many
*/
package resvol

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/opensvc/fcntllock"
	"github.com/opensvc/flock"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/core/volaccess"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	ulock "github.com/opensvc/om3/v3/util/lock"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	T struct {
		resource.T
		resource.Restart
		datarecv.DataRecv

		// startBlocker is what the resources of the volume would refuse a
		// start for, as read by the last status evaluation.
		startBlocker *resource.StartBlocker
		Name         string `json:"name"`
		Access       string `json:"access"`
		Exclusive    bool   `json:"exclusive"`
		Pool         string `json:"pool"`
		PoolType     string `json:"type"`
		Size         *int64 `json:"size"`
		Format       bool   `json:"format"`
		Volatile     bool   `json:"volatile"`
		Snap         bool   `json:"snap"`
		VolNodes     []string

		// Context
		Path          naming.Path
		Topology      topology.T
		Nodes         []string
		ObjectParents []string
	}
)

const (
	Usage int = iota
	NoUsage
)

func New() resource.Driver {
	t := &T{}
	return t
}

func (t *T) startVolume(ctx context.Context, volume object.Vol) error {
	if volumeStatus, err := t.statusVolume(ctx, volume); err != nil {
		return err
	} else if volumeStatus.Avail.Is(status.Up, status.StandbyUpWithUp) {
		t.Log().Infof("volume %s is already up", volume.Path())
		return nil
	}
	if err := volume.Start(actioncontext.WithoutResourceSelector(ctx)); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.stopVolume(ctx, volume, false)
	})
	return nil
}

func (t *T) stopVolume(ctx context.Context, volume object.Vol, force bool) error {
	ctx = actioncontext.WithForce(ctx, force)
	holders, err := volume.HoldersExcept(ctx, t.Path)
	if err != nil {
		return err
	}
	if len(holders) > 0 {
		t.Log().Infof("skip volume %s stop: active users: %s", volume.Path(), holders)
		return nil
	}
	return volume.Stop(actioncontext.WithoutResourceSelector(ctx))
}

func (t *T) statusVolume(ctx context.Context, volume object.Vol) (instance.Status, error) {
	return volume.FreshStatus(ctx)
}

func (t *T) Start(ctx context.Context) error {
	volume, err := t.Volume()
	if err != nil {
		t.Log().Errorf("%s", err)
		return fmt.Errorf("volume %s does not exist (and no pool can create it)", t.name())
	}
	if !volume.Path().Exists() {
		return fmt.Errorf("volume %s does not exist", t.name())
	}
	if err = t.startVolume(ctx, volume); err != nil {
		return err
	}
	if err = t.startFlag(ctx); err != nil {
		return err
	}
	if err = t.DataRecv.Do(ctx); err != nil {
		return err
	}
	return nil
}

func (t *T) stopFlag(ctx context.Context) error {
	if !t.flagInstalled() {
		return nil
	}
	if err := t.uninstallFlag(); err != nil {
		return err
	}
	return nil
}

func (t *T) startFlag(ctx context.Context) error {
	if t.flagInstalled() {
		return nil
	}
	if err := t.installFlag(); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.uninstallFlag()
	})
	return nil
}

func (t *T) Stop(ctx context.Context) error {
	if err := t.stopFlag(ctx); err != nil {
		return err
	}
	volume, err := t.Volume()
	if err != nil {
		return err
	}
	if err = t.stopVolume(ctx, volume, false); err != nil {
		return err
	}
	return nil
}

// Boot removes the flag a crash left, as v2 did: the node booted, the
// instance is not started, and the flag would read the volume of the
// instance up, holding it. The volume object is booted by the daemon on its
// own, so the boot does not stop it.
func (t *T) Boot(ctx context.Context) error {
	return t.stopFlag(ctx)
}

func (t *T) name() string {
	if t.Name != "" {
		return t.Name
	}
	return t.Path.Name + "-vol-" + t.ResourceID.Index()
}

func (t *T) CanInstall(ctx context.Context) (bool, error) {
	volume, err := t.Volume()
	if err != nil {
		return false, err
	}
	st, err := volume.Status(ctx)
	if err != nil {
		return false, err
	}
	return takesInstalledKeys(st.Avail), nil
}

// takesInstalledKeys says the volume of this avail is mounted here, so the
// keys can be installed in it: up. A volume on standby resources, as the
// drbd devices of a volume of a drbd pool, is standby up with up once its
// filesystem is mounted. That avail is the one a status evaluated in this
// process says, and it reads as up once marshaled, so it counts as up.
//
// A volume warn is not known mounted: its avail is warn with its filesystem
// down over a disk up, or with a device whose reservation another node
// holds. An install would write the keys in the directory under the mount
// point, where the mount hides them, or to a device the node can not write.
// The start of the volume installs them.
func takesInstalledKeys(avail status.T) bool {
	return avail.Is(status.Up, status.StandbyUpWithUp)
}

// holdsInstalledKeys says the keys installed in the volume of this avail
// are checked: where they can be installed, and on a volume warn, whose
// checks only read, as fs.host checks them on a filesystem mounted only
// (df15e08a5).
func holdsInstalledKeys(avail status.T) bool {
	return takesInstalledKeys(avail) || avail == status.Warn
}

func (t *T) Status(ctx context.Context) status.T {
	volume, err := t.Volume()
	if err != nil {
		t.StatusLog().Info("Volume %s does not exist (and no pool can provision it)", t.name())
		t.StatusLog().Info("%s", err)
		return status.Down
	}
	if !volume.Path().Exists() {
		t.StatusLog().Info("Volume %s does not exist", t.name())
		return status.Down
	}
	data, err := t.statusVolume(ctx, volume)
	if err != nil {
		t.StatusLog().Error("%s", err)
		return status.Undef
	}
	t.startBlocker = volumeStartBlocker(volume.Path(), data)
	if !data.RPOBreachedAt.IsZero() {
		t.StatusLog().RPOBreachesAt(data.RPOBreachedAt)
	}
	t.warnVolumeAccess(volume)
	if data.Overall == status.Warn {
		t.StatusLog().Warn("Volume %s has warnings", volume.Path())
	}
	if !t.flagInstalled() {
		if data.Avail == status.Warn {
			t.StatusLog().Error("%s avail %s", volume.Path(), data.Avail)
		} else {
			t.StatusLog().Info("%s avail %s", volume.Path(), data.Avail)
		}
		return status.Down
	}
	if holdsInstalledKeys(data.Avail) {
		// The installed keys are files of the volume, there only while
		// it is up, as a standby or down volume is not mounted.
		t.DataRecv.Status()
	}
	return data.Avail
}

// StartBlocker implements resource.StartBlockerer, saying what the resources
// of the volume say, as read by the last status evaluation.
func (t *T) StartBlocker(ctx context.Context) *resource.StartBlocker {
	return t.startBlocker
}

// volumeStartBlocker returns the blocker of the volume, the first of its
// resources, its reason prefixed with the volume and its standby start the
// one of the volume.
func volumeStartBlocker(p naming.Path, data instance.Status) *resource.StartBlocker {
	rids := make([]string, 0, len(data.Resources))
	for rid := range data.Resources {
		rids = append(rids, rid)
	}
	sort.Strings(rids)
	for _, rid := range rids {
		b := data.Resources[rid].StartBlocker
		if b == nil {
			continue
		}
		blocker := *b
		blocker.Reason = fmt.Sprintf("%s %s: %s", p, rid, b.Reason)
		if blocker.Path == "" {
			blocker.Path = p.String()
		}
		return &blocker
	}
	return nil
}

func (t *T) flagFile() string {
	return filepath.Join(t.VarDir(), "flag")
}

func (t *T) flagInstalled() bool {
	return file.Exists(t.flagFile())
}

func (t *T) uninstallFlag() error {
	return os.Remove(t.flagFile())
}

func (t *T) installFlag() error {
	p := t.flagFile()
	if file.Exists(p) {
		return nil
	}
	d := filepath.Dir(p)
	if !file.Exists(d) {
		if err := os.MkdirAll(d, os.ModePerm); err != nil {
			return err
		}
	}
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	f.Close()
	return nil
}

func (t *T) removeHolders(ctx context.Context) error {
	for _, dev := range t.ExposedDevices(ctx) {
		if err := dev.RemoveHolders(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (t *T) unclaim(volume object.Vol) error {
	volumeChildren, err := volume.Children()
	if err != nil {
		return err
	}
	if v, err := volumeChildren.HasPath(t.Path); err != nil {
		return err
	} else if !v {
		t.Log().Infof("volume %s is already unclaimed by %s", volume.Path(), t.Path)
		return nil
	}
	t.Log().Infof("unclaim volume %s", volume.Path())
	return volume.Config().Set(
		keyop.T{Key: key.Parse("children"), Op: keyop.Remove, Value: t.Path.String()},
		keyop.T{Key: key.Parse("children"), Op: keyop.Remove, Value: t.Path.String() + "@{nodename}"},
	)
}

func (t *T) incompatibleClaims(volumeChildren naming.Relations) []string {
	volumeChildrenNotInObjectParents := make(map[string]any)
	for _, volumeChild := range volumeChildren {
		volumeChildPath, err := volumeChild.Path()
		if err != nil {
			continue
		}
		rel1 := fmt.Sprintf("%s@%s", volumeChildPath, hostname.Hostname())
		rel2 := fmt.Sprintf("%s@%s", volumeChildPath.Name, hostname.Hostname())
		if !slices.Contains(t.ObjectParents, rel1) && !slices.Contains(t.ObjectParents, rel2) {
			volumeChildrenNotInObjectParents[volumeChildPath.String()] = nil
		}
	}
	l := make([]string, len(volumeChildrenNotInObjectParents))
	i := 0
	for k := range volumeChildrenNotInObjectParents {
		l[i] = k
		i++
	}
	return l
}

func (t *T) claim(volume object.Vol) error {
	volumeChildren, err := volume.Children()
	if err != nil {
		return err
	}
	if t.Shared {
		if v, err := volumeChildren.HasPath(t.Path); err != nil {
			return err
		} else if v {
			t.Log().Infof("shared volume %s is already claimed by %s", volume.Path(), t.Path)
			return nil
		}
		if l := t.incompatibleClaims(volumeChildren); len(l) > 0 {
			return fmt.Errorf("shared %s children %v must be local parents of %s to preserve placement affinity", volume.Path(), l, t.Path)
		}
		t.Log().Infof("shared volume %s current claims are compatible: %v", volume.Path(), volumeChildren)
	} else {
		if v, err := volumeChildren.HasPath(t.Path); err != nil {
			return err
		} else if v {
			t.Log().Infof("volume %s is already claimed by %s", volume.Path(), t.Path)
			return nil
		}
	}
	t.Log().Infof("claim volume %s", volume.Path())

	// use a local relation so the vol instance shutdown does not wait for a peer instance to stop
	// e.g. a drbd vol is "stdby up" on secondary nodes, so shutdown must stop these instance and
	// we don't want them waiting for their remote children to stop.
	child := fmt.Sprintf("%s@{nodename}", t.Path)

	return volume.Config().Set(keyop.T{Key: key.Parse("children"), Op: keyop.Merge, Value: child})
}

// access is the access the volume of the resource is created with: the one
// configured, opened to several nodes for a flex object, whose instances each
// start the volume on their node.
func (t *T) access() (volaccess.T, error) {
	a, err := volaccess.Parse(t.Access)
	if err != nil {
		return a, err
	}
	if t.Topology == topology.Flex && !t.perNode() {
		// translations: roo => rox, rwo => rwx
		a.SetOnce(false)
	}
	return a, nil
}

// warnVolumeAccess says when the volume is a failover object, or one to
// open by one node only, while the object is flex: each of its instances
// starts the volume on its node, which the volume does not expect, and which
// a volume on a shared device does not survive. The volume was created so
// before its object turned flex, or before the access of a flex object was
// opened to several nodes.
func (t *T) warnVolumeAccess(volume object.Vol) {
	if t.Topology != topology.Flex || t.perNode() {
		return
	}
	topo := topology.Failover
	if i, ok := volume.(interface{ Topology() topology.T }); ok {
		topo = i.Topology()
	}
	a, err := volume.Access()
	if err != nil {
		return
	}
	if topo == topology.Flex && !a.IsOnce() {
		return
	}
	want, err := t.access()
	if err != nil {
		return
	}
	t.StatusLog().Warn("volume %s is %s with access %s, and the flex %s starts it on each of its nodes: where its pool allows it, set topology=flex, flex_min=0 and access=%s on it", volume.Path(), topo, a, t.Path, want)
}

// volumeLogger returns a logger that hints about this resource and object
// as the volume origin.
func (t *T) volumeLogger() *plog.Logger {
	return plog.NewDefaultLogger().Attr("from_obj_path", t.Path.String()).Attr("from_rid", t.ResourceID.String())
}

// StatusInfo names the vol object of the resource, whose local instance the
// resource status relays: the daemon refreshes the status of the consumer
// when it changes.
func (t *T) StatusInfo(context.Context) map[string]any {
	p, err := naming.NewPath(t.Path.Namespace, naming.KindVol, t.name())
	if err != nil {
		return nil
	}
	return map[string]any{
		"path": p.String(),
	}
}

func (t *T) Volume() (object.Vol, error) {
	p, err := naming.NewPath(t.Path.Namespace, naming.KindVol, t.name())
	if err != nil {
		return nil, err
	}

	logger := t.volumeLogger()
	return object.NewVol(p, object.WithLogger(logger))
}

func (t *T) createVolume(ctx context.Context, volume object.Vol) (object.Vol, error) {
	if err := t.ValidateNodesAndName(); err != nil {
		return nil, err
	}
	p := filepath.Join(volume.Path().VarDir(), "create_volume.lock")
	lock := flock.New(p, xsession.SessionID().String(), fcntllock.New)
	if err := lock.Lock(20*time.Second, ""); err != nil {
		return nil, ulock.Explain(lock, 20*time.Second, err)
	}
	defer func() { _ = lock.UnLock() }()
	return t.lockedCreateVolume(ctx, volume)
}

func (t *T) lockedCreateVolume(ctx context.Context, volume object.Vol) (object.Vol, error) {
	volume.SetVolatile(false)
	err := t.configureVolume(ctx, volume, true)
	if err != nil {
		return nil, err
	}
	return volume, nil
}

// poolLookup exposes some methods like ConfigureVolume, which
// are relayed to the pool best matching the lookup criteria.
// The withUsage critierium can be toggled on/off because it
// may be slow to get fresh usage metrics, and only the
// provision codepath needs them (others are satisfied with the
// guarantee the pool is of the same type).
func (t *T) poolLookup(withUsage bool) (*pool.Lookup, error) {
	node, err := object.NewNode()
	if err != nil {
		return nil, err
	}
	l := pool.NewLookup(node)
	l.Namespace = t.Path.Namespace
	l.Name = pool.RefName(t.Pool, t.Path.Namespace)
	l.Type = t.PoolType
	if t.Size == nil {
		// unprovisionned volume should be able to access vol.Head()
		// avoid stacking in this situation.
		l.Size = 0.0
	} else {
		l.Size = *t.Size
	}
	l.Format = t.Format
	l.Shared = t.Shared
	l.Volatile = t.Volatile
	l.Snap = t.Snap
	l.Access, err = t.access()
	if err != nil {
		return nil, err
	}
	l.Nodes = t.VolNodes
	if withUsage {
		l.Usage = true
	}
	return l, err
}

func (t *T) volEnv() []string {
	return []string{}
}

func (t *T) configureVolume(ctx context.Context, v object.Vol, withUsage bool) error {
	l, err := t.poolLookup(withUsage)
	if err != nil {
		return err
	}
	// The volume is what claims the storage of the pool, so it is what the
	// claim is granted to: the grant stops being counted on its own as soon
	// as the configuration of the volume says the same size.
	l.Path = v.Path().String()
	logger := t.volumeLogger()
	obj, err := object.New(t.Path, object.WithLogger(logger))
	if err != nil {
		return err
	}
	return l.ConfigureVolume(ctx, v, obj)
}

// VolumeList implements the volumeLister interface: the vol object of the
// resource, its name as set or by default, the one Volume opens.
func (t *T) VolumeList(_ context.Context) naming.Paths {
	p, err := naming.NewPath(t.Path.Namespace, naming.KindVol, t.name())
	if err != nil {
		return nil
	}
	return naming.Paths{p}
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return t.Name
}

// perNode says the volume is the one of this node alone: no other node of
// the object evaluates its name to the same, as {name}-{nodename} does. Each
// instance of a flex object then starts a volume of its own, which keeps its
// access to one node, and is no failover volume started on several nodes.
//
// An object of one node is not: a node added to it would evaluate the same
// name, unless the name says the node.
func (t *T) perNode() bool {
	obj, ok := t.GetObject().(object.Configurer)
	if !ok {
		return false
	}
	k := key.T{Section: t.RID(), Option: "name"}
	localhost := hostname.Hostname()
	others := make([]string, 0, len(t.Nodes))
	for _, nodename := range t.Nodes {
		if nodename != localhost {
			others = append(others, nodename)
		}
	}
	return namePerNode(t.Name, others, func(nodename string) (string, error) {
		v, err := obj.Config().EvalAs(k, nodename)
		if err != nil {
			return "", err
		}
		return fmt.Sprint(v), nil
	})
}

// namePerNode says no other node evaluates the name of the local node to the
// same, there being another node at least. A name not evaluated says nothing
// of it, so it is not one.
func namePerNode(name string, others []string, eval func(string) (string, error)) bool {
	if name == "" || len(others) == 0 {
		return false
	}
	for _, nodename := range others {
		other, err := eval(nodename)
		if err != nil || other == name {
			return false
		}
	}
	return true
}

func (t *T) ValidateNodesAndName() error {
	m := make(map[string]string)
	for _, nodename := range t.VolNodes {
		m[nodename] = t.Name
	}
	obj := t.GetObject().(object.Configurer)
	k := key.T{
		Section: t.RID(),
		Option:  "name",
	}
	localhost := hostname.Hostname()
	for _, nodename := range t.Nodes {
		if nodename == localhost {
			continue
		}
		otherName, err := obj.Config().EvalAs(k, nodename)
		if err != nil {
			return err
		}
		if _, ok := m[nodename]; !ok && t.Name == otherName {
			return fmt.Errorf("%s conflicts with a volume of the same name on %s", t.Name, nodename)
		}
	}
	return nil
}

func (t *T) ProvisionAsFollower(ctx context.Context) error {
	volume, err := t.Volume()
	if err != nil {
		return err
	}
	if !volume.Path().Exists() {
		// The volume is made by the leader, for the nodes it names:
		// this node is not one, as when added to the object after the
		// volume was made. Root adds it to the volume, which a
		// provision then extends to it.
		return fmt.Errorf("volume %s has no configuration on node %s: add the node to the nodes of %s, then provision", volume.Path(), hostname.Hostname(), volume.Path())
	}
	if volumeStatus, err := volume.Status(ctx); err != nil {
		return err
	} else if volumeStatus.Provisioned == provisioned.True {
		t.Log().Infof("volume %s is already provisioned", volume.Path())
		return nil
	}
	return volume.Provision(actioncontext.WithoutResourceSelector(ctx))
}

func (t *T) ProvisionAsLeader(ctx context.Context) (err error) {
	volume, err := t.Volume()
	if err != nil {
		return err
	}
	if !volume.Path().Exists() {
		// The daemon learns of the vol from its filesystem watcher, a
		// moment after this provision is done: a command on the vol run
		// meanwhile, which selects it through the daemon, was told the
		// vol does not exist. The provision ends once the daemon lists
		// the vol, watched from before its configuration is written.
		listing := object.WatchDaemonListing(ctx, volume.Path(), object.DaemonListingTimeout)
		defer func() {
			if err != nil {
				listing.Close()
			} else if err := listing.Wait(); err != nil {
				t.Log().Warnf("volume %s is made: %s", volume.Path(), err)
			}
		}()
		if volume, err = t.createVolume(ctx, volume); err != nil {
			return err
		}
		// the volume resources cache is now wrong. Allocate a new one.
		volume, err = t.Volume()
		if err != nil {
			return err
		}
	} else {
		t.Log().Infof("volume %s is already created", volume.Path())
	}
	if err := t.claim(volume); err != nil {
		return err
	}
	if volumeStatus, err := volume.Status(ctx); err != nil {
		return err
	} else if volumeStatus.Provisioned == provisioned.True {
		t.Log().Infof("volume %s is already provisioned", volume.Path())
		return nil
	}
	return volume.Provision(actioncontext.WithoutResourceSelector(ctx))
}

func (t *T) UnprovisionAsLeader(ctx context.Context) error {
	volume, err := t.Volume()
	if err != nil {
		return err
	}
	if !volume.Path().Exists() {
		t.Log().Infof("volume %s is already unprovisioned", volume.Path())
		return nil
	}
	if err := t.unclaim(volume); err != nil {
		return err
	}
	// don't unprovision vol objects (independent lifecycle)
	return nil
}

// Provisioned says the volume of the resource exists, is claimed by the
// object, and its instance on this node is provisioned, as v2 did. A volume
// existing but not claimed, as one a service created again points at after
// the purge of its former self, is not: the provision claims it, and the
// claim is what the volume reads its children from, which its stop, its
// purge and its sync store wait for. A volume whose instance on this node is
// not provisioned, as on a node added to the volume after it was made, is
// not either: the provision of the service provisions it there.
func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	volume, err := t.Volume()
	if err != nil {
		return provisioned.False, err
	}
	if !volume.Path().Exists() {
		return provisioned.False, nil
	}
	children, err := volume.Children()
	if err != nil {
		return provisioned.Undef, err
	}
	claimed, err := claimedBy(children, t.Path)
	if err != nil || claimed != provisioned.True {
		return claimed, err
	}
	volumeStatus, err := volume.Status(ctx)
	if err != nil {
		return provisioned.Undef, err
	}
	return localProvisioned(volumeStatus.Provisioned), nil
}

// localProvisioned is the provisioned state of the resource, the volume
// claimed, by the one of the instance of the volume on this node: mixed is
// not provisioned, what is missing being the provision's to make.
func localProvisioned(v provisioned.T) provisioned.T {
	switch v {
	case provisioned.True, provisioned.NotApplicable:
		return provisioned.True
	case provisioned.Undef:
		return provisioned.Undef
	default:
		return provisioned.False
	}
}

// claimedBy says the children of a volume hold p, on any node.
func claimedBy(children naming.Relations, p naming.Path) (provisioned.T, error) {
	v, err := children.HasPath(p)
	if err != nil {
		return provisioned.Undef, err
	}
	return provisioned.FromBool(v), nil
}

// ResizeTarget implements resource.ResizeTargeter.
//
// A volume resource holds no size of its own: it stands for the head of the
// volume it points at, which is where a resize asked of it belongs.
func (t *T) ResizeTarget(ctx context.Context) (naming.Path, error) {
	volume, err := t.Volume()
	if err != nil {
		return naming.Path{}, err
	}
	return volume.Path(), nil
}

// IsVolatile tells whether the volume is volatile: its data is discarded at
// stop, so nothing in it is meant to outlive the instance, nor be backed up.
func (t *T) IsVolatile() bool {
	return t.Volatile
}

func (t *T) Head() string {
	volume, err := t.Volume()
	if err != nil {
		return ""
	}
	return volume.Head()
}

// SnapshotHead implements resource.HeadSnapshotter: the snapshot of the head
// of the vol, which the resource of the vol holding it takes, when its storage
// takes them.
func (t *T) SnapshotHead(ctx context.Context, name string) (string, func() error, bool, error) {
	volume, err := t.Volume()
	if err != nil {
		return "", nil, false, err
	}
	rid, err := volume.HeadRID(ctx)
	if err != nil || rid == "" {
		return "", nil, false, err
	}
	snapshotter, ok := volume.ResourceByID(rid).(resource.HeadSnapshotter)
	if !ok {
		return "", nil, false, nil
	}
	return snapshotter.SnapshotHead(ctx, name)
}

func (t *T) exposedDevice(ctx context.Context) *device.T {
	volume, err := t.Volume()
	if err != nil {
		return nil
	}
	return volume.ExposedDevice(ctx)
}

func (t *T) ExposedDevices(ctx context.Context) device.L {
	volume, err := t.Volume()
	if err != nil {
		return nil
	}
	return volume.ExposedDevices(ctx)
}

func (t *T) SubDevices(ctx context.Context) device.L {
	volume, err := t.Volume()
	if err != nil {
		return nil
	}
	return volume.SubDevices(ctx)
}

// Configure installs a resource backpointer in the DataStoreInstall
func (t *T) Configure() error {
	t.DataRecv.SetReceiver(t)
	return nil
}

// moveResource returns the resource of the volume a move of the container
// using it is about: the one the volume exposes to its consumers, as the
// filesystem mounted on its head a disk file of the container lives in, when
// that resource knows how to move, or else the one exposing the device the
// container uses. The others are under it, as the logical volume or the zvol
// a drbd replicates, and are moved by moving it: asked to move themselves, the
// zvol under a drbd would send itself to a destination holding a replica of
// its own.
//
// A volume of a zpool pool is a zfs filesystem the disk file of the container
// lives in, and exposes no device: looking for the device alone, its move
// copied nothing and sent nothing, and libvirt refused a migration without
// shared storage.
func (t *T) moveResource(ctx context.Context) (resource.Driver, error) {
	volume, err := t.Volume()
	if err != nil {
		t.Log().Errorf("%s", err)
		return nil, fmt.Errorf("volume %s does not exist (and no pool can create it)", t.name())
	}
	if rid, err := volume.HeadRID(ctx); err == nil {
		if r := volume.ResourceByID(rid); r != nil && !r.IsDisabled() && handlesMove(r) {
			return r, nil
		}
	}
	r := volume.ExposedDeviceResource(ctx)
	if r == nil || r.IsDisabled() {
		return nil, nil
	}
	return r, nil
}

// handlesMove says whether a resource takes part in a move, copying its
// storage or preparing the destination.
func handlesMove(r resource.Driver) bool {
	if i, ok := r.(resource.MoveStorageCopier); ok && i.MoveCopiesStorage() {
		return true
	}
	_, ok := r.(resource.PreMover)
	return ok
}

// MoveCopiesStorage implements resource.MoveStorageCopier, saying what the
// resource exposing the device of the volume says.
func (t *T) MoveCopiesStorage() bool {
	if t.IsDisabled() {
		return false
	}
	r, err := t.moveResource(context.Background())
	if err != nil || r == nil {
		return false
	}
	i, ok := r.(resource.MoveStorageCopier)
	return ok && i.MoveCopiesStorage()
}

func (t *T) PreMove(ctx context.Context, to string) error {
	if t.IsDisabled() {
		return nil
	}
	r, err := t.moveResource(ctx)
	if err != nil {
		return err
	}
	if i, ok := r.(resource.PreMover); ok {
		return i.PreMove(ctx, to)
	}
	return nil
}

func (t *T) PreMoveRollback(ctx context.Context, to string) error {
	if t.IsDisabled() {
		return nil
	}
	r, err := t.moveResource(ctx)
	if err != nil {
		return err
	}
	if i, ok := r.(resource.PreMoveRollbacker); ok {
		return i.PreMoveRollback(ctx, to)
	}
	return nil
}

func (t *T) PostMove(ctx context.Context, to string) error {
	if t.IsDisabled() {
		return nil
	}
	r, err := t.moveResource(ctx)
	if err != nil {
		return err
	}
	if i, ok := r.(resource.PostMover); ok {
		return i.PostMove(ctx, to)
	}
	return nil
}
