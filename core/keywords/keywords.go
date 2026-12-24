package keywords

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/danwakefield/fnmatch"
	"github.com/ssrathi/go-attr"
	"golang.org/x/exp/maps"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	// Keyword represents a configuration option in an object or node configuration file
	Keyword struct {
		Section string
		Option  string
		Attr    string

		// Scopable means the keyword can have a different value on nodes, drpnodes, encapnodes or a specific node.
		Scopable bool

		// Required means the keyword mean be set, and thus disregards the default value.
		Required bool

		// Converter is the routine converting the string value into the
		// keyword expected type. A nil Converter means no conversion.
		Converter converters.Converter

		// Validate, when set, says whether a value is one the keyword
		// takes, for the values no Converter or Candidates tell apart: a
		// value refused is an error of the configuration validation, so it
		// is refused when written rather than when used. It is given the
		// value evaluated, and never an empty one.
		Validate func(value string) error

		// Text is a text explaining the role of the keyword.
		Text string

		// Group is the id of the group of the keyword, the topic a wizard
		// shows it under. Empty is the group of the keywords not grouped
		// yet, GroupOtherID.
		Group string

		// DefaultText is a text explaining the default value.
		DefaultText string

		// Example demonstrates the keyword usage.
		Example string

		// Default is the value returned when the non-required keyword is not set.
		Default string

		// DefaultOption is the name of the option looked up in the
		// DEFAULT section if the keyword is not set. If not set,
		// the string in the Option field is looked up in the DEFAULT
		// section.
		DefaultOption string

		// Candidates is the list of accepted values. An empty list.
		Candidates []string

		// Depends is a list of key-value conditions to meet to accept this keyword in a config.
		Depends []keyop.T

		// Kind limits the scope of this keyword to the object with kind matching this mask.
		Kind naming.Kinds

		// Provisioning is set to true for keywords only used for resource provisioning
		Provisioning bool

		// EvalAtProvision means the value is read when the resource is
		// provisioned only. A reference it names to the free space of
		// another resource, as {disk#vg.free}, is resolved then, rather
		// than at every load of the object: a measure is a command run,
		// as a vgs, for a value nothing else reads, and that says 0 once
		// the resource took the space. The value is unset until the
		// provision, or the estimate of what the object takes of its
		// pools, resolves it.
		//
		// A reference to a capacity, as {disk#vg.capacity}, is resolved
		// at the load: the share of a capacity is a stable size, which
		// the pools the object takes of are charged.
		//
		// Provisioning alone does not say it: a Provisioning keyword may
		// be read by other actions, as the size of a tmpfs at its mount.
		EvalAtProvision bool

		// ProvisioningRequired means the provision of the resource fails
		// without a value: the size of a logical volume, the devices of a
		// md. It is set on Provisioning keywords only, and not on one with
		// a default the provision works with. Unlike Required, a resource
		// configured on what a sysadmin provisioned runs without it.
		ProvisioningRequired bool

		// StopToChange means the value says what the resource holds on a
		// node once started, as the mount point of a filesystem or the
		// address of an ip: a change is refused while the resource is
		// up on a node, as its stop would act on the new value and leave
		// what the former one set up there. The resource is stopped
		// first, or root forces the change.
		StopToChange bool

		// Types limits the scope of the keyword to sections with matching type value
		Types []string

		// Aliases defines alternate names of the keyword.
		Aliases []string

		// Inherit defines weither DEFAULT.<name> overrides <rid>.<name> (Head2Leaf), or
		// <rid>.<name> overrides DEFAULT.<name> (Leaf2Head, the default), or only <rid>.<name>
		// is used (Leaf).
		Inherit Inherit

		// Since is the release the keyword appeared in. It is read by an
		// operator asking whether the agent they run has it, and by the
		// documentation, which says it next to the keyword.
		//
		// It is not filled for the keywords that predate it: what a release
		// has is what its own documentation lists, and when a keyword
		// appeared is answered for the ones added from here on. A keyword
		// that is gone is answered by the documentation of the releases that
		// had it, which no field of a later binary could.
		Since string

		// Deprecated is the release where the keyword has been deprecated. Users can
		// expect the keyword to be unsupported in the next release.
		Deprecated string

		// ReplacedBy means the keyword is deprecated but another keyword can be used instead.
		ReplacedBy string

		// Minimal force the keyword to be included in the minimal configlet of the driver doc.
		Minimal bool

		// RedactSecret means the keyword value is a secret: it is hidden on
		// config show with the flag --redact-secrets, and an object
		// configuration can not reference the one of the node.
		RedactSecret bool

		// DeprecatedValue is a regular expression matching the values om
		// still accepts and no longer recommends, and DeprecatedValueText
		// says what to write instead.
		//
		// The keyword itself is the one to use. It is one of the forms it
		// takes that is on its way out: the size of a logical volume written
		// as the share of its volume group lvm2 computes, which om never
		// learns the result of.
		DeprecatedValue     string
		DeprecatedValueText string

		// Arithmetic means an expression written "$(...)" in this keyword's
		// value is computed.
		//
		// It is implied by a converter that makes a number, which is most of
		// the keywords a sum makes sense in. It is declared where the keyword
		// holds a number but converts to none, because it also accepts a form
		// no number can express: the size of a logical volume, which lvm2
		// also takes as a share of the volume group it is carved from.
		Arithmetic bool

		// Recorded means the value names a thing that now exists, and was
		// written into the configuration when that thing was made: the id an
		// object was created with, the uuid an md array was created with and
		// is assembled by. om writes it where om makes the thing, and an
		// administrator who makes it themselves writes it themselves.
		//
		// A configuration copied to make another thing must not carry it, or
		// the copy names the original. So these are reset when an object is
		// cloned: by "om <path> create --config <source>" unless --restore is
		// given, and by a virtual pool copying its template volume, where a
		// copy keeping the array uuid assembles the template's array under
		// its own name instead of making one.
		Recorded bool

		// KeySources, when set, returns the keys of a sec or a cfg the
		// value names with a source to seed them from: the install lines
		// and the environment references written "source <uri>". It is
		// given the value evaluated, its relative datastore paths being of
		// the namespace given, and errs on a value it cannot read, which
		// the resource refuses at its action.
		//
		// The object reads them to refuse two keywords seeding a key from
		// two sources, or a key of a datastore of another namespace, and
		// to seed the keys missing at its provision and its start.
		KeySources func(value []string, namespace string) ([]KeySource, error)

		// References, when set, says the value names resources of the object:
		// the sections of the groups it lists, in the shape it says.
		References *References

		// RestsOn means the value names what the resource is built on, as
		// the physical volumes of a volume group: the resources of the
		// object it names, by their id or by a reference to one of their
		// keywords, must be up for this one to be. A standby resource makes
		// them standby, see object.StandbyOf.
		//
		// A keyword reading the value of another resource for something
		// else, as a size set to the one of a disk, does not have it.
		RestsOn bool
	}

	// References says what a keyword value names of the resources of its
	// object, for a designer to offer the sections the configuration has,
	// and for the validation to warn of a value naming none.
	References struct {
		// Groups are the driver groups of the resources the value may name,
		// as "container". Empty is any resource group.
		Groups []string

		// Shape is how the value writes the resources it names:
		// ReferencesRID, ReferencesRIDs or ReferencesRequires.
		Shape string
	}

	// KeySource is a key of a sec or a cfg a keyword names with the source
	// seeding it when the datastore does not hold it.
	KeySource struct {
		// Path is the datastore.
		Path naming.Path

		// Key is the name of the key.
		Key string

		// Source is the uri the key is seeded from: an http or https url
		// fetched, SourceRandom generated, or the path of a file of the
		// node.
		Source string
	}

	Store   []*Keyword
	Inherit int

	Index   [2]string
	Indices []Index
)

