package daemonapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The drbd configuration of the node is replaced by one naming its members
// still, or written when the node has none. A configuration dropping a
// member is refused, and so is any configuration when the one of the node
// can not be read, which might name members.
func TestDRBDConfigChange(t *testing.T) {
	members := []byte("resource r1 {\n    on n1 {\n    }\n    on n2 {\n    }\n}\n")
	dropping := []byte("resource r1 {\n    on n1 {\n    }\n}\n")

	unchanged, _, err := drbdConfigChange("r1", nil, os.ErrNotExist, members)
	require.NoError(t, err, "no configuration on the node")
	assert.False(t, unchanged)

	unchanged, _, err = drbdConfigChange("r1", members, nil, members)
	require.NoError(t, err)
	assert.True(t, unchanged, "the same configuration")

	_, code, err := drbdConfigChange("r1", members, nil, dropping)
	assert.Error(t, err, "a member dropped")
	assert.Equal(t, http.StatusConflict, code)

	_, code, err = drbdConfigChange("r1", nil, &os.PathError{Op: "read", Path: "/etc/drbd.d/r1.res", Err: syscall.EIO}, members)
	assert.True(t, errors.Is(err, syscall.EIO), "the configuration of the node not read")
	assert.Equal(t, http.StatusInternalServerError, code)
}

type fakeDRBDResource struct {
	definedErr, adjustErr error
	defined, adjusted     bool
}

func (t *fakeDRBDResource) IsDefined(context.Context) (bool, error) {
	return t.defined, t.definedErr
}

func (t *fakeDRBDResource) Adjust(context.Context) error {
	t.adjusted = true
	return t.adjustErr
}

// The configuration written is applied to the resource up, and put back
// when the resource refuses it, or can not be told up: kept, it would stay
// applied to no resource up. A resource not up, or one of a node with no
// configuration before, reads the file as it comes up.
func TestApplyDRBDConfig(t *testing.T) {
	previous, data := []byte("before"), []byte("after")
	for _, tc := range []struct {
		name     string
		dev      fakeDRBDResource
		previous []byte
		failed   bool
		adjusted bool
	}{
		{name: "up", dev: fakeDRBDResource{defined: true}, previous: previous, adjusted: true},
		{name: "not up", dev: fakeDRBDResource{}, previous: previous},
		{name: "no configuration before", dev: fakeDRBDResource{definedErr: errors.New("status failed")}},
		{name: "refused", dev: fakeDRBDResource{defined: true, adjustErr: errors.New("adjust failed")}, previous: previous, failed: true, adjusted: true},
		{name: "status failed", dev: fakeDRBDResource{definedErr: errors.New("status failed")}, previous: previous, failed: true},
	} {
		cf := filepath.Join(t.TempDir(), "r1.res")
		require.NoError(t, os.WriteFile(cf, data, 0644))
		err := applyDRBDConfig(context.Background(), &tc.dev, cf, tc.previous)
		assert.Equal(t, tc.adjusted, tc.dev.adjusted, tc.name)
		b, readErr := os.ReadFile(cf)
		require.NoError(t, readErr)
		if tc.failed {
			assert.ErrorContains(t, err, "the former configuration is put back", tc.name)
			assert.Equal(t, previous, b, tc.name)
		} else {
			assert.NoError(t, err, tc.name)
			assert.Equal(t, data, b, tc.name)
		}
	}
}
