package manifest

import (
	"context"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
)

type (
	//
	// T describes a driver so callers can format the input as the
	// driver expects.
	//
	// A typical allocation is:
	// m := New("fs", "flag").AddKeyword(kws...).AddContext(ctx...)
	//
	T struct {
		DriverID driver.ID `json:"driver"`
		Kinds    naming.Kinds
		Attrs    map[string]Attr

		// Groups are the groups of keywords the driver declares, beside
		// the ones every resource has.
		Groups []keywords.Group

		// kws is the keywords of the attributes, sorted, and their
		// index, built at the first lookup after the last change of the
		// attributes, see keywordsOf.
		kws atomic.Pointer[manifestKeywords]
	}

	manifestKeywords struct {
		sorted []*keywords.Keyword
		index  *keywords.StoreIndex
	}

	//
	// Context is a key-value the resource expects to find in the input,
	// merged with keywords coming from configuration file.
	//
	// For example, a driver often needs the parent object Path, which
	// can be asked via:
	//
	// T{
	//     Context: []Context{
	//         {
	//             Key: "path",
	//             Ref:"object.path",
	//         },
	//     },
	// }
	//
	Context struct {
		// Key is the name of the key in the json representation of the context.
		Key string

		// Attr is the name of the field in the resource struct.
		Attr string

		// Ref is the code describing what context information to embed in the resource struct.
		Ref string
	}

	Attr interface {
		Name() string
	}

	tcache struct {
		sync.RWMutex
		m map[string]*T
	}
)

type (
	starter interface {
		Start(context.Context) error
	}
	stopper interface {
		Stop(context.Context) error
	}
	runner interface {
		Run(context.Context) error
	}
	syncer interface {
		Update(context.Context) error
	}
)

var (
	cache tcache
)

func init() {
	cache = tcache{
		m: make(map[string]*T),
	}
}

func (t Context) Name() string {
	return t.Attr
}

// AddInterfacesKeywords adds keywords from interfaces and returns t
//
// When interfaces contains both value and pointer receiver r should be a pointer
func (t *T) AddInterfacesKeywords(r any) *T {
	if _, ok := r.(starter); ok {
		t.AddKeywords(starterKeywords...)
	}
	if _, ok := r.(stopper); ok {
		t.AddKeywords(stopperKeywords...)
	}
	if _, ok := r.(syncer); ok {
		t.AddKeywords(syncerKeywords...)
	}
	if _, ok := r.(runner); ok {
		t.AddKeywords(runnerKeywords...)
	}
	return t
}

// New returns *T with keywords defined
//
// It adds generic keywords + keywords from interface keywords.
func New(did driver.ID, r any) *T {
	t := &T{
		DriverID: did,
		Attrs:    make(map[string]Attr),
		Kinds:    make(naming.Kinds),
	}
	t.AddKeywords(genericKeywords...)
	// Every resource goes through the provision and unprovision actions,
	// which honor their triggers and requirements, whether or not the
	// driver implements a Provision or Unprovision method.
	t.AddKeywords(provisionerKeywords...)
	t.AddKeywords(unprovisionerKeywords...)
	t.AddInterfacesKeywords(r)
	return t
}

// Add dedups the attribute providers
func (t *T) Add(attrs ...Attr) *T {
	for _, attr := range attrs {
		t.Attrs[attr.Name()] = attr
	}
	t.kws.Store(nil)
	return t
}

func (t *T) AddKeywords(attrs ...*keywords.Keyword) *T {
	for _, attr := range attrs {
		t.Attrs[attr.Name()] = attr
	}
	t.kws.Store(nil)
	return t
}

// AddGroups adds the groups of keywords the driver declares, and returns t.
func (t *T) AddGroups(groups ...keywords.Group) *T {
	t.Groups = append(t.Groups, groups...)
	return t
}

// OwnGroup returns the group of the id the driver declares, and whether it
// declares one.
func (t *T) OwnGroup(id string) (keywords.Group, bool) {
	for _, g := range t.Groups {
		if g.ID == id {
			return g, true
		}
	}
	return keywords.Group{}, false
}

// AllGroups returns the groups the keywords of the driver may name: the ones
// the driver declares, and the ones every resource has.
func (t *T) AllGroups() []keywords.Group {
	l := make([]keywords.Group, 0, len(t.Groups)+len(SharedGroups)+1)
	l = append(l, t.Groups...)
	l = append(l, SharedGroups...)
	return append(l, keywords.GroupOther)
}

// Keywords returns the keywords of the manifest, in a stable order.
//
// The attributes are held in a map, and what is generated from this list is
// compared from one agent version to the next: the keyword documentation of a
// release is diffed against the previous one, which a listing that comes out
// in a different order every run makes impossible.
func (t *T) Keywords() []*keywords.Keyword {
	return slices.Clone(t.keywordsOf().sorted)
}

// KeywordIndex returns the keywords of the manifest indexed by option and
// alias, read only, for the lookups the configurations make of every key.
func (t *T) KeywordIndex() *keywords.StoreIndex {
	return t.keywordsOf().index
}

// keywordsOf returns the keywords of the attributes, sorted, and their
// index, built once per change of the attributes: a manifest is asked them
// at every key of every configuration read.
func (t *T) keywordsOf() *manifestKeywords {
	if c := t.kws.Load(); c != nil {
		return c
	}
	l := make([]*keywords.Keyword, 0, len(t.Attrs))
	for _, attr := range t.Attrs {
		if o, ok := attr.(*keywords.Keyword); ok {
			l = append(l, o)
		}
	}
	sort.Slice(l, func(i, j int) bool {
		if l[i].Section != l[j].Section {
			return l[i].Section < l[j].Section
		}
		return l[i].Option < l[j].Option
	})
	c := &manifestKeywords{sorted: l, index: keywords.NewStoreIndex(l)}
	t.kws.Store(c)
	return c
}

type manifester interface {
	Manifest() *T
	DriverID() driver.ID
}

// Get provides a manifest from a cache indexed by driver id.
// If the cache
func Get(r manifester) *T {
	cache.Lock()
	defer cache.Unlock()
	key := r.DriverID().String()
	if m, ok := cache.m[key]; ok {
		return m
	}
	m := r.Manifest()
	cache.m[key] = m
	return m
}