const (
	// ReferencesRID is the shape of a value naming one resource, as
	// "container#1".
	ReferencesRID = "rid"

	// ReferencesRIDs is the shape of a value naming resources separated by
	// whitespaces, as "fs#1 volume#1".
	ReferencesRIDs = "rids"

	// ReferencesRequires is the shape of the value of a *_requires keyword,
	// naming resources each followed by the states it requires them in, as
	// "ip#0 fs#0(down,stdby down)".
	ReferencesRequires = "requires"
)

// SourceRandom is the source of a key generated: a random password the
// provision of the object writes once, on its leader node.
const SourceRandom = "random"

const (
	InheritLeaf2Head Inherit = iota
	InheritHead2Leaf
	InheritLeaf
	InheritHead
)

// IsRandom says the key is generated rather than read from a source.
func (t KeySource) IsRandom() bool {
	return t.Source == SourceRandom
}

func (t Inherit) String() string {
	switch t {
	case InheritLeaf2Head:
		return "leaf2head"
	case InheritHead2Leaf:
		return "head2leaf"
	case InheritLeaf:
		return "leaf"
	case InheritHead:
		return "head"
	default:
		return "unknown"
	}
}

func ParseInherit(s string) Inherit {
	switch s {
	case "leaf2head":
		return InheritLeaf2Head
	case "head2leaf":
		return InheritHead2Leaf
	case "leaf":
		return InheritLeaf
	case "head":
		return InheritHead
	default:
		return -1
	}
}

