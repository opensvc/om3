package pool

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/volaccess"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/filesystems"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	manager interface {
		Pools() []Pooler
	}
	Lookup struct {
		Name      string
		Type      string
		Access    volaccess.T
		Size      int64
		Namespace string

		// Path is the volume the storage is looked up for, which the claim
		// on the pool is granted to. It is empty where the lookup is not
		// about a volume of its own, and the grant is then held until it
		// expires rather than until the volume says it was claimed.
		Path     string
		Format   bool
		Shared   bool
		Usage    bool
		Volatile bool

		// Snap asks a pool whose volumes take snapshots, which a backup
		// copies rather than the head of the volume.
		Snap  bool
		Nodes []string

		manager manager
	}
	WeightedPools []Pooler
	By            func(p1, p2 *StatusItem) bool
	statusSorter  struct {
		data StatusList
		by   func(p1, p2 *StatusItem) bool // Closure used in the Less method.
	}
)

const (
	CapBlk      Capability = "blk"
	CapFile     Capability = "file"
	CapMove     Capability = "move"
	CapROO      Capability = "roo"
	CapROX      Capability = "rox"
	CapRWO      Capability = "rwo"
	CapRWX      Capability = "rwx"
	CapShared   Capability = "shared"
	CapSnap     Capability = "snap"
	CapVolatile Capability = "volatile"

	// CapQuota says the size of a volume bounds what it holds: its storage
	// is of that size, rather than a share of something larger.
	CapQuota Capability = "quota"
)

func (by By) Sort(l StatusList) {
	s := &statusSorter{
		data: l,
		by:   by, // The Sort method's receiver is the function (closure) that defines the sort order.
	}
	sort.Sort(s)
}

func (t statusSorter) Len() int {
	return len(t.data)
}

func (t statusSorter) Less(i, j int) bool {
	return t.by(&t.data[i], &t.data[j])
}

func (t statusSorter) Swap(i, j int) {
	t.data[i], t.data[j] = t.data[j], t.data[i]
}

// fsSizeCause says why the filesystem the pool p makes on the volume can not
// be of the size asked, as an xfs under 300MB with the xfsprogs of the node,
// or "" when it can, or when the filesystem does not tell. The provision
// would otherwise make the volume, and fail on its mkfs. It is checked on
// the provision of the volume, the lookup weighing the usage of the pools.
func (t Lookup) fsSizeCause(ctx context.Context, p Pooler) string {
	if !t.Format || !t.Usage || t.Size <= 0 {
		return ""
	}
	fp, ok := p.(interface {
		FSType() string
		MkfsOptions() string
	})
	if !ok {
		return ""
	}
	fsType := fp.FSType()
	checker, ok := filesystems.FromType(fsType).(filesystems.SizeChecker)
	if !ok {
		return ""
	}
	why, err := checker.CheckSize(ctx, t.Size, strings.Fields(fp.MkfsOptions()))
	if err != nil || why == "" {
		return ""
	}
	return fmt.Sprintf("[%s] %s refuses a filesystem of %s on this node: %s", p.Name(), fsType, sizeconv.BSizeCompact(float64(t.Size)), why)
}

// sharedOnlyCause says why the pool p does not serve a volume of the nodes,
// shared or not, or "" when it does: a pool whose volumes are shared by
// construction gives the nodes of an object one volume, which a volume not
// shared, an instance per node, is not. The provision of each node would
// make the volume its own, and the second one fail on the device the first
// made primary (card 316). A volume of one node is not refused.
func sharedOnlyCause(p Pooler, shared bool, nodes []string) string {
	if shared || len(nodes) < 2 || !IsSharedOnly(p) {
		return ""
	}
	return fmt.Sprintf("[%s] makes shared volumes only: set shared=true on the volume of an object of several nodes", p.Name())
}

func NewLookup(m manager) *Lookup {
	t := Lookup{
		manager: m,
	}
	return &t
}

