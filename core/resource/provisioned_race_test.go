package resource

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/provisioned"
)

// racedDriver has its flag written by an action while it answers whether it
// is provisioned.
type racedDriver struct {
	flagDriver
	answer    provisioned.T
	meanwhile func()
}

func (t *racedDriver) ProvisionAsLeader(context.Context) error { return nil }

func (t *racedDriver) Provisioned(context.Context) (provisioned.T, error) {
	if t.meanwhile != nil {
		t.meanwhile()
	}
	return t.answer, nil
}

// A status finding no provisioned flag asks the driver, and records its
// answer. The provision of the resource ending meanwhile wrote true, and the
// status wrote false over it: the filesystem of a drbd volume, not readable
// yet on the node drbd was copying to, stayed not provisioned there, and the
// volume mixed for good (QA 31537, 511.03.2). The flag written is kept.
func TestTheFlagWrittenWhileTheDriverAnswersIsKept(t *testing.T) {
	ctx := context.Background()
	r := &racedDriver{flagDriver: flagDriver{varDir: t.TempDir()}, answer: provisioned.False}
	r.meanwhile = func() { require.NoError(t, setProvisionedValue(true, r)) }

	v, err := Provisioned(ctx, r)
	require.NoError(t, err)
	assert.Equal(t, provisioned.True, v, "the state is the one recorded")
	assert.True(t, readFlag(t, r), "the provision wrote true")

	// With no flag written meanwhile, the answer is recorded, once.
	r = &racedDriver{flagDriver: flagDriver{varDir: t.TempDir()}, answer: provisioned.False}
	v, err = Provisioned(ctx, r)
	require.NoError(t, err)
	assert.Equal(t, provisioned.False, v)
	assert.False(t, readFlag(t, r))
	r.answer = provisioned.True
	v, err = Provisioned(ctx, r)
	require.NoError(t, err)
	assert.Equal(t, provisioned.False, v, "the flag is read, the driver not asked again")
}