func NewText(fs embed.FS, path string) string {
	b, _ := fs.ReadFile(path)
	return string(b)
}

func ParseIndex(s string) Index {
	l := strings.SplitN(s, ".", 2)
	n := len(l)
	switch n {
	case 1:
		return Index{s, ""}
	case 2:
		return Index{l[0], l[1]}
	default:
		return Index{"", ""}
	}
}

func (t Index) String() string {
	if t[1] == "" {
		return t[0]
	}
	return t[0] + "." + t[1]
}

func (t Indices) Len() int {
	return len(t)
}

func (t Indices) Less(i, j int) bool {
	if t[i][0] != t[j][0] {
		return t[i][0] < t[j][0]
	}
	return t[i][1] < t[j][1]
}

func (t Indices) Swap(i, j int) {
	t[i], t[j] = t[j], t[i]
}

// Name is a func required by the resource manifest Attr interface
func (t *Keyword) Name() string {
	return t.Attr
}

func (t *Keyword) String() string {
	if t.Section == "" {
		return "DEFAULT." + t.Option
	}
	return t.Section + "." + t.Option
}

func (t Store) Len() int {
	return len(t)
}

func (t Store) Less(i, j int) bool {
	if t[i].Section < t[j].Section {
		return true
	} else if t[i].Section > t[j].Section {
		return false
	}
	return t[i].Option < t[j].Option
}

func (t Store) Swap(i, j int) {
	t[i], t[j] = t[j], t[i]
}

func (t Store) ByOption(option string) Store {
	for _, kw := range t {
		if kw.Option == option {
			return Store{kw}
		}
	}
	return Store{}
}

// MatchingOption returns the keywords whose option matches the fnmatch
// pattern, as "sched*", in every section of the store.
func (t Store) MatchingOption(pattern string) (store Store) {
	for _, kw := range t {
		if fnmatch.Match(pattern, kw.Option, 0) {
			store = append(store, kw)
		}
	}
	return store
}

// WithOption returns the keywords of the option, in every section.
func (t Store) WithOption(option string) (store Store) {
	for _, kw := range t {
		if kw.Option == option {
			store = append(store, kw)
		}
	}
	return store
}

func (t Store) WithKind(kind naming.Kind) (store Store) {
	for _, kw := range t {
		if kw.Kind.Has(kind) {
			store = append(store, kw)
		}
	}
	return store
}

func (t Store) Lookup(k key.T, kind naming.Kind, sectionType string) *Keyword {
	sectionGroup, baseOption := lookupKey(k)
	for _, kw := range t {
		if baseOption != kw.Option && !slices.Contains(kw.Aliases, baseOption) {
			continue
		}
		if kw.answers(k, sectionGroup, kind, sectionType) {
			return kw
		}
	}
	return nil
}

