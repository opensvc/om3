// Package keyoprbac is the rbac policy of the object configuration keywords:
// which of them a user holding no root grant may set, and with which values.
//
// The policy is a table rather than a function body because two callers need
// it. The api enforces it on every keyword of a configuration a user sends,
// and the keyword documentation explains it, so a keyword whose rule lives
// here is documented and enforced from one text: neither can drift from the
// other, and a driver keyword added later needs no edit in a second place to
// be documented.
package keyoprbac

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/netrule"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/util/capability"
	"github.com/opensvc/om3/v3/util/hostname"
)

type (
	// Rule is what the policy says about one keyword.
	//
	// A rule with neither Values nor Denies needs the grant whatever the
	// value. The two are the way a rule can be about the value instead: a
	// keyword can be harmless with one value and a way to run arbitrary code
	// on the node with another.
	Rule struct {
		// Grant is the grant a user must hold to set the keyword.
		Grant rbac.Grant

		// Reason ends the denial the api returns, after the keyword operation
		// it refuses, and is also the sentence the keyword documentation
		// shows. It is written to read after "denied: <section>.<option>=…: ".
		Reason string

		// Values, when not empty, is the values a user holding no grant may
		// set anyway. Any other value needs the grant.
		//
		// A keyword converted to a list holds several values at once, so
		// every value the keyword names must be in here, and a keyword
		// naming none is not a keyword naming an allowed one.
		Values []string

		// Denies, when not nil, reports whether a value needs the grant. It
		// is for the rules a value list cannot express: a shape of the value
		// rather than the whole of it, or the setup the rest of the section
		// describes.
		//
		// A rule with a Denies writes its whole sentence in Reason, values
		// included, because the policy cannot derive one from a function.
		Denies func(value string, section Section) bool

		// NeedsRoot, when not nil, reports whether a value needs the root
		// grant, the grant of the rule not being enough. It is for a
		// keyword one of whose values does more than the others.
		NeedsRoot func(value string) bool

		// RootReason is the Reason of the values NeedsRoot reports.
		RootReason string

		// MayUnset says a user holding no grant may take the keyword away,
		// whatever it holds. It is for a keyword om writes itself, as the
		// record of something it gave the object: taking the record away
		// gives the object nothing, while setting it chooses what it gets.
		MayUnset bool
	}

	// Group is the policy of one driver group.
	Group struct {
		// KindRules is what the policy says about the keywords of one object
		// kind, for a keyword one kind gives a reach another does not. A pg
		// limit set on a namespace caps every object of that namespace, where
		// the same keyword on a service caps that service alone.
		//
		// A kind naming a keyword here answers for it, whatever Rules says.
		KindRules map[naming.Kind]map[string]Rule

		// Rules is what the policy says about the keywords it names. A zero
		// Rule is a keyword any user may set, which is how a group whose
		// Default asks for a grant opens a few of its keywords.
		Rules map[string]Rule

		// Default is the rule of every keyword the group does not name. A nil
		// Default leaves them to any user, which suits a group whose keywords
		// describe what the object runs. A group whose keywords describe what
		// the object takes from the node names a Default instead, so a
		// keyword added to one of its drivers later is refused until the
		// policy has weighed it.
		Default *Rule

		// KindDefaults is Default for the kinds it names, for a group whose
		// sections mean one thing on one kind and another on the next. A
		// volume section of a service is the consumer asking a pool for
		// storage; the same section of a volume is part of the storage.
		//
		// It answers for every keyword of the group on that kind except the
		// ones KindRules or Rules name, and except the keywords every section
		// carries, which no group takes away.
		KindDefaults map[naming.Kind]*Rule
	}

	// Section answers whether an option is set in the section the keyword
	// being checked belongs to, whatever node it is scoped to.
	//
	// It is a callback because the policy is asked about one keyword at a
	// time, while some setups are only safe or unsafe as a whole: an address
	// a user may not choose is not a keyword of its own, it is a name set
	// where a network to draw one from should have been.
	Section func(option string) bool
)

const (
	// reasonRoot is the reason of every keyword a user may not set at all.
	reasonRoot = "requires the root grant"

	// reasonGroup is the reason of a driver group the policy says nothing
	// about.
	reasonGroup = "this driver group requires the root grant"

	// reasonTrigger is the reason of the keywords that run a command of the
	// user's choosing on the node, whichever driver they are set on.
	reasonTrigger = "triggers require the root grant"
)

// containerTypes is the container and task types a user holding no root grant
// may ask for. They run an image, under the container engine, which confines
// what the object can reach. The other types, the ones that run on the node
// itself, do not.
var containerTypes = []string{"oci", "docker", "podman"}

// guestTypes is containerTypes, and the kvm type: qemu confines a guest as an
// engine does a container, and the keywords of the section say what it takes
// of the node, which kvmKeywords weighs one by one.
var guestTypes = append(slices.Clone(containerTypes), "kvm")

// kvmKeywords is the keywords of a section running the kvm driver a user
// holding no root grant may set, each with the check of its value, nil for a
// keyword whose value decides nothing the object does not own.
//
// The other ones are refused, as the keywords of a type of the group is
// refused: the driver runs virt-install as root, so a keyword added to it later
// is not one to open by not having weighed it. What is out of the list is
// what reaches past the guest: virtinst and virtinst_args say any device of
// the node, the bridge a segment no filter guards, network_filter the guard
// itself, and rcmd and osvc_root_path run commands.
//
// net_rules is in: a filter only narrows what the guest reaches, on the
// interfaces of the networks it was given, and takes nothing of the node.
// Its rules naming another namespace, or a datastore of one, are judged by
// DeniedNetRules, as on any section taking them.
var kvmKeywords = map[string]func(string) bool{
	"net_rules":     nil,
	"cloud_init":    nil,
	"start_timeout": nil,
	"stop_timeout":  nil,
	"vcpus":         nil,
	"memory":        nil,
	"disk":          deniesGuestDisk,
	"image":         deniesGuestFile,
	"cdrom":         deniesGuestFile,
	"network":       deniesGuestNetwork,
	"osinfo":        deniesGuestOSInfo,
}

// guestOSInfo is what a name of the osinfo database is. virt-install reads the
// keyword as a list of options, so anything else is an option.
var guestOSInfo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func deniesGuestOSInfo(value string) bool {
	return value != "" && !guestOSInfo.MatchString(value)
}

// deniesGuestDisk reports whether a disk value names something else than the
// volumes of the object, a device of the node first of all.
func deniesGuestDisk(value string) bool {
	for _, e := range strings.Fields(value) {
		group, index, ok := strings.Cut(e, "#")
		if !ok || group != "volume" || index == "" || strings.ContainsAny(index, "/:") {
			return true
		}
	}
	return false
}

// deniesGuestFile reports whether what a guest is made from is neither a url,
// fetched as the policy on urls says, nor a file of a volume of the object. A
// path is read by root and written to the disk of the guest, whichever file of
// the node it names.
func deniesGuestFile(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") && !isVolumeFile(value)
}

// isVolumeFile says s is written volume#<index>:/<path>, with a path leading
// nowhere else.
func isVolumeFile(s string) bool {
	ref, rel, ok := strings.Cut(s, ":")
	if !ok || !strings.HasPrefix(rel, "/") || rel == "/" || path.Clean(rel) != rel {
		return false
	}
	return !deniesGuestDisk(ref)
}

