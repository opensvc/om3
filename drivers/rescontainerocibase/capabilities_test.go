package rescontainerocibase

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
)

// capArgs returns the run arguments of a container for the capability
// options, as "--cap-drop X" and "--cap-add X" whatever their form, in their
// order, and the error of the run arguments.
func capArgs(t *testing.T, bt *BT) ([]string, error) {
	t.Helper()
	bt.T = resource.T{ResourceID: &resourceid.T{Name: "container#1"}}
	bt.Path = naming.Path{Name: "foo", Kind: naming.KindSvc}
	require.NoError(t, bt.Configure())
	ea := ExecutorArg{BT: bt}
	base, err := ea.RunArgsBase(context.Background())
	if err != nil {
		return nil, err
	}
	l := make([]string, 0)
	a := base.Get()
	for i, s := range a {
		for _, option := range []string{"--cap-drop", "--cap-add"} {
			if s == option && i+1 < len(a) {
				l = append(l, option+" "+a[i+1])
			} else if v, ok := strings.CutPrefix(s, option+"="); ok {
				l = append(l, option+" "+v)
			}
		}
	}
	return l, nil
}

// cap_drop and cap_add are the --cap-drop and --cap-add options, the drops
// first, each capability once, named as the engines name it.
func TestTheCapabilityKeywordsAreTheCapOptions(t *testing.T) {
	l, err := capArgs(t, &BT{})
	require.NoError(t, err)
	assert.Empty(t, l, "no keyword, no option")

	l, err = capArgs(t, &BT{CapDrop: []string{"all"}, CapAdd: []string{"CAP_NET_BIND_SERVICE", "net_bind_service"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"--cap-drop ALL", "--cap-add NET_BIND_SERVICE"}, l)

	// Every capability but one: docker and podman both apply a named
	// drop over an add of ALL, in either order.
	l, err = capArgs(t, &BT{CapAdd: []string{"ALL"}, CapDrop: []string{"NET_RAW"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"--cap-drop NET_RAW", "--cap-add ALL"}, l)
}

// The keywords add to the capability options of run_args, in either form:
// a drop written in run_args is not lifted by a keyword. With no keyword,
// run_args is left as it is.
func TestTheCapabilityKeywordsAddToRunArgs(t *testing.T) {
	l, err := capArgs(t, &BT{
		CapAdd:  []string{"NET_ADMIN"},
		RunArgs: []string{"--cap-drop", "NET_RAW", "--cap-drop=MKNOD", "--cap-add", "SYS_TIME"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"--cap-drop NET_RAW", "--cap-drop MKNOD", "--cap-add NET_ADMIN", "--cap-add SYS_TIME"}, l)

	l, err = capArgs(t, &BT{RunArgs: []string{"--cap-drop=ALL", "--cap-add", "cap_net_bind_service"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"--cap-drop ALL", "--cap-add cap_net_bind_service"}, l, "with no keyword, run_args as written")
}

// A capability both added and dropped is refused, by the keywords or with
// run_args: docker would let the add win, podman refuses the run.
func TestACapabilityAddedAndDroppedIsRefused(t *testing.T) {
	_, err := capArgs(t, &BT{CapAdd: []string{"NET_RAW"}, CapDrop: []string{"cap_net_raw"}})
	assert.ErrorContains(t, err, "NET_RAW both added and dropped")

	_, err = capArgs(t, &BT{CapAdd: []string{"NET_RAW"}, RunArgs: []string{"--cap-drop=NET_RAW"}})
	assert.ErrorContains(t, err, "NET_RAW both added and dropped", "a keyword against run_args")

	_, err = capArgs(t, &BT{CapDrop: []string{"ALL"}, CapAdd: []string{"ALL"}})
	assert.ErrorContains(t, err, "ALL both added and dropped")
}

// A privileged container is given every capability by the engines, whatever
// the options: a keyword on one, a drop above all, would not apply.
func TestTheCapabilityKeywordsAreRefusedOnAPrivilegedContainer(t *testing.T) {
	_, err := capArgs(t, &BT{Privileged: true, CapDrop: []string{"ALL"}})
	assert.ErrorContains(t, err, "privileged")
	_, err = capArgs(t, &BT{Privileged: true, CapAdd: []string{"SYS_ADMIN"}})
	assert.ErrorContains(t, err, "privileged")
	_, err = capArgs(t, &BT{Privileged: true})
	assert.NoError(t, err)

	// privileged by the run_args, as root may have written them
	for _, runArgs := range [][]string{{"--privileged"}, {"--privileged=true"}, {"-v", "/a:/b", "--privileged"}} {
		_, err = capArgs(t, &BT{RunArgs: runArgs, CapDrop: []string{"ALL"}})
		assert.ErrorContains(t, err, "privileged", "%v", runArgs)
	}
	_, err = capArgs(t, &BT{RunArgs: []string{"--privileged=false"}, CapDrop: []string{"ALL"}})
	assert.NoError(t, err, "--privileged=false")
}

// A name of no capability is refused by the validation of the keywords.
func TestTheCapabilityKeywordsValidateTheNames(t *testing.T) {
	for _, kw := range CapabilityKeywords {
		assert.NoError(t, kw.Validate("NET_RAW cap_mknod all"), kw.Option)
		assert.Error(t, kw.Validate("NET_RAW,MKNOD"), kw.Option)
		assert.Error(t, kw.Validate("FOO"), kw.Option)
	}
}
