package daemonapi

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/network"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/keyoprbac"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/netrule"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/rootless"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
)

// configRbac refuses a configuration write the grants do not allow.
//
// What the write changes is what has to be allowed, not what the
// configuration ends up holding. A keyword already there was written by
// whoever was allowed to write it, and asking for that grant again on every
// write would make an object nobody but root can touch out of one that holds a
// single root keyword: the object administrator could not so much as fix a
// comment on a service that mounts a filesystem.
//
// An object being created has nothing to compare against, so every keyword of
// it is a change, and every keyword answers for itself.
//
// Every refusal is returned, not the first one: the author of a configuration
// learns in one write what the grants do not allow of it.
func configRbac(ctx echo.Context, p naming.Path, body []byte) error {
	return errors.Join(configRbacRefusals(ctx, p, body)...)
}

// configRbacRefusals returns the refusals of configRbac one by one, so a dry
// run or a validation says each of them, by the keyword it is about.
func configRbacRefusals(ctx echo.Context, p naming.Path, body []byte) []error {
	o, err := object.New(p, object.WithConfigData(body), object.WithVolatile(true))
	if err != nil {
		return []error{fmt.Errorf("new object: %s", err)}
	}
	configurer := o.(object.Configurer)
	cfg := configurer.Config()
	grants := grantsFromContext(ctx)

	if err := networkNamespaceRbac(p, cfg); err != nil {
		return []error{err}
	}
	if grants.HasGrant(rbac.GrantRoot) {
		return nil
	}
	from := currentConfig(p)
	l := []error{sectionNameRbac(cfg)}
	l = append(l, configRbacChangeList(grants, p.Kind, from, cfg)...)
	l = append(l,
		usrRbac(grants, p, from, cfg),
		hostIPRbac(from, cfg),
		netnsIPRbac(from, cfg),
		rootlessRbac(p, from, cfg),
	)
	l = append(l, netRuleRbac(grants, p, from, cfg)...)
	l = append(l, capDropRbac(grants, from, cfg)...)
	l = append(l, registryRbac(p, from, cfg)...)
	l = append(l, networkShareRbac(p, from, cfg)...)
	l = append(l, systemRegistryRbac(p))
	return slices.DeleteFunc(l, func(err error) bool { return err == nil })
}

// systemRegistryRbac refuses a write of a registry, a store, an array, a
// pool or a switch of the system namespace to whoever is not root, an administrator of
// that namespace included: the ones offered to every namespace from there
// are root's, their keys read as root, and their endpoints not held to the
// node.endpoint_rules, as the ones of a namespace are. A network is root's
// wherever: every node applies it as root.
func systemRegistryRbac(p naming.Path) error {
	switch p.Kind {
	case naming.KindNetwork:
		return fmt.Errorf("%w: %s: a %s requires the root grant", ErrDenied, p, p.Kind)
	case naming.KindRegistry, naming.KindStore, naming.KindArray, naming.KindPool, naming.KindSwitch:
	default:
		return nil
	}
	if p.Namespace != naming.NsSys {
		return nil
	}
	return fmt.Errorf("%w: %s: a %s of the system namespace requires the root grant", ErrDenied, p, p.Kind)
}

// networkNamespaceRbac refuses a network object outside the system
// namespace, root's included: every node applies a network as root, so it
// is root's, offered from the system namespace, and an object of another
// namespace would be none.
//
// An array or a pool outside the system namespace is one of a driver whose
// arrays or pools are namespaced, see driver.Namespaced: the nodes set up the
// disks of the other ones as root, with tools om holds to nothing. A rados
// pool of a namespace rests on a ceph array, the node reaching no cluster
// of its own for it.
func networkNamespaceRbac(p naming.Path, cfg *xconfig.T) error {
	group := driver.GroupUnknown
	switch p.Kind {
	case naming.KindNetwork:
	case naming.KindArray:
		group = driver.GroupArray
	case naming.KindPool:
		group = driver.GroupPool
	case naming.KindSwitch:
		// No switch driver is namespaced: the push logs in the switch
		// with root's keys, from the nodes.
		group = driver.GroupSwitch
	default:
		return nil
	}
	if p.Namespace == naming.NsSys {
		return nil
	}
	if group == driver.GroupUnknown {
		return fmt.Errorf("%w: %s: a %s is an object of the system namespace, as system/%s/%s", ErrDenied, p, p.Kind, p.Kind, p.Name)
	}
	typeKey := key.New("DEFAULT", "type")
	typ := cfg.GetString(typeKey)
	if !driver.IsNamespaced(driver.NewID(group, typ)) {
		return refusalOf(typeKey, fmt.Errorf("%w: %s: a %s %s is an object of the system namespace, as system/%s/%s: %s", ErrDenied, p, typ, p.Kind, p.Kind, p.Name, namespacedTypes(group)))
	}
	if p.Kind == naming.KindPool && typ == "rados" && cfg.GetString(key.New("DEFAULT", "array")) == "" {
		return refusalOf(key.New("DEFAULT", "array"), fmt.Errorf("%w: %s: a rados pool of a namespace rests on a ceph array, as array = ./array/<name>", ErrDenied, p))
	}
	return nil
}

// namespacedTypes says the types of the group an object of a namespace may
// be of.
func namespacedTypes(group driver.Group) string {
	l := make([]string, 0)
	for id := range driver.All {
		if id.Group == group && driver.IsNamespaced(id) {
			l = append(l, id.Name)
		}
	}
	slices.Sort(l)
	if len(l) == 0 {
		return "no type is one of a namespace"
	}
	return "a namespace has the types " + strings.Join(l, ", ")
}

// registryRbac refuses a write naming, in the registry keyword of a
// container or a task, a registry of another namespace whose share does not
// admit the namespace of the object, or, in the store keyword of a sync, a
// store object of another namespace that does not: the share is the consent
// of the administrator of the registry or the store to the objects of that
// namespace using it, see registryShared. A bare store name is the
// system/store/<name> object, judged on its share, or a store of the
// cluster configuration while no such object exists. The keyword is judged as it
// evaluates on every node of the object, and only what the write changes is
// refused. Root is not asked: it may write any.
//
// The pull and the sync read the share again, so a share taken back after
// the write stops them: what is judged here is who may write the reference.
func registryRbac(p naming.Path, from, to *xconfig.T) []error {
	var errs []error
	scopes := rbacScopes(from, to)
	if len(scopes) == 0 {
		scopes = []string{hostname.Hostname()}
	}
	for _, section := range to.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		var option string
		var kind naming.Kind
		switch group {
		case "task", "container":
			option, kind = "registry", naming.KindRegistry
		case "sync":
			option, kind = "store", naming.KindStore
		default:
			continue
		}
		k := key.New(section, option)
		existed := from != nil && slices.Contains(from.SectionStrings(), section)
		for _, nodename := range scopes {
			after := evaluatedOrWrittenAs(to, k, nodename)
			if after == "" || (existed && evaluatedOrWrittenAs(from, k, nodename) == after) {
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(after), "from ") {
				// A store of a sec: judged elsewhere.
				continue
			}
			if !strings.Contains(after, "/") && kind != naming.KindStore {
				// The validation refuses a bare registry name.
				continue
			}
			rp, err := naming.ParseRef(strings.TrimSpace(after), kind, p.Namespace)
			if err != nil || rp.Namespace == p.Namespace {
				// The validation refuses what names no such object.
				continue
			}
			if !strings.Contains(after, "/") && !refExists(rp) {
				// A bare name of no store object is a store of the
				// cluster configuration, which every namespace uses.
				continue
			}
			if registryShared(rp, p.Namespace) {
				continue
			}
			errs = append(errs, refusalOf(k, fmt.Errorf("%w: %s: the %s %s does not share with the %s namespace", ErrDenied, k, kind, rp, p.Namespace)))
			break
		}
	}
	return errs
}

