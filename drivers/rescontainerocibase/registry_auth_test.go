package rescontainerocibase

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
)

const testRegistryAuth = `{"auths":{"registry.example.com":{"auth":"dXNlcjpwYXNz"}}}`

// setupRegistryCreds makes the sec ns1/sec/<name> holding the keys given.
func setupRegistryCreds(t *testing.T, p naming.Path, keys map[string]string) {
	t.Helper()
	sec, err := object.NewSec(p)
	require.NoError(t, err)
	for k, v := range keys {
		require.NoError(t, sec.AddKey(k, []byte(v)))
	}
}

func setupRegistryEnv(t *testing.T) {
	t.Helper()
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
}

// The credentials of a pull are the config.json key of the sec
// registry_creds names, in the namespace of the object, and none without
// registry_creds.
func TestRegistryAuthIsTheConfigJSONOfTheSecOfTheNamespace(t *testing.T) {
	setupRegistryEnv(t)
	setupRegistryCreds(t, naming.Path{Namespace: "ns1", Kind: naming.KindSec, Name: "creds"}, map[string]string{"config.json": testRegistryAuth})
	setupRegistryCreds(t, naming.Path{Namespace: "ns2", Kind: naming.KindSec, Name: "other"}, map[string]string{"config.json": testRegistryAuth})
	setupRegistryCreds(t, naming.Path{Namespace: "ns1", Kind: naming.KindSec, Name: "nokey"}, map[string]string{"token": "x"})
	setupRegistryCreds(t, naming.Path{Namespace: "ns1", Kind: naming.KindSec, Name: "notjson"}, map[string]string{"config.json": "user:pass"})
	web := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "web"}

	b, err := (&BT{Path: web}).registryAuth()
	require.NoError(t, err)
	assert.Nil(t, b, "no registry_creds")

	b, err = (&BT{Path: web, RegistryCreds: "creds"}).registryAuth()
	require.NoError(t, err)
	assert.Equal(t, testRegistryAuth, string(b))

	_, err = (&BT{Path: web, RegistryCreds: "other"}).registryAuth()
	assert.Error(t, err, "a sec of another namespace is not read")

	_, err = (&BT{Path: web, RegistryCreds: "nokey"}).registryAuth()
	assert.ErrorContains(t, err, "config.json")

	_, err = (&BT{Path: web, RegistryCreds: "notjson"}).registryAuth()
	assert.ErrorContains(t, err, "not json")

	_, err = (&BT{Path: web, RegistryCreds: "../x"}).registryAuth()
	assert.Error(t, err, "not a sec name")
}

// The engine finds the credentials where both engines look for them, in a
// file readable by the agent alone, removed after the pull.
func TestPullWritesTheCredentialsForThePullAlone(t *testing.T) {
	setupRegistryEnv(t)
	out := filepath.Join(t.TempDir(), "out")
	script := `test "$DOCKER_CONFIG/config.json" = "$REGISTRY_AUTH_FILE" || exit 3
{ echo "$REGISTRY_AUTH_FILE"; stat -c %a "$DOCKER_CONFIG" "$REGISTRY_AUTH_FILE"; cat "$REGISTRY_AUTH_FILE"; } >` + out
	e := NewExecutor("/bin/sh", pullArgs{script: script}, testLogger{})
	require.NoError(t, e.Pull(context.Background(), []byte(testRegistryAuth)))
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	require.Len(t, lines, 4)
	assert.Equal(t, []string{"700", "600", testRegistryAuth}, lines[1:])
	_, err = os.Stat(filepath.Dir(lines[0]))
	assert.ErrorIs(t, err, os.ErrNotExist, "removed after the pull")

	require.NoError(t, NewExecutor("/bin/sh", pullArgs{script: `test -z "$REGISTRY_AUTH_FILE$DOCKER_CONFIG"`}, testLogger{}).Pull(context.Background(), nil), "no credentials, none named")
}

// The credentials of a command run as a user are in their runtime
// directory, theirs to read.
func TestRegistryAuthOfAUserIsTheirs(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to give the file to a user")
	}
	runtimeDir := t.TempDir()
	cred := &Credential{UID: 65534, GID: 65534, Env: []string{"XDG_RUNTIME_DIR=" + runtimeDir}}
	env, cleanup, err := writeRegistryAuth([]byte(testRegistryAuth), cred)
	require.NoError(t, err)
	file := env["REGISTRY_AUTH_FILE"]
	assert.Equal(t, runtimeDir, filepath.Dir(env["DOCKER_CONFIG"]))
	for _, p := range []string{file, env["DOCKER_CONFIG"]} {
		fi, err := os.Stat(p)
		require.NoError(t, err)
		st := fi.Sys().(*syscall.Stat_t)
		assert.Equal(t, uint32(65534), st.Uid, p)
	}
	cleanup()
	_, err = os.Stat(env["DOCKER_CONFIG"])
	assert.ErrorIs(t, err, os.ErrNotExist)

	_, _, err = writeRegistryAuth([]byte(testRegistryAuth), &Credential{UID: 65534})
	assert.ErrorContains(t, err, "no runtime directory")
}
