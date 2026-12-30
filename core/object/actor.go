package object

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ssrathi/go-attr"

	"github.com/opensvc/om3/v3/core/actionresdeps"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/resourceset"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/scsi"
)

type (
	actor struct {
		core
		pg                 *pg.Config
		resources          resource.Drivers
		_resources         resource.Drivers
		actionResourceDeps *actionresdeps.Store

		// unsupported holds the resource sections of a driver this agent
		// does not have, by rid, with the driver they name. They are not
		// configured, so no action touches them, and the status reports
		// them.
		unsupported map[string]string

		// ociEngineName caches the engine the oci resources run with,
		// see ociEngine.
		ociEngineName string

		// editForce has an edit of the configuration written even when
		// a resource up on this node would leak by it.
		editForce bool
	}

	// freezer is implemented by object kinds supporting freeze and unfreeze.
	freezer interface {
		Freeze(ctx context.Context) error
		Unfreeze(ctx context.Context) error
		Frozen() time.Time
	}

	// resourceLister provides a method to list and filter resources
	resourceLister interface {
		Resources() resource.Drivers
		IsDesc() bool
	}

	// Actor is implemented by object kinds supporting start, stop, ...
	Actor interface {
		Core
		resourceLister
		freezer
		PG() *pg.Config
		IsVolatile() bool
		ResourceSets() resourceset.L
		ResourceByID(rid string) resource.Driver
		GetActionResDeps() *actionresdeps.Store
		ConfigureResources()
		IsDisabled() bool

		Boot(context.Context) error
		Restart(context.Context) error
		Run(context.Context) error
		Shutdown(context.Context) error
		Start(context.Context) error
		StartStandby(context.Context) error
		Stop(context.Context) error
		Install(context.Context) error
		PRStart(context.Context) error
		PRStop(context.Context) error
		PGUpdate(context.Context) error
		Provision(context.Context) error
		Unprovision(context.Context) error
		ResourceHandlingDevice(ctx context.Context, p device.T) (resource.Driver, error)
		ResourceHandlingFile(ctx context.Context, filename string) (resource.Driver, error)
		SetProvisioned(context.Context) error
		SetUnprovisioned(context.Context) error
		SyncFull(context.Context) error
		SyncResync(context.Context) error
		SyncRestore(context.Context) error
		SyncSnapshots(context.Context) ([]SyncSnapshot, error)
		RestoredConfig(context.Context) ([]byte, []string, error)
		SyncSplit(context.Context) error
		SyncUpdate(context.Context) error
		SyncIngest(context.Context) error
		Enter(context.Context, string) error
		ContainerLogs(context.Context, string, bool, int) error
		ContainerLogsStream(context.Context, string, bool, int) (<-chan []byte, error)
		Prefetch(context.Context, string) ([]resource.PrefetchReport, error)

		Schedules() schedule.Table
		RefreshResInfo(context.Context) (resource.Infos, error)

		HardAffinity() []string
		HardAntiAffinity() []string
		SoftAffinity() []string
		SoftAntiAffinity() []string
	}
)

func (t *actor) PG() *pg.Config {
	return t.pg
}

func (t *actor) registerNamespacePG(ctx context.Context) error {
	nscfgPath := naming.Path{
		Namespace: t.path.Namespace,
		Kind:      naming.KindNscfg,
		Name:      "namespace",
	}
	nscfgObj, err := NewNscfg(nscfgPath, WithVolatile(true))
	if err != nil {
		return fmt.Errorf("new nscfg %s: %w", nscfgPath, err)
	}
	mgr := pg.FromContext(ctx)
	if mgr != nil {
		mgr.Register(nscfgObj.PGConfig())
	}
	return nil
}

func (t *actor) registerObjectPG(ctx context.Context) error {
	if t.pg == nil {
		return nil
	}
	mgr := pg.FromContext(ctx)
	if mgr != nil {
		mgr.Register(t.pg.WithLogger(t.log))
	}
	return nil
}

