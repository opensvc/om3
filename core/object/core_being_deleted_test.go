package object

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/file"
)

// daemonSays has the local daemon answer the global expects given, one for
// each time it is asked, the last one again after, and returns the count of
// the times it was asked.
func daemonSays(t *testing.T, expects ...instance.MonitorGlobalExpect) *int {
	t.Helper()
	asked := 0
	saved := localGlobalExpect
	localGlobalExpect = func(naming.Path) (instance.MonitorGlobalExpect, bool) {
		i := min(asked, len(expects)-1)
		asked++
		return expects[i], true
	}
	t.Cleanup(func() { localGlobalExpect = saved })
	return &asked
}

func readConfig(t *testing.T, p naming.Path) string {
	t.Helper()
	b, err := os.ReadFile(p.ConfigFile())
	require.NoError(t, err)
	return string(b)
}

// A write of the configuration of an object the daemon is deleting or
// purging is refused, and says so: it would be lost with the object, as the
// delete removes it next (card 361).
func TestAConfigWriteOfAnObjectBeingDeletedIsRefused(t *testing.T) {
	for _, expect := range []instance.MonitorGlobalExpect{instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged} {
		t.Run(expect.String(), func(t *testing.T) {
			p := configDeletedEnv(t)
			before := readConfig(t, p)
			daemonSays(t, expect)

			store, err := NewDataStore(p)
			require.NoError(t, err)
			err = store.AddKey("k1", []byte("v1"))
			require.ErrorIs(t, err, ErrBeingDeleted)
			assert.Contains(t, err.Error(), "test/cfg/store is being "+expect.String())
			assert.ErrorIs(t, store.ChangeKey("k0", []byte("v1")), ErrBeingDeleted)
			assert.ErrorIs(t, store.RemoveKey("k0"), ErrBeingDeleted)

			o, err := NewConfigurer(p)
			require.NoError(t, err)
			err = o.(interface {
				Set(context.Context, ...keyop.T) error
			}).Set(context.Background(), *keyop.Parse("env.a=b"))
			assert.ErrorIs(t, err, ErrBeingDeleted)

			assert.Equal(t, before, readConfig(t, p))
		})
	}
}

// An orchestration that deletes nothing refuses no write, and neither does
// a daemon that does not answer, as one not running: the test environment
// has none.
func TestAConfigWriteIsNotRefusedOtherwise(t *testing.T) {
	t.Run("another orchestration", func(t *testing.T) {
		p := configDeletedEnv(t)
		asked := daemonSays(t, instance.MonitorGlobalExpectStopped)
		store, err := NewDataStore(p)
		require.NoError(t, err)
		require.NoError(t, store.AddKey("k1", []byte("v1")))
		assert.Equal(t, 1, *asked, "the daemon is asked once for a write")
	})
	t.Run("no daemon", func(t *testing.T) {
		p := configDeletedEnv(t)
		_, ok := daemonLocalGlobalExpect(p)
		require.False(t, ok, "the daemon of the test environment answered")
		store, err := NewDataStore(p)
		require.NoError(t, err)
		require.NoError(t, store.AddKey("k1", []byte("v1")))
	})
}

