package object

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

// installedPoolPaths is the listing of the pool objects from the listing of
// every object installed, the reference.
func installedPoolPaths() naming.Paths {
	paths, err := naming.InstalledPaths()
	if err != nil {
		return nil
	}
	l := make(naming.Paths, 0)
	for _, p := range paths {
		if p.Kind == naming.KindPool {
			l = append(l, p)
		}
	}
	slices.SortFunc(l, func(a, b naming.Path) int { return strings.Compare(a.String(), b.String()) })
	return l
}

func installTestConfigs(t testing.TB, objects int) {
	t.Helper()
	touch := func(elem ...string) {
		p := filepath.Join(elem...)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
		require.NoError(t, os.WriteFile(p, nil, 0644))
	}
	touch(rawconfig.Paths.Etc, "node.conf")
	touch(rawconfig.Paths.Etc, "cluster.conf")
	touch(rawconfig.Paths.Etc, "svc0.conf")
	touch(rawconfig.Paths.Etc, "pool.conf")
	touch(rawconfig.Paths.Etc, "vol", "pool.conf")
	touch(rawconfig.Paths.Etc, "pool", "rootpool.conf")
	touch(rawconfig.Paths.EtcNs, "system", "pool", "p1.conf")
	touch(rawconfig.Paths.EtcNs, "system", "pool", "p2.conf")
	touch(rawconfig.Paths.EtcNs, "system", "pool", "notaconf.txt")
	touch(rawconfig.Paths.EtcNs, "system", "network", "pool.conf")
	touch(rawconfig.Paths.EtcNs, "ns1", "pool", "p1.conf")
	touch(rawconfig.Paths.EtcNs, "pool", "svc", "pool.conf")
	touch(rawconfig.Paths.EtcNs, "pool", "pool", "pool.conf")
	for i := 0; i < objects; i++ {
		ns := "ns" + string(rune('a'+i%20))
		touch(rawconfig.Paths.EtcNs, ns, "svc", "svc"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+".conf")
		touch(rawconfig.Paths.EtcNs, ns, "vol", "vol"+strings.Repeat("x", i%5)+string(rune('a'+i%26))+".conf")
	}
}

// The pool objects listed from their directories are the ones the listing
// of every object installed gives, with the namespace and kind of the
// environment or without.
func TestPoolObjectPathsAreTheInstalledPools(t *testing.T) {
	testhelper.Setup(t)
	installTestConfigs(t, 60)
	expected := []string{"ns1/pool/p1", "pool/pool/pool", "pool/rootpool", "system/pool/p1", "system/pool/p2"}
	assert.Equal(t, expected, poolObjectPaths().StrSlice())
	assert.Equal(t, installedPoolPaths(), poolObjectPaths())

	for _, c := range []struct{ ns, kind string }{
		{"system", ""}, {"ns1", ""}, {"root", ""}, {"", "pool"}, {"", "svc"}, {"system", "pool"}, {"none", ""},
	} {
		t.Setenv("OSVC_NAMESPACE", c.ns)
		t.Setenv("OSVC_KIND", c.kind)
		assert.Equal(t, installedPoolPaths().StrSlice(), poolObjectPaths().StrSlice(), "namespace %q kind %q", c.ns, c.kind)
	}
}

func BenchmarkPoolObjectPaths(b *testing.B) {
	testhelper.SetupEnv(testhelper.Env{Root: b.TempDir(), ClusterName: "cluster1"})
	installTestConfigs(b, 200)
	b.Run("installed-paths", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			installedPoolPaths()
		}
	})
	b.Run("pool-object-paths", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			poolObjectPaths()
		}
	})
}
