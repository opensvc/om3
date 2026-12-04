package object

import (
	"sync"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/key"
)

// sectionKinds are the kinds of the objects holding, in their DEFAULT
// section, the keywords of a section of the node configuration: a network,
// an array or a pool of the cluster configuration made an object.
var sectionKinds = map[naming.Kind]string{
	naming.KindNetwork: "network",
	naming.KindArray:   "array",
	naming.KindPool:    "pool",
}

var (
	sectionKindKeywords   = make(map[naming.Kind]keywords.Store)
	sectionKindKeywordsMu sync.Mutex

	// sectionKindOrigins are the keywords of the node configuration the
	// keywords of sectionKindKeywords were cloned from, by clone.
	sectionKindOrigins = make(map[*keywords.Keyword]*keywords.Keyword)
)

// sectionKindKeywordStore returns the keywords of the DEFAULT section of an
// object of a kind of sectionKinds: the ones of its section of the node
// configuration, and none for another kind.
func sectionKindKeywordStore(kind naming.Kind) keywords.Store {
	section, ok := sectionKinds[kind]
	if !ok {
		return nil
	}
	sectionKindKeywordsMu.Lock()
	defer sectionKindKeywordsMu.Unlock()
	if store, ok := sectionKindKeywords[kind]; ok {
		return store
	}
	store := make(keywords.Store, 0)
	for _, kw := range NodeKeywordStore {
		if kw.Section != section {
			continue
		}
		clone := kw.Clone()
		clone.Section = "DEFAULT"
		clone.Kind = naming.NewKinds(kind)
		store = append(store, clone)
		sectionKindOrigins[clone] = kw
	}
	sectionKindKeywords[kind] = store
	return store
}

// sectionKindKeywordLookup looks the keyword up among the ones of the
// section of the node configuration the kind holds in its DEFAULT section,
// then among the keywords of the objects.
func sectionKindKeywordLookup(k key.T, kind naming.Kind, sectionType string) *keywords.Keyword {
	if k.Section == "DEFAULT" {
		if kw := sectionKindKeywordStore(kind).Lookup(k, kind, sectionType); kw != nil {
			return kw
		}
	}
	return keywordLookup(keywordStore, k, kind, sectionType)
}

// sectionKindOrigin returns the keyword of the node configuration a keyword
// of the DEFAULT section of a kind of sectionKinds was cloned from, which
// declares its groups.
func sectionKindOrigin(kw *keywords.Keyword) (*keywords.Keyword, bool) {
	sectionKindKeywordsMu.Lock()
	defer sectionKindKeywordsMu.Unlock()
	o, ok := sectionKindOrigins[kw]
	return o, ok
}
