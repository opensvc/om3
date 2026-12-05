package naming

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

func TestNewPath(t *testing.T) {
	tests := map[string]struct {
		name      string
		namespace string
		kind      string
		output    string
		ok        bool
	}{
		"fully qualified": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			output:    "ns1/svc/svc1",
			ok:        true,
		},
		"implicit kind svc": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "",
			output:    "ns1/svc/svc1",
			ok:        true,
		},
		"cannonicalization": {
			name:      "svc1",
			namespace: NsRoot,
			kind:      "svc",
			output:    "svc1",
			ok:        true,
		},
		"lowerization": {
			name:      "SVC1",
			namespace: "ROOT",
			kind:      "SVC",
			output:    "",
			ok:        false,
		},
		"one char name is allowed": {
			name:      "a",
			namespace: NsRoot,
			kind:      "svc",
			output:    "a",
			ok:        true,
		},
		"invalid kind": {
			name:      "svc1",
			namespace: NsRoot,
			kind:      "unknown",
			output:    "",
			ok:        false,
		},
		"invalid name": {
			name:      "name#",
			namespace: NsRoot,
			kind:      "svc",
			output:    "",
			ok:        false,
		},
		"invalid name (longer than 63 char)": {
			name:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			namespace: NsRoot,
			kind:      "svc",
			output:    "",
			ok:        false,
		},
		"invalid namespace": {
			name:      "name",
			namespace: "root#",
			kind:      "svc",
			output:    "",
			ok:        false,
		},
		"reserved svc name": {
			name:      "namespace",
			namespace: "root",
			kind:      "svc",
			output:    "",
			ok:        false,
		},
		"empty name": {
			name:      "",
			namespace: NsRoot,
			kind:      "svc",
			output:    "",
			ok:        false,
		},
		"forbidden name": {
			name:      "svc",
			namespace: NsRoot,
			kind:      "svc",
			output:    "",
			ok:        false,
		},
		"cluster": {
			name:      "cluster",
			namespace: NsRoot,
			kind:      "ccfg",
			output:    "cluster",
			ok:        true,
		},
		"root nscfg": {
			name:      "namespace",
			namespace: NsRoot,
			kind:      "nscfg",
			output:    "/",
			ok:        true,
		},
		"non-root nscfg": {
			name:      "namespace",
			namespace: "test",
			kind:      "nscfg",
			output:    "test/",
			ok:        true,
		},
		"zero value": {
			name:      "",
			namespace: "",
			kind:      "",
			output:    "",
			ok:        false,
		},
	}
	for testName, test := range tests {
		path, err := NewPathFromStrings(test.namespace, test.kind, test.name)
		if test.ok {
			if ok := assert.Nil(t, err); !ok {
				return
			}
		} else {
			if ok := assert.NotNil(t, err); !ok {
				return
			}
		}
		output := path.String()
		assert.Equalf(t, test.output, output, "%s", testName)
	}
}

func TestPathsLen(t *testing.T) {
	p1, _ := ParsePath("ns1/svc/n1")
	p2, _ := ParsePath("ns1/svc/n2")
	assert.Equal(t, 0, len(Paths{}))
	assert.Equal(t, 1, len(Paths{p1}))
	assert.Equal(t, 2, len(Paths{p1, p2}))
	var l Paths
	assert.Equal(t, 0, len(l))
}

func TestParsePathRel(t *testing.T) {
	tests := []struct {
		input  string
		rel    string
		expect string
	}{
		{
			input:  "system/sec/ca",
			rel:    "ns2",
			expect: "system/sec/ca",
		},
		{
			input:  "./sec/ca",
			rel:    "ns2",
			expect: "ns2/sec/ca",
		},
		{
			input:  "sec/ca",
			rel:    "ns2",
			expect: "sec/ca",
		},
	}
	for _, test := range tests {
		t.Logf("input: '%s'", test.input)
		actual, err := ParsePathRel(test.input, test.rel)
		assert.NoError(t, err)
		assert.Equal(t, test.expect, actual.String())
	}
}