// deniesGuestNetwork reports whether a network value names something else than
// networks, by name: what a namespace may draw from is its claims' to say,
// when an address is drawn.
func deniesGuestNetwork(value string) bool {
	return slices.ContainsFunc(strings.Fields(value), isNoName)
}

// deniesKVMKeyword reports whether a keyword of a section running the kvm
// driver needs the root grant.
func deniesKVMKeyword(option, value string) bool {
	check, ok := kvmKeywords[option]
	if !ok {
		return true
	}
	return check != nil && check(value)
}

// taskTypes is the task types a user holding no root grant may ask for: the
// container ones, and acme, whose action is om's own, renewing the
// certificates of secs the namespace may use, and which writes on the node
// only inside a volume of the object.
var taskTypes = append(slices.Clone(containerTypes), "acme")

// containerNameRule is the rule of the name of a container.
//
// The container engine knows the containers by name, and the driver stops,
// removes and starts the one of that name, whichever object it belongs to:
// a name of the user's choosing could name a container of another object, or
// of the node. The default name is the object's own.
var containerNameRule = Rule{
	Grant:  rbac.GrantRoot,
	Reason: "a container name of the user's choosing requires the root grant: the default name is the object's own",
}

// containerImageRule is the rule of the image of a container.
//
// The image is the first operand of the run command of the engine, after its
// options: one starting with a '-' would be read as an option, and set what
// the other rules refuse, as a host path mount.
var containerImageRule = Rule{
	Grant:  rbac.GrantRoot,
	Reason: "an image starting with a '-' requires the root grant",
	Denies: valueOnly(func(s string) bool { return strings.HasPrefix(s, "-") }),
}

// rootRule is the group default of the driver groups whose keywords describe
// what the object takes from the node.
var rootRule = Rule{Grant: rbac.GrantRoot, Reason: reasonRoot}

// volDefaultRule is the rule of what a volume is, as against what it holds.
//
// Which pool served the volume, which nodes it lives on, how it may be reached
// and what consumes it were all decided when it was served. The size is the
// exception: a namespace grows a volume within the claim it holds on the pool,
// which is the claim's whole purpose.
var volDefaultRule = Rule{Grant: rbac.GrantRoot, Reason: reasonVolDefault}

const reasonVolDefault = "a volume keyword other than size requires the root grant"

// volResourceRule is the rule of the resources of a volume.
//
// A volume is the storage itself, where a service is what consumes it. Its
// resources are written when the volume is served and describe what the node
// handed out: which device, which filesystem, which volume it rests on.
// Changing one parts the object from the storage it was given, and asking for
// different storage is a keyword of the service that consumes it, not of the
// volume.
var volResourceRule = Rule{Grant: rbac.GrantRoot, Reason: reasonVolResource}

const reasonVolResource = "a resource of a volume requires the root grant"

// squatterRule is the rule of the keywords that set what a namespace may take
// of the resources the cluster shares.
//
// They are not the namespace administrator's to set: a limit is what weighs
// one namespace against the others, so it is given from outside the namespace,
// like the priority that decides which objects a node sheds first.
var squatterRule = Rule{Grant: rbac.GrantSquatter, Reason: reasonSquatter}

const reasonSquatter = "requires the squatter grant"

// netKeywords is the keyword restricting the network traffic of what a
// resource runs, net_rules, which the administrator of a namespace sets on
// the app, task and container resources of its objects, whichever driver
// they run, the kvm one included.
//
// It takes nothing of the node: a filter only narrows what the processes of
// the resource reach, or its guest, and its rules name addresses, cluster
// networks, cluster nodes, the objects of the namespace and the keys of its
// datastores. So it is open on a section whose other keywords are root's,
// as an app, which runs a command of the node, or a task of the host type.
//
// A rule naming an object of another namespace, or another namespace, asks
// for a grant on that namespace, and one reading its addresses from a
// datastore of another namespace for the datastore to share its keys with
// the namespace of the object: see netRule.
//
// Lifting a filter root wrote is open with it: a filter the administrator
// of a namespace may not loosen is a policy of the namespace, which this
// keyword is not.
var netKeywords = map[string]bool{
	netrule.Keyword: true,
}

// reasonNet is the reason of the rules of net_rules a user
// holding no root grant may not write.
const reasonNet = "a rule naming an object of another namespace than the one of the object, or another namespace, requires the guest, operator or admin grant on that namespace, or the root grant"

// reasonNetDatastore is the reason of the rules reading their addresses
// from a datastore a user holding no root grant may not write.
const reasonNetDatastore = "a rule reading its addresses from a datastore of another namespace than the one of the object requires the datastore to share its keys with the namespace of the object, by its share keyword"

// reasonNetDatastoreRoot is the reason of the rules whose datastore is not
// known until its references are evaluated.
const reasonNetDatastoreRoot = "a rule reading its addresses from a datastore named by a reference that does not evaluate requires the root grant"

// netRule is the rule of net_rules.
//
// A rule naming an object, or a namespace, resolves to the addresses its
// resources publish, which the status of the resource counts, and the
// warnings of its start tell whether they exist: what a user may be told of
// the objects of a namespace it reads, and not of the ones of another. So
// such a rule, allowing or denying, asks for a grant reading the namespace it names, guest,
// operator or admin, or the root grant, where ./ and . , the namespace of the
// object, and a path spelling it, ask for none. No more is asked: a filter
// only narrows what the resource reaches, and the namespace named keeps its
// say on what reaches its objects with filters of its own.
//
// A rule reading its addresses from a key of a datastore, address from, is
// held to the datastores of the namespace of the object and to the ones of
// another namespace sharing their keys with it, as the keys a resource
// installs or is seeded from are: a filter reading the keys of a namespace
// that did not consent to it would tell them, address by address, to who
// may not decode them. The share keyword of the datastore is the consent
// of its administrator: a datastore sharing its keys with the namespace of
// the object asks for no grant on its own namespace, and one that does not
// is refused whatever the grants held there, a guest role on a namespace
// reading none of the keys of its sec. The validation refuses such a rule
// for root too, and it resolves to nothing, the sharing being read again
// each time the rule is resolved: the guard here is what holds should
// either be loosened. A datastore named by a reference that does not
// evaluate may be any, and asks for the root grant.
//
// The value alone does not say it: what is another namespace depends on
// the one of the object, and what is asked for is what the write adds, not
// what root wrote there before. So the rule here holds the sentence, for the
// documentation of the keyword, and denies nothing: the api judges the
// change with DeniedNetRules, which knows the object.
var netRule = Rule{
	Grant:  rbac.GrantRoot,
	Reason: reasonNet + ", " + reasonNetDatastore + ", and " + reasonNetDatastoreRoot,
	Denies: func(string, Section) bool { return false },
}

