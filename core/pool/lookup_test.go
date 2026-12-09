package pool

import (
	"context"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/naming"
)

func TestQuotaCause(t *testing.T) {
	assert.Empty(t, quotaCause(true, true, 1024), "bounded, sized and claimed")
	assert.Empty(t, quotaCause(false, false, 0), "a directory holds what it is given")
	assert.Contains(t, quotaCause(true, false, 0), "says none")
	assert.Contains(t, quotaCause(false, true, 1024), "does not bound")
}

// A namespace takes a pool of its own first, then the ones the system
// namespace shares with it.
func TestPreferOwn(t *testing.T) {
	own := &fakePool{}
	own.SetObject(naming.Path{Namespace: "ns1", Kind: naming.KindPool, Name: "fast"}, nil, nil)
	sys := &fakePool{T: T{name: "p0"}}
	m := map[string]Pooler{own.Name(): own, sys.Name(): sys}
	l := StatusList{{Name: "p0"}, {Name: "ns1/pool/fast"}}
	assert.Equal(t, StatusList{{Name: "ns1/pool/fast"}}, Lookup{Namespace: "ns1"}.preferOwn(l, m))
	assert.Equal(t, l, Lookup{Namespace: "ns2"}.preferOwn(l, m), "no pool of its own")
	assert.Equal(t, l, Lookup{Namespace: "system"}.preferOwn(l, m))
	assert.Equal(t, StatusList{{Name: "p0"}}, Lookup{Namespace: "ns1"}.preferOwn(StatusList{{Name: "p0"}}, m))
}

type fakePool struct {
	T
}

func (t *fakePool) Head() string                         { return "" }
func (t *fakePool) Capabilities() Capabilities           { return nil }
func (t *fakePool) Usage(context.Context) (Usage, error) { return Usage{}, nil }

type fakeSharedOnlyPool struct {
	fakePool
}

func (t *fakeSharedOnlyPool) SharedOnly() bool { return true }

// A pool whose volumes are shared by construction, as a drbd one, does not
// serve a volume not shared of an object of several nodes: each node would
// make it its own (card 316). It serves a shared volume, and a volume of one
// node. A pool not saying it, as an array one, serves a volume not shared,
// wasting what it shares.
func TestSharedOnlyCause(t *testing.T) {
	drbd := &fakeSharedOnlyPool{fakePool{T: T{name: "drbd"}}}
	array := &fakePool{T: T{name: "array"}}
	two := []string{"n1", "n2"}
	assert.Contains(t, sharedOnlyCause(drbd, false, two), "[drbd] makes shared volumes only: set shared=true")
	assert.Empty(t, sharedOnlyCause(drbd, true, two), "a shared volume")
	assert.Empty(t, sharedOnlyCause(drbd, false, []string{"n1"}), "a volume of one node")
	assert.Empty(t, sharedOnlyCause(drbd, false, nil), "a volume of no nodes keyword, the local node")
	assert.Empty(t, sharedOnlyCause(array, false, two), "a pool not shared only")
	assert.True(t, IsSharedOnly(drbd))
	assert.False(t, IsSharedOnly(array))
}

type fakeFsPool struct {
	fakePool
	fsType string
}

func (t *fakeFsPool) FSType() string      { return t.fsType }
func (t *fakeFsPool) MkfsOptions() string { return "" }

// The lookup of the provision of a volume refuses a pool whose filesystem
// can not be made of the size asked, as mkfs.xfs of the node says: the
// provision would make the volume, and fail on its mkfs. Not asked a
// filesystem, nor weighing the usage of the pools, it does not ask.
func TestFsSizeCause(t *testing.T) {
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		t.Skip("no mkfs.xfs")
	}
	p := &fakeFsPool{fakePool: fakePool{T: T{name: "drbd"}}, fsType: "xfs"}
	l := Lookup{Format: true, Usage: true, Size: 1 << 20}
	assert.Contains(t, l.fsSizeCause(t.Context(), p), "[drbd] xfs refuses a filesystem of 1mi on this node: ")
	l.Size = 1 << 30
	assert.Empty(t, l.fsSizeCause(t.Context(), p), "large enough")
	l.Size = 1 << 20
	l.Format = false
	assert.Empty(t, l.fsSizeCause(t.Context(), p), "a block volume, no filesystem")
	l.Format, l.Usage = true, false
	assert.Empty(t, l.fsSizeCause(t.Context(), p), "not the lookup of a provision")
	assert.Empty(t, Lookup{Format: true, Usage: true, Size: 1 << 20}.fsSizeCause(t.Context(), &fakeFsPool{fsType: "ext4"}), "a filesystem that does not tell")
}