func TestParsePath(t *testing.T) {
	tests := map[string]struct {
		name      string
		namespace string
		kind      string
		ok        bool
	}{
		"svc1": {
			name:      "svc1",
			namespace: NsRoot,
			kind:      "svc",
			ok:        true,
		},
		"svc/svc1": {
			name:      "svc1",
			namespace: NsRoot,
			kind:      "svc",
			ok:        true,
		},
		"ns1/svc/svc1": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			ok:        true,
		},
		"ns1/foo/name": {
			name:      "",
			namespace: "",
			kind:      "",
			ok:        false,
		},
		"ns1/svc/name#": {
			name:      "",
			namespace: "",
			kind:      "",
			ok:        false,
		},
		"ns1#/svc/name": {
			name:      "",
			namespace: "",
			kind:      "",
			ok:        false,
		},
		"ns1/svc/": {
			name:      "",
			namespace: "",
			kind:      "",
			ok:        false,
		},
		"ns1/": {
			name:      "namespace",
			namespace: "ns1",
			kind:      "nscfg",
			ok:        true,
		},
		"ns1/nscfg/": {
			name:      "namespace",
			namespace: "ns1",
			kind:      "nscfg",
			ok:        true,
		},
		"ns1/nscfg/namespace": {
			name:      "namespace",
			namespace: "ns1",
			kind:      "nscfg",
			ok:        true,
		},
		"cluster": {
			name:      "cluster",
			namespace: NsRoot,
			kind:      "ccfg",
			ok:        true,
		},
		"": {
			name:      "",
			namespace: "",
			kind:      "",
			ok:        false,
		},
	}
	for input, test := range tests {
		t.Logf("input: '%s'", input)
		path, err := ParsePath(input)
		switch test.ok {
		case true:
			assert.Nil(t, err)
		case false:
			assert.NotNil(t, err)
			continue
		}
		assert.Equal(t, test.name, path.Name)
		assert.Equal(t, test.namespace, path.Namespace)
		assert.Equal(t, test.kind, path.Kind.String())
	}

}

func TestPathMarshalJSON(t *testing.T) {
	path, _ := ParsePath("ns1/svc/svc1")
	b, err := json.Marshal(path)
	assert.Nil(t, err)
	assert.Equal(t, b, []byte(`"ns1/svc/svc1"`))
}

func TestPathUnmarshalJSON(t *testing.T) {
	tests := map[string]struct {
		name      string
		namespace string
		kind      string
		ok        bool
	}{
		`"ns1/svc/svc1"`: {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			ok:        true,
		},
		`{}`: {
			name:      "",
			namespace: "",
			kind:      "",
			ok:        false,
		},
	}
	for s, test := range tests {
		t.Logf("json unmarshal %s", s)
		b := []byte(s)
		var path Path
		err := json.Unmarshal(b, &path)
		switch test.ok {
		case true:
			assert.Nil(t, err)
		case false:
			assert.NotNil(t, err)
		}
		assert.Equal(t, test.namespace, path.Namespace)
		assert.Equal(t, test.name, path.Name)
		assert.Equal(t, test.kind, path.Kind.String())
	}
}

func TestPathMatch(t *testing.T) {
	tests := map[string]struct {
		name      string
		namespace string
		kind      string
		pattern   string
		match     bool
	}{
		"ns1/svc/svc1 matches */svc/*": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			pattern:   "*/svc/*",
			match:     true,
		},
		"vol/vol1 matches */*/v*": {
			name:      "vol1",
			namespace: "",
			kind:      "vol",
			pattern:   "*/*/v*",
			match:     true,
		},
		"vol/vol1 matches vol/v*": {
			name:      "vol1",
			namespace: "",
			kind:      "vol",
			pattern:   "vol/v*",
			match:     true,
		},
		"vol/vol1 does not match v*": {
			name:      "vol1",
			namespace: "",
			kind:      "vol",
			pattern:   "v*",
			match:     false,
		},
		"ns1/svc/svc1 does not match svc/*": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			pattern:   "svc/*",
			match:     false,
		},
		"ns1/svc/svc1 matches */*/svc*": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			pattern:   "*/*/svc*",
			match:     true,
		},
		"ns1/svc/svc1 matches *": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			pattern:   "*",
			match:     true,
		},
		"svc1 matches *": {
			name:      "svc1",
			namespace: NsRoot,
			kind:      "svc",
			pattern:   "*",
			match:     true,
		},
	}
	for testName, test := range tests {
		path, _ := NewPathFromStrings(test.namespace, test.kind, test.name)
		assert.Equalf(t, test.match, path.Match(test.pattern), "%s", testName)
	}
}