// netReferences returns the references of the rules of a net_rules value
// to another namespace than the one given, as they resolve for an object of
// it, each with the verb of its rule: "allow object prod/svc/db", "deny
// namespace prod".
//
// The verb is of the reference: a namespace an allow rule names is not one
// a deny rule may name for it, each rule telling its writer, by what it
// lets through or drops, of the addresses of that namespace. So is the
// place of a rule not: a rule moved in the list adds no reference.
//
// A value the grammar refuses names nothing: the validation refuses it. An
// object or a namespace still holding a reference of the configuration, one
// that did not evaluate, may resolve to anything where it does: it is taken
// for another namespace.
func netReferences(namespace, option, value string) []netReference {
	rules, err := netrule.Parse(option, value)
	if err != nil {
		return nil
	}
	l := make([]netReference, 0)
	for _, rule := range rules {
		var ref netReference
		switch {
		case rule.Kind == netrule.KindAddress && rule.From != "":
			if strings.ContainsAny(rule.From, "{}") {
				// May expand to any datastore.
				ref = netReference{text: rule.Text, root: true}
				break
			}
			other, err := rule.Datastore(namespace)
			if err != nil || other.Namespace == namespace {
				// A datastore of the namespace of the object, or
				// none, which the validation refuses.
				continue
			}
			ref = netReference{text: string(rule.Action) + " address from " + other.String() + " key " + rule.Key, datastore: other}
		case rule.Kind != netrule.KindObject && rule.Kind != netrule.KindNamespace:
			continue
		case strings.ContainsAny(rule.Object+rule.Namespace, "{}"):
			// No namespace: no grant on one is enough.
			ref = netReference{text: rule.Text}
		case rule.Foreign(namespace):
			ref = netReference{text: string(rule.Action) + " " + rule.Reference(namespace), namespace: rule.NamespaceName(namespace)}
			if rule.Kind == netrule.KindObject {
				if p, err := rule.ObjectPath(namespace); err == nil {
					ref.namespace = p.Namespace
				}
			}
		default:
			continue
		}
		if !slices.Contains(l, ref) {
			l = append(l, ref)
		}
	}
	return l
}

// netReference is a reference of a rule to another namespace, as it
// resolves, and the namespace it names, empty for one that did not
// evaluate. root says no grant on a namespace is enough for it: the
// reference is one to a datastore not known until it evaluates. datastore
// is the datastore of another namespace the rule reads, which no grant on a
// namespace is enough for either: its sharing is what is asked.
type netReference struct {
	text      string
	namespace string
	root      bool
	datastore naming.Path
}

// netReaderRoles are the roles on a namespace letting a rule name it.
var netReaderRoles = []rbac.Role{rbac.RoleGuest, rbac.RoleOperator, rbac.RoleAdmin}

// capAddRule asks for the root grant to add capabilities to a container or
// a task, whatever they are: an added capability is a privilege of the
// node the container gets, as the run_args giving it ask for the root grant.
var capAddRule = Rule{
	Grant:  rbac.GrantRoot,
	Reason: reasonCapAdd,
}

const reasonCapAdd = "adding capabilities to a container requires the root grant"

// capDropRule says the capabilities a container or a task drops may be
// added to by any user, and taken out by the root grant alone: a drop root
// wrote, as on a container sharing the network of the node, is a confinement
// the administrator of the namespace may not lift.
//
// The value alone does not say it: what is taken out depends on the value
// before the write. So the rule here holds the sentence, for the
// documentation of the keyword, and denies nothing: the api judges the
// change with DeniedCapDrop.
var capDropRule = Rule{
	Grant:  rbac.GrantRoot,
	Reason: reasonCapDrop,
	Denies: func(string, Section) bool { return false },
	// Unsetting is a change DeniedCapDrop judges, the value before known.
	MayUnset: true,
}

const reasonCapDrop = "any user may add a capability to it, and taking one out of it requires the root grant"

// DeniedCapDrop returns the reason these grants are not enough to change a
// cap_drop keyword from the value before to the value after, or nil when they
// are: a capability the value before drops and the value after does not,
// ALL included, asks for the root grant. A capability added, a name written
// another way, or the order changed, takes nothing out, and neither does a
// value dropping ALL: every capability the value before drops stays dropped.
func DeniedCapDrop(grants rbac.Grants, option, before, after string) error {
	option, _, _ = strings.Cut(option, "@")
	if option != "cap_drop" || grants.HasGrant(rbac.GrantRoot) {
		return nil
	}
	names := func(s string) []string {
		if l, err := capability.CanonicalList(s); err == nil {
			return l
		}
		return strings.Fields(strings.ToUpper(s))
	}
	kept := names(after)
	if slices.Contains(kept, capability.All) {
		return nil
	}
	var lifted []string
	for _, name := range names(before) {
		if !slices.Contains(kept, name) {
			lifted = append(lifted, name)
		}
	}
	if len(lifted) == 0 {
		return nil
	}
	return fmt.Errorf("taking %s out of the capabilities dropped requires the root grant", strings.Join(lifted, ", "))
}

// DeniedNetRules returns the reason these grants are not enough to change a
// net_rules keyword of an object of the namespace given from the value
// before to the value after, or nil when they are.
//
// What is judged is what the change adds to the references to another
// namespace, as they resolve: a rule written another way, moved, or left
// where root wrote it adds none, and neither does a rule taken away. A
// reference added asks for a grant reading the namespace it names, or the
// root grant. One to a datastore of another namespace asks for the
// datastore to share its keys with the namespace of the object, and for no
// grant then, and one to a datastore not known until its references
// evaluate for the root grant. See netRule.
//
// shared says a datastore shares its keys with a namespace, as the node
// holds it. The values judged here do not say it, so who knows the
// datastores does: nil, nobody does, and no datastore of another namespace
// is taken for shared.
func DeniedNetRules(grants rbac.Grants, namespace, option, before, after string, shared func(datastore naming.Path, namespace string) bool) error {
	option, _, _ = strings.Cut(option, "@")
	if !netKeywords[option] || grants.HasGrant(rbac.GrantRoot) {
		return nil
	}
	held := netReferences(namespace, option, before)
	for _, ref := range netReferences(namespace, option, after) {
		if slices.Contains(held, ref) {
			continue
		}
		if ref.root {
			return fmt.Errorf("%s: %s", ref.text, reasonNetDatastoreRoot)
		}
		if !ref.datastore.IsZero() {
			if shared != nil && shared(ref.datastore, namespace) {
				continue
			}
			return fmt.Errorf("%s: %s", ref.text, reasonNetDatastore)
		}
		if ref.namespace != "" && grants.AssertRoleOn(ref.namespace, netReaderRoles...) {
			continue
		}
		return fmt.Errorf("%s: %s", ref.text, reasonNet)
	}
	return nil
}

// appGroupRule is the rule of the keywords of an app, which run commands of
// the user's choosing on the node, as root unless told otherwise.
var appGroupRule = Rule{Grant: rbac.GrantRoot, Reason: reasonGroup}

