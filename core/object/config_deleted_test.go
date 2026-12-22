package object

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/file"
)

func configDeletedEnv(t *testing.T) naming.Path {
	t.Helper()
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := SetClusterConfig()
	require.NoError(t, err)
	p := naming.Path{Name: "store", Kind: naming.KindCfg, Namespace: "test"}
	// An object with no configuration file is created by its first
	// write, as before.
	o, err := NewDataStore(p)
	require.NoError(t, err)
	require.NoError(t, o.AddKey("k0", []byte("v0")))
	require.FileExists(t, p.ConfigFile())
	return p
}

// A key write that loaded the configuration before the delete of the
// object, as a "key add --from" fetching its value meanwhile, does not
// create the configuration file again when it commits: the object came back
// on the node with the id of the one deleted, its monitor waiting for an end
// that did not come, and every later delete refused (card 361).
func TestAKeyAddDoesNotBringADeletedObjectBack(t *testing.T) {
	p := configDeletedEnv(t)

	writer, err := NewDataStore(p)
	require.NoError(t, err)

	deleter, err := NewCore(p)
	require.NoError(t, err)
	require.NoError(t, deleter.(interface{ Delete(context.Context) error }).Delete(context.Background()))
	require.NoFileExists(t, p.ConfigFile())

	err = writer.AddKey("k1", []byte("v1"))
	assert.ErrorIs(t, err, xconfig.ErrConfigDeleted)
	assert.NoFileExists(t, p.ConfigFile(), "the write created the configuration of the deleted object again")

	t.Run("the name is free for a new object", func(t *testing.T) {
		o, err := NewDataStore(p)
		require.NoError(t, err)
		require.NoError(t, o.AddKey("k0", []byte("v0")))
		assert.FileExists(t, p.ConfigFile())
		require.NoError(t, o.AddKey("k1", []byte("v1")), "and written again, its file there")
	})
}

// A key write over a configuration another command changed meanwhile lands
// as before: only a file gone refuses it.
func TestAKeyAddLandsOverAConfigChangedMeanwhile(t *testing.T) {
	p := configDeletedEnv(t)

	writer, err := NewDataStore(p)
	require.NoError(t, err)
	other, err := NewDataStore(p)
	require.NoError(t, err)
	require.NoError(t, other.AddKey("k2", []byte("v2")))

	require.NoError(t, writer.AddKey("k1", []byte("v1")))
	b, err := os.ReadFile(p.ConfigFile())
	require.NoError(t, err)
	assert.Contains(t, string(b), "k1 = ")
}

// A set waiting for the lock of the object behind its delete loads again a
// configuration gone: it created an object under the name, with a new id and
// nothing but the keyword set.
func TestASetBehindADeleteDoesNotCreateTheObject(t *testing.T) {
	p := configDeletedEnv(t)

	writer, err := NewConfigurer(p)
	require.NoError(t, err)

	deleter, err := NewCore(p)
	require.NoError(t, err)
	require.NoError(t, deleter.(interface{ Delete(context.Context) error }).Delete(context.Background()))

	err = writer.(interface {
		Set(context.Context, ...keyop.T) error
	}).Set(context.Background(), *keyop.Parse("env.a=b"))
	assert.ErrorIs(t, err, xconfig.ErrConfigDeleted)
	assert.NoFileExists(t, p.ConfigFile())
}

// An edit of the configuration of an object deleted meanwhile is not
// installed, and its changes are kept.
func TestAnEditDoesNotBringADeletedObjectBack(t *testing.T) {
	p := configDeletedEnv(t)
	cf := p.ConfigFile()

	editor, err := NewConfigurer(p)
	require.NoError(t, err)
	// The editor changes the copy, and the object is deleted while it
	// runs.
	t.Setenv("EDITOR", "sh -c 'echo \"[env]\" >>\"$1\" && echo \"a = b\" >>\"$1\" && rm -f \""+cf+"\"' sh")
	err = editor.(interface{ EditConfig() error }).EditConfig()
	assert.ErrorIs(t, err, file.ErrEditSourceRemoved)
	assert.NoFileExists(t, cf)
	b, err := os.ReadFile(file.EditCopy(cf))
	require.NoError(t, err, "the changes are kept")
	assert.Contains(t, string(b), "a = b")
}

// A delete that does not remove the configuration file fails, with the
// error of the removal: the instance is the file, which the daemon still
// finds. Reported done, it had the daemon see the file as written back,
// delete again, and end with a reason that was not the one (card 361).
func TestADeleteFailsWhenTheConfigFileIsNotRemoved(t *testing.T) {
	p := configDeletedEnv(t)
	o, err := NewCfg(p)
	require.NoError(t, err)
	// A file that is not removed, whoever asks: a directory with a file
	// in, as root removes a file of a read only directory.
	cf := p.ConfigFile()
	require.NoError(t, os.Remove(cf))
	require.NoError(t, os.MkdirAll(cf, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(cf, "held"), nil, 0600))
	// What else the delete removes is removed all the same.
	editCopy := file.EditCopy(cf)
	require.NoError(t, os.WriteFile(editCopy, nil, 0600))

	err = o.Delete(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the configuration file "+cf+" is not removed")
	assert.DirExists(t, cf)
	assert.NoFileExists(t, editCopy)

	require.NoError(t, os.RemoveAll(cf))
	require.NoError(t, o.Delete(context.Background()), "the delete of an instance with no configuration file is done")
}

// A delete removes the configuration file, and is done when the var
// directory or the edit copy is not there to remove.
func TestADeleteRemovesTheConfigFile(t *testing.T) {
	p := configDeletedEnv(t)
	o, err := NewCfg(p)
	require.NoError(t, err)
	require.NoError(t, o.Delete(context.Background()))
	assert.NoFileExists(t, p.ConfigFile())
}

// A delete removes a configuration file that is a link whose target is
// gone: tested as the file it leads to, the link stayed behind a delete
// reported done.
func TestADeleteRemovesAConfigFileThatIsADanglingLink(t *testing.T) {
	p := configDeletedEnv(t)
	o, err := NewCfg(p)
	require.NoError(t, err)
	cf := p.ConfigFile()
	require.NoError(t, os.Remove(cf))
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone"), cf))

	require.NoError(t, o.Delete(context.Background()))
	_, err = os.Lstat(cf)
	require.ErrorIs(t, err, os.ErrNotExist, "the link is removed")
}