func (t *actor) init(referrer xconfig.Referrer, path naming.Path, opts ...funcopt.O) error {
	if err := t.core.init(referrer, path, opts...); err != nil {
		return err
	}
	t.actionResourceDeps = actionresdeps.NewStore()
	t.actionResourceDeps.SetActionMap(map[string]string{
		"provision":   "start",
		"shutdown":    "stop",
		"unprovision": "stop",
		"toc":         "stop",
	})
	return nil
}

func (t *actor) ResourceSets() resourceset.L {
	l := resourceset.NewList()
	done := make(map[string]*resourceset.T)
	//
	// subsetSectionString returns the existing section name found in the
	// config file
	//   [subset#fs:g1]   (most precise)
	//   [subset#g1]      (less precise)
	//
	subsetSectionString := func(g driver.Group, name string) string {
		s := resourceset.FormatSectionName(g.String(), name)
		if t.config.HasSectionString(s) {
			return s
		}
		return "subset#" + name
	}
	//
	// configureResourceSet allocates and configures the resourceset, looking
	// for keywords in the following sections:
	//   [subset#fs:g1]   (most precise)
	//   [subset#g1]      (less precise)
	//
	// If the rset is already configured, avoid doing the job twice.
	//
	configureResourceSet := func(g driver.Group, name string) *resourceset.T {
		id := resourceset.FormatSectionName(g.String(), name)
		if rset, ok := done[id]; ok {
			return rset
		}
		k := subsetSectionString(g, name)
		rset := resourceset.New()
		rset.DriverGroup = g
		rset.Name = name
		rset.SectionName = k
		rset.ResourceLister = t
		parallelKey := key.New(k, "parallel")
		rset.Parallel = t.config.GetBool(parallelKey)
		rset.PG = t.pgConfig(k)
		rset.SetLogger(t.log)
		done[id] = rset
		l = append(l, rset)
		return rset
	}

	for _, k := range t.config.SectionStrings() {
		//
		// look for resource sections with a defined subset
		//   [fs#1]
		//   subset = g1
		//
		rid, err := resourceid.Parse(k)
		if err != nil {
			continue
		}
		subsetKey := key.New(k, "subset")
		subsetName := t.config.Get(subsetKey)
		if subsetName == "" {
			// discard section with no 'subset' keyword
			continue
		}
		configureResourceSet(rid.DriverGroup(), subsetName)
	}

	// add generic resourcesets not already found as a section
	for _, k := range driver.GroupNames() {
		if _, ok := done[k]; ok {
			continue
		}
		if rset, err := resourceset.Generic(k); err == nil {
			rset.ResourceLister = t
			rset.SetLogger(t.log)
			l = append(l, rset)
		} else {
			t.log.Tracef("%s", err)
		}
	}
	// The resources starting before the disks are of the disk group, or of the
	// sync one by their former name.
	for _, rset := range l {
		switch rset.DriverGroup {
		case driver.GroupDisk, driver.GroupSync:
			l = append(l, rset.NewBeforeDisks())
		}
	}
	sort.Sort(l)
	return l
}

func (t *actor) getConfiguringResourceByID(rid string) resource.Driver {
	for _, r := range t._resources {
		if r.RID() == rid {
			return r
		}
	}
	return nil
}

func (t *actor) getConfiguredResourceByID(rid string) resource.Driver {
	for _, r := range t.resources {
		if r.RID() == rid {
			return r
		}
	}
	return nil
}

func (t *actor) ResourceByID(rid string) resource.Driver {
	if r := t.getConfiguredResourceByID(rid); r != nil {
		return r
	}
	return t.getConfiguringResourceByID(rid)
}

func listResources(i interface{}) resource.Drivers {
	if lister, ok := i.(resourceLister); ok {
		return lister.Resources()
	}
	return resource.Drivers{}
}

func listResourceSets(i interface{}) resourceset.L {
	if actor, ok := i.(Actor); ok {
		return actor.ResourceSets()
	}
	return resourceset.L{}
}

func (t *actor) ResourcesByDrivergroups(drvgrps []driver.Group) resource.Drivers {
	return resourcesByDrivergroups(t, drvgrps)
}

func resourcesByDrivergroups(i interface{}, drvgrps []driver.Group) resource.Drivers {
	l := make([]resource.Driver, 0)
	for _, r := range listResources(i) {
		drvgrp := r.ID().DriverGroup()
		for _, d := range drvgrps {
			if drvgrp == d {
				l = append(l, r)
				break
			}
		}
	}
	return l
}