func (t Lookup) Do(ctx context.Context) (Pooler, error) {
	cause := make([]string, 0)
	l := NewStatusList()
	m := make(map[string]Pooler)
	for _, p := range t.manager.Pools() {
		if !Usable(p, t.Namespace) {
			// A pool the namespace may not use is not said either.
			continue
		}
		if t.Name != "" && t.Name != p.Name() {
			// The pool named is the only one the volume takes: why the
			// others do not match would hide why it does not.
			continue
		}
		if t.Type != "" && t.Type != p.Type() {
			cause = append(cause, fmt.Sprintf("[%s] type %s not matching %s", p.Name(), p.Type(), t.Type))
			continue
		}
		if !t.Access.IsZero() && !HasAccess(p, t.Access) {
			cause = append(cause, fmt.Sprintf("[%s] not %s capable %s", p.Name(), t.Access, p.Capabilities()))
			continue
		}
		if t.Format == false && !HasCapability(p, CapBlk) {
			cause = append(cause, fmt.Sprintf("[%s] not blk capable", p.Name()))
			continue
		}
		if t.Format == true && !HasCapability(p, CapFile) {
			cause = append(cause, fmt.Sprintf("[%s] not file capable", p.Name()))
			continue
		}
		if t.Shared == true && !HasCapability(p, CapShared) {
			cause = append(cause, fmt.Sprintf("[%s] not shared capable", p.Name()))
			continue
		}
		if why := t.fsSizeCause(ctx, p); why != "" {
			cause = append(cause, why)
			continue
		}
		if why := sharedOnlyCause(p, t.Shared, t.Nodes); why != "" {
			cause = append(cause, why)
			continue
		}
		if t.Snap && !HasCapability(p, CapSnap) {
			cause = append(cause, fmt.Sprintf("[%s] not snap capable", p.Name()))
			continue
		}
		if t.Volatile == true && !HasCapability(p, CapVolatile) {
			cause = append(cause, fmt.Sprintf("[%s] not volatile capable", p.Name()))
			continue
		}
		if t.Volatile == false && HasCapability(p, CapVolatile) && t.Type != "shm" {
			cause = append(cause, fmt.Sprintf("[%s] not persistent capable", p.Name()))
			continue
		}
		if t.Usage == true {
			if why := t.roomCause(ctx, p); why != "" {
				cause = append(cause, why)
				continue
			}
		}
		_, claimed, err := ClaimLimit(t.Namespace, p.Name())
		if err != nil {
			cause = append(cause, fmt.Sprintf("[%s] claim check: %s", p.Name(), err))
			continue
		}
		if why := quotaCause(HasCapability(p, CapQuota), claimed, t.Size); why != "" {
			cause = append(cause, fmt.Sprintf("[%s] %s", p.Name(), why))
			continue
		}
		// Weighed, not taken: the claim of the pool this picks is taken when
		// the volume is written to it.
		if ok, why, err := ClaimProbe(ctx, t.Namespace, p.Name(), t.Path, t.Size); err != nil {
			cause = append(cause, fmt.Sprintf("[%s] claim check: %s", p.Name(), err))
			continue
		} else if !ok {
			cause = append(cause, fmt.Sprintf("[%s] %s", p.Name(), why))
			continue
		}
		l = l.Add(ctx, p, t.Usage)
		m[p.Name()] = p
	}
	if len(l) == 0 {
		if t.Name != "" && len(cause) == 0 {
			return nil, fmt.Errorf("no pool matching criteria: no pool %s", t.Name)
		}
		return nil, fmt.Errorf("no pool matching criteria: %s", strings.Join(cause, " "))
	}
	l = t.preferOwn(l, m)
	weight := func(p1, p2 *StatusItem) bool {
		if !t.Shared {
			p1shared := p1.HasCapability(CapShared)
			p2shared := p2.HasCapability(CapShared)
			switch {
			case p1shared && p2shared:
				// not decisive
			case !p1shared && !p2shared:
				// not decisive
			case p1shared && !p2shared:
				// prefer p2, not shared-capable
				return false
			case !p1shared && p2shared:
				// prefer p1, not shared-capable
				return true
			}
		}
		if p1.Usage.Free < p2.Usage.Free {
			return true
		}
		return p1.Name < p2.Name
	}
	By(weight).Sort(l)
	return m[l[0].Name], nil
}

type (
	consumer interface {
		String() string
		Config() *xconfig.T
	}
)

func (t Lookup) Env(p Pooler, c consumer, optional bool) ([]string, error) {
	env := make([]string, 0)
	cfg := c.Config()
	for k1, k2 := range p.Mappings() {
		val, err := cfg.GetStringStrict(key.Parse(k1))
		if err != nil {
			if optional {
				continue
			} else {
				return env, fmt.Errorf("missing mapped key in %s: %s", c, k1)
			}
		}
		if strings.Contains(val, "..") {
			return env, fmt.Errorf("the '..' substring is forbidden in volume env keys: %s %s=%s", c, k1, val)
		}
		s := fmt.Sprintf("%s=%s", k2, val)
		env = append(env, s)
	}
	return env, nil
}

func (t Lookup) ConfigureVolume(ctx context.Context, volume Volumer, obj interface{}) error {
	c, ok := obj.(consumer)
	if !ok {
		return fmt.Errorf("configure volume: the <obj> argument is not a consumer")
	}
	p, err := t.Do(ctx)
	if err != nil {
		return err
	}
	env, err := t.Env(p, c, false)
	if err != nil {
		return err
	}
	return ConfigureVolume(ctx, p, volume, t.Namespace, t.Path, t.Size, t.Format, t.Access, t.Shared, t.Nodes, env)
}