// lookupKey returns the group of the section of the key, the section name
// before its #, and the option of the key without its @scope.
func lookupKey(k key.T) (sectionGroup, baseOption string) {
	sectionGroup, _, _ = strings.Cut(k.Section, "#")
	baseOption, _, _ = strings.Cut(k.Option, "@")
	return
}

// answers says whether the keyword, of the option of the key, is the one of
// the key in a configuration of the kind, its section of the type.
func (t *Keyword) answers(k key.T, sectionGroup string, kind naming.Kind, sectionType string) bool {
	if !t.Kind.Has(kind) {
		return false
	}
	if t.Section == "" {
		return true
	}
	if sectionType != "" && len(t.Types) > 0 && !slices.Contains(t.Types, sectionType) {
		return false
	}
	return k.Section == "*" || k.Section == t.Section || sectionGroup == t.Section
}

// StoreIndex is the keywords of a store by option and alias, for the lookups
// that would otherwise scan the store: the keywords of a name keep the order
// of the store, so a lookup answers the keyword Store.Lookup answers. It is
// built of a store that no longer changes, and read only.
type StoreIndex struct {
	byName map[string][]*Keyword
}

// NewStoreIndex returns the index of the keywords of the store.
func NewStoreIndex(t Store) *StoreIndex {
	idx := &StoreIndex{byName: make(map[string][]*Keyword, len(t))}
	for _, kw := range t {
		idx.byName[kw.Option] = append(idx.byName[kw.Option], kw)
		for i, alias := range kw.Aliases {
			if alias == kw.Option || slices.Contains(kw.Aliases[:i], alias) {
				continue
			}
			idx.byName[alias] = append(idx.byName[alias], kw)
		}
	}
	return idx
}

// Lookup returns the keyword of the key, as Store.Lookup does of the store
// indexed.
func (t *StoreIndex) Lookup(k key.T, kind naming.Kind, sectionType string) *Keyword {
	sectionGroup, baseOption := lookupKey(k)
	for _, kw := range t.byName[baseOption] {
		if kw.answers(k, sectionGroup, kind, sectionType) {
			return kw
		}
	}
	return nil
}

// RBACDoc returns the sentence the documentation of a keyword shows about the
// grant a user needs to set it through the api, or an empty string when any
// user may set it.
//
// It is a callback rather than a call into the rbac policy because every
// driver imports this package, and the policy reads the install grammar of
// core/datarecv, which imports this package back. The caller of Doc, which
// sits above both, passes doc.KeywordGrantDoc.
//
// types are the drivers the keyword belongs to, empty for a keyword of every
// driver of the section: a keyword of a driver the user may not choose needs
// the grant choosing it does.
type RBACDoc func(kind naming.Kind, section, option string, types []string) string

func (t Store) Doc(w io.Writer, kind naming.Kind, driver, asked string, depth int, rbacDoc RBACDoc) error {
	depth += 1
	if asked != "" {
		switch len(t) {
		case 0:
			return fmt.Errorf("keyword '%s' not found", asked)
		case 1:
			return t[0].Doc(w, depth, kind, docSection(driver, asked, t[0]), rbacDoc)
		default:
			sort.Sort(t)
			// Keywords of several drivers or sections, as the "schedule" of
			// every task and sync driver an option named with no section
			// finds, are told apart by where they belong, their options
			// being the same. The keywords of a section or a driver asked
			// for all belong to it.
			mixed := false
			if _, _, inSection := strings.Cut(asked, "."); driver == "" && !inSection {
				for _, kw := range t[1:] {
					if kw.docOwner() != t[0].docOwner() {
						mixed = true
						break
					}
				}
			}
			for _, kw := range t {
				of := ""
				if mixed {
					of = kw.docOwner()
				}
				if err := kw.doc(w, depth, kind, docSection(driver, asked, kw), of, rbacDoc); err != nil {
					return err
				}
			}
			return nil
		}
	}
	m := t.KeywordsByDriver(kind)
	if driver != "" {
		index := ParseIndex(driver)
		if i, ok := m[index]; ok {
			return driverDoc(w, i, index, kind, depth, rbacDoc)
		} else {
			return fmt.Errorf("driver '%s' not found", driver)
		}
	}
	l := Indices(maps.Keys(m))
	sort.Sort(l)
	for _, index := range l {
		err := driverDoc(w, m[index], index, kind, depth, rbacDoc)
		if err != nil {
			return err
		}
	}
	return nil
}

