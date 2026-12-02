package rescontainer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/netif"
)

// TestSearchDomains pins the list a container looks a short name up in: its
// own domain first, then each parent of it, so "pod2" reaches
// "pod2.root.svc.cluster1" from an object of the root namespace.
func TestSearchDomains(t *testing.T) {
	for _, tc := range []struct {
		name   string
		domain string
		extra  []string
		want   []string
	}{
		{
			name:   "an object domain walks up to the cluster",
			domain: "root.svc.cluster1",
			want:   []string{"root.svc.cluster1", "svc.cluster1", "cluster1"},
		},
		{
			name:   "another namespace searches its own first",
			domain: "test.vol.cluster1",
			want:   []string{"test.vol.cluster1", "vol.cluster1", "cluster1"},
		},
		{
			name:   "a configured domain comes first",
			domain: "root.svc.cluster1",
			extra:  []string{"corp.example"},
			want:   []string{"corp.example", "root.svc.cluster1", "svc.cluster1", "cluster1"},
		},
		{
			name:   "no object domain leaves the configured ones",
			domain: "",
			extra:  []string{"corp.example"},
			want:   []string{"corp.example"},
		},
		{
			name:   "a domain with no parent is the whole list",
			domain: "cluster1",
			want:   []string{"cluster1"},
		},
		{
			name:   "nothing to search",
			domain: "",
			want:   []string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SearchDomains(tc.domain, tc.extra))
		})
	}
}

func TestResolvConfString(t *testing.T) {
	resolvConf := ResolvConf{
		Nameservers: []string{"10.29.0.11", "10.29.0.12"},
		Searches:    []string{"root.svc.cluster1", "svc.cluster1"},
		Options:     ResolvConfOptions,
	}
	assert.Equal(t, `search root.svc.cluster1 svc.cluster1
nameserver 10.29.0.11
nameserver 10.29.0.12
options ndots:2 edns0 timeout:2 attempts:2
`, resolvConf.String())
}

// TestResolvConfStopsAtTheNameserversAResolverReads pins that the file holds
// no line a resolver would not read. glibc stops at MAXNS, and a cluster can
// name more servers than that.
func TestResolvConfStopsAtTheNameserversAResolverReads(t *testing.T) {
	resolvConf := ResolvConf{
		Nameservers: []string{"10.29.0.11", "10.29.0.12", "10.29.0.13", "1.2.2.4"},
	}
	assert.Equal(t, `nameserver 10.29.0.11
nameserver 10.29.0.12
nameserver 10.29.0.13
`, resolvConf.String())
}

// TestResolvConfIsZero pins that a container is left with the resolver its
// engine gives it, rather than a file naming no nameserver, when neither the
// cluster nor the dns keyword names one. The search list of the object does
// not change that: without the cluster dns, its domains name nothing.
func TestResolvConfIsZero(t *testing.T) {
	assert.True(t, ResolvConf{Options: ResolvConfOptions}.IsZero())
	assert.True(t, ResolvConf{Searches: []string{"svc.cluster1"}, Options: ResolvConfOptions}.IsZero())
	assert.False(t, ResolvConf{Nameservers: []string{"10.29.0.11"}}.IsZero())
}

func TestWriteResolvConfCreatesItsDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "container#1", "resolv.conf")
	got, err := WriteResolvConf(path, ResolvConf{Nameservers: []string{"10.29.0.11"}})
	require.NoError(t, err)
	assert.Equal(t, path, got)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "nameserver 10.29.0.11\n", string(b))
}

// TestWriteResolvConfRewritesInPlace pins that a rewrite keeps the inode.
//
// A container bind mounts this file, and a bind mount follows the inode: a
// write to a new file renamed over this one would leave every running
// container reading the file it was started with, with nothing to say so.
func TestWriteResolvConfRewritesInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	_, err := WriteResolvConf(path, ResolvConf{Nameservers: []string{"10.29.0.11"}})
	require.NoError(t, err)
	before, err := os.Stat(path)
	require.NoError(t, err)

	_, err = WriteResolvConf(path, ResolvConf{Nameservers: []string{"10.29.0.99"}})
	require.NoError(t, err)
	after, err := os.Stat(path)
	require.NoError(t, err)

	assert.True(t, os.SameFile(before, after), "the rewrite must keep the inode a mount follows")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "nameserver 10.29.0.99\n", string(b))
}