// rules is the policy, by driver group then by keyword.
//
// A driver group absent from here needs the root grant whatever the keyword: a
// group whose consequences nobody has weighed is refused rather than allowed,
// so a driver group added to om later is refused until this table says
// otherwise. A group present here says the same thing about its own keywords
// through its Default.
var rules = map[string]Group{
	// The acme section of a sec says where its certificate is issued. The
	// directory and the renewal window are the namespace's to choose. The
	// webroot is a host path the renewal writes the challenge token in, as
	// root, so it is not: a task.acme writes the token in a volume of its
	// object instead.
	"acme": {
		Rules: map[string]Rule{
			"directory":    {},
			"renew_before": {},
			"webroot": {
				Grant:  rbac.GrantRoot,
				Reason: "a host path the challenge token is written in requires the root grant",
			},
		},
		Default: &rootRule,
	},
	// The store sections of a sec declare the stores of its namespace, which
	// the daemon writes and reads as root: a store of a namespace is one it
	// reaches over the network, an sftp server whose key the namespace keeps
	// in a sec, never a directory of the node.
	//
	// A plakar store is the namespace's too, at a sftp server or a s3
	// bucket, which its driver reaches with the credentials of the store
	// alone, never with what the node holds for root: see storeSchemes,
	// which DeniedByDriver holds the url of each type to.
	//
	// The secrets of a store, and the certificate authorities it trusts,
	// are keys of the sec declaring it, written from . key <key>. The key
	// is read as the object using the store, not as the one who wrote the
	// reference: a reference to another datastore would have a store shared
	// with other namespaces read their keys for them, as a token sent to a
	// server, or a passphrase of a repository at a url of their choosing.
	//
	// The region of a s3 store is a value of the section, no secret: it
	// names what the requests are signed for, and reaches nothing the url
	// does not.
	//
	// The disable_tls of a s3 store is root's: it has the requests of the
	// store cross the network with no TLS, to a server not authenticated,
	// which the administrator of a namespace does not decide for the
	// network of the cluster.
	"store": {
		Rules: map[string]Rule{
			"type": {
				Grant:  rbac.GrantRoot,
				Reason: reasonRoot,
				Values: []string{"plakar", "tar"},
			},
			"url": {
				Grant:  rbac.GrantRoot,
				Reason: "a store url other than sftp://, or s3:// for a plakar store, as a directory of the node, requires the root grant",
				Denies: valueOnly(func(value string) bool { return !hasStoreScheme(value, "plakar") }),
			},
			"host_key":        {},
			"ssh_private_key": storeKeyRule("an ssh private key"),
			"passphrase":      storeKeyRule("a passphrase"),
			"access_key":      storeKeyRule("an access key"),
			"secret_key":      storeKeyRule("a secret key"),
			"region":          {},
			"disable_tls": {
				Grant:  rbac.GrantRoot,
				Reason: "a store reached without TLS requires the root grant",
			},
			"token": storeKeyRule("a token"),
			"ca":    storeKeyRule("the certificate authorities"),
			"keep":  {},
		},
		Default: &rootRule,
	},
	// A sync resource of the store type backs the object up into a store of
	// a sec its namespace may use. The stores of the cluster configuration
	// are root's, and so are the other sync drivers, which copy data between
	// nodes.
	"sync": {
		Rules: map[string]Rule{
			"type": {
				Grant:  rbac.GrantRoot,
				Reason: reasonRoot,
				Values: []string{"store"},
			},
			"store": {
				Grant:  rbac.GrantRoot,
				Reason: "a store of the cluster configuration, named bare, requires the root grant: name a store object by its path, ./store/<name> or system/store/<name>, or a store of a sec, from <sec> store#<name>",
				Denies: valueOnly(func(value string) bool {
					value = strings.TrimSpace(value)
					return !strings.HasPrefix(value, "from ") && !strings.Contains(value, "/")
				}),
			},
			"exclude":      {},
			"include_refs": {},
			"keep":         {},
			"log":          {},
			"max_delay":    {},
			"rids":         {},
			"schedule":     {},
		},
		Default: &rootRule,
	},
	// An app runs commands on the node, so its keywords are root's, as
	// those of a group the policy does not name. The filter of its network
	// is the exception, see netKeywords.
	"app": {
		Rules: map[string]Rule{
			netrule.Keyword: netRule,
		},
		Default: &appGroupRule,
	},
	"task": {Rules: map[string]Rule{
		"type": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
			Values: taskTypes,
		},
		"run_args": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		"name":  containerNameRule,
		"image": containerImageRule,
		// om writes the resolver of the container from these, so they decide
		// what the names in it resolve to.
		"dns": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		"dns_search": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		// A task runs in a container like a container resource does, so it
		// is held to the same rules.
		"volume_mounts": hostPathMountRule,
		"devices":       devicesRule,
		"privileged":    privilegedRule,
		"netns":         namespaceRule,
		"pidns":         namespaceRule,
		"ipcns":         namespaceRule,
		"utsns":         namespaceRule,
		"userns":        namespaceRule,
		"environment":   environmentSourceRule,
		// The limits of the processes of the container, see limitRootRule.
		"limit_as":      {},
		"limit_core":    limitRootRule,
		"limit_cpu":     {},
		"limit_data":    {},
		"limit_fsize":   {},
		"limit_memlock": limitRootRule,
		"limit_nofile":  {},
		"limit_nproc":   {},
		"limit_rss":     {},
		"limit_stack":   {},
		"limit_vmem":    {},
		// The filter of the network of the task, see netKeywords.
		netrule.Keyword: netRule,
		"cap_add":       capAddRule,
		"cap_drop":      capDropRule,
	}},
	"container": {Rules: map[string]Rule{
		"type": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
			Values: guestTypes,
		},
		"run_args": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		"name":  containerNameRule,
		"image": containerImageRule,
		// The grants a process of the container gets on the user
		// socket are what this grants: root, for a sidecar.
		"uxgrant": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		"dns": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		"dns_search": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		"volume_mounts": hostPathMountRule,
		"devices":       devicesRule,
		"privileged":    privilegedRule,
		"cap_add":       capAddRule,
		"cap_drop":      capDropRule,
		"netns":         namespaceRule,
		"pidns":         namespaceRule,
		"ipcns":         namespaceRule,
		"utsns":         namespaceRule,
		"userns":        namespaceRule,
		"environment":   environmentSourceRule,
		// The apparmor profile confines what the processes of the
		// container reach of the node: unconfined, or any profile loaded
		// there, is root's to choose.
		"apparmor_profile": {
			Grant:  rbac.GrantRoot,
			Reason: reasonRoot,
		},
		// The environment of the creation of a lxc container is the one
		// of lxc-create and of its template, run as root on the node, not
		// the one of the container: a name the loader, a shell or an
		// interpreter reads, as LD_PRELOAD, PATH or BASH_ENV, would run
		// code of the namespace as root. The type requires the root grant
		// already, and a section root made stays editable by the
		// namespace administrator: its environment does not.
		"create_environment":         rootRule,
		"create_secrets_environment": rootRule,
		"create_configs_environment": rootRule,
		// The limits of the processes of the container, see limitRootRule.
		"limit_as":      {},
		"limit_core":    limitRootRule,
		"limit_cpu":     {},
		"limit_data":    {},
		"limit_fsize":   {},
		"limit_memlock": limitRootRule,
		"limit_nofile":  {},
		"limit_nproc":   {},
		"limit_rss":     {},
		"limit_stack":   {},
		"limit_vmem":    {},
		// The filter of the network of the container, see netKeywords.
		netrule.Keyword: netRule,
	}},
	// A volume section of a service is the consumer asking a pool for storage,
	// which is what an object administrator is for. The same section of a
	// volume is not a request: it is part of the storage, written when the
	// volume was served, and editing it parts the object from what it was
	// given.
	"volume": {
		KindDefaults: map[naming.Kind]*Rule{naming.KindVol: &volResourceRule},
		KindRules: map[naming.Kind]map[string]Rule{
			naming.KindVol: {"install": volResourceRule},
		},
		Rules: map[string]Rule{
			"install": {
				Grant:  rbac.GrantRoot,
				Reason: "a server-local source uri, or a setuid or setgid mode, requires the root grant",
				Denies: valueOnly(func(s string) bool {
					return datarecv.TextHasLocalSource(s) || datarecv.TextHasSpecialMode(s)
				}),
			},
			// A file installed setuid or setgid runs as its owner for
			// whoever executes it, and its owner can be any account of the
			// node: that is the node's to allow.
			"perm": {
				Grant:  rbac.GrantRoot,
				Reason: "a setuid or setgid mode requires the root grant",
				Denies: valueOnly(datarecv.ModeHasSpecialBits),
			},
			"dirperm": {
				Grant:  rbac.GrantRoot,
				Reason: "a setuid or setgid mode requires the root grant",
				Denies: valueOnly(datarecv.ModeHasSpecialBits),
			},
		},
	},

	// A filesystem is a device of the node, mounted somewhere on it, made with
	// the options the node's tools take. None of that is the object's to
	// decide, so the group is root by default and opens only the one type
	// that touches nothing outside the object.
	//
	// The filesystems of a volume are read more strictly still: what a service
	// mounts it was given, and what a volume is made of is the storage itself.
	"fs": {
		Default:      &rootRule,
		KindDefaults: map[naming.Kind]*Rule{naming.KindVol: &volResourceRule},
		KindRules: map[naming.Kind]map[string]Rule{
			naming.KindVol: {"type": volResourceRule},
		},
		Rules: map[string]Rule{
			"type": {
				Grant:  rbac.GrantRoot,
				Reason: reasonRoot,
				// A flag is a file in the object var directory. Every other fs
				// type mounts something, which is the node's to decide.
				Values: []string{"flag"},
			},
		},
	},

	// A share exports a directory of the node to clients of the network, and
	// exportfs runs as root, following any symbolic link on the way. So a
	// namespace exports a volume of its own, whole: a mount point is made by
	// root, where a directory in the volume is the namespace's to turn into
	// a link out of it, even between a check and the export. And it exports
	// it with the options that keep the clients to the volume, as the
	// clients see it.
	//
	// The shares of a volume are part of the volume, as its filesystems are.
	"share": {
		Default:      &rootRule,
		KindDefaults: map[naming.Kind]*Rule{naming.KindVol: &volResourceRule},
		KindRules: map[naming.Kind]map[string]Rule{
			naming.KindVol: {
				"type": volResourceRule,
				"path": volResourceRule,
				"opts": volResourceRule,
			},
		},
		Rules: map[string]Rule{
			"type": {
				Grant:  rbac.GrantRoot,
				Reason: reasonRoot,
				Values: []string{"nfs"},
			},
			"path": {
				Grant:  rbac.GrantRoot,
				Reason: "a path other than the mount point of a volume, written <vol name> or volume#<n>:/, requires the root grant",
				Denies: valueOnly(func(s string) bool { return !isVolumeHead(s) }),
			},
			"opts": {
				Grant: rbac.GrantRoot,
				Reason: "an export option other than " + strings.Join(nfsOpts, ", ") +
					", sec, anonuid and anongid, or an anonuid or anongid of 0, requires the root grant",
				Denies: valueOnly(deniesNFSOpts),
			},
		},
	},

	// An ip resource takes an address, and a link to carry it, from the node.
	// Which address, and which link, are the node administrator's to decide,
	// so the group is root by default and opens only the keywords that say
	// what the object does with an address it was given.
	"ip": {
		Default: &rootRule,
		Rules: map[string]Rule{
			"type": {
				Grant: rbac.GrantRoot,
				Reason: "requires the root grant, except for a cni address, " +
					"for a netns address om draws from a cluster network, other than a layer 2 one, " +
					"and for a host address om draws from a lan network, on the interface and with the netmask the network says",
				Denies: deniesIPType,
			},

			// The networks are the cluster's, and om hands out the addresses
			// of the one named here. A cni address reads the configuration
			// named after it, whose type names the plugin run as root, so it
			// is a name, and not a path to a configuration elsewhere.
			"network": {
				Grant:  rbac.GrantRoot,
				Reason: "a network named by a path requires the root grant",
				Denies: valueOnly(isNoName),
			},

			// The address om drew from the network, which it writes itself.
			// Writing it is choosing the address, which is the node
			// administrator's to do. Taking it away releases the address,
			// which is how a section holding one is removed.
			"addr": {
				Grant:    rbac.GrantRoot,
				Reason:   "an address of the user's choosing requires the root grant: om writes the address it draws from the network",
				MayUnset: true,
			},

			// A published port is a port of the node, forwarded on every
			// address of the node unless one is named: publishing 22 would
			// take the ssh of the node. The ports of the node, and its
			// addresses, are the node administrator's to hand out. A publish
			// naming neither, its port of the node drawn free by the kernel,
			// takes nothing a process of the node holds, and is open.
			"publish": {
				Grant:  rbac.GrantRoot,
				Reason: "a publish naming a port or an address of the node requires the root grant",
				Denies: valueOnly(deniesPublish),
			},

			// These say what the object does with its address, inside the
			// object: which of its containers holds the namespace, what the
			// device is called in it, which ports it serves, and how the
			// record is named.
			"netns":           namespaceRule,
			"nsdev":           {},
			"expose":          {},
			"dns_name_suffix": {},

			// How long the object waits for its own record to appear.
			"wait_dns": {},
		},
	},

	"DEFAULT": {
		KindRules: map[naming.Kind]map[string]Rule{
			// A pg keyword of a namespace caps the slice every object of that
			// namespace runs under, so it rations the node between namespaces.
			// The same keyword on a service caps that service alone, and is
			// the object administrator's to set.
			naming.KindNscfg: {
				"pg_cpus":            squatterRule,
				"pg_mems":            squatterRule,
				"pg_cpu_shares":      squatterRule,
				"pg_cpu_quota":       squatterRule,
				"pg_cpu_burst":       squatterRule,
				"pg_mem_oom_control": squatterRule,
				"pg_mem_limit":       squatterRule,
				"pg_mem_high":        squatterRule,
				"pg_vmem_limit":      squatterRule,
				"pg_mem_swappiness":  squatterRule,
				"pg_blkio_weight":    squatterRule,
				"pg_pids_max":        squatterRule,
				// The accounts a namespace runs rootless containers as
				// reach everything else those accounts own on the node,
				// so which ones are the namespace's is not its to say.
				"rootless_users":  squatterRule,
				"rootless_groups": squatterRule,
				// The endpoints the stores and the registries of a
				// namespace may reach are the cluster's to say.
				"endpoint_rules": squatterRule,
			},

			// The size a volume is asked to hold is what the pool claim of
			// the namespace rations, so it is the one keyword of a volume an
			// administrator of the namespace writes. The claim is what bounds
			// it: a write taking the namespace over what it claimed of the
			// pool is refused, whoever asks.
			naming.KindVol: {
				"size": {},
			},
		},
		KindDefaults: map[naming.Kind]*Rule{naming.KindVol: &volDefaultRule},
		Rules: map[string]Rule{
			"priority": {
				// A priority decides which objects a node sheds first, so it
				// weighs objects of a namespace against objects of another.
				Grant:  rbac.GrantPrioritizer,
				Reason: "requires the prioritizer grant",
				// A negative one has the actions of the object ignore
				// the limit the node sets on the ones running at once.
				NeedsRoot:  isNegative,
				RootReason: "a negative priority " + reasonRoot,
			},
			"monitor_action": {
				Grant:  rbac.GrantRoot,
				Reason: reasonRoot,
				// These three act on the object. The others act on the node, up
				// to rebooting it.
				Values: []string{"switch", "freezestop", "none"},
			},
			"pre_monitor_action": {
				Grant:  rbac.GrantRoot,
				Reason: reasonRoot,
			},
			// The provision restores the heads from the snapshot it
			// names, which may be of an object of another namespace: the
			// daemon sets it on a create from a store, once it checked the
			// requester is an administrator of the namespace of that one.
			"restore_from": {
				Grant:    rbac.GrantRoot,
				Reason:   reasonRoot,
				MayUnset: true,
			},
		}},

	// A claim says how much of a pool, or how many addresses of a network,
	// the objects of a namespace may take.
	"claim": {Default: &squatterRule},

	// These two sections hold values the object reads, and nothing om acts
	// on, so no keyword of theirs needs a grant.
	"env":    {},
	"labels": {},

	// A subset section says whether the resources of a subset start, stop
	// and provision in parallel: the order the object runs its own
	// resources in, nothing it takes of the node. A keyword added to subsets
	// later is refused until weighed.
	"subset": {
		Rules: map[string]Rule{
			"parallel": {},
		},
		Default: &rootRule,
	},
}