// refExists says the object a reference names exists, as the node holds
// its configuration. It is replaced by the tests.
var refExists = func(p naming.Path) bool {
	return p.Exists()
}

// registryShared says a registry, or a store object, shares with a
// namespace, as the node holds its configuration: its share keyword names
// the namespace, or every namespace. An object the node does not hold
// shares nothing. It is replaced by the tests.
var registryShared = func(p naming.Path, namespace string) bool {
	if !p.Exists() {
		return false
	}
	ds, err := object.NewDataStore(p, object.WithVolatile(true))
	if err != nil {
		return false
	}
	return ds.Allow(namespace)
}

// keyRefusal is a refusal of a write naming the keyword it is about, or the
// section, so a dry run or a validation says which. It reads as the refusal
// it wraps.
type keyRefusal struct {
	key key.T
	err error
}

func (t keyRefusal) Error() string {
	return t.err.Error()
}

func (t keyRefusal) Unwrap() error {
	return t.err
}

// refusalOf returns err naming the keyword k it is about, and nil for no
// refusal.
func refusalOf(k key.T, err error) error {
	if err == nil {
		return nil
	}
	return keyRefusal{key: k, err: err}
}

// instanceStatusesOf returns the status of the instances of an object, by
// node, replaced by the tests.
var instanceStatusesOf = func(p naming.Path) map[string]*instance.Status {
	return instance.StatusData.GetByPath(p)
}

// stopToChange refuses a write a resource up on a node would leak by, for
// every user: a change of a keyword saying what it holds there, of its type,
// or the removal of its section, as object.CheckStopToChange says.
//
// Root forces the write, as to undo a change that left a resource it
// cannot stop: the resource stays up for root to find and undo.
func stopToChange(ctx echo.Context, p naming.Path, body []byte, force bool) error {
	if force {
		if !grantsFromContext(ctx).HasGrant(rbac.GrantRoot) {
			return fmt.Errorf("%w: force requires the root grant", ErrDenied)
		}
		return nil
	}
	from := currentConfig(p)
	if from == nil {
		return nil
	}
	o, err := object.New(p, object.WithConfigData(body), object.WithVolatile(true))
	if err != nil {
		return fmt.Errorf("new object: %s", err)
	}
	to := o.(object.Configurer).Config()
	if err := object.CheckStopToChangeOf(p, from, to, instanceStatusesOf(p), heldByOthersOf(p)); err != nil {
		return fmt.Errorf("%w: %w", ErrDenied, err)
	}
	return nil
}

// lookupNetwork returns the network of a name, replaced by the tests.
var lookupNetwork = func(name string) (network.Networker, error) {
	nw, _, err := network.Lookup(name)
	return nw, err
}

// networkShareRbac refuses a write naming, in the network keyword of an ip,
// a disk or a container resource, a network object whose share does not
// admit the namespace of the object: the share is the consent of root, who
// writes the networks, to the objects of that namespace joining it. A network
// of the cluster configuration, or an implicit one, is every namespace's.
// The keyword is judged as it evaluates on every node of the object, and
// only the networks the write adds are refused. Root is not asked.
//
// The resources read the share again when they draw from the network, so a
// share taken back after the write stops them.
func networkShareRbac(p naming.Path, from, to *xconfig.T) []error {
	var errs []error
	scopes := rbacScopes(from, to)
	if len(scopes) == 0 {
		scopes = []string{hostname.Hostname()}
	}
	for _, section := range to.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		switch group {
		case "ip", "disk", "container":
		default:
			continue
		}
		k := key.New(section, "network")
		existed := from != nil && slices.Contains(from.SectionStrings(), section)
	scopes:
		for _, nodename := range scopes {
			var before []string
			if existed {
				before = strings.Fields(evaluatedOrWrittenAs(from, k, nodename))
			}
			for _, name := range strings.Fields(evaluatedOrWrittenAs(to, k, nodename)) {
				if slices.Contains(before, name) {
					continue
				}
				nw, err := lookupNetwork(name)
				if err != nil || nw == nil || network.Usable(nw, p.Namespace) {
					// The drivers refuse a name of no network.
					continue
				}
				errs = append(errs, refusalOf(k, fmt.Errorf("%w: %s: the network %s, %s, does not share with the %s namespace", ErrDenied, k, name, nw.Path(), p.Namespace)))
				break scopes
			}
		}
	}
	return errs
}

// hostIPRbac refuses a write giving an ip.host resource an address of a
// network other than a lan one, or another network than the one root gave an
// address it named.
//
// The keyword policy lets a user holding no root grant have an ip.host draw
// its address from a network, the network saying the address, the interface
// and the netmask. Only a lan network, a range root made for the cluster on a
// segment the nodes share, is one to draw a node address from: the addresses
// of a bridge network are the node's own bridge, and the ones of a
// routed_bridge the subnet of the node. The network type is known here, from
// the cluster configuration, and not where the keywords are.
//
// Only what the write changes is judged: the type or the network of the
// section, on any node the object runs on.
func hostIPRbac(from, to *xconfig.T) error {
	scopes := rbacScopes(from, to)
	defaultType := driver.DefaultDriver[driver.NewGroup("ip")]
	typeOf := func(cfg *xconfig.T, section, nodename string) string {
		if s := evaluatedOrWrittenAs(cfg, key.New(section, "type"), nodename); s != "" {
			return s
		}
		return defaultType
	}
	for _, section := range to.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		if group != "ip" {
			continue
		}
		kn := key.New(section, "network")
		for _, nodename := range scopes {
			if typeOf(to, section, nodename) != "host" {
				continue
			}
			name := evaluatedOrWrittenAs(to, kn, nodename)
			if from != nil && len(from.Keys(section)) > 0 &&
				typeOf(from, section, nodename) == "host" &&
				evaluatedOrWrittenAs(from, kn, nodename) == name {
				continue
			}
			if name == "" {
				// The keyword policy refused it, or root named the address.
				continue
			}
			if evaluatedOrWrittenAs(to, key.New(section, "name"), nodename) != "" {
				return refusalOf(kn, fmt.Errorf("%w: %s on %s: the network of an address root named requires the root grant", ErrDenied, section, nodename))
			}
			nw, err := lookupNetwork(name)
			if err != nil {
				return refusalOf(kn, fmt.Errorf("%s: network %s: %w", section, name, err))
			}
			if nw == nil {
				return refusalOf(kn, fmt.Errorf("%w: %s on %s: no network %s to draw the address from", ErrDenied, section, nodename, name))
			}
			if i, ok := nw.(network.ClusterWider); !ok || !i.IsClusterWide() {
				return refusalOf(kn, fmt.Errorf("%w: %s on %s: a host address drawn from network %s, a %s network rather than a lan one, requires the root grant", ErrDenied, section, nodename, name, nw.Type()))
			}
		}
	}
	return nil
}