func (t Store) DriverKeywords(section, typ string, kind naming.Kind) ([]*Keyword, error) {
	keywordsByDriver := t.KeywordsByDriver(kind)
	index := Index{section, typ}
	m, ok := keywordsByDriver[index]
	if ok {
		return maps.Values(m), nil
	}

	// The driver may have registered with empty type, and use the `type` keyword differently.
	index = Index{section, ""}
	m, ok = keywordsByDriver[index]
	if ok {
		return maps.Values(m), nil
	}

	// A section with no type is of the default driver of its group, as the
	// validation and the resources of the section take it.
	if typ == "" {
		if name := driver.NewID(driver.NewGroup(section), "").Name; name != "" {
			if m, ok := keywordsByDriver[Index{section, name}]; ok {
				return maps.Values(m), nil
			}
		}
	}

	return nil, ErrDriverNotFound
}

// ErrDriverNotFound is the error of a lookup of the keywords of a driver
// that does not exist.
var ErrDriverNotFound = errors.New("driver not found")

func driverDoc(w io.Writer, m map[string]*Keyword, index Index, kind naming.Kind, depth int, rbacDoc RBACDoc) error {
	section := index[0]
	typ := index[1]
	title := index.String()
	if title == "DEFAULT" {
		fmt.Fprintf(w, "%s Section `%s`\n\n", strings.Repeat("#", depth), title)
	} else if title != "" {
		fmt.Fprintf(w, "%s Driver `%s`\n\n", strings.Repeat("#", depth), title)
	}
	optL := maps.Keys(m)
	sort.Strings(optL)

	cfgL := make([]string, 0)
	cmdL := make([]string, 0)

	if typ != "" {
		cfgL = append(cfgL, fmt.Sprintf("\t%s = %s\n", "type", typ))
		cmdL = append(cmdL, fmt.Sprintf("--kw=\"%s=%s\"", "type", typ))
	}

	for _, name := range optL {
		kw := m[name]
		if name == "type" {
			continue
		}
		if !kw.Required && !kw.Minimal {
			continue
		}
		cfgL = append(cfgL, fmt.Sprintf("\t%s = %s\n", kw.Option, kw.Example))
		cmdL = append(cmdL, fmt.Sprintf("--kw=\"%s=%s\"", kw.Option, kw.Example))
	}

	if len(cfgL) > 0 {
		fmt.Fprint(w, "**Minimal configlet:**\n\n")
		if driver.NewGroup(section) == driver.GroupUnknown {
			fmt.Fprintf(w, "\t[%s]\n", section)
		} else {
			fmt.Fprintf(w, "\t[%s#1]\n", section)
		}
		fmt.Fprintln(w, strings.Join(cfgL, ""))
	}

	if len(cmdL) > 0 {
		fmt.Fprint(w, "**Minimal setup command:**\n\n")
		var selector string
		switch kind {
		case naming.KindInvalid:
			selector = "node"
		default:
			path := naming.Path{Namespace: "test", Kind: kind, Name: "foo"}
			selector = path.String()
		}
		if len(cmdL) > 1 {
			fmt.Fprintf(w, "\tom %s set \\\n\t\t%s\n\n", selector, strings.Join(cmdL, " \\\n\t\t"))
		} else {
			fmt.Fprintf(w, "\tom %s set %s\n\n", selector, cmdL[0])
		}
	}

	if len(optL) > 0 {
		fmt.Fprint(w, "**Supported keywords:**\n\n")
		for _, opt := range optL {
			fmt.Fprintf(w, "- %s\n", opt)
		}
		fmt.Fprintln(w, "")
	}

	for _, opt := range optL {
		kw := m[opt]
		kw.Doc(w, depth, kind, section, rbacDoc)
		fmt.Fprintln(w, "")
	}
	return nil
}