func TestPathsMerge(t *testing.T) {
	l1 := Paths{
		Path{"s1", "ns1", KindSvc},
		Path{"s2", "ns2", KindSvc},
	}
	l2 := Paths{
		Path{"s2", "ns2", KindSvc},
		Path{"v1", "ns1", KindVol},
	}
	l1l2 := Paths{
		Path{"s1", "ns1", KindSvc},
		Path{"s2", "ns2", KindSvc},
		Path{"v1", "ns1", KindVol},
	}
	l2l1 := Paths{
		Path{"s2", "ns2", KindSvc},
		Path{"v1", "ns1", KindVol},
		Path{"s1", "ns1", KindSvc},
	}
	merged := l1.Merge(l2)
	assert.Equal(t, merged.String(), l1l2.String())
	merged = l2.Merge(l1)
	assert.Equal(t, merged.String(), l2l1.String())

}

func TestPathsFilter(t *testing.T) {
	l := Paths{
		Path{"s1", "ns1", KindSvc},
		Path{"s2", "ns2", KindSvc},
		Path{"s3", NsRoot, KindSvc},
		Path{"v1", "ns1", KindVol},
		SecHb,
	}
	tests := []struct {
		pattern  string
		expected Paths
	}{
		{
			"*",
			Paths{
				Path{"s1", "ns1", KindSvc},
				Path{"s2", "ns2", KindSvc},
				Path{"s3", NsRoot, KindSvc},
			},
		},
		{
			"**",
			Paths{
				Path{"s1", "ns1", KindSvc},
				Path{"s2", "ns2", KindSvc},
				Path{"s3", NsRoot, KindSvc},
				Path{"v1", "ns1", KindVol},
				SecHb,
			},
		},
		{
			"ns1/**",
			Paths{
				Path{"s1", "ns1", KindSvc},
				Path{"v1", "ns1", KindVol},
			},
		},
		{
			"root/svc/*",
			Paths{
				Path{"s3", NsRoot, KindSvc},
			},
		},
		{
			"system/sec/*",
			Paths{
				SecHb,
			},
		},
		{
			"ns1/svc/*",
			Paths{
				Path{"s1", "ns1", KindSvc},
			},
		},
		{
			"ns*/svc/s*",
			Paths{
				Path{"s1", "ns1", KindSvc},
				Path{"s2", "ns2", KindSvc},
			},
		},
		{
			"**/s*",
			Paths{
				Path{"s1", "ns1", KindSvc},
				Path{"s2", "ns2", KindSvc},
				Path{"s3", NsRoot, KindSvc},
				SecHb,
			},
		},
		{
			"s*",
			Paths{
				Path{"s3", NsRoot, KindSvc},
			},
		},
		{
			"*/vol/*",
			Paths{
				Path{"v1", "ns1", KindVol},
			},
		},
		{
			"ns1/*/[vs]1",
			Paths{
				Path{"s1", "ns1", KindSvc},
				Path{"v1", "ns1", KindVol},
			},
		},
	}
	for _, test := range tests {
		filtered := l.Filter(test.pattern)
		assert.Equalf(t, test.expected.String(), filtered.String(), "match %s in %s", test.pattern, l)
	}
}

