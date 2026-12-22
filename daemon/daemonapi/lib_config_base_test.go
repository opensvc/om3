package daemonapi

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

// A write checked against a configuration lands only over that
// configuration: one another user wrote meanwhile is not replaced by a file
// checked against the one before it.
func TestConfigBaseCommit(t *testing.T) {
	testhelper.Setup(t)
	t.Cleanup(func() { rawconfig.Load(map[string]string{}) })
	p, err := naming.ParsePath("test/svc/foo")
	require.NoError(t, err)
	cf := p.ConfigFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(cf), 0700))
	setFile := func(s string) {
		require.NoError(t, os.WriteFile(cf, []byte(s), 0600))
	}
	content := func() string {
		b, err := os.ReadFile(cf)
		require.NoError(t, err)
		return string(b)
	}
	// update checks the base, changes the file with meanwhile, and commits
	// a comment set over the base.
	update := func(meanwhile func()) error {
		base, err := readConfigBase(p)
		require.NoError(t, err)
		meanwhile()
		oc, err := object.NewConfigurer(p)
		require.NoError(t, err)
		require.NoError(t, oc.Config().PrepareUpdate(nil, nil, keyop.ParseOps([]string{"comment=capped"})))
		return base.commit(oc.Config(), oc.Config().CommitInvalid)
	}

	t.Run("the file checked against is written over", func(t *testing.T) {
		setFile("[DEFAULT]\nnodes = n1\n")
		require.NoError(t, update(func() {}))
		assert.Contains(t, content(), "comment = capped")
	})

	t.Run("a file written meanwhile is not", func(t *testing.T) {
		setFile("[DEFAULT]\nnodes = n1\n")
		err := update(func() { setFile("[DEFAULT]\nnodes = n1\norchestrate = ha\n") })
		assert.True(t, errors.Is(err, ErrConfigChanged), "%v", err)
		assert.Contains(t, err.Error(), "test/svc/foo was written by someone else meanwhile")
		assert.Equal(t, "[DEFAULT]\nnodes = n1\norchestrate = ha\n", content())
	})
}

// A write of the configuration of an object being deleted or purged is
// refused as it lands, a conflict: it would be lost with the object, or
// bring it back.
func TestConfigBaseCommitOfAnObjectBeingDeleted(t *testing.T) {
	testhelper.Setup(t)
	t.Cleanup(func() { rawconfig.Load(map[string]string{}) })
	p, err := naming.ParsePath("test/svc/foo")
	require.NoError(t, err)
	cf := p.ConfigFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(cf), 0700))
	initial := "[DEFAULT]\nnodes = n1\n"
	update := func() error {
		require.NoError(t, os.WriteFile(cf, []byte(initial), 0600))
		base, err := readConfigBase(p)
		require.NoError(t, err)
		oc, err := object.NewConfigurer(p)
		require.NoError(t, err)
		require.NoError(t, oc.Config().PrepareUpdate(nil, nil, keyop.ParseOps([]string{"comment=capped"})))
		return base.commit(oc.Config(), oc.Config().CommitInvalid)
	}
	content := func() string {
		b, err := os.ReadFile(cf)
		require.NoError(t, err)
		return string(b)
	}

	for _, expect := range []instance.MonitorGlobalExpect{instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged} {
		instance.MonitorData.Set(p, "n2", &instance.Monitor{GlobalExpect: expect})
		err := update()
		instance.MonitorData.Unset(p, "n2")
		require.Error(t, err, "%s", expect)
		assert.True(t, errors.Is(err, ErrBeingDeleted), "%v", err)
		assert.Equal(t, http.StatusConflict, configUpdateStatus(err))
		assert.Contains(t, err.Error(), "test/svc/foo is being "+expect.String())
		assert.NotContains(t, err.Error(), "ask again")
		assert.Equal(t, initial, content())
	}

	instance.MonitorData.Set(p, "n2", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectStopped})
	t.Cleanup(func() { instance.MonitorData.Unset(p, "n2") })
	require.NoError(t, update(), "another orchestration refuses no write")
	assert.Contains(t, content(), "comment = capped")
}
