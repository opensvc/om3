package doc_test

import (
	"reflect"
	"testing"

	"github.com/opensvc/om3/v3/core/doc"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
)

func TestConvertKeywordStoreProducesStableNonNullCollections(t *testing.T) {
	store := keywords.Store{
		{Section: "z", Option: "last"},
		{Section: "a", Option: "second", Types: []string{"z"}},
		{Section: "a", Option: "first", Kind: naming.NewKinds(naming.KindVol, naming.KindSvc)},
	}

	got := doc.ConvertKeywordStore(store)
	if len(got) != 3 {
		t.Fatalf("got %d items, want 3", len(got))
	}
	if got[0].Section != "a" || got[0].Option != "first" || got[1].Option != "second" || got[2].Section != "z" {
		t.Fatalf("items are not sorted by stable identity: %#v", got)
	}
	for _, item := range got {
		if item.Aliases == nil || item.Candidates == nil || item.Depends == nil || item.Kind == nil || item.Types == nil {
			t.Fatalf("item contains a nil collection: %#v", item)
		}
	}
	if !reflect.DeepEqual(got[0].Kind, []string{"svc", "vol"}) {
		t.Fatalf("got sorted kinds %#v, want [svc vol]", got[0].Kind)
	}
}

// The DEFAULT section of a pool takes the keywords of its type: an option
// asked about a pool of a type is the one of its type, as the fs_type of a
// rados pool, and the one of every type for a pool not installed.
func TestFilterKeywordStoreByObjectType(t *testing.T) {
	testhelper.Setup(t)
	p, err := naming.ParsePath("test/pool/p1")
	if err != nil {
		t.Fatal(err)
	}
	o, err := object.New(p, object.WithConfigData([]byte("[DEFAULT]\ntype = rados\nrbd_pool = dev2\n")))
	if err != nil {
		t.Fatal(err)
	}
	if err := o.(object.Configurer).Config().Commit(); err != nil {
		t.Fatal(err)
	}
	provider := func(p naming.Path) func() (doc.ConfigProvider, error) {
		return func() (doc.ConfigProvider, error) {
			i, err := object.NewConfigurer(p, object.WithVolatile(true))
			if err != nil {
				return nil, err
			}
			return i.(doc.ConfigProvider), nil
		}
	}
	option := "fs_type"
	defaults := func(p naming.Path) []string {
		store, err := doc.FilterKeywordStore(object.KeywordStoreWithDrivers(naming.KindPool), nil, nil, &option, p, provider(p))
		if err != nil {
			t.Fatal(err)
		}
		l := make([]string, 0)
		for _, kw := range store {
			l = append(l, kw.Default)
		}
		return l
	}
	if got := defaults(p); !reflect.DeepEqual(got, []string{"xfs"}) {
		t.Fatalf("the fs_type of a rados pool: got %v", got)
	}
	other, _ := naming.ParsePath("test/pool/p2")
	if got := defaults(other); len(got) != 2 {
		t.Fatalf("the fs_type of every type for no pool: got %v", got)
	}
}