// commonKeywords is the keywords every section carries, whatever its driver.
//
// They describe what the object does with the resource across its own
// lifecycle, not what the resource takes from the node, so a group that asks
// for a grant by default does not ask for one here. Leaving them out would
// revoke, on the day a group gains a Default, keywords every group allowed
// until then.
//
// The triggers are common keywords too, and are refused above: they run a
// command of the user's choosing, which is the one thing in this set that is
// not about the object alone.
//
// A rule is looked up by the name written, so the aliases of a keyword are
// listed with it: sync_requires, sync_update_requires, sync_nodes_requires
// and sync_drp_requires are update_requires.
var commonKeywords = map[string]bool{
	"comment":          true,
	"disable":          true,
	"encap":            true,
	"monitor":          true,
	"no_preempt_abort": true,
	"optional":         true,

	// The process group limits cap what the object may take of the node.
	// Lowering one takes nothing from anybody. Raising pg_cpu_quota or
	// pg_mem_limit does take from the namespace when it claims the cpu or
	// the memory, and that is not refused here: the claim check weighs every
	// configuration write, and refuses the one taking the namespace over
	// what it claimed, which a grant could not say.
	"pg_blkio_weight":      true,
	"pg_cpu_burst":         true,
	"pg_cpu_quota":         true,
	"pg_cpu_shares":        true,
	"pg_cpus":              true,
	"pg_mem_high":          true,
	"pg_mem_limit":         true,
	"pg_mem_oom_control":   true,
	"pg_mem_swappiness":    true,
	"pg_mems":              true,
	"pg_pids_max":          true,
	"pg_vmem_limit":        true,
	"prkey":                true,
	"provision":            true,
	"provision_requires":   true,
	"restart":              true,
	"restart_delay":        true,
	"run_requires":         true,
	"scsireserv":           true,
	"shared":               true,
	"standby":              true,
	"start_requires":       true,
	"stat_timeout":         true,
	"stop_requires":        true,
	"subset":               true,
	"sync_drp_requires":    true,
	"sync_nodes_requires":  true,
	"sync_requires":        true,
	"sync_update_requires": true,
	"tags":                 true,
	"unprovision":          true,
	"unprovision_requires": true,
	"update_requires":      true,
}