// TestNameserversPutTheClusterFirst pins the order the two sources are
// written in. A resolver moves to the next nameserver only when one does not
// answer, and NXDOMAIN is an answer: a nameserver that does not serve the
// cluster zone, asked first, would end the search for every object name.
func TestNameserversPutTheClusterFirst(t *testing.T) {
	assert.Equal(t,
		[]string{"10.29.0.11", "10.29.0.12", "9.9.9.9"},
		Nameservers([]string{"10.29.0.11", "10.29.0.12"}, []string{"9.9.9.9"}))

	assert.Equal(t, []string{"9.9.9.9"}, Nameservers(nil, []string{"9.9.9.9"}))
	assert.Equal(t, []string{"10.29.0.11"}, Nameservers([]string{"10.29.0.11"}, nil))
	assert.Empty(t, Nameservers(nil, nil))
}

// TestNameserversPastWhatAResolverReads pins that the extra nameservers of a
// cluster already naming the maximum are written nowhere, which is what the
// warning at start is for.
func TestNameserversPastWhatAResolverReads(t *testing.T) {
	all := Nameservers([]string{"10.29.0.11", "10.29.0.12", "10.29.0.13"}, []string{"9.9.9.9"})
	assert.Len(t, all, 4)
	assert.NotContains(t, ResolvConf{Nameservers: all}.String(), "9.9.9.9")
}

type fakeAddresser struct {
	rid, netns  string
	nameservers []string
}

func (t fakeAddresser) RID() string                  { return t.rid }
func (t fakeAddresser) NetNSResource() string        { return t.netns }
func (t fakeAddresser) NetworkNameservers() []string { return t.nameservers }

// A container is given the nameservers of the networks the addresses of its
// network namespace are on, each once, in the order of the addresses, and
// none of the addresses of another namespace.
func TestNetworkNameservers(t *testing.T) {
	addrs := []NetNSAddresser{
		fakeAddresser{rid: "ip#1", netns: "container#0", nameservers: []string{"2001:db8::53", "192.0.2.53"}},
		fakeAddresser{rid: "ip#2", netns: "container#0", nameservers: []string{"192.0.2.53", "198.51.100.53"}},
		fakeAddresser{rid: "ip#3", netns: "container#9", nameservers: []string{"203.0.113.53"}},
		fakeAddresser{rid: "ip#4", netns: "container#0"},
	}
	assert.Equal(t, []string{"2001:db8::53", "192.0.2.53", "198.51.100.53"}, NetworkNameservers("container#0", addrs))
	assert.Empty(t, NetworkNameservers("container#5", addrs))
}

// The nameservers written are the first ones named, as many as a resolver
// reads: what the file holds, and what a network filter opens for it.
func TestWrittenNameservers(t *testing.T) {
	assert.Equal(t, []string{"10.29.0.11", "10.29.0.12", "10.29.0.13"},
		ResolvConf{Nameservers: []string{"10.29.0.11", "10.29.0.12", "10.29.0.13", "9.9.9.9"}}.WrittenNameservers())
	assert.Equal(t, []string{"10.29.0.11"}, ResolvConf{Nameservers: []string{"10.29.0.11"}}.WrittenNameservers())
	assert.Empty(t, ResolvConf{}.WrittenNameservers())
}

// The nameserver the node runs, an address of cluster.dns an interface of the
// host holds, comes first, the others in their order, then the extra ones:
// with more cluster nameservers than a resolver reads, it is still read.
func TestNameserversPutTheNodeNameserverFirst(t *testing.T) {
	prev := netif.IsLocalAddr
	netif.IsLocalAddr = func(s string) bool { return s == "10.29.0.14" }
	defer func() { netif.IsLocalAddr = prev }()
	got := Nameservers([]string{"10.29.0.11", "10.29.0.12", "10.29.0.13", "10.29.0.14"}, []string{"8.8.8.8"})
	assert.Equal(t, []string{"10.29.0.14", "10.29.0.11", "10.29.0.12", "10.29.0.13", "8.8.8.8"}, got)
	assert.Contains(t, ResolvConf{Nameservers: got}.WrittenNameservers(), "10.29.0.14")
}