// netnsIPRbac refuses a write having an ip.netns resource join a layer 2
// network, as a l2_bridge one.
//
// The keyword policy lets a user holding no root grant have an ip.netns draw
// its address from a network, relying on the driver to refuse a network
// handing out none. A layer 2 network hands out none and is joined all the
// same: the container is plugged into a segment om neither addresses nor
// filters, where it speaks from any address, and answers for the dhcp server
// or the router of the hosts and guests of the segment. Which containers
// join such a segment is root's to say. The network type is known here, from
// the cluster configuration, and not where the keywords are.
//
// Only what the write changes is judged: the type or the network of the
// section, on any node the object runs on.
func netnsIPRbac(from, to *xconfig.T) error {
	scopes := rbacScopes(from, to)
	defaultType := driver.DefaultDriver[driver.NewGroup("ip")]
	typeOf := func(cfg *xconfig.T, section, nodename string) string {
		if s := evaluatedOrWrittenAs(cfg, key.New(section, "type"), nodename); s != "" {
			return s
		}
		return defaultType
	}
	for _, section := range to.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		if group != "ip" {
			continue
		}
		kn := key.New(section, "network")
		for _, nodename := range scopes {
			if typeOf(to, section, nodename) != "netns" {
				continue
			}
			name := evaluatedOrWrittenAs(to, kn, nodename)
			if name == "" {
				continue
			}
			if from != nil && len(from.Keys(section)) > 0 &&
				typeOf(from, section, nodename) == "netns" &&
				evaluatedOrWrittenAs(from, kn, nodename) == name {
				continue
			}
			nw, err := lookupNetwork(name)
			if err != nil {
				return refusalOf(kn, fmt.Errorf("%s: network %s: %w", section, name, err))
			}
			if nw == nil {
				// Not a network: the driver refuses it.
				continue
			}
			if i, ok := nw.(network.Layer2er); ok && i.IsLayer2() {
				return refusalOf(kn, fmt.Errorf("%w: %s on %s: joining network %s, a %s segment om neither addresses nor filters, requires the root grant", ErrDenied, section, nodename, name, nw.Type()))
			}
		}
	}
	return nil
}

// usrRbac refuses a write of a user giving it more than the writer holds.
//
// A user is its grants: whoever writes the grant keyword of a user, or the
// certificate name it authenticates by, decides what that user may do. So the
// grants a write adds must all be held by the writer, as v2 required, and the
// cn of a user is changed by root alone. Without it, an administrator of the
// system namespace, where the users live, made a user granted root, and was
// root.
//
// The grants the user already holds are not asked for again: an
// administrator can still edit, and take grants away from, a user they could
// not have made.
func usrRbac(grants rbac.Grants, p naming.Path, from, to *xconfig.T) error {
	if p.Kind != naming.KindUsr {
		return nil
	}
	grantKey := key.New("DEFAULT", "grant")
	cnKey := key.New("DEFAULT", "cn")
	var held []string
	// The cn defaults to the name of the user, which is the certificate
	// the user is issued anyway, so a new user may have that one.
	heldCN := p.Name
	if from != nil {
		held = from.GetStrings(grantKey)
		heldCN, _ = from.EvalNoConv(cnKey)
	}
	var added rbac.Grants
	for _, s := range to.GetStrings(grantKey) {
		if !slices.Contains(held, s) {
			added = append(added, rbac.Grant(s))
		}
	}
	if l := grants.Uncovered(added...); len(l) > 0 {
		return refusalOf(grantKey, fmt.Errorf("%w: %s: granting %s requires holding it", ErrDenied, p, l))
	}
	if cn, _ := to.EvalNoConv(cnKey); cn != heldCN {
		return refusalOf(cnKey, fmt.Errorf("%w: %s: setting the cn of a user requires the root grant", ErrDenied, p))
	}
	// The local logins a user is bound to authenticate as that user on the
	// user socket, as the certificate named by its cn does.
	uxuserKey := key.New("DEFAULT", "uxuser")
	var heldUX string
	if from != nil {
		heldUX = strings.Join(from.GetStrings(uxuserKey), " ")
	}
	if strings.Join(to.GetStrings(uxuserKey), " ") != heldUX {
		return refusalOf(uxuserKey, fmt.Errorf("%w: %s: setting the uxuser of a user requires the root grant", ErrDenied, p))
	}
	// The share of a user hands its keys, which root alone reads, to the
	// objects of the namespaces named: they authenticate as that user.
	shareKey := key.New("DEFAULT", "share")
	var heldShare string
	if from != nil {
		heldShare, _ = from.GetStrict(shareKey)
	}
	if share, _ := to.GetStrict(shareKey); strings.Join(strings.Fields(share), " ") != strings.Join(strings.Fields(heldShare), " ") && !grants.HasGrant(rbac.GrantRoot) {
		return refusalOf(shareKey, fmt.Errorf("%w: %s: setting the share of a user requires the root grant", ErrDenied, p))
	}
	return nil
}

// rootlessRbac refuses a write having a container run as an account its
// namespace does not allow.
//
// The account a rootless container runs as reaches everything else it owns
// on the node, so the namespace configuration lists the ones a namespace may
// use, and a user holding no root grant may not name another. Root is not
// bound by the list.
//
// The account is judged as the keywords evaluate, on every node of the
// object, the way the other keywords are: rootless_user can be a reference,
// or be written for one node alone. Only what the write changes is judged, so
// an object whose account the squatter stopped allowing can still be edited,
// and is said to be running as a disallowed account by its status instead.
func rootlessRbac(p naming.Path, from, to *xconfig.T) error {
	var allowed *rootless.Allowed
	scopes := rbacScopes(from, to)
	for _, section := range to.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		if group != "container" && group != "task" {
			continue
		}
		ku := key.New(section, "rootless_user")
		kg := key.New(section, "rootless_group")
		for _, nodename := range scopes {
			u := evaluatedOrWrittenAs(to, ku, nodename)
			g := evaluatedOrWrittenAs(to, kg, nodename)
			if u == "" {
				continue
			}
			if from != nil && len(from.Keys(section)) > 0 &&
				evaluatedOrWrittenAs(from, ku, nodename) == u &&
				evaluatedOrWrittenAs(from, kg, nodename) == g {
				continue
			}
			if allowed == nil {
				a, err := rootless.Load(p.Namespace)
				if err != nil {
					return refusalOf(ku, fmt.Errorf("read the rootless accounts of the %s namespace: %w", p.Namespace, err))
				}
				allowed = &a
			}
			if err := allowed.Check(u, g); err != nil {
				return refusalOf(ku, fmt.Errorf("%w: %s runs as %s on %s: %w", ErrDenied, section, u, nodename, err))
			}
		}
	}
	return nil
}

// netRuleRbac refuses a write adding, to a net_rules keyword, a rule
// allowing or denying, naming an object of another namespace than the one of the object,
// or another namespace, as keyoprbac.DeniedNetRules says.
//
// The keyword policy judges a value by itself, and what is another
// namespace depends on the one of the object, known here. The rules are
// judged as the keywords evaluate, on every node of the object, their
// references expanded, and a section taking them from DEFAULT is judged as
// one writing them. Only what the write adds is refused: a section root
// wrote such a rule in can still be edited, the rule left as it is.
//
// A rule reading its addresses from a datastore of another namespace is
// refused unless the datastore shares its keys with the namespace of the
// object, see netDatastoreShared: the keyword policy sees values only, and
// the datastores are known here.
func netRuleRbac(grants rbac.Grants, p naming.Path, from, to *xconfig.T) []error {
	var errs []error
	localhost := hostname.Hostname()
	// The node of the request is weighed first: a rule refused on every
	// node, as one of DEFAULT, is refused as written, whatever the names
	// of the other nodes sort before.
	scopes := []string{localhost}
	for _, nodename := range rbacScopes(from, to) {
		if nodename != localhost {
			scopes = append(scopes, nodename)
		}
	}
	valueAs := rbacValueAs
	for _, section := range to.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		if group != "app" && group != "task" && group != "container" {
			continue
		}
		existed := from != nil && slices.Contains(from.SectionStrings(), section)
		for _, option := range []string{netrule.Keyword} {
			k := key.New(section, option)
			for _, nodename := range scopes {
				after := valueAs(to, k, nodename)
				if after == "" {
					continue
				}
				before := ""
				if existed {
					before = valueAs(from, k, nodename)
				}
				err := keyoprbac.DeniedNetRules(grants, p.Namespace, option, before, after, netDatastoreShared)
				if err == nil {
					continue
				}
				if nodename == localhost {
					errs = append(errs, refusalOf(k, fmt.Errorf("%w: %s: %w", ErrDenied, k, err)))
				} else {
					errs = append(errs, refusalOf(k, fmt.Errorf("%w: %s on %s: %w", ErrDenied, k, nodename, err)))
				}
				break
			}
		}
	}
	return errs
}