func (t *actor) Resources() resource.Drivers {
	if t.resources != nil {
		return t.resources
	}
	t.ConfigureResources()
	return t.resources
}

func (t *actor) ConfigureResources() {
	t.Lock()
	defer t.Unlock()
	begin := time.Now()
	postponed := make(map[string][]resource.Driver)
	standbys := StandbyOf(t.config, "")
	t._resources = make(resource.Drivers, 0)
	unsupported := make(map[string]string)
	isEncapNode, err := t.config.IsInEncapNodes(hostname.Hostname())
	if err != nil {
		t.log.Errorf("configure resources: IsInEncapNodes: %s", err)
		return
	}
	for _, k := range t.config.SectionStrings() {
		rid, err := resourceid.Parse(k)
		if err != nil {
			continue
		}
		isEncapResource := func() bool {
			encap := t.config.GetBool(key.New(k, "encap"))
			if encap {
				return true
			}
			tags := t.config.GetSet(key.New(k, "tags"))
			if tags.Has("encap") {
				return true
			}
			return false
		}
		if isEncapNode && !isEncapResource() {
			continue
		}
		driverGroup := rid.DriverGroup()
		typeKey := key.New(k, "type")
		driverName := t.config.GetString(typeKey)
		if driverGroup == driver.GroupUnknown {
			// Only a section shaped as a resource id is a resource this
			// agent has no driver for. A bare one, as the empty "node" a
			// past bug left in object configurations, is no resource, and
			// is the validation of the configuration's to report.
			if rid.IsIndexed() {
				name, _, _ := strings.Cut(k, "#")
				unsupported[k] = unsupportedDriverName(name, driverName)
			}
			continue
		}
		if driverName == "" && driver.DefaultDriver[driverGroup] == "oci" {
			// A section naming no type runs the driver of its group,
			// which is the oci one for a container: the engine of the
			// node too, not the one the oci virtual driver prefers.
			driverName = "oci"
		}
		if driverName == "oci" && (driverGroup == driver.GroupContainer || driverGroup == driver.GroupTask) {
			// The engine of the node, as in v2: the resource is the one
			// of the engine, and says so as its type.
			driverName = t.ociEngine()
		}
		driverID := driver.NewID(driverGroup, driverName)
		factory := resource.NewResourceFunc(driverID)
		if factory == nil {
			unsupported[k] = driverID.String()
			continue
		}
		r := factory()
		rBegin := time.Now()
		if err := t.configureResource(r, k, standbys); err != nil {
			switch o := err.(type) {
			case xconfig.ErrPostponedRef:
				if _, ok := postponed[o.RID]; !ok {
					postponed[o.RID] = make([]resource.Driver, 0)
				}
				postponed[o.RID] = append(postponed[o.RID], r)
			default:
				r.SetConfigurationError(err)
				t.log.Tracef("resource %s configuration error: %s", k, err)
				t._resources = append(t._resources, r)
			}
			continue
		}
		dur := time.Now().Sub(rBegin)
		t.log.Tracef("resource %s configured in %s", k, dur)
		t._resources = append(t._resources, r)
	}
	for _, resources := range postponed {
		for _, r := range resources {
			rBegin := time.Now()
			k := r.RID()
			if err := t.configureResource(r, k, standbys); err != nil {
				r.SetConfigurationError(err)
				t.log.Tracef("postponed resource %s configuration error: %s", k, err)
				t._resources = append(t._resources, r)
				continue
			}
			dur := time.Now().Sub(rBegin)
			t.log.Tracef("postponed resource %s configured in %s", k, dur)
			t._resources = append(t._resources, r)
		}
	}
	t.resources = t._resources
	t._resources = nil
	t.unsupported = unsupported
	dur := time.Now().Sub(begin)
	t.log.Tracef("%d resources configured in %s", len(t.resources), dur)
	return
}

func (t *actor) ReconfigureResource(r resource.Driver) error {
	return t.configureResource(r, r.RID(), StandbyOf(t.config, ""))
}