// roomCause says why a pool has no room for the volume, and nothing when it
// has.
//
// A volume takes its size on every node it has an instance on: the storage
// behind a pool that is not shared holds a copy of it per node, and that copy
// is what has to fit. So every one of those nodes is asked, not this one
// alone, or a volume is let in here and fails to provision on a peer.
//
// What a copy costs the storage is the driver's to say. It is the size the
// volume hands out, unless the pool holds it in something else.
//
// The figures come from the daemon, which is where the peers report theirs,
// and are as old as the last load of the pools by each node: one per
// node.load_pool_interval, a minute by default, and one when a volume of the
// node is seen provisioned, unprovisioned, deleted, or of another filesystem
// size, in the status of its instance. A change with no such status, as the
// resize of a volume that is down, or one the node has not loaded and
// reported yet, is not in them. A node reporting the pools it has, this one
// among them not, is a node the volume cannot be held on, and is refused: the
// volume would be provisioned there, and what it takes would be found out
// afterwards.
//
// A node that reports no pool at all is another matter. It has not reported
// yet, which is what a node does for as long as it takes its daemon to read
// its storage after starting, and holding that against the allocation would
// make a cluster refuse to provision anything for a while after a restart.
func (t Lookup) roomCause(ctx context.Context, p Pooler) string {
	need := CopySize(p, t.Size)
	nodes := t.Nodes
	if len(nodes) == 0 {
		nodes = []string{hostname.Hostname()}
	}
	byNode, err := UsageByNode(ctx)
	if err != nil {
		// No daemon to ask is no peer to ask about. What this node holds is
		// what this node can say, and allocating with the daemon down is an
		// administrator acting directly, which is how an unbrokered claim is
		// read too.
		return t.localRoomCause(ctx, p, need)
	}
	return roomCauseOf(p.Name(), nodes, byNode, need)
}

// roomCauseOf says why the pool name has no room for need bytes on the
// nodes, by the usage each node reports of it, and nothing when it has.
//
// Every node is looked at for the pool missing or its status failing: the
// room of a pool shared by the nodes is checked once, but a node whose share
// is not mounted can not serve the volume however much room the others see.
func roomCauseOf(name string, nodes []string, byNode map[string]map[string]Usage, need int64) string {
	sharedChecked := false
	for _, nodename := range nodes {
		byPool, ok := byNode[nodename]
		if !ok || len(byPool) == 0 {
			// Nothing heard from that node yet.
			continue
		}
		usage, ok := byPool[name]
		if !ok {
			return fmt.Sprintf("[%s] node %s has no such pool", name, nodename)
		}
		if len(usage.Errors) > 0 {
			// A pool whose status failed has a usage of zero, which is
			// not the one of a pool with no size of its own.
			return fmt.Sprintf("[%s] node %s: %s", name, nodename, strings.Join(usage.Errors, ", "))
		}
		if usage.Size <= 0 {
			// A pool with no size of its own, a virtual one, says nothing
			// about room. What its volumes take is taken of other pools.
			continue
		}
		if usage.Shared && sharedChecked {
			// One storage, seen from every node: its room is checked.
			continue
		}
		if usage.Free < need {
			return fmt.Sprintf("[%s] not enough free space on %s: %s free, %s requested",
				name, nodename, sizeconv.BSize(float64(usage.Free)), sizeconv.BSize(float64(need)))
		}
		if usage.Shared {
			// One storage, seen from every node. Asking one of them is
			// asking all of them about room.
			sharedChecked = true
		}
	}
	return ""
}

// localRoomCause says why this node has no room for the volume, and nothing
// when it has.
//
// It is what a pool can be asked when there is no daemon to ask about the
// peers: the pool of a node is read from the node itself.
// quotaCause says why a pool can not serve a volume of the size: storage of the
// size of the volume has to be told one, and a claim counts the size of the
// volumes, which is no limit of a pool not bounding what they hold.
func quotaCause(bounds, claimed bool, size int64) string {
	switch {
	case bounds && size <= 0:
		return "the pool makes storage of the size of the volume, which says none"
	case claimed && !bounds:
		return "the namespace claims it, and the pool does not bound the size of a volume"
	}
	return ""
}

func (t Lookup) localRoomCause(ctx context.Context, p Pooler, need int64) string {
	usage, err := p.Usage(ctx)
	if err != nil {
		return fmt.Sprintf("[%s] no usage data: %s", p.Name(), err)
	}
	if usage.Size > 0 && usage.Free < need {
		return fmt.Sprintf("[%s] not enough free space: %s free, %s requested",
			p.Name(), sizeconv.BSize(float64(usage.Free)), sizeconv.BSize(float64(need)))
	}
	return ""
}

// preferOwn keeps, of the pools matching the lookup, the ones of the
// namespace of the volume when one matches: a namespace takes its own
// storage first, then the one the system namespace shares with it.
func (t Lookup) preferOwn(l StatusList, m map[string]Pooler) StatusList {
	if t.Namespace == "" || t.Namespace == naming.NsSys {
		return l
	}
	own := slices.DeleteFunc(slices.Clone(l), func(item StatusItem) bool {
		return m[item.Name].Path().Namespace != t.Namespace
	})
	if len(own) == 0 {
		return l
	}
	return own
}