// rbacValueAs returns the value of the keyword as it evaluates on the node,
// its references expanded, and as written, in the section or in DEFAULT,
// when it does not evaluate.
func rbacValueAs(cfg *xconfig.T, k key.T, nodename string) string {
	if cfg.Referrer != nil {
		if kw := cfg.Referrer.KeywordLookup(k, cfg.SectionType(k)); kw != nil {
			if v, err := cfg.EvalKeywordAs(k, kw, nodename); err == nil {
				return xconfig.EvaluatedString(v)
			}
		}
	}
	// As written, in the section or in DEFAULT: a reference that does not
	// evaluate is judged as one to another namespace.
	if s := cfg.Get(k); s != "" {
		return s
	}
	return cfg.Get(key.New("DEFAULT", k.Option))
}

// capDropRbac refuses a write taking a capability out of the cap_drop of a
// container or a task, as keyoprbac.DeniedCapDrop says: the keyword policy
// judges a value by itself, and what a write takes out depends on the value
// before it. The values are judged as they evaluate, on every node of the
// object, their references expanded, and from DEFAULT, so a drop is not
// lifted by a reference, a scope or an unset either. A section taken away
// runs no container, and lifts nothing. A section created is judged against
// DEFAULT, as it reads before the write: a drop root wrote there binds the
// containers of the object, the ones created after it too. So the DEFAULT
// drop is judged as a container of neither configuration reads it: it is not
// lifted while no container reads it, nor with the containers taken away in
// the same write, to be created again after.
func capDropRbac(grants rbac.Grants, from, to *xconfig.T) []error {
	if from == nil {
		return nil
	}
	var errs []error
	localhost := hostname.Hostname()
	scopes := []string{localhost}
	for _, nodename := range rbacScopes(from, to) {
		if nodename != localhost {
			scopes = append(scopes, nodename)
		}
	}
	// judge refuses the write when the value k reads is lessened on a
	// node, the refusal naming the keyword as.
	judge := func(k, as key.T) {
		for _, nodename := range scopes {
			before := rbacValueAs(from, k, nodename)
			if before == "" {
				continue
			}
			err := keyoprbac.DeniedCapDrop(grants, k.Option, before, rbacValueAs(to, k, nodename))
			if err == nil {
				continue
			}
			if nodename == localhost {
				errs = append(errs, refusalOf(as, fmt.Errorf("%w: %s: %w", ErrDenied, as, err)))
			} else {
				errs = append(errs, refusalOf(as, fmt.Errorf("%w: %s on %s: %w", ErrDenied, as, nodename, err)))
			}
			return
		}
	}
	for _, section := range to.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		if group != "task" && group != "container" {
			continue
		}
		k := key.New(section, "cap_drop")
		judge(k, k)
	}
	judge(key.New(unusedSection("container#capdrop", from, to), "cap_drop"), key.New("DEFAULT", "cap_drop"))
	return errs
}

// unusedSection is a section named as prefix, or as prefix followed by a
// number, that none of the configurations holds.
func unusedSection(prefix string, cfgs ...*xconfig.T) string {
	used := func(section string) bool {
		for _, cfg := range cfgs {
			if cfg != nil && slices.Contains(cfg.SectionStrings(), section) {
				return true
			}
		}
		return false
	}
	section := prefix
	for i := 1; used(section); i++ {
		section = fmt.Sprintf("%s%d", prefix, i)
	}
	return section
}

// netDatastoreShared says a datastore shares its keys with a namespace, as
// the node holds its configuration: its share keyword names the namespace,
// or every namespace. It is replaced by the tests.
//
// It is the consent of the administrator of the datastore to the objects of
// that namespace reading its keys, the one the keys a resource installs are
// read under: a rule reading the addresses of such a key asks for no grant
// on the namespace of the datastore. A datastore the node does not hold, or
// can not read, shares nothing: a consent not read is none.
//
// The sharing may be taken back after the rule is written: the rule then
// resolves to nothing, the sharing being read again at every resolution,
// see netrule.View.Key. What is judged here is only who may write the rule.
var netDatastoreShared = func(datastore naming.Path, namespace string) bool {
	if !datastore.Exists() {
		return false
	}
	ds, err := object.NewDataStore(datastore, object.WithVolatile(true))
	if err != nil {
		return false
	}
	return ds.Allow(namespace)
}

// currentConfig is the configuration the object holds before the write, and
// nil when it holds none.
//
// A configuration this cannot read is read as none, so the write answers for
// every keyword it lands: a comparison that could not be made is not a
// comparison that found nothing.
func currentConfig(p naming.Path) *xconfig.T {
	if !file.Exists(p.ConfigFile()) {
		return nil
	}
	o, err := object.New(p, object.WithVolatile(true))
	if err != nil {
		return nil
	}
	configurer, ok := o.(object.Configurer)
	if !ok {
		return nil
	}
	return configurer.Config()
}

// sectionNameRbac refuses a section named with a character no resource id is
// made of.
//
// The policy judges a section by the driver group before its '#', and the
// rest of the name is the id of the resource, which names its paths on the
// node and is written in the commands the drivers run: a "fs#x/../.." is a
// flag the policy allows, kept outside the var directory of the object.
// Parsing refuses such an id, so the resource would be silently ignored: the
// write is refused instead, so its author knows.
func sectionNameRbac(cfg *xconfig.T) error {
	for _, section := range cfg.SectionStrings() {
		if strings.HasPrefix(section, "subset#") {
			continue
		}
		if err := resourceid.CheckName(section); err != nil {
			return refusalOf(key.T{Section: section}, fmt.Errorf("%w: section %s: %w", ErrDenied, section, err))
		}
	}
	return nil
}

// configRbacChanges checks the keywords a write changes against the policy,
// and returns every refusal.
func configRbacChanges(grants rbac.Grants, kind naming.Kind, from, to *xconfig.T) error {
	return errors.Join(configRbacChangeList(grants, kind, from, to)...)
}