// triggers is the keywords that run a command of the user's choosing, in the
// agent's context, on every driver.
var triggers = map[string]bool{
	"blocking_post_provision":   true,
	"blocking_post_run":         true,
	"blocking_post_start":       true,
	"blocking_post_stop":        true,
	"blocking_post_unprovision": true,

	"blocking_pre_provision":   true,
	"blocking_pre_run":         true,
	"blocking_pre_start":       true,
	"blocking_pre_stop":        true,
	"blocking_pre_unprovision": true,

	"post_provision":   true,
	"post_run":         true,
	"post_start":       true,
	"post_stop":        true,
	"post_unprovision": true,

	"pre_provision":   true,
	"pre_run":         true,
	"pre_start":       true,
	"pre_stop":        true,
	"pre_unprovision": true,
}

// The rules of the container and task keywords that decide what of the node
// the container reaches, as v2 had them.
var (
	hostPathMountRule = Rule{
		Grant:  rbac.GrantRoot,
		Reason: "host path mounts in container require the root grant",
		Denies: valueOnly(hasHostPathMount),
	}
	devicesRule = Rule{
		Grant:  rbac.GrantRoot,
		Reason: "host devices in container require the root grant",
		Denies: valueOnly(func(s string) bool { return strings.TrimSpace(s) != "" }),
	}
	privilegedRule = Rule{
		Grant:  rbac.GrantRoot,
		Reason: "a privileged container requires the root grant",
		Denies: valueOnly(isTrue),
	}
	// limitRootRule is the rule of the two limit_* keywords of a container
	// or a task the administrator of a namespace may not set, whatever the
	// value: limit_core, a core dump being handed to the core handler of
	// the node, and limit_memlock, locked memory being memory the node can
	// not reclaim. The other limit_* keywords bound what the processes of
	// the container take of what the container is already given, and are
	// open: the --ulimit of run_args, the only way to set one before,
	// requires the root grant as all of run_args does.
	limitRootRule = Rule{
		Grant:  rbac.GrantRoot,
		Reason: "the core dump and locked memory limits of a container require the root grant",
	}
	// namespaceRule is the rule of the keywords choosing the namespaces a
	// container or a task joins: netns, pidns, ipcns, utsns and userns.
	// A user holding no root grant may leave the namespace the engine's
	// own, empty, private with none, or join the one of a container of the
	// same object, container#<n>. Any other value is passed to the engine
	// as it is, and reaches what the object does not own: host is the
	// namespace of the node, container:<name> the one of a container of
	// any object, and podman takes ns:<path> as well, as the ones of the
	// node under /proc/1/ns.
	namespaceRule = Rule{
		Grant:  rbac.GrantRoot,
		Reason: "a namespace other than none or a container#<n> of the object requires the root grant",
		Denies: valueOnly(func(s string) bool { return !isOwnNamespace(s) }),
	}

	// environmentSourceRule refuses a reference of an environment seeding
	// its key from a file of the node: the server would read it as root,
	// and write it in a datastore the object reads. A source fetched over
	// http, as the SSRF policies allow, or generated, "random", reads
	// nothing of the node.
	environmentSourceRule = Rule{
		Grant:  rbac.GrantRoot,
		Reason: "a server-local source uri requires the root grant",
		Denies: valueOnly(datarecv.EnvironmentHasLocalSource),
	}
)

// nfsOpts is the nfs export options a user holding no root grant may set,
// besides sec, anonuid and anongid: the ones that say how the clients reach
// the volume exported, and nothing beyond it.
//
// Every other option is refused until weighed. Among them, no_root_squash
// lets the root of a client write setuid binaries in a filesystem mounted on
// the node, fsid names the export to the clients and makes it the root of
// the nfsv4 pseudo filesystem when 0, which one export may not choose for
// the others, crossmnt and nohide export the filesystems mounted below the
// path, and refer and replicas send the clients to another server.
var nfsOpts = []string{
	"rw", "ro",
	"sync", "async",
	"wdelay", "no_wdelay",
	"subtree_check", "no_subtree_check",
	"secure", "hide",
	"root_squash", "all_squash", "no_all_squash",
}

