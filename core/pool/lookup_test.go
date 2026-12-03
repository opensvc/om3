package pool

import (
	"context"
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