// configRbacChangeList returns the refusals of configRbacChanges one by one.
func configRbacChangeList(grants rbac.Grants, kind naming.Kind, from, to *xconfig.T) []error {
	var errs []error
	scopes := rbacScopes(from, to)
	for _, section := range to.SectionStrings() {
		keys := to.Keys(section)
		set := inheritingSetter(kind, to, section, keys)
		for _, option := range keys {
			k := key.New(section, option)
			nodename, changed := keyChangedOn(from, to, k, scopes)
			if !changed {
				// The keywords of a section mean what its driver makes of
				// them: one written under a type reading nothing of it
				// says something the day the type changes, which is
				// the write that decides it.
				for _, nodename := range typeChangedOn(from, to, section, scopes) {
					value := evaluatedOrWrittenAs(to, k, nodename)
					if err := driverRbacOn(grants, kind, to, k, value, set, nodename); err != nil {
						errs = append(errs, err)
					}
				}
				continue
			}
			if followsObjectSize(kind, from, to, k) {
				continue
			}
			// The value judged is the one the keyword takes where it
			// changed, which is not always the one it takes here.
			kop := keyop.T{
				Key:   k,
				Op:    keyop.Set,
				Value: evaluatedOrWrittenAs(to, k, nodename),
				Index: 0,
			}
			if err := keyopRbacOn(grants, kind, kop, set, nodename); err != nil {
				errs = append(errs, err)
				continue
			}
			if err := driverRbacOn(grants, kind, to, k, kop.Value, set, nodename); err != nil {
				errs = append(errs, err)
			}
		}
		if err := sectionDriverRbac(grants, kind, from, to, section, set, scopes); err != nil {
			errs = append(errs, err)
		}
		errs = append(errs, inheritedRbac(grants, kind, from, to, section, set, scopes)...)
	}
	if err := encapRbac(grants, from, to, scopes); err != nil {
		errs = append(errs, err)
	}
	if from == nil {
		return errs
	}
	// A keyword the write takes away is a change like the ones it makes. A
	// user who may not set a keyword may not unset it either, and a section
	// deleted is every keyword of it unset.
	for _, section := range from.SectionStrings() {
		keys := from.Keys(section)
		set := inheritingSetter(kind, from, section, keys)
		for _, option := range keys {
			k := key.New(section, option)
			if to.HasKey(k) {
				continue
			}
			if err := keyUnsetRbac(grants, kind, k, evaluatedOrWritten(from, k), set); err != nil {
				errs = append(errs, err)
				continue
			}
			if err := driverRbacOn(grants, kind, from, k, "", set, ""); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errs
}

// inheritedRbac checks the keywords a resource section takes from DEFAULT,
// which it does not write.
//
// A keyword a section does not write takes the value of DEFAULT, under its
// own name or the one its DefaultOption gives. The policy judges a keyword by
// the section it is written in, and the DEFAULT rules know nothing of the
// keywords of the drivers: a privileged, a volume_mounts or a devices written
// in DEFAULT was let through, and every container and task of the object ran
// with it. So the value a section inherits is judged as the keyword of that
// section it is, by its rule, where the write changes it: a DEFAULT keyword
// changed, a section added under a DEFAULT keyword, or a keyword of the
// section taken away, which uncovers the DEFAULT one.
//
// A DEFAULT keyword no section inherits changes nothing yet, and is judged
// when a section comes to inherit it. A section added under a value root
// wrote in DEFAULT is refused all the same: root let it in for the sections
// it saw, and the user writes the value they may in the section instead.
func inheritedRbac(grants rbac.Grants, kind naming.Kind, from, to *xconfig.T, section string, set keyoprbac.Section, scopes []string) []error {
	if to.Referrer == nil {
		return nil
	}
	group, _, _ := strings.Cut(section, "#")
	if !driver.NewGroup(group).IsValid() {
		return nil
	}
	defaults := defaultOptions(from, to)
	if len(defaults) == 0 {
		return nil
	}
	existed := from != nil && slices.Contains(from.SectionStrings(), section)
	localhost := hostname.Hostname()
	var errs []error
	for _, option := range object.KeywordOptions(kind, section) {
		k := key.New(section, option)
		kw := to.Referrer.KeywordLookup(k, to.SectionType(k))
		if !inheritsFromDefault(kw) || !defaults[kw.DefaultKey().Option] {
			continue
		}
		for _, nodename := range append([]string{localhost}, scopes...) {
			if writesKeywordAs(to, k, kw, nodename) {
				// The section says what it takes there: the write of
				// that keyword is judged as written.
				continue
			}
			before := ""
			if existed {
				before = inheritedAs(from, k, kw, nodename)
			}
			after := inheritedAs(to, k, kw, nodename)
			if before == after {
				continue
			}
			var err error
			if after == "" {
				err = keyoprbac.DeniedUnset(grants, kind, section, option, before, set)
			} else if err = keyoprbac.Denied(grants, kind, section, option, after, set); err == nil {
				typ := to.GetStringAs(key.New(section, "type"), nodename)
				if typ == "" {
					typ = driver.DefaultDriver[driver.NewGroup(group)]
				}
				err = keyoprbac.DeniedByDriver(grants, kind, section, option, after, typ, set)
			}
			if err == nil {
				continue
			}
			on := ""
			if nodename != localhost {
				on = " on " + nodename
			}
			origin := "DEFAULT." + kw.DefaultKey().Option
			if after == "" {
				errs = append(errs, refusalOf(k, fmt.Errorf("%w: unset %s=%s%s, inherited from %s: %w", ErrDenied, k, before, on, origin, err)))
			} else {
				errs = append(errs, refusalOf(k, fmt.Errorf("%w: %s=%s%s, inherited from %s: %w", ErrDenied, k, after, on, origin, err)))
			}
			break
		}
	}
	return errs
}

// inheritsFromDefault says a keyword of a resource section takes the value
// of DEFAULT when the section does not write it.
func inheritsFromDefault(kw *keywords.Keyword) bool {
	if kw == nil || kw.Option == "" || kw.Option == "*" || kw.Section == "DEFAULT" {
		return false
	}
	return kw.Inherit != keywords.InheritLeaf
}

// writesKeywordAs says a section writes a keyword, under its name or an
// alias, for nodename: scoped to it, to a node set it is in, or for every
// node. A keyword written for one node alone leaves the others to DEFAULT,
// so the section is asked node by node, as the configuration resolves it.
func writesKeywordAs(cfg *xconfig.T, k key.T, kw *keywords.Keyword, nodename string) bool {
	options := append([]string{kw.Option}, kw.Aliases...)
	has := func(scope string) bool {
		for _, o := range options {
			if scope != "" {
				o += "@" + scope
			}
			if cfg.HasKey(key.New(k.Section, o)) {
				return true
			}
		}
		return false
	}
	if has(nodename) || has("") {
		return true
	}
	for scope, in := range map[string]func(string) (bool, error){
		"nodes":      cfg.IsInNodes,
		"drpnodes":   cfg.IsInDRPNodes,
		"encapnodes": cfg.IsInEncapNodes,
	} {
		if !has(scope) {
			continue
		}
		// A node set that can not be read is not taken to hold the
		// node: the value DEFAULT gives there is judged, on the safe
		// side of a refusal.
		if ok, err := in(nodename); ok && err == nil {
			return true
		}
	}
	return false
}

// defaultOptions returns the options written in DEFAULT, for any node, in
// the configurations.
func defaultOptions(cfgs ...*xconfig.T) map[string]bool {
	m := make(map[string]bool)
	for _, cfg := range cfgs {
		if cfg == nil {
			continue
		}
		for _, option := range cfg.Keys("DEFAULT") {
			option, _, _ = strings.Cut(option, "@")
			m[option] = true
		}
	}
	return m
}

// inheritedAs is the value a keyword a section does not write takes on
// nodename, as it evaluates, or as DEFAULT writes it when it does not.
func inheritedAs(cfg *xconfig.T, k key.T, kw *keywords.Keyword, nodename string) string {
	v, err := cfg.EvalKeywordAs(k, kw, nodename)
	if err != nil {
		return cfg.Get(kw.DefaultKey())
	}
	return xconfig.EvaluatedString(v)
}

// inheritingSetter answers whether an option is set in a section, written
// there or taken from DEFAULT: a rule about the setup of a section, as the
// address of an ip named or drawn from a network, reads what the resource
// runs with, wherever it is written.
func inheritingSetter(kind naming.Kind, cfg *xconfig.T, section string, keys []string) keyoprbac.Section {
	written := sectionSetter(keys)
	defaults := defaultOptions(cfg)
	return func(option string) bool {
		if written(option) {
			return true
		}
		if cfg.Referrer == nil || section == "DEFAULT" {
			return false
		}
		k := key.New(section, option)
		kw := cfg.Referrer.KeywordLookup(k, cfg.SectionType(k))
		return inheritsFromDefault(kw) && defaults[kw.DefaultKey().Option]
	}
}

// typeChangedOn returns the nodes a write changes the type of a section on, as
// driverRbacOn reads it: a type written for one node changes nothing of the
// keyword as the other ones read it.
func typeChangedOn(from, to *xconfig.T, section string, scopes []string) []string {
	if from == nil {
		return nil
	}
	k := key.New(section, "type")
	l := make([]string, 0)
	for _, nodename := range scopes {
		if from.GetStringAs(k, nodename) != to.GetStringAs(k, nodename) {
			l = append(l, nodename)
		}
	}
	return l
}

// encapRbac refuses a kvm guest with encapsulated nodes to a user holding no
// root grant.
//
// The node reaches a guest by name, as root, to run the actions of what the
// guest is said to host: a name of the object could be the one of another
// host, and what answers there would be run commands the user chose. A
// container is reached through its engine, which only reaches the container.
func encapRbac(grants rbac.Grants, from, to *xconfig.T, scopes []string) error {
	if grants.HasGrant(rbac.GrantRoot) {
		return nil
	}
	encapNodes := key.New("DEFAULT", "encapnodes")
	for _, section := range to.SectionStrings() {
		if !strings.HasPrefix(section, "container#") {
			continue
		}
		k := key.New(section, "type")
		for _, nodename := range scopes {
			if to.GetStringAs(encapNodes, nodename) == "" || to.GetStringAs(k, nodename) != "kvm" {
				continue
			}
			if from != nil && from.GetStringAs(encapNodes, nodename) == to.GetStringAs(encapNodes, nodename) && from.GetStringAs(k, nodename) == "kvm" {
				// Root set it up: the write is about something else.
				continue
			}
			return refusalOf(encapNodes, fmt.Errorf("%w: %s with encapnodes on %s: requires the root grant", ErrDenied, section, nodename))
		}
	}
	return nil
}

// sectionDriverRbac checks the driver a section runs when it names none.
//
// A rule about a driver type is asked about a keyword, and a section writing
// no type gives it no keyword to ask about. It runs the driver its group falls
// back to all the same: a task writing no type runs its command on the node
// exactly as "type = host" does, and that is refused where the fallback is not
// written only because nothing looked.
//
// So the fallback is checked as though it had been written. It is checked when
// the section is new to the object, and when the write is what stopped the
// section naming a type, which are the two ways a section comes to run a
// driver it does not name.
//
// It is asked node by node, because a type is a keyword like any other and can
// be written for one node alone: a section naming a type on one node names
// nothing on the others, and runs the fallback there. Reading "a type is
// written" as "a type is written everywhere" turned the check into a way
// around itself.
func sectionDriverRbac(grants rbac.Grants, kind naming.Kind, from, to *xconfig.T, section string, set keyoprbac.Section, scopes []string) error {
	group, _, _ := strings.Cut(section, "#")
	name := driver.DefaultDriver[driver.NewGroup(group)]
	if name == "" {
		// A group with no fallback runs nothing it was not told to run.
		return nil
	}
	k := key.New(section, "type")
	for _, nodename := range scopes {
		if to.GetStringAs(k, nodename) != "" {
			// The section names what it runs there, and that keyword was
			// checked as the keyword it is.
			continue
		}
		if from != nil && len(from.Keys(section)) > 0 && from.GetStringAs(k, nodename) == "" {
			// The section ran this driver there before the write too.
			continue
		}
		if err := keyoprbac.Denied(grants, kind, section, "type", name, set); err != nil {
			return refusalOf(k, fmt.Errorf("%w: %s runs the %s driver on %s, which it does not name: %w", ErrDenied, section, name, nodename, err))
		}
	}
	return nil
}

// followsObjectSize says a keyword changed only because the size of the
// volume it points at changed.
//
// A pool writes the size of the resource it serves as a reference to
// DEFAULT.size, so that growing the volume grows the storage and the claim
// the cluster rations it by, together and in step. Reading that as a write of
// a volume resource would leave the administrator of the namespace unable to
// grow the volume at all, which is the one thing a claim is for.
//
// It is the narrowest reading of that arrangement: the size option, the whole
// value a reference to the size of the object, and the same before the write
// and after it. A keyword pointed at another one is not opened by it
// otherwise, so a root-only "pre_start = {env.cmd}" still answers for a write
// of the env keyword it reads.
func followsObjectSize(kind naming.Kind, from, to *xconfig.T, k key.T) bool {
	const ref = "{DEFAULT.size}"
	if kind != naming.KindVol || k.Option != "size" || k.Section == "DEFAULT" {
		return false
	}
	return from != nil && from.Get(k) == ref && to.Get(k) == ref
}

// keyChangedOn says whether a write changes what a keyword means, and on
// which node it changed it.
//
// The written value is not the whole of it. A keyword can hold a reference,
// and moving what it refers to changes the keyword without touching it: a
// root-only "pre_start = {env.cmd}" is rewritten by any write of env.cmd,
// however many references deep it sits. So the values are compared as they
// evaluate, which is what resolves those references.
//
// They are compared on every node the object runs on, before and after,
// because a keyword can be written once per node: a reference that resolves
// the same here can resolve to something else on a peer. A node the write
// adds makes every keyword new there, which is the comparison finding nothing
// to compare against.
func keyChangedOn(from, to *xconfig.T, k key.T, scopes []string) (string, bool) {
	localhost := hostname.Hostname()
	if from == nil || !from.HasKey(k) {
		return localhost, true
	}
	if from.Get(k) != to.Get(k) {
		return localhost, true
	}
	// This node is asked first, so a keyword that changed everywhere is
	// answered for plainly rather than named after a peer.
	for _, nodename := range append([]string{localhost}, scopes...) {
		a, errA := from.EvalAs(k, nodename)
		b, errB := to.EvalAs(k, nodename)
		if errA != nil || errB != nil {
			// A value that cannot be read cannot be said to be unchanged.
			return nodename, true
		}
		if xconfig.EvaluatedString(a) != xconfig.EvaluatedString(b) {
			return nodename, true
		}
	}
	return "", false
}

// rbacScopes is the nodes the keywords are compared on: the ones the object
// runs on before the write and after it, its drp nodes and its encap nodes
// with them, and this one, which answers for a configuration that names no
// node. A keyword scoped to a drp node, as cap_drop@drpnodes, is one the
// object runs with there, and one scoped to an encap node, as
// cap_drop@encapnodes, is one the agent of the guest runs its encapsulated
// resources with.
func rbacScopes(cfgs ...*xconfig.T) []string {
	set := map[string]bool{hostname.Hostname(): true}
	for _, cfg := range cfgs {
		if cfg == nil {
			continue
		}
		for _, option := range []string{"nodes", "drpnodes", "encapnodes"} {
			for _, nodename := range cfg.GetStrings(key.New("DEFAULT", option)) {
				set[nodename] = true
			}
		}
	}
	l := make([]string, 0, len(set))
	for nodename := range set {
		l = append(l, nodename)
	}
	sort.Strings(l)
	return l
}

// evaluatedOrWritten is a keyword value as it evaluates, or as it is written
// when it no longer evaluates. A rule reading the value is then given the
// reference itself, which no rule opens, rather than nothing at all.
func evaluatedOrWritten(cfg *xconfig.T, k key.T) string {
	return evaluatedOrWrittenAs(cfg, k, hostname.Hostname())
}

// evaluatedOrWrittenAs is evaluatedOrWritten in the scope the keyword is
// judged in.
//
// What a keyword evaluates to is not always readable: a node selector needs
// the nodes the cluster knows, and a configuration written where they cannot
// be read has keywords nothing can resolve. A write is not refused for it.
// The value is read as it is written instead, which is what the policy is
// given, and a rule looking for a value it names does not find it in a
// reference.
func evaluatedOrWrittenAs(cfg *xconfig.T, k key.T, nodename string) string {
	v, err := cfg.EvalAs(k, nodename)
	if err != nil {
		return cfg.Get(k)
	}
	return xconfig.EvaluatedString(v)
}

// assertGuest asserts that the authenticated user has is either granted the "guest", "operator" or "admin" role on the namespace or is granted the "root" role.
func assertGuest(ctx echo.Context, namespace string) (bool, error) {
	return assertGrant(ctx,
		rbac.NewGrant(rbac.RoleGuest, namespace),
		rbac.NewGrant(rbac.RoleOperator, namespace),
		rbac.NewGrant(rbac.RoleAdmin, namespace),
		rbac.NewGrant(rbac.RoleGuest, ""),
		rbac.NewGrant(rbac.RoleOperator, ""),
		rbac.NewGrant(rbac.RoleAdmin, ""),
		rbac.GrantJoin,
		rbac.GrantRoot,
	)
}

// assertOperator asserts that the authenticated user has is either granted the "operator" or "admin" role on the namespace or is granted the "root" role.
func assertOperator(ctx echo.Context, namespace string) (bool, error) {
	return assertGrant(ctx,
		rbac.NewGrant(rbac.RoleOperator, namespace),
		rbac.NewGrant(rbac.RoleAdmin, namespace),
		rbac.NewGrant(rbac.RoleOperator, ""),
		rbac.NewGrant(rbac.RoleAdmin, ""),
		rbac.GrantRoot,
	)
}

// assertAdmin asserts that the authenticated user has is either granted the "admin" role on the namespace or is granted the "root" role.
func assertAdmin(ctx echo.Context, namespace string) (bool, error) {
	return assertGrant(ctx,
		rbac.NewGrant(rbac.RoleAdmin, namespace),
		rbac.NewGrant(rbac.RoleAdmin, ""),
		rbac.GrantRoot,
	)
}

// assertSecReader asserts that the authenticated user can read the key values
// of the sec objects of the namespace: granted the "secreader" or the "admin"
// role on it, or on all the namespaces, or the "root" role.
func assertSecReader(ctx echo.Context, namespace string) (bool, error) {
	return assertGrant(ctx,
		rbac.NewGrant(rbac.RoleSecReader, namespace),
		rbac.NewGrant(rbac.RoleAdmin, namespace),
		rbac.NewGrant(rbac.RoleSecReader, ""),
		rbac.NewGrant(rbac.RoleAdmin, ""),
		rbac.GrantRoot,
	)
}

// secretKeyKinds are the kinds whose keys are read as the ones of a sec: by
// the administrators and the secret readers of the namespace, each read
// audited.
var secretKeyKinds = naming.NewKinds(naming.KindSec, naming.KindRegistry, naming.KindStore, naming.KindArray, naming.KindSwitch)

// auditSecRead logs, at the debug level, the read of the key values names of
// the sec, registry, store or array p by the authenticated user, never the
// values: who read a secret can be traced.
func auditSecRead(ctx echo.Context, log *plog.Logger, p naming.Path, names []string, from string) {
	username := ""
	if user, ok := ctx.Get("user").(*daemonauth.Info); ok && user != nil {
		username = user.Username
	}
	if from != "" {
		log.Debugf("serve the keys %s of %s to %s, read from %s", strings.Join(names, ","), p, username, from)
	} else {
		log.Debugf("serve the keys %s of %s to %s", strings.Join(names, ","), p, username)
	}
}

// assertNamespaceConfigWriter asserts the authenticated user may write the
// configuration of a namespace, which is also what creating one is.
//
// A namespace configuration says what the objects of the namespace may take of
// the resources the cluster shares. That is not the namespace administrator's
// to write, whatever admin of it they hold: a limit is what weighs one
// namespace against the others, so it is given from outside, by the squatter
// rationing the cluster between them.
func assertNamespaceConfigWriter(ctx echo.Context) (bool, error) {
	return assertGrant(ctx, rbac.GrantSquatter, rbac.GrantRoot)
}

// assertRoot asserts that the authenticated user has is granted the "root" role.
func assertRoot(ctx echo.Context) (bool, error) {
	return assertGrant(ctx, rbac.GrantRoot)
}

// assertSessionReader asserts that the authenticated user reads some of the
// execs and of the orchestrations: root reads them all, a role on a namespace
// the ones of the objects of that namespace, see readableSessionPath.
//
// It is asked before the request is forwarded to a peer, which knows the
// records and sorts them out with the same grants.
func assertSessionReader(ctx echo.Context) (bool, error) {
	if grants := grantsFromContext(ctx); grants.HasRole(rbac.RoleRoot) || hasObjectAccess(grants) {
		return true, nil
	}
	return assertRoot(ctx)
}

// readableSessionPath returns what says an exec or an orchestration is one
// the grants may read, from the path of the object it is of, nil when they
// read all of them.
//
// A record is read by root, or by a role on the namespace of its object:
// whoever may ask an action reads how it went, and a guest reads no more
// than the Exec and ObjectOrchestrationEnd events and the log entries of
// the object already tell it. A record of no object, as an action or an
// orchestration of the node, is root's, as the log entries of the node are:
// its command line is the node's.
func readableSessionPath(grants rbac.Grants) func(string) bool {
	if grants.HasRole(rbac.RoleRoot) {
		return nil
	}
	isGuestOn := guestOn(grants)
	return func(s string) bool {
		if s == "" {
			return false
		}
		p, err := naming.ParsePath(s)
		if err != nil {
			return false
		}
		return isGuestOn(p.Namespace)
	}
}

// assertScraper asserts that the authenticated user can read every metric of
// the node, which the "scraper" role allows with nothing else of the api, and
// "root" along with the rest.
func assertScraper(ctx echo.Context) (bool, error) {
	return assertGrant(ctx, rbac.GrantScraper, rbac.GrantRoot)
}

// assertInspector asserts that the authenticated user can read how the
// networks are set up on the nodes, which the "inspector" role allows with
// nothing else of the api, and "root" along with the rest.
func assertInspector(ctx echo.Context) (bool, error) {
	return assertGrant(ctx, rbac.GrantInspector, rbac.GrantRoot)
}

// seesNetworkSetup says the grants read how the networks are set up on the
// nodes: the addresses the nodes reach each other at, the devices and the
// ports. The cluster status and the event stream leave it out for the
// others.
func seesNetworkSetup(userGrants rbac.Grants) bool {
	return userGrants.HasGrant(rbac.GrantInspector, rbac.GrantRoot)
}

func assertStrategy(ctx echo.Context, expected string) (bool, error) {
	if strategy := strategyFromContext(ctx); strategy != expected {
		return false, JSONForbiddenStrategy(ctx, strategy, expected)
	}
	return true, nil
}

func assertGrant(ctx echo.Context, grants ...rbac.Grant) (bool, error) {
	if !grantsFromContext(ctx).HasGrant(grants...) {
		return false, JSONForbiddenMissingGrant(ctx, grants...)
	}
	return true, nil
}

func assertRole(ctx echo.Context, roles ...rbac.Role) (bool, error) {
	if !grantsFromContext(ctx).HasRole(roles...) {
		return false, JSONForbiddenMissingRole(ctx, roles...)
	}
	return true, nil
}

// ErrDenied heads every refusal the keyword policy makes, so a caller deep
// enough to have lost sight of why an update failed can still answer with the
// forbidden it is rather than an internal error.
var ErrDenied = errors.New("denied")

// keyopRbac refuses a keyword operation the grants of the user are not enough
// for.
//
// What is refused, and why, is the policy in core/keyoprbac, which the keyword
// documentation reads too. Here it is only turned into the error the api
// returns, naming the operation it is about.
// keyopRbacOn refuses a write of a keyword, naming the node the keyword takes
// that value on when it is not this one: a keyword written once per node is
// refused for what it does where it changed, which the message has to say or
// it names a value the configuration does not hold here.
func keyopRbacOn(grants rbac.Grants, kind naming.Kind, op keyop.T, set keyoprbac.Section, nodename string) error {
	err := keyoprbac.Denied(grants, kind, op.Key.Section, op.Key.Option, op.Value, set)
	switch {
	case err == nil:
		return nil
	case nodename == "" || nodename == hostname.Hostname():
		return refusalOf(op.Key, fmt.Errorf("%w: %s: %w", ErrDenied, op, err))
	default:
		return refusalOf(op.Key, fmt.Errorf("%w: %s on %s: %w", ErrDenied, op, nodename, err))
	}
}

// driverRbacOn refuses a change to a keyword of a section running, on
// nodename, a driver the grants may not choose: the type written there, or
// the one the group falls back to when it names none. cfg is the
// configuration the section runs that driver in, the one written for a
// keyword set, the one before the write for a keyword taken away.
func driverRbacOn(grants rbac.Grants, kind naming.Kind, cfg *xconfig.T, k key.T, value string, set keyoprbac.Section, nodename string) error {
	typ := cfg.GetStringAs(key.New(k.Section, "type"), nodename)
	if typ == "" {
		group, _, _ := strings.Cut(k.Section, "#")
		typ = driver.DefaultDriver[driver.NewGroup(group)]
	}
	err := keyoprbac.DeniedByDriver(grants, kind, k.Section, k.Option, value, typ, set)
	switch {
	case err == nil:
		return nil
	case nodename == "" || nodename == hostname.Hostname():
		return refusalOf(k, fmt.Errorf("%w: %s: %w", ErrDenied, k, err))
	default:
		return refusalOf(k, fmt.Errorf("%w: %s on %s: %w", ErrDenied, k, nodename, err))
	}
}

// keyUnsetRbac refuses taking a keyword away, which is judged on the value it
// is being taken away from: a user who may not set a keyword to a value may
// not unset it from that value either.
func keyUnsetRbac(grants rbac.Grants, kind naming.Kind, k key.T, value string, set keyoprbac.Section) error {
	if err := keyoprbac.DeniedUnset(grants, kind, k.Section, k.Option, value, set); err != nil {
		return refusalOf(k, fmt.Errorf("%w: unset %s: %w", ErrDenied, k, err))
	}
	return nil
}

// sectionSetter answers whether an option is set in a section, from the keys
// the section holds.
//
// A key scoped to a node is the same keyword as an unscoped one, and a config
// naming an address only on a peer node names it here too: this reads the keys
// as written rather than as evaluated for this node, so a scope is not a way
// around a rule about the setup.
func sectionSetter(keys []string) keyoprbac.Section {
	set := make(map[string]bool, len(keys))
	for _, option := range keys {
		option, _, _ = strings.Cut(option, "@")
		set[option] = true
	}
	return func(option string) bool {
		return set[option]
	}
}

func hasRoleGuestOn(grants rbac.Grants, namespace string) bool {
	return grants.AssertRoleOn(namespace, rbac.RoleGuest, rbac.RoleOperator, rbac.RoleAdmin)
}

// guestOn returns the check of hasRoleGuestOn for the grants, keeping the
// verdict of each namespace: the namespace selectors of the grants may be
// glob patterns, matched once per namespace of a listing or of an event
// stream rather than once per item. The check is not safe for concurrent use.
func guestOn(grants rbac.Grants) func(string) bool {
	verdicts := make(map[string]bool)
	return func(namespace string) bool {
		if v, ok := verdicts[namespace]; ok {
			return v
		}
		v := hasRoleGuestOn(grants, namespace)
		verdicts[namespace] = v
		return v
	}
}

// hasRoleOperatorOn checks if the Grants contain either `RoleOperator` or `RoleAdmin` for the specified `namespace`.
func hasRoleOperatorOn(grants rbac.Grants, namespace string) bool {
	return grants.AssertRoleOn(namespace, rbac.RoleOperator, rbac.RoleAdmin)
}

// hasRoleAdminOn determines if the given grants contain the `RoleAdmin` for the specified `namespace`.
func hasRoleAdminOn(grants rbac.Grants, namespace string) bool {
	return grants.AssertRoleOn(namespace, rbac.RoleAdmin)
}

// assertUsrKeyWrite refuses a write of a key of a user whose grants the
// writer does not all hold.
//
// The keys of a user are its credentials, its password and its certificate,
// and whoever sets them authenticates as that user. So writing them is taking
// the grants of the user, and needs holding them already: an administrator of
// the system namespace can manage the users up to their own grants, and not a
// user granted root. v2 let an administrator reset the password of any user,
// which made the system namespace administrator root.
//
// It reads the user configuration of this node, so it is asked on the node
// that writes the key.
//
// A key of a registry, a store, an array or a switch of the system namespace is
// root's to write, as the object is: see systemRegistryRbac.
func assertUsrKeyWrite(ctx echo.Context, p naming.Path) (bool, error) {
	if (p.Kind == naming.KindRegistry || p.Kind == naming.KindStore || p.Kind == naming.KindArray || p.Kind == naming.KindSwitch) && p.Namespace == naming.NsSys {
		return assertRoot(ctx)
	}
	if p.Kind != naming.KindUsr {
		return true, nil
	}
	grants := grantsFromContext(ctx)
	if grants.HasGrant(rbac.GrantRoot) {
		return true, nil
	}
	cfg := currentConfig(p)
	if cfg == nil {
		return false, JSONProblemf(ctx, http.StatusNotFound, "Not found", "%s: no configuration on this node", p)
	}
	var held rbac.Grants
	for _, s := range cfg.GetStrings(key.New("DEFAULT", "grant")) {
		held = append(held, rbac.Grant(s))
	}
	if l := grants.Uncovered(held...); len(l) > 0 {
		return false, JSONProblemf(ctx, http.StatusForbidden, "Forbidden", "%s: writing the keys of a user requires holding its grants, missing %s", p, l)
	}
	return true, nil
}