// isVolumeHead reports whether a share path is the mount point of a volume:
// a vol of the namespace, written by its name, or a volume resource of the
// object, written volume#<n>:/. A path written in a volume and leading
// nowhere under it, as data/. or volume#1:/x/.., is its mount point too: the
// driver cleans it as a path from the mount point.
func isVolumeHead(s string) bool {
	s = strings.TrimSpace(s)
	if ref, rel, ok := strings.Cut(s, ":"); ok {
		group, index, ok := strings.Cut(ref, "#")
		if !ok || group != "volume" || index == "" || strings.ContainsAny(index, "/:") {
			return false
		}
		return strings.HasPrefix(rel, "/") && path.Clean(rel) == "/"
	}
	name, rel, _ := strings.Cut(s, "/")
	if !hostname.IsValid(name) {
		return false
	}
	return path.Clean("/"+rel) == "/"
}

// deniesNFSOpts reports whether a share opts value sets an export option a
// user holding no root grant may not set, or is not one the policy can read,
// a client(opt,...) entry for each client.
func deniesNFSOpts(value string) bool {
	entries := strings.Fields(value)
	if len(entries) == 0 {
		return true
	}
	for _, entry := range entries {
		client, opts, ok := strings.Cut(entry, "(")
		if !ok || client == "" || strings.HasPrefix(client, "-") || !strings.HasSuffix(opts, ")") {
			return true
		}
		for _, opt := range strings.Split(strings.TrimSuffix(opts, ")"), ",") {
			if !isNFSOptAllowed(opt) {
				return true
			}
		}
	}
	return false
}

func isNFSOptAllowed(opt string) bool {
	name, value, hasValue := strings.Cut(opt, "=")
	switch name {
	case "sec":
		return hasValue && value != ""
	case "anonuid", "anongid":
		id, err := strconv.ParseUint(value, 10, 32)
		return hasValue && err == nil && id != 0
	default:
		return !hasValue && slices.Contains(nfsOpts, name)
	}
}

// isTrue reports whether a boolean keyword value is not a false one. A value
// that does not parse is taken as true: what the driver makes of it is not
// for the policy to guess.
// storeSchemes is the schemes of the url a user holding no root grant may
// give a store of a sec, by store type: the locations the driver reaches
// over the network with the credentials of the store only.
//
// A tar store is a sftp server. A plakar store is a sftp server or a s3
// bucket, the schemes whose credentials its driver refuses to do without:
// the ssh setup of root and the role of the instance are not what a
// namespace logs in with.
//
// A plakar server, https://, is root's: its store sends the requests of an
// http client, with a token and to a server of the namespace's choosing,
// from the node, to any host the node reaches and the namespace may not.
// So are http://, in the clear, and the other schemes plakar knows, as the
// ones of the packages root installed, reached with what the node holds.
var storeSchemes = map[string][]string{
	"tar":    {"sftp"},
	"plakar": {"s3", "sftp"},
}

// hasStoreScheme says whether the url opens with a scheme of storeSchemes
// for the store type, written as the drivers read it, in lower case.
func hasStoreScheme(url, typ string) bool {
	for _, scheme := range storeSchemes[typ] {
		if strings.HasPrefix(url, scheme+"://") {
			return true
		}
	}
	return false
}

// storeKeyRule is the rule of a keyword of a store naming a secret, or what
// the store trusts: written from . key <key>, a key of the sec declaring the
// store, where a value written in the section is one any reader of the
// configuration of the sec would see, and a key of another datastore one the
// writer may not read, the key being read as the object using the store.
func storeKeyRule(what string) Rule {
	return Rule{
		Grant:  rbac.GrantRoot,
		Reason: what + " not written from . key <key>, a key of the sec declaring the store, requires the root grant",
		Denies: valueOnly(func(value string) bool { return !isOwnKeyReference(value) }),
	}
}

// isOwnKeyReference says whether s is written from . key <key>, a key of the
// datastore holding the section.
func isOwnKeyReference(s string) bool {
	words := strings.Fields(s)
	return len(words) >= 4 && words[0] == "from" && words[1] == "." && words[2] == "key"
}

func isTrue(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	v, err := strconv.ParseBool(s)
	return err != nil || v
}

// isNegative reports whether s is a number below 0, or may be one: a reference
// the caller could not evaluate is not known to be 0 or above.
func isNegative(s string) bool {
	s = strings.TrimSpace(s)
	if v, err := strconv.Atoi(s); err == nil {
		return v < 0
	}
	return strings.HasPrefix(s, "-") || strings.ContainsAny(s, "{$")
}

