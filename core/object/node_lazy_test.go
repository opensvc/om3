package object_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// The node configuration is loaded by the first reference to the node, not
// by the load of the object configuration: an object that never refers to
// the node loads whatever the node configuration holds, and the references
// evaluated in parallel, as by the resources of an object, get one node.
func TestNodeConfigIsLoadedByTheFirstReference(t *testing.T) {
	testhelper.Setup(t)
	p, err := naming.ParsePath("ci/svc/lazy")
	require.NoError(t, err)
	conf := "[DEFAULT]\nnodes = *\n\n[env]\na = {node.env.x}\nb = plain\n"
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0755))
	require.NoError(t, os.WriteFile(p.ConfigFile(), []byte(conf), 0644))

	// An unreadable node configuration does not fail the object that
	// does not refer to it.
	require.NoError(t, os.WriteFile(rawconfig.NodeConfigFile(), []byte("[env\nx = "), 0600))
	o, err := object.NewSvc(p)
	require.NoError(t, err)
	v, err := o.Config().GetStringStrict(key.New("env", "b"))
	require.NoError(t, err)
	assert.Equal(t, "plain", v)

	// The node configuration as it is when first referred to is the one
	// read.
	require.NoError(t, os.WriteFile(rawconfig.NodeConfigFile(), []byte("[env]\nx = hello\n"), 0600))
	var wg sync.WaitGroup
	nodes := make([]*object.Node, 8)
	for i := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := o.Config().GetStringStrict(key.New("env", "a"))
			assert.NoError(t, err)
			assert.Equal(t, "hello", v)
			nodes[i], err = o.Node()
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	for _, n := range nodes {
		assert.Same(t, nodes[0], n)
	}

	// And it is kept for the life of the object.
	require.NoError(t, os.WriteFile(rawconfig.NodeConfigFile(), []byte("[env]\nx = changed\n"), 0600))
	v, err = o.Config().GetStringStrict(key.New("env", "a"))
	require.NoError(t, err)
	assert.Equal(t, "hello", v)
}