func (t Store) KeywordsByDriver(kind naming.Kind) map[Index]map[string]*Keyword {
	m := make(map[Index]map[string]*Keyword)
	sections := make(map[string]any)

	typesByGroup := make(map[string][]string)
	for group, names := range driver.NamesByGroup() {
		typesByGroup[group.String()] = names
	}
	// The types of a section are also the ones its keywords of the kind
	// name: a store read from the api documents the drivers of the daemon,
	// which the client may not hold, as ox holds none of the node drivers.
	// The keywords of another kind say nothing of the sections of this
	// one: the DEFAULT section of a store object is typed, the one of a
	// service is not.
	for _, kw := range t {
		if kw.Section == "" || !kw.Kind.Has(kind) {
			continue
		}
		for _, typ := range kw.Types {
			if !slices.Contains(typesByGroup[kw.Section], typ) {
				typesByGroup[kw.Section] = append(typesByGroup[kw.Section], typ)
			}
		}
	}

	do := func(ptr *Keyword, section string) {
		kw := *ptr
		kw.Section = section
		var types []string
		if len(kw.Types) > 0 {
			types = kw.Types
		} else if l, ok := typesByGroup[kw.Section]; ok {
			types = append(types, l...)
			if driver.NewGroup(kw.Section) == driver.GroupUnknown {
				// A section typed by its keywords alone, as the
				// DEFAULT section of a store object, has no default
				// driver: before its type is chosen, it is the
				// keywords of every type, the type among them.
				types = append(types, "")
			}
		} else if driver.NewGroup(kw.Section) == driver.GroupUnknown {
			types = append(types, "")
		}
		for _, typ := range types {
			key := Index{kw.Section, typ}
			if _, ok := m[key]; !ok {
				m[key] = make(map[string]*Keyword)
			}
			m[key][kw.Option] = &kw
		}
	}
	for _, kw := range t {
		if kw.Section != "" && kw.Kind.Has(kind) {
			sections[kw.Section] = nil
		}
	}
	for _, kw := range t {
		if !kw.Kind.Has(kind) {
			continue
		}
		if kw.Section == "" {
			for section, _ := range sections {
				do(kw, section)
			}
		} else {
			do(kw, kw.Section)
		}
	}
	return m
}

func (t *Keyword) Clone() *Keyword {
	if t == nil {
		return t
	}
	clone := *t // copies all scalar fields
	clone.Candidates = slices.Clone(t.Candidates)
	clone.Depends = slices.Clone(t.Depends)
	clone.Types = slices.Clone(t.Types)
	clone.Aliases = slices.Clone(t.Aliases)
	clone.Kind = t.Kind.Clone()
	clone.References = t.References.Clone()
	return &clone
}

// Clone returns a copy of the references sharing no slice with t.
func (t *References) Clone() *References {
	if t == nil {
		return nil
	}
	return &References{
		Groups: slices.Clone(t.Groups),
		Shape:  t.Shape,
	}
}

// String says what the value names, as "container rid", "fs|volume rids" or
// "requires", the groups left out when any resource is named.
func (t References) String() string {
	if len(t.Groups) == 0 {
		return t.Shape
	}
	return strings.Join(t.Groups, "|") + " " + t.Shape
}

// HasGroup reports whether the value may name a resource of the driver group.
func (t References) HasGroup(group string) bool {
	return len(t.Groups) == 0 || slices.Contains(t.Groups, group)
}

// GroupsText says the groups the value may name a resource of, as "ip or
// container".
func (t References) GroupsText() string {
	switch n := len(t.Groups); n {
	case 0:
		return ""
	case 1:
		return t.Groups[0]
	default:
		return strings.Join(t.Groups[:n-1], ", ") + " or " + t.Groups[n-1]
	}
}

func (t *Keyword) DefaultKey() key.T {
	k := key.T{
		Section: "DEFAULT",
		Option:  t.Option,
	}
	if t.DefaultOption != "" {
		k.Option = t.DefaultOption
	}
	return k
}

