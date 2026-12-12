package object_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	_ "github.com/opensvc/om3/v3/core/driverdb"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// The keyword lookup answers the keyword the scan of the keywords of the
// drivers answered before its caches, for every kind, section, type and
// option: the drivers asked in the same order, the store of the kind last.
func TestTheKeywordLookupAnswersAsTheScanOfTheKeywords(t *testing.T) {
	kinds := []naming.Kind{naming.KindInvalid, naming.KindSvc, naming.KindVol, naming.KindCfg, naming.KindSec, naming.KindUsr, naming.KindCcfg, naming.KindNscfg, naming.KindPool, naming.KindNetwork, naming.KindArray}
	types := map[driver.Group][]string{}
	for g, names := range driver.NamesByGroup() {
		types[g] = append(names, "", "nosuchtype")
	}
	sections := []string{"DEFAULT", "*", "env", "data", "labels", "subset#fs:a", "node", "cluster", "bad sec#1", "hb#1", "pool#a", "network#a", "array#a", "switch#a", "stonith#a"}
	for _, g := range driver.GroupNames() {
		sections = append(sections, g+"#1", g)
	}
	n, diff := 0, 0
	for _, kind := range kinds {
		options := map[string]bool{"nosuch": true, "type": true}
		for _, kw := range object.KeywordStoreWithDrivers(kind) {
			options[kw.Option] = true
			for _, a := range kw.Aliases {
				options[a] = true
			}
		}
		if kind == naming.KindInvalid {
			for _, kw := range object.NodeKeywordStore {
				options[kw.Option] = true
			}
		}
		for _, section := range sections {
			k := key.New(section, "")
			group, _, _ := strings.Cut(k.Section, "#")
			tl := types[driver.NewGroup(group)]
			if len(tl) == 0 {
				tl = []string{"", "nosuchtype", "ext4", "docker"}
			}
			for _, typ := range tl {
				for option := range options {
					for _, o := range []string{option, option + "@nodes"} {
						k := key.New(section, o)
						indexed, scanned := object.KeywordLookupPair(k, kind, typ)
						n++
						same := indexed == scanned
						if !same && indexed != nil && scanned != nil && indexed.Option == "*" && scanned.Option == "*" {
							// The free keywords of the data, env
							// and labels sections, made at each
							// call by the scan.
							same = indexed.Scopable == scanned.Scopable && indexed.Inherit == scanned.Inherit
						}
						if !same {
							diff++
							if diff < 20 {
								t.Errorf("kind=%s key=%s type=%q indexed=%v scanned=%v", kind, k, typ, indexed, scanned)
							}
						}
					}
				}
			}
		}
	}
	require.Greater(t, n, 100000)
	assert.Zero(t, diff, "%d lookups compared", n)
}

// keywordFake is a driver of the app group with one keyword of its own.
type keywordFake struct {
	resource.T
	id driver.ID
	kw string
}

func (t *keywordFake) DriverID() driver.ID             { return t.id }
func (t *keywordFake) Label(context.Context) string    { return t.kw }
func (t *keywordFake) Status(context.Context) status.T { return status.Up }
func (t *keywordFake) Provisioned(context.Context) (provisioned.T, error) {
	return provisioned.True, nil
}
func (t *keywordFake) Manifest() *manifest.T {
	return manifest.New(t.id, t).AddKeywords(&keywords.Keyword{Option: t.kw, Section: "app"})
}

// A virtual driver picks among others at each allocation, as the oci
// container picks podman or docker by the capabilities of the node: its
// keywords are the ones of the driver it picks at the lookup, not at the
// first one.
func TestAVirtualDriverIsAskedItsKeywordsAtEachLookup(t *testing.T) {
	virtual := driver.NewID(driver.GroupApp, "testkwvirtual")
	a := driver.NewID(driver.GroupApp, "testkwa")
	b := driver.NewID(driver.GroupApp, "testkwb")
	pick := a
	driver.Register(virtual, func() resource.Driver {
		return &keywordFake{id: pick, kw: pick.Name + "_kw"}
	})
	driver.SetSelects(virtual, a, b)
	t.Cleanup(func() { driver.Unregister(virtual) })

	lookup := func(option string) *keywords.Keyword {
		kw, _ := object.KeywordLookupPair(key.New("app#1", option), naming.KindSvc, "testkwvirtual")
		return kw
	}
	require.NotNil(t, lookup("testkwa_kw"))
	assert.Nil(t, lookup("testkwb_kw"))
	pick = b
	assert.Nil(t, lookup("testkwa_kw"), "the driver picked now")
	assert.NotNil(t, lookup("testkwb_kw"))
}

