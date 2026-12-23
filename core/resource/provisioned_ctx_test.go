package resource

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/provisioned"
)

// endedContext returns a context that ended already, as the context of a
// status evaluation past its deadline.
func endedContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// A status evaluation past its deadline asked the driver of a resource with
// no provisioned flag. The driver had its command killed, and answered false
// with no error. The status wrote this answer for good, and the daemon no
// longer started the instance on the node. A context that ended writes no
// flag, and the state is not known.
func TestAnEndedContextWritesNoProvisionedFlag(t *testing.T) {
	r := &racedDriver{flagDriver: flagDriver{varDir: t.TempDir()}, answer: provisioned.False}
	v, err := Provisioned(endedContext(), r)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, provisioned.Undef, v)
	_, err = os.Stat(provisionedFile(r))
	assert.ErrorIs(t, err, os.ErrNotExist, "no flag is written")

	// The context ends while the driver answers.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.meanwhile = cancel
	v, err = Provisioned(ctx, r)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, provisioned.Undef, v)
	_, err = os.Stat(provisionedFile(r))
	assert.ErrorIs(t, err, os.ErrNotExist, "no flag is written")

	// A live context writes the answer of the driver.
	r.meanwhile = nil
	v, err = Provisioned(context.Background(), r)
	require.NoError(t, err)
	assert.Equal(t, provisioned.False, v)
	assert.False(t, readFlag(t, r))

	// A flag that exists is read with a context that ended.
	require.NoError(t, setProvisionedValue(true, r))
	r.answer = provisioned.False
	v, err = Provisioned(endedContext(), r)
	require.NoError(t, err)
	assert.Equal(t, provisioned.True, v)
	assert.True(t, readFlag(t, r))
}

// A status evaluation past its deadline found the resource up while its
// flag was false. The status may come from a command killed at the
// deadline, so the flag is not changed.
func TestAnEndedContextSetsNoProvisionedFound(t *testing.T) {
	r := &flagDriver{varDir: t.TempDir()}
	require.NoError(t, setProvisionedValue(false, r))

	ok, err := SetProvisionedFoundSince(endedContext(), r, ReadProvisionedFlag(r))
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, ok)
	assert.False(t, readFlag(t, r), "the flag is not changed")

	ok, err = SetProvisionedFoundSince(context.Background(), r, ReadProvisionedFlag(r))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, readFlag(t, r), "a live context sets the flag")
}