// docSection returns the driver group a keyword is documented under, which the
// rbac policy is written by. A keyword looked up by name alone is documented
// with the group of the driver asked for, or with its own section when the
// keyword is not a driver's.
func docSection(driver, asked string, kw *Keyword) string {
	if driver != "" {
		return ParseIndex(driver)[0]
	}
	if kw.Section != "" {
		return kw.Section
	}
	// A driver keyword names no section: it lives in any rid of its driver
	// group, and which one is not the keyword's to know. The keyword asked
	// about names one when it is asked about as "volume#1.pool", which is how
	// the documentation is usually read.
	if section, _, found := strings.Cut(asked, "."); found {
		return section
	}
	return ""
}

// docOwner is where a keyword belongs as a documentation heading says it: the
// driver of its group and types, as "driver `task.acme`", or the section of a
// keyword of no driver, as "section `DEFAULT`".
func (t *Keyword) docOwner() string {
	types := slices.DeleteFunc(slices.Clone(t.Types), func(s string) bool { return s == "" })
	if driver.NewGroup(t.Section) == driver.GroupUnknown {
		// The DEFAULT section of a pool or an array takes the keywords
		// of its type, the same option of another type told apart.
		if len(types) > 0 {
			return fmt.Sprintf("section `%s` of type `%s`", t.Section, strings.Join(types, "|"))
		}
		return fmt.Sprintf("section `%s`", t.Section)
	}
	if len(types) == 0 {
		return fmt.Sprintf("driver `%s`", t.Section)
	}
	return fmt.Sprintf("driver `%s.%s`", t.Section, strings.Join(types, "|"))
}

func (t *Keyword) Doc(w io.Writer, depth int, kind naming.Kind, section string, rbacDoc RBACDoc) error {
	return t.doc(w, depth, kind, section, "", rbacDoc)
}

// doc renders the documentation of the keyword, its heading saying where it
// belongs when of is set.
func (t *Keyword) doc(w io.Writer, depth int, kind naming.Kind, section, of string, rbacDoc RBACDoc) error {
	fprintProp := func(a, b string) {
		fmt.Fprintf(w, "\t%-12s %s\n", a+":", b)
	}
	if of != "" {
		fmt.Fprintf(w, "%s Keyword `%s` of %s\n\n", strings.Repeat("#", depth+1), t.Option, of)
	} else {
		fmt.Fprintf(w, "%s Keyword `%s`\n\n", strings.Repeat("#", depth+1), t.Option)
	}
	fprintProp("required", fmt.Sprint(t.Required))
	fprintProp("scopable", fmt.Sprint(t.Scopable))
	fprintProp("group", t.GroupID())
	if t.Since != "" {
		fprintProp("since", t.Since)
	}
	if t.Deprecated != "" {
		// The same phrasing as the config validate alert.
		s := "since " + t.Deprecated
		if t.ReplacedBy != "" {
			s += ", replaced by " + t.ReplacedBy
		}
		fprintProp("deprecated", s)
	}
	if len(t.Aliases) > 0 {
		fprintProp("aliases", strings.Join(t.Aliases, ", "))
	}
	if t.RedactSecret {
		fprintProp("secret", "true")
	}
	if t.Arithmetic && t.Converter == nil {
		// Said only where it is not already implied by the converter, which
		// would otherwise print it on most of the keywords there are.
		fprintProp("arithmetic", "an expression written $(...) is computed")
	}
	if t.Recorded {
		// Said as what it means for the reader of a configuration holding
		// one: what it names already exists, and a copy of this object does
		// not get it.
		fprintProp("recorded", "written when what it names is made, and reset when the object is cloned")
	}
	if t.Provisioning {
		// Said as what it means for the writer of a configuration: the
		// value is read by the provision alone, and setting it on a
		// container has the provision create what the resource names.
		if t.ProvisioningRequired {
			fprintProp("provision", "used only by the provision of the resource, which fails without it")
		} else {
			fprintProp("provision", "used only by the provision of the resource")
		}
	}
	if t.StopToChange {
		// Said as what it means for the writer of a change: when it is
		// refused, and what to do.
		fprintProp("stop first", "a change is refused while the resource is up")
	}
	if len(t.Candidates) > 0 {
		fprintProp("candidates", strings.Join(t.Candidates, ", "))
	}
	if t.References != nil {
		fprintProp("references", t.References.String())
	}
	if len(t.Depends) > 0 {
		l := make([]string, len(t.Depends))
		for i, kop := range t.Depends {
			l[i] = kop.String()
		}
		fprintProp("depends", strings.Join(l, ", "))
	}
	if t.Default != "" {
		fprintProp("default", t.Default)
	}
	if t.Converter != nil {
		fprintProp("convert", t.Converter.String())
	}
	// The grant a keyword needs depends on the section it is set in, so a
	// keyword documented for no section in particular, as a driver keyword
	// asked about by its bare name, carries no rbac line rather than the
	// one of a section it is not in.
	if rbacDoc != nil && section != "" {
		if s := rbacDoc(kind, section, t.Option, t.Types); s != "" {
			fprintProp("rbac", s)
		}
	}
	fmt.Fprintln(w, "")

	if t.DefaultText != "" {
		fmt.Fprintln(w, "**Default:**")
		fmt.Fprintln(w, "")
		fmt.Fprintln(w, t.DefaultText)
	}
	if t.Example != "" {
		fmt.Fprintln(w, "**Example:**")
		fmt.Fprintln(w, "")
		fmt.Fprintf(w, "\t%s=%s\n\n", t.Option, t.Example)
	}
	fmt.Fprintln(w, "**Description:**")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, t.Text)
	return nil
}

