package collector

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
)

// The body of a local instance config is the configuration file passed
// through the redaction of its secrets, which leaves a service as written,
// its keywords naming the secs holding its secrets, and the checksum is the
// one of the file, which the cache of the configs sent compares.
func TestObjectConfigBody(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "s1"}
	raw := []byte("[DEFAULT]\nnodes = n1\n\n[env]\nfoo = bar\n")
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0700))
	require.NoError(t, os.WriteFile(p.ConfigFile(), raw, 0600))

	v := &msgbus.InstanceConfigUpdated{Path: p, Node: "n1", Value: instance.Config{Path: p}}
	checksum, b, err := objectConfigBody(context.Background(), "n1", p, v)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%x", md5.Sum(raw)), checksum)
	var pa objectConfigPost
	require.NoError(t, json.Unmarshal(b, &pa))
	assert.Contains(t, string(pa.RawConfig), "foo = bar")
	assert.Contains(t, string(pa.RawConfig), "nodes = n1")
}