// A driver registered after a lookup is asked by the next lookups of its
// group, and no longer once unregistered.
func TestADriverRegisteredAfterALookupIsAsked(t *testing.T) {
	id := driver.NewID(driver.GroupApp, "testkwlate")
	lookup := func(typ string) *keywords.Keyword {
		kw, _ := object.KeywordLookupPair(key.New("app#1", "testkwlate_kw"), naming.KindSvc, typ)
		return kw
	}
	require.Nil(t, lookup("testkwlate"))
	driver.Register(id, func() resource.Driver { return &keywordFake{id: id, kw: "testkwlate_kw"} })
	require.NotNil(t, lookup("testkwlate"), "the driver of the type")
	driver.Unregister(id)
	assert.Nil(t, lookup("testkwlate"), "unregistered")
}

const keywordBenchConf = `
[DEFAULT]
nodes = n1 n2 n3
orchestrate = ha
topology = failover
id = 6a0e3d2c-5b1f-4f6e-9f5d-0c9a2b1d3e4f

[env]
img = ghcr.io/opensvc/pause
port = 8080

[ip#1]
type = netns
netns = container#1
ipname = 10.0.0.1
ipdev = br0
netmask = 24

[disk#1]
type = loop
file = /var/tmp/{fqdn}.img
size = 100m

[disk#2]
type = vg
name = {name}
pvs = {disk#1.exposed_devs[0]}

[disk#3]
type = lv
name = data
vg = {name}
size = 50m

[fs#1]
type = ext4
dev = {disk#3.exposed_devs[0]}
mnt = /srv/{fqdn}
mnt_opt = noatime

[fs#2]
type = flag

[fs#3]
type = tmpfs
mnt = /srv/{fqdn}/tmp
size = 10m

[volume#1]
name = {name}-data
size = 1g
pool = default

[container#1]
type = docker
image = {env.img}
rm = true

[container#2]
type = docker
image = {env.img}
netns = container#1
rm = true
volume_mounts = fs#1:/data

[app#1]
type = forking
start = /bin/true
stop = /bin/true
check = /bin/true

[app#2]
type = simple
start = /bin/sleep 100

[task#1]
type = host
command = /bin/true
schedule = @1h

[sync#i0]
disable = true
`

var keywordBenchKeys = []struct {
	name string
	k    key.T
	typ  string
}{
	{"DEFAULT.nodes", key.New("DEFAULT", "nodes"), ""},
	{"env.img", key.New("env", "img"), ""},
	{"fs.mnt.ext4", key.New("fs#1", "mnt"), "ext4"},
	{"fs.type", key.New("fs#1", "type"), ""},
	{"fs.disable.ext4", key.New("fs#1", "disable"), "ext4"},
	{"disk.size.lv", key.New("disk#3", "size"), "lv"},
	{"container.image.docker", key.New("container#1", "image"), "docker"},
	{"app.start.default", key.New("app#1", "start"), ""},
	{"volume.size", key.New("volume#1", "size"), ""},
	{"ip.unknown.netns", key.New("ip#1", "nosuchkw"), "netns"},
}

func keywordBenchSvc(b *testing.B) object.Svc {
	p, _ := naming.ParsePath("test/svc/bench")
	o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData([]byte(keywordBenchConf)))
	if err != nil {
		b.Fatal(err)
	}
	return o
}

func BenchmarkKeywordLookup(b *testing.B) {
	testhelper.SetupEnv(testhelper.Env{Root: b.TempDir(), ClusterName: "cluster1"})
	o := keywordBenchSvc(b)
	ref := o.Config().Referrer
	for _, c := range keywordBenchKeys {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				ref.KeywordLookup(c.k, c.typ)
			}
		})
	}
}

func BenchmarkLoadObjectKeywords(b *testing.B) {
	testhelper.SetupEnv(testhelper.Env{Root: b.TempDir(), ClusterName: "cluster1"})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		o := keywordBenchSvc(b)
		if n := len(o.Resources()); n < 10 {
			b.Fatalf("%d resources", n)
		}
	}
}

func BenchmarkValidateObjectKeywords(b *testing.B) {
	testhelper.SetupEnv(testhelper.Env{Root: b.TempDir(), ClusterName: "cluster1"})
	o := keywordBenchSvc(b)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		o.Config().Validate()
	}
}