func TestConfigFile(t *testing.T) {
	tests := map[string]struct {
		name      string
		namespace string
		kind      string
		cf        string
		root      string
	}{
		"namespaced, package install": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			cf:        "/etc/opensvc/namespaces/ns1/svc/svc1.conf",
			root:      "",
		},
		"rooted svc, package install": {
			name:      "svc1",
			namespace: "",
			kind:      "svc",
			cf:        "/etc/opensvc/svc1.conf",
			root:      "",
		},
		"rooted cfg, package install": {
			name:      "cfg1",
			namespace: "",
			kind:      "cfg",
			cf:        "/etc/opensvc/cfg/cfg1.conf",
			root:      "",
		},
		"cluster cfg, package install": {
			name:      "cluster",
			namespace: "",
			kind:      "ccfg",
			cf:        "/etc/opensvc/cluster.conf",
			root:      "",
		},
		"root namespace": {
			name:      "namespace",
			namespace: "",
			kind:      "nscfg",
			cf:        "/etc/opensvc/namespace.conf",
			root:      "",
		},
		"non-root namespace": {
			name:      "namespace",
			namespace: "test",
			kind:      "nscfg",
			cf:        "/etc/opensvc/namespaces/test/namespace.conf",
			root:      "",
		},
		"namespaced, dev install": {
			name:      "svc1",
			namespace: "ns1",
			kind:      "svc",
			cf:        "/opt/opensvc/etc/namespaces/ns1/svc/svc1.conf",
			root:      "/opt/opensvc",
		},
		"rooted svc, dev install": {
			name:      "svc1",
			namespace: "",
			kind:      "svc",
			cf:        "/opt/opensvc/etc/svc1.conf",
			root:      "/opt/opensvc",
		},
		"rooted cfg, dev install": {
			name:      "cfg1",
			namespace: "",
			kind:      "cfg",
			cf:        "/opt/opensvc/etc/cfg/cfg1.conf",
			root:      "/opt/opensvc",
		},
		"cluster cfg, dev install": {
			name:      "cluster",
			namespace: "",
			kind:      "ccfg",
			cf:        "/opt/opensvc/etc/cluster.conf",
			root:      "/opt/opensvc",
		},
	}
	for testName, test := range tests {
		t.Run(testName, func(t *testing.T) {
			_ = testhelper.SetupEnvWithoutCreateMandatoryDirectories(testhelper.Env{
				TestingT: t,
				Root:     test.root,
			})
			p, _ := NewPathFromStrings(test.namespace, test.kind, test.name)
			require.Equal(t, test.cf, p.ConfigFile())
		})
	}
}

func TestPathStringer(t *testing.T) {
	p := Path{}
	assert.Equal(t, "", p.String())
}

func TestPathEqual(t *testing.T) {
	p := Path{Name: "foo", Namespace: "ns1", Kind: KindSvc}

	assert.True(t, p.Equal(Path{Name: "foo", Namespace: "ns1", Kind: KindSvc}))

	assert.False(t, p.Equal(Path{Name: "foo", Namespace: "ns2", Kind: KindSvc}))
	assert.False(t, p.Equal(Path{Name: "foo", Namespace: "ns1", Kind: KindCfg}))
	assert.False(t, p.Equal(Path{Name: "bar", Namespace: "ns1", Kind: KindSvc}))
}

func TestNsNames(t *testing.T) {
	assert.Equal(t, "root", NsRoot)
	assert.Equal(t, "system", NsSys)
}

