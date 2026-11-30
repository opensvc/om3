package resource

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actionrollback"
)

// The rollback of a provisioning step unmakes what it made and forgets the
// record of the provision, the next status asking the driver; an undo
// failing keeps the record, what it names being still there.
func TestAProvisionUndoneForgetsItsRecord(t *testing.T) {
	r := &flagDriver{varDir: t.TempDir()}
	ctx := actionrollback.NewContext(context.Background())
	undone := false
	RegisterProvisionUndo(ctx, r, func(context.Context) error { undone = true; return nil })
	require.NoError(t, setProvisionedValue(true, r))
	require.NoError(t, setProvisionRecorded(true, r))
	require.NoError(t, actionrollback.FromContext(ctx).Rollback(ctx))
	assert.True(t, undone)
	_, err := getProvisionedValue(r)
	assert.Error(t, err, "no flag: the next status asks the driver")
	assert.False(t, ProvisionRecorded(r))

	ctx = actionrollback.NewContext(context.Background())
	RegisterProvisionUndo(ctx, r, func(context.Context) error { return errors.New("lvremove failed") })
	require.NoError(t, setProvisionedValue(true, r))
	require.NoError(t, setProvisionRecorded(true, r))
	assert.Error(t, actionrollback.FromContext(ctx).Rollback(ctx))
	assert.True(t, readFlag(t, r), "kept")
	assert.True(t, ProvisionRecorded(r))
}

// A record of a provision undone that can not be forgotten does not stop the
// rollback: the resources provisioned before are undone all the same, and
// the provision record is forgotten even when the flag is not.
func TestARecordNotForgottenDoesNotStopTheRollback(t *testing.T) {
	first, second := &flagDriver{varDir: t.TempDir()}, &flagDriver{varDir: t.TempDir()}
	ctx := actionrollback.NewContext(context.Background())
	undone := []string{}
	RegisterProvisionUndo(ctx, first, func(context.Context) error { undone = append(undone, "first"); return nil })
	RegisterProvisionUndo(ctx, second, func(context.Context) error { undone = append(undone, "second"); return nil })
	require.NoError(t, setProvisionRecorded(true, second))
	// a flag file that can not be removed, even by root
	require.NoError(t, os.MkdirAll(filepath.Join(provisionedFile(second), "x"), 0o755))
	require.NoError(t, actionrollback.FromContext(ctx).Rollback(ctx))
	assert.Equal(t, []string{"second", "first"}, undone)
	assert.False(t, ProvisionRecorded(second), "the record forgotten, the flag not")
}