// isNoName reports whether s is no name of a file in a directory, but a path
// leading elsewhere.
func isNoName(s string) bool {
	return s == "." || s == ".." || strings.ContainsAny(s, `/\`)
}

// drawnPublishRe matches a publish declaration naming neither a port nor an
// address of the node: a port of the address, and a protocol.
var drawnPublishRe = regexp.MustCompile(`^[0-9]{1,5}(/(tcp|udp))?$`)

// deniesPublish reports whether a publish value names a port or an address
// of the node, in one of its declarations at least. Only the form
// <port>[/<proto>] passes: anything else, as a reference whose value could
// name a port of the node, asks for the grant.
func deniesPublish(value string) bool {
	for _, s := range strings.Fields(value) {
		if !drawnPublishRe.MatchString(s) {
			return true
		}
	}
	return false
}

// valueOnly adapts a check that only reads the value to the rule signature.
// isOwnNamespace reports whether a value of a namespace keyword leaves the
// container in a namespace of the object: the engine's private one, empty or
// none, or the one of a container section of the object.
func isOwnNamespace(value string) bool {
	switch s := strings.TrimSpace(value); s {
	case "", "none":
		return true
	default:
		return containerRIDRegexp.MatchString(s)
	}
}

// containerRIDRegexp matches the id of one container section, never a pattern
// of them: the characters of a resource id, the wildcards out.
var containerRIDRegexp = regexp.MustCompile(`^container#[A-Za-z0-9_.-]+$`)

func valueOnly(f func(value string) bool) func(string, Section) bool {
	return func(value string, _ Section) bool {
		return f(value)
	}
}

// deniesIPType reports whether an ip resource of this type decides an address,
// or a link to the node, that a user holding no root grant may not decide.
//
// A cni address is drawn from a cluster network, by the plugin om configured
// for it, and the ip.cni driver has no keyword naming an address.
//
// A netns address is drawn from a cluster network too, but only when the
// resource names one to draw from and no address of its own: naming the
// address is exactly what a user may not do here. A network that turns out to
// hand out no address is refused by the driver rather than silently letting
// the user pick, but for a layer 2 one, as a l2_bridge, which is joined with
// no address: that one is root's to join, and is refused where the network
// is known, the networks being the node's, and this running on whichever
// node received the configuration.
func deniesIPType(value string, section Section) bool {
	switch value {
	case "cni":
		return false
	case "netns":
		return !section("network") || section("name")
	case "host":
		// The network says the address, the interface and the netmask: a
		// section naming any of them configures an address of the node
		// its user chose. The addr om writes is judged as a keyword of its
		// own, a user setting it choosing the address, so the section it
		// was written in stays theirs to remove. That the network is a
		// lan one, whose range root made for the cluster, is checked where
		// the network is known.
		return !section("network") || section("name") || section("dev") || section("netmask")
	default:
		return true
	}
}

// hasHostPathMount reports whether a volume_mounts value mounts a path of the
// node rather than a volume of the object, either by naming it outright or by
// climbing out of the volume with a relative path.
//
// A source naming a path of the node begins with a slash, as the keyword
// documents it and as the driver reads it; a source naming a volume begins
// with the volume name.
func hasHostPathMount(value string) bool {
	for _, e := range strings.Fields(value) {
		if strings.HasPrefix(e, "/") || strings.Contains(e, "/../") || strings.HasPrefix(e, "../") || strings.HasSuffix(e, "../") {
			return true
		}
	}
	return false
}

// allValuesAllowed reports whether every value a keyword names is one a user
// holding no grant may set.
func allValuesAllowed(value string, allowed []string) bool {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return false
	}
	for _, field := range fields {
		if !slices.Contains(allowed, field) {
			return false
		}
	}
	return true
}

// normalize returns the driver group and the keyword a section and an option
// name.
//
// A section carries the resource index, and an option the node or environment
// it is scoped to. Neither changes what the keyword is, so the policy is
// written without them and they are stripped here.
func normalize(section, option string) (string, string) {
	group, _, _ := strings.Cut(section, "#")
	option, _, _ = strings.Cut(option, "@")
	return group, option
}

// Lookup returns the rule of a keyword, and whether the policy has one.
//
// A keyword of a driver group the policy says nothing about has the group
// rule, which needs the root grant: the answer is never "no rule" because the
// table forgot a group. Neither is it "no rule" for a keyword of a group whose
// Default asks for a grant.
func Lookup(kind naming.Kind, section, option string) (Rule, bool) {
	group, option := normalize(section, option)
	if triggers[option] {
		return Rule{Grant: rbac.GrantRoot, Reason: reasonTrigger}, true
	}
	groupPolicy, ok := rules[group]
	if !ok {
		return Rule{Grant: rbac.GrantRoot, Reason: reasonGroup}, true
	}
	if kindRules, ok := groupPolicy.KindRules[kind]; ok {
		if rule, ok := kindRules[option]; ok {
			return rule, rule.Grant != ""
		}
	}
	rule, ok := groupPolicy.Rules[option]
	if ok {
		// A zero rule is a keyword the group opens, whatever its Default.
		return rule, rule.Grant != ""
	}
	if commonKeywords[option] {
		return Rule{}, false
	}
	if rule, ok := groupPolicy.KindDefaults[kind]; ok {
		return *rule, true
	}
	if groupPolicy.Default != nil {
		return *groupPolicy.Default, true
	}
	return Rule{}, false
}

// Denied returns the reason these grants are not enough to set this keyword to
// this value, or nil when they are.
//
// The caller has already let a user holding the root grant through, so a rule
// naming that grant is a refusal here. The reason is returned bare, for the
// caller to prefix with the operation it refuses.
// The set callback answers what else the section holds, for the rules that are
// about the setup rather than the keyword. A rule needing it and given none
// refuses: a check that could not run is not a check that passed.
func Denied(grants rbac.Grants, kind naming.Kind, section, option, value string, set Section) error {
	rule, ok := Lookup(kind, section, option)
	if !ok {
		return nil
	}
	if rule.NeedsRoot != nil && rule.NeedsRoot(value) {
		if grants.HasGrant(rbac.GrantRoot) {
			return nil
		}
		return fmt.Errorf("%s", rule.RootReason)
	}
	switch {
	case rule.Denies != nil:
		if set != nil && !rule.Denies(value, set) {
			return nil
		}
	case len(rule.Values) > 0:
		if allValuesAllowed(value, rule.Values) {
			return nil
		}
	}
	if grants.HasGrant(rule.Grant) {
		return nil
	}
	return fmt.Errorf("%s", rule.Reason)
}

// DeniedByDriver returns the reason these grants are not enough to change a
// keyword of a section running the driver typ, or nil when they are.
//
// The policy of a group names the keywords it guards, and the type is guarded
// by value: the container group opens the types an engine confines, and says
// nothing of the keywords only the other types read, as the rcmd of a kvm or
// the command of a task running on the node. Root writing such a section
// does not make those keywords the namespace administrator's: a section
// running a driver the writer may not choose is root's whole, but for the
// common keywords, which are about the lifecycle of the object and not what
// the resource takes from the node.
//
// A kvm section is opened by its type, and answers keyword by keyword: see
// kvmKeywords.
//
// The keywords filtering the network of the resource are the other
// exception, on a kvm section as on any other: see netKeywords.
//
// typ is the driver the section runs where the keyword changed, the one its
// group falls back to when it names none, and "" when it runs none. value is
// what the keyword takes there.
func DeniedByDriver(grants rbac.Grants, kind naming.Kind, section, option, value, typ string, set Section) error {
	option, _, _ = strings.Cut(option, "@")
	if typ == "" || option == "type" || commonKeywords[option] {
		return nil
	}
	if group, _, _ := strings.Cut(section, "#"); netKeywords[option] && (group == "app" || group == "task" || group == "container") {
		// Open whatever the driver, see netKeywords.
		return nil
	}
	if err := Denied(grants, kind, section, "type", typ, set); err != nil {
		return fmt.Errorf("a keyword of a section running the %s driver: %w", typ, err)
	}
	// The url of a store is held to the schemes of its type: the rule of
	// the keyword knows the ones of every type, not which the section runs.
	if group, _, _ := strings.Cut(section, "#"); (group == "store" || (kind == naming.KindStore && section == "DEFAULT")) && option == "url" && !hasStoreScheme(value, typ) && !grants.HasGrant(rbac.GrantRoot) {
		return fmt.Errorf("a url of a %s store other than %s://, as a directory of the node, %s", typ, strings.Join(storeSchemes[typ], ":// or "), reasonRoot)
	}
	if typ == "kvm" && deniesKVMKeyword(option, value) && !grants.HasGrant(rbac.GrantRoot) {
		return fmt.Errorf("this keyword of a kvm section, or this value of it, %s", reasonRoot)
	}
	return nil
}

// DeniedUnset returns the reason these grants are not enough to take this
// keyword away from this value, or nil when they are. A keyword a user may
// not set is one they may not unset either, but for a keyword om writes the
// record of what it gave in.
func DeniedUnset(grants rbac.Grants, kind naming.Kind, section, option, value string, set Section) error {
	if rule, ok := Lookup(kind, section, option); ok && rule.MayUnset {
		return nil
	}
	return Denied(grants, kind, section, option, value, set)
}

// Doc returns the sentence the documentation of a keyword shows about the
// grant needed to set it through the api, or an empty string when any user may
// set it.
func Doc(kind naming.Kind, section, option string) string {
	rule, ok := Lookup(kind, section, option)
	if !ok {
		return ""
	}
	s := rule.Reason
	if s == "" {
		return ""
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if rule.Denies == nil && len(rule.Values) > 0 {
		s += ", except for the values " + strings.Join(rule.Values, ", ")
	}
	if rule.RootReason != "" {
		s += ", and " + rule.RootReason
	}
	return s + "."
}