func (t *Keyword) SetValue(r, v interface{}) error {
	elements := strings.Split(t.Attr, ".")
	n := len(elements)
	if n == 0 {
		return fmt.Errorf("set keyword %s: no Attr in keyword definition", t.Option)
	}
	o := r
	var err error
	for i := 0; i < n-1; i = i + 1 {
		o, err = getValueAddr(o, elements[i])
		if err != nil {
			return fmt.Errorf("set keyword %s=%s: %w", t.Option, elements[i], err)
		}
	}
	if err := attr.SetValue(o, elements[n-1], v); err != nil {
		return fmt.Errorf("set keyword %s = %s: %w", t.Option, elements[n-1], err)
	}
	return nil
}

// ResetValue sets the attribute of r the keyword configures to its zero
// value: a value the keyword no longer sets is not left from a former one.
func (t *Keyword) ResetValue(r interface{}) error {
	elements := strings.Split(t.Attr, ".")
	o := r
	var err error
	for i := 0; i < len(elements)-1; i = i + 1 {
		o, err = getValueAddr(o, elements[i])
		if err != nil {
			return fmt.Errorf("reset keyword %s=%s: %w", t.Option, elements[i], err)
		}
	}
	objValue, err := getReflectValue(o)
	if err != nil {
		return fmt.Errorf("reset keyword %s: %w", t.Option, err)
	}
	fieldValue := objValue.FieldByName(elements[len(elements)-1])
	if !fieldValue.IsValid() {
		return fmt.Errorf("reset keyword %s: %w", t.Option, attr.ErrNoField)
	}
	if !fieldValue.CanSet() {
		return fmt.Errorf("reset keyword %s: %w", t.Option, attr.ErrUnexportedField)
	}
	fieldValue.Set(reflect.Zero(fieldValue.Type()))
	return nil
}

func getReflectValue(obj interface{}) (reflect.Value, error) {
	value := reflect.ValueOf(obj)

	if value.Kind() == reflect.Struct {
		return value, nil
	}

	if value.Kind() == reflect.Ptr && value.Elem().Kind() == reflect.Struct {
		return value.Elem(), nil
	}

	var retval reflect.Value
	return retval, attr.ErrNotStruct
}

func getValueAddr(obj interface{}, fieldName string) (interface{}, error) {
	objValue, err := getReflectValue(obj)
	if err != nil {
		return nil, err
	}

	fieldValue := objValue.FieldByName(fieldName)
	if !fieldValue.IsValid() {
		return nil, attr.ErrNoField
	}

	if !fieldValue.CanInterface() {
		return nil, attr.ErrUnexportedField
	}

	return fieldValue.Addr().Interface(), nil
}