func (t *actor) configureResource(r resource.Driver, rid string, standbys map[string]Standby) error {
	r.SetRID(rid)
	r.SetObject(t)
	// Said first: a resource failing on another keyword is standby or not
	// as the daemon reads it.
	standby, isStandby := standbys[rid]
	r.SetStandby(isStandby, standby.For)
	m := manifest.Get(r)
	// Read first too: the loop on the keywords, in the random order of a map,
	// ends on the first error, the subset read or not. The resource would be in
	// the set of the resources with no subset, then in the one of its subset once
	// the action configures it again, and run twice.
	if kw, ok := m.Attrs[manifest.KWSubset.Name()].(*keywords.Keyword); ok {
		if val, err := t.config.EvalKeywordAs(key.New(rid, kw.Option), kw, ""); err == nil {
			if err := kw.SetValue(r, val); err != nil {
				return fmt.Errorf("%s.%s: %w", rid, kw.Option, err)
			}
		}
	}
	getDNS := func() ([]string, error) {
		n, err := t.Node()
		if err != nil {
			return nil, err
		}
		return n.Nameservers()
	}
	getCNIConfig := func() (string, error) {
		n, err := t.Node()
		if err != nil {
			return "", err
		}
		return n.CNIConfig()
	}
	getCNIPlugins := func() (string, error) {
		n, err := t.Node()
		if err != nil {
			return "", err
		}
		return n.CNIPlugins()
	}
	getPRKey := func() (string, error) {
		n, err := t.Node()
		if err != nil {
			return "", err
		}
		key, err := n.PRKey()
		if err != nil {
			return key, err
		}
		return scsi.StripPRKey(key), nil
	}

	if v, err := attr.Has(r, "Key"); err != nil {
		return err
	} else if v {
		prKey, err := getPRKey()
		if err != nil {
			return err
		}
		err = attr.SetValue(r, "Key", prKey)
		if err != nil {
			return err
		}
	}

	setAttr := func(c manifest.Context) error {
		switch {
		case c.Ref == "object.path":
			if err := attr.SetValue(r, c.Attr, t.path); err != nil {
				return err
			}
		case c.Ref == "object.drpnodes":
			if nodes, err := t.DRPNodes(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, nodes); err != nil {
				return err
			}
		case c.Ref == "object.encapnodes":
			if nodes, err := t.EncapNodes(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, nodes); err != nil {
				return err
			}
		case c.Ref == "object.nodes":
			if nodes, err := t.Nodes(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, nodes); err != nil {
				return err
			}
		case c.Ref == "object.parents":
			if l, err := t.config.GetStringsStrict(key.New("DEFAULT", "parents")); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, l); err != nil {
				return err
			}
		case c.Ref == "object.peers":
			if nodes, err := t.Peers(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, nodes); err != nil {
				return err
			}
		case c.Ref == "object.id":
			if err := attr.SetValue(r, c.Attr, t.ID()); err != nil {
				return err
			}
		case c.Ref == "object.topology":
			if err := attr.SetValue(r, c.Attr, t.Topology()); err != nil {
				return err
			}
		case c.Ref == "object.domain":
			s := t.Domain()
			if err := attr.SetValue(r, c.Attr, s); err != nil {
				return err
			}
		case c.Ref == "object.fqdn":
			s := t.FQDN()
			if err := attr.SetValue(r, c.Attr, s); err != nil {
				return err
			}
		case c.Ref == "object.dns_domain":
			if err := attr.SetValue(r, c.Attr, t.DNSDomain()); err != nil {
				return err
			}
		case c.Ref == "object.dns_fqdn":
			if err := attr.SetValue(r, c.Attr, t.DNSFQDN()); err != nil {
				return err
			}
		case c.Ref == "object.env":
			if err := attr.SetValue(r, c.Attr, t.Env()); err != nil {
				return err
			}
		case c.Ref == "node.env":
			if node, err := t.Node(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, node.Env()); err != nil {
				return err
			}
		case c.Ref == "node.dns":
			if dns, err := getDNS(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, dns); err != nil {
				return err
			}
		case c.Ref == "cni.config":
			if s, err := getCNIConfig(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, s); err != nil {
				return err
			}
		case c.Ref == "cni.plugins":
			if s, err := getCNIPlugins(); err != nil {
				return err
			} else if err := attr.SetValue(r, c.Attr, s); err != nil {
				return err
			}
		}
		return nil
	}
	for _, attr := range m.Attrs {
		switch o := attr.(type) {
		case *keywords.Keyword:
			k := key.New(rid, o.Option)
			var (
				val any
				err error
			)
			if o.EvalAtProvision {
				val, err = t.config.EvalKeywordDeferringAs(k, o, "", isFreeReference)
			} else {
				val, err = t.config.EvalKeywordAs(k, o, "")
			}
			if errors.Is(err, xconfig.ErrRefDeferred) {
				// Resolved by the provision, the only action reading it.
				// A value set by a former configuration, or a former
				// provision, is not kept: it is not the one the
				// configuration says now.
				r.Log().Tracef("%s keyword eval deferred to the provision: %s", k, err)
				if err := o.ResetValue(r); err != nil {
					return fmt.Errorf("%s.%s: %w", rid, o.Option, err)
				}
				continue
			}
			if err != nil {
				if o.Required {
					return err
				}
				if errors.Is(err, xconfig.ErrRefusedValue) {
					// A value written the keyword does not take is
					// not the keyword unset: running the resource
					// with its default, as a container with no
					// command for a command with a quote left
					// open, is not what the configuration says.
					return fmt.Errorf("%s: %w", k, err)
				}
				if !errors.Is(err, xconfig.ErrNoValue) {
					// An empty value is the keyword unset: the
					// zero value of the attribute is meant.
					r.Log().Tracef("%s keyword eval: %s", k, err)
				}
				continue
			}
			if err := o.SetValue(r, val); err != nil {
				return fmt.Errorf("%s.%s: %w", rid, o.Option, err)
			}
		case manifest.Context:
			if err := setAttr(o); err != nil {
				return fmt.Errorf("%s: %w", o.Attr, err)
			}
		}
	}

	// A disabled instance disables all its resources, even if they have disable=false
	if t.IsDisabled() {
		r.SetDisabled(true)
	}

	r.SetPG(t.pgConfig(rid))
	if i, ok := r.(resource.Configurer); ok {
		if err := i.Configure(); err != nil {
			return err
		}
	}
	if i, ok := r.(resource.SetSSHKeyFiler); ok {
		i.SetSSHKeyFile()
	}
	if i, ok := r.(resource.ActionResourceDepser); ok {
		deps := i.ActionResourceDeps()
		t.actionResourceDeps.RegisterSlice(deps)
	}
	//r.Log().Debug().Msgf("configured resource: %+v", r)
	return nil
}