// The daemon is not asked where it has nothing to say, or where its answer
// must not refuse the write: the commands it runs, which the delete and the
// purge are made of, the writes an action makes of what it did, the daemon
// itself, a new object, and the cluster configuration.
func TestTheDaemonIsNotAskedOfTheWritesItRunsItself(t *testing.T) {
	add := func(t *testing.T, p naming.Path) error {
		t.Helper()
		store, err := NewDataStore(p)
		require.NoError(t, err)
		return store.AddKey("k1", []byte("v1"))
	}
	t.Run("a command the daemon runs", func(t *testing.T) {
		for _, origin := range []env.ActionOrigin{env.ActionOriginDaemonMonitor, env.ActionOriginDaemonAPI, env.ActionOriginDaemonScheduler} {
			p := configDeletedEnv(t)
			asked := daemonSays(t, instance.MonitorGlobalExpectPurged)
			t.Setenv(env.ActionOriginVar, string(origin))
			require.NoError(t, add(t, p), "%s", origin)
			assert.Zero(t, *asked, "%s", origin)
		}
	})
	t.Run("a client pointed at another cluster", func(t *testing.T) {
		p := configDeletedEnv(t)
		asked := daemonSays(t, instance.MonitorGlobalExpectPurged)
		t.Setenv(env.ContextVar, "other")
		require.NoError(t, add(t, p))
		assert.Zero(t, *asked)
	})
	t.Run("the daemon", func(t *testing.T) {
		p := configDeletedEnv(t)
		asked := daemonSays(t, instance.MonitorGlobalExpectPurged)
		daemonProcess.Store(true)
		t.Cleanup(func() { daemonProcess.Store(false) })
		require.NoError(t, add(t, p))
		assert.Zero(t, *asked)
	})
	t.Run("the record of an action", func(t *testing.T) {
		// As the unprovision of a purge, run by hand, unsetting what
		// it deprovisioned.
		p := configDeletedEnv(t)
		asked := daemonSays(t, instance.MonitorGlobalExpectPurged)
		o, err := NewCfg(p)
		require.NoError(t, err)
		ctx := actioncontext.WithProps(context.Background(), actioncontext.Unprovision)
		unlock, err := o.lockAction(ctx)
		require.NoError(t, err)
		defer unlock()
		require.NoError(t, o.config.Set(*keyop.Parse("env.a=b")))
		assert.Zero(t, *asked)
	})
	t.Run("a new object", func(t *testing.T) {
		configDeletedEnv(t)
		asked := daemonSays(t, instance.MonitorGlobalExpectPurged)
		require.NoError(t, add(t, naming.Path{Name: "new", Kind: naming.KindCfg, Namespace: "test"}))
		assert.Zero(t, *asked, "an object with no configuration file has no instance being deleted")
	})
	t.Run("the cluster configuration", func(t *testing.T) {
		configDeletedEnv(t)
		asked := daemonSays(t, instance.MonitorGlobalExpectPurged)
		require.NoError(t, BeingDeleted(naming.Cluster))
		assert.Zero(t, *asked)
	})
}

// The edit of the configuration of an object being deleted is refused as it
// starts, the editor not run, and as it is installed, the delete asked
// while the user edited.
func TestAnEditOfAnObjectBeingDeletedIsRefused(t *testing.T) {
	edit := func(t *testing.T, p naming.Path) error {
		t.Helper()
		o, err := NewConfigurer(p)
		require.NoError(t, err)
		return o.(interface{ EditConfig() error }).EditConfig()
	}
	t.Run("as it starts", func(t *testing.T) {
		p := configDeletedEnv(t)
		before := readConfig(t, p)
		daemonSays(t, instance.MonitorGlobalExpectDeleted)
		t.Setenv("EDITOR", "sh -c 'echo \"[env]\" >>\"$1\"' sh")
		require.ErrorIs(t, edit(t, p), ErrBeingDeleted)
		assert.Equal(t, before, readConfig(t, p))
		assert.NoFileExists(t, file.EditCopy(p.ConfigFile()), "the editor ran")
	})
	t.Run("as it is installed", func(t *testing.T) {
		p := configDeletedEnv(t)
		before := readConfig(t, p)
		asked := daemonSays(t, instance.MonitorGlobalExpectNone, instance.MonitorGlobalExpectDeleted)
		t.Setenv("EDITOR", "sh -c 'echo \"[env]\" >>\"$1\" && echo \"a = b\" >>\"$1\"' sh")
		err := edit(t, p)
		require.ErrorIs(t, err, ErrBeingDeleted)
		assert.Equal(t, 2, *asked)
		assert.Equal(t, before, readConfig(t, p))
		assert.Contains(t, err.Error(), file.EditCopy(p.ConfigFile()))
	})
	t.Run("not otherwise", func(t *testing.T) {
		p := configDeletedEnv(t)
		daemonSays(t, instance.MonitorGlobalExpectNone)
		t.Setenv("EDITOR", "sh -c 'echo \"[env]\" >>\"$1\" && echo \"a = b\" >>\"$1\"' sh")
		require.NoError(t, edit(t, p))
		assert.Contains(t, readConfig(t, p), "a = b")
	})
}
