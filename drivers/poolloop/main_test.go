//go:build linux

package poolloop

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/key"
)

// fakeConfig answers the keywords of the pool section from a map.
type fakeConfig map[string]string

func (c fakeConfig) Eval(k key.T) (any, error)               { return c[k.Option], nil }
func (c fakeConfig) GetInt(k key.T) int                      { return 0 }
func (c fakeConfig) GetString(k key.T) string                { return c[k.Option] }
func (c fakeConfig) GetStringAs(k key.T, _ string) string    { return c[k.Option] }
func (c fakeConfig) GetStringStrict(k key.T) (string, error) { return c[k.Option], nil }
func (c fakeConfig) GetStrings(k key.T) []string             { return nil }
func (c fakeConfig) GetBool(k key.T) bool                    { return false }
func (c fakeConfig) GetSize(k key.T) *int64                  { return nil }
func (c fakeConfig) HasSectionString(s string) bool          { return true }

// The loop driver has no name keyword: the validation of every volume of the
// pool warned of an unknown one.
func TestTheLoopOfAVolumeHasNoName(t *testing.T) {
	p := New()
	p.SetName("p1")
	p.SetConfig(fakeConfig{"path": "/srv/pool"})
	kws, err := p.BlkTranslate("v1", 1<<30, false)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"disk#0.type=loop",
		"disk#0.size={DEFAULT.size}",
		"disk#0.file=/srv/pool/v1.img",
	}, kws)
}