func (t *actor) GetActionResDeps() *actionresdeps.Store {
	return t.actionResourceDeps
}

// IsDesc is a requirement of the ResourceLister interface. actor Resources() is always ascending.
func (t *actor) IsDesc() bool {
	return false
}

// IsDisabled returns true if the object config evaluates DEFAULT.disable as true.
// CRM actions are skipped on a disabled instance.
func (t *actor) IsDisabled() bool {
	k := key.Parse("disable")
	return t.config.GetBool(k)
}

func (t *actor) HardAffinity() []string {
	l, _ := t.config.Eval(key.Parse("hard_affinity"))
	return l.([]string)
}

func (t *actor) HardAntiAffinity() []string {
	l, _ := t.config.Eval(key.Parse("hard_anti_affinity"))
	return l.([]string)
}

func (t *actor) SoftAffinity() []string {
	l, _ := t.config.Eval(key.Parse("soft_affinity"))
	return l.([]string)
}

func (t *actor) SoftAntiAffinity() []string {
	l, _ := t.config.Eval(key.Parse("soft_anti_affinity"))
	return l.([]string)
}

func (t *actor) EncapNodes() ([]string, error) {
	l, err := t.config.Eval(key.Parse("encapnodes"))
	if errors.Is(err, xconfig.ErrNoKeyword) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return l.([]string), nil
}