func TestConfigFilePath(t *testing.T) {
	tests := map[string]struct {
		filename string
		expected Path
		ok       bool
	}{
		"cluster.conf in /etc/opensvc/": {
			filename: "/etc/opensvc/cluster.conf",
			expected: Path{Namespace: NsRoot, Kind: KindCcfg, Name: "cluster"},
			ok:       true,
		},
		"namespace.conf in /etc/opensvc/": {
			filename: "/etc/opensvc/namespace.conf",
			expected: Path{Namespace: NsRoot, Kind: KindNscfg, Name: "namespace"},
			ok:       true,
		},
		"namespace.conf in /etc/opensvc/sec/": {
			filename: "/etc/opensvc/sec/namespace.conf",
			expected: Path{Namespace: NsRoot, Kind: KindSec, Name: "namespace"},
			ok:       true,
		},
		"namespace.conf in /etc/opensvc/test/": {
			filename: "/etc/opensvc/test/namespace.conf",
			expected: Path{Namespace: "test", Kind: KindNscfg, Name: "namespace"},
			ok:       true,
		},
		"namespace.conf in /etc/opensvc/test/svc/": {
			filename: "/etc/opensvc/test/svc/namespace.conf",
			expected: Path{Namespace: "test", Kind: KindSvc, Name: "namespace"},
			ok:       true,
		},
	}
	for testName, test := range tests {
		t.Run(testName, func(t *testing.T) {
			_ = testhelper.SetupEnvWithoutCreateMandatoryDirectories(testhelper.Env{
				TestingT: t,
				Root:     "",
			})
			path, err := ConfigFilePath(test.filename)
			if test.ok {
				assert.NoError(t, err)
				assert.Equal(t, test.expected.Namespace, path.Namespace)
				assert.Equal(t, test.expected.Kind, path.Kind)
				assert.Equal(t, test.expected.Name, path.Name)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// The configuration directory holds files no object owns, as node.conf: they
// are not installed objects, rather than the zero path, which a selector
// matching all selected, and no object could be made of.
func TestInstalledPathsSkipsTheFilesNoObjectOwns(t *testing.T) {
	testhelper.Setup(t)
	for _, f := range []string{"node.conf", "cluster.conf", "web.conf", "sec/s1.conf", "namespaces/ns1/svc/db.conf"} {
		p := filepath.Join(rawconfig.Paths.Etc, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte{}, 0o600))
	}
	l, err := InstalledPaths()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"cluster", "web", "sec/s1", "ns1/svc/db"}, l.StrSlice())
}

// The kinds added after v2 are not reserved names: an object named after one
// of them existed before the kind.
func TestNamesOfTheNewKindsAreNotReserved(t *testing.T) {
	for _, name := range []string{"registry"} {
		p, err := NewPath("prod", KindSvc, name)
		require.NoError(t, err, name)
		assert.Equal(t, "prod/svc/"+name, p.String())
	}
	for _, name := range []string{"svc", "sec", "usr", "nscfg", "node"} {
		_, err := NewPath("prod", KindSvc, name)
		assert.ErrorIs(t, err, ErrInvalid, name)
	}
}

// A keyword referencing a kind reads a name alone as the object the cluster
// offers, which named a section of the cluster configuration before the
// kind, and a path as in the namespace of the referencing object.
func TestARefNameAloneIsTheObjectOfTheSystemNamespace(t *testing.T) {
	for ref, want := range map[string]string{
		"fast":              "system/store/fast",
		"./store/fast":      "prod/store/fast",
		"system/store/fast": "system/store/fast",
		"test/store/fast":   "test/store/fast",
		"store/fast":        "store/fast",
		"test//fast":        "test/store/fast",
		".//fast":           "prod/store/fast",
		"system//fast":      "system/store/fast",
	} {
		p, err := ParseRef(ref, KindStore, "prod")
		require.NoError(t, err, ref)
		assert.Equal(t, want, p.String(), ref)
	}
	_, err := ParseRef("./sec/fast", KindStore, "prod")
	assert.ErrorContains(t, err, "no store")
	for _, ref := range []string{"test//", "//fast", "a//b/c"} {
		_, err := ParseRef(ref, KindStore, "prod")
		assert.Error(t, err, ref)
	}
}

// The listings of a kind name an object as a keyword does, the kind
// implied: by its name in the system namespace, <namespace>//<name> in
// another, which ParseRef reads back.
func TestKindRef(t *testing.T) {
	for _, p := range []Path{
		{Namespace: NsSys, Kind: KindStore, Name: "tar1"},
		{Namespace: "test", Kind: KindStore, Name: "tar1"},
		{Namespace: NsRoot, Kind: KindArray, Name: "a1"},
	} {
		ref := KindRef(p)
		got, err := ParseRef(ref, p.Kind, "prod")
		require.NoError(t, err, ref)
		assert.Equal(t, p, got, ref)
	}
	assert.Equal(t, "tar1", KindRef(Path{Namespace: NsSys, Kind: KindStore, Name: "tar1"}))
	assert.Equal(t, "test//tar1", KindRef(Path{Namespace: "test", Kind: KindStore, Name: "tar1"}))
}

// A value naming an object path is named as a keyword names it, the root
// namespace named; a name alone, which a path would read as a svc, and a
// value naming no object path are not.
func TestKindRefOf(t *testing.T) {
	for s, want := range map[string]string{
		"system/store/tar1": "tar1",
		"test/store/tar1":   "test//tar1",
		"registry/corp":     "root//corp",
	} {
		got, ok := KindRefOf(s)
		assert.True(t, ok, s)
		assert.Equal(t, want, got, s)
	}
	for _, s := range []string{"tar3", "10.0.0.0/24", "ns1/", "from ns1/sec/s1 store#x", "a/b/c/d"} {
		_, ok := KindRefOf(s)
		assert.False(t, ok, s)
	}
}
