package object_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/capabilities"

	_ "github.com/opensvc/om3/v3/drivers/resdiskloop"
)

// A size naming the capacity of a resource not built or not provisioned yet
// holds the reference as written until it resolves: the converter of the
// keyword refusing the reference is no refusal of the value, so the
// configuration validates, as a write does before anything is provisioned,
// and the resource has no configuration error. A value refused whatever its
// references resolve to still is, a ${VAR} being no reference.
func TestAValueHoldingAReferenceNotResolvedYetIsNotRefused(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	capabilities.Register(func(context.Context) ([]string, error) {
		return []string{driver.NewID(driver.GroupDisk, "loop").Cap()}, nil
	})
	require.NoError(t, capabilities.Scan(t.Context()))
	p, err := naming.ParsePath("c1/svc/v")
	require.NoError(t, err)
	conf := func(size string) []byte {
		return []byte("[disk#1]\ntype = loop\nfile = /var/tmp/a.img\nsize = " + size + "\n\n[disk#2]\ntype = loop\nfile = /var/tmp/b.img\nsize = 100m\n")
	}
	alerts := func(o object.Configurer) []string {
		t.Helper()
		l := make([]string, 0)
		v, err := o.Config().Validate()
		require.NoError(t, err)
		for _, a := range v {
			l = append(l, a.Level.String()+" "+a.Kind.String()+" "+a.Key.String()+": "+a.Comment)
		}
		return l
	}
	for size, want := range map[string][]string{
		"{disk#2.capacity}":          {},
		"$(50% * {disk#2.capacity})": {},
		"abc":                        {"error evaluation error disk#1.size: invalid size: 'abc'"},
		"abc${FOO}":                  {"error evaluation error disk#1.size: invalid size: 'abc${FOO}'"},
	} {
		// As a write validates: no resource is built.
		o, err := object.NewConfigurer(p, object.WithConfigData(conf(size)), object.WithVolatile(true))
		require.NoError(t, err)
		assert.Equal(t, want, alerts(o), "%s, no resource built", size)

		// As an action reads it: the resources are built, and disk#2
		// has no file to say a capacity of.
		svc, err := object.NewSvc(p, object.WithConfigData(conf(size)), object.WithVolatile(true))
		require.NoError(t, err)
		var r resource.Driver
		for _, e := range svc.Resources() {
			if e.RID() == "disk#1" {
				r = e
			}
		}
		require.NotNil(t, r)
		if len(want) == 0 {
			assert.NoError(t, r.GetConfigurationError(), size)
		} else {
			assert.ErrorIs(t, r.GetConfigurationError(), xconfig.ErrRefusedValue, size)
		}
	}
}