// ResourceHandlingDevice returns the resource exposing the device p, nil for
// none.
//
// Several can: a volume group exposes the devices of its logical volumes, and
// each logical volume its own. The one handling p is the one no other of them
// rests on: a filesystem on a logical volume rests on the volume, not on its
// group, which a resize walking down from the filesystem would grow instead
// of the volume. Among those, the one exposing the fewest devices.
//
// Exposing the fewest devices alone tied a group of a single logical volume
// with the volume, and the group, first in the configuration, was taken.
func (t *actor) ResourceHandlingDevice(ctx context.Context, p device.T) (resource.Driver, error) {
	type exposedDevicer interface {
		ExposedDevices(context.Context) device.L
	}
	var candidates []deviceCandidate
	for _, r := range t.Resources() {
		h, ok := r.(exposedDevicer)
		if !ok {
			continue
		}
		if v, err := r.Provisioned(ctx); err != nil {
			return nil, err
		} else if v == provisioned.False {
			continue
		}
		exposed := h.ExposedDevices(ctx)
		if v, err := exposed.Contains(p); err != nil {
			return nil, err
		} else if v {
			candidates = append(candidates, deviceCandidate{r: r, exposed: len(exposed)})
		}
	}
	return pickDeviceHandler(ctx, candidates), nil
}

// deviceCandidate is a resource exposing a device, and how many devices it
// exposes.
type deviceCandidate struct {
	r       resource.Driver
	exposed int
}

// pickDeviceHandler returns the resource handling a device among the ones
// exposing it: the one exposing the fewest devices among those no other rests
// on.
func pickDeviceHandler(ctx context.Context, candidates []deviceCandidate) resource.Driver {
	restedOn := make(map[resource.Driver]bool)
	for _, a := range candidates {
		namer, ok := a.r.(resource.ResizeRestsOn)
		if !ok {
			continue
		}
		name := namer.ResizeRestsOn(ctx)
		if name == "" {
			continue
		}
		for _, b := range candidates {
			if provider, ok := b.r.(resource.ResizeProvides); ok && b.r != a.r && provider.ResizeProvides(ctx) == name {
				restedOn[b.r] = true
			}
		}
	}
	var found resource.Driver
	fewest := 0
	for _, c := range candidates {
		if restedOn[c.r] {
			continue
		}
		if found == nil || c.exposed < fewest {
			found = c.r
			fewest = c.exposed
		}
	}
	return found
}

// ResourceHandlingFile returns the resource hosting a filename.
// If multiple resource have a head matching the filename prefix,
// return the longuest.
// e.g.
//
//	fs#1 head is /a
//	fs#2 head is /a/b
//	ResourceHandlingFile("/a/b/c") must return fs#2
func (t *actor) ResourceHandlingFile(ctx context.Context, filename string) (resource.Driver, error) {
	type header interface {
		Head() string
	}
	var (
		longestHeadLen    int
		longestHeadDriver resource.Driver
	)
	for _, r := range t.Resources() {
		h, ok := r.(header)
		if !ok {
			continue
		}
		if v, err := r.Provisioned(ctx); err != nil {
			return nil, err
		} else if v == provisioned.False {
			continue
		}
		head := strings.TrimRight(h.Head(), "/") + "/"
		if strings.HasPrefix(filename, head) {
			if n := len(head); n > longestHeadLen {
				longestHeadLen = n
				longestHeadDriver = r
			}
		}
	}
	return longestHeadDriver, nil
}

// HasResourceSections tells the validation of the configuration that a
// section is a resource, so it reports the ones ConfigureResources ignores:
// the resource of a driver group this agent does not have, and the section
// that is no resource at all.
func (t *actor) HasResourceSections() bool {
	return true
}

// unsupportedDriverName names the driver of a section whose driver group this
// agent does not have.
func unsupportedDriverName(group, name string) string {
	if name == "" {
		return group
	}
	return group + "." + name
}

// ociEngine returns the engine the oci container and task resources of the
// object run with, the one of the node, see Node.OCIEngine. Without the node
// configuration, it is the oci virtual driver, which prefers the same.
func (t *actor) ociEngine() string {
	if t.ociEngineName != "" {
		return t.ociEngineName
	}
	n, err := t.Node()
	if err != nil {
		t.log.Warnf("oci engine: %s", err)
		return "oci"
	}
	t.ociEngineName = n.OCIEngine()
	return t.ociEngineName
}
