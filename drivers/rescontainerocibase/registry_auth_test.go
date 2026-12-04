package rescontainerocibase

import (
	"context"
	"errors"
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
	"github.com/opensvc/om3/v3/util/args"
)

const testRegistryAuth = `{"auths":{"registry.example.com":{"auth":"dXNlcjpwYXNz"}}}`

// setupRegistryCreds makes the sec ns1/sec/<name> holding the keys given.
// The tests of the package pull from no real registry: the endpoint rules,
// tested with core/object, allow every registry unless a test says
// otherwise, and no test asks the DNS or a daemon.
func init() {
	checkRegistryEndpoint = func(string, naming.Path, []string) error { return nil }
}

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

// setupRegistry makes the registry object of the path given, with a
// password, sharing with the namespaces given.
func setupRegistry(t *testing.T, p naming.Path, share string) {
	t.Helper()
	conf := "[DEFAULT]\nserver = registry.example.com:5000\nusername = puller\n"
	if share != "" {
		conf += "share = " + share + "\n"
	}
	reg, err := object.NewRegistry(p, object.WithConfigData([]byte(conf)))
	require.NoError(t, err)
	require.NoError(t, reg.AddKey(object.RegistryPasswordKey, []byte("s3cr3t")))
}

// The registry keyword names a registry of the namespace of the object, or
// of another one whose share admits it. The server of a registry of a
// namespace is held to the endpoint rules, and the ones of the system
// namespace are not.
func TestRegistryAuthOfARegistryObject(t *testing.T) {
	setupRegistryEnv(t)
	var checked []string
	saved := checkRegistryEndpoint
	t.Cleanup(func() { checkRegistryEndpoint = saved })
	checkRegistryEndpoint = func(server string, _ naming.Path, _ []string) error {
		checked = append(checked, server)
		return nil
	}
	setupRegistry(t, naming.Path{Namespace: "ns1", Kind: naming.KindRegistry, Name: "corp"}, "")
	setupRegistry(t, naming.Path{Namespace: "ns2", Kind: naming.KindRegistry, Name: "shared"}, "ns1")
	setupRegistry(t, naming.Path{Namespace: "ns3", Kind: naming.KindRegistry, Name: "private"}, "")
	setupRegistry(t, naming.Path{Namespace: "system", Kind: naming.KindRegistry, Name: "mirror"}, "*")
	web := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "web"}

	b, err := (&BT{Path: web, Registry: "./registry/corp"}).registryAuth()
	require.NoError(t, err)
	assert.Contains(t, string(b), `"registry.example.com:5000":{"auth":"cHVsbGVyOnMzY3IzdA=="}`)
	assert.Equal(t, []string{"registry.example.com:5000"}, checked)

	_, err = (&BT{Path: web, Registry: "ns2/registry/shared"}).registryAuth()
	assert.NoError(t, err, "shared with ns1")
	_, err = (&BT{Path: web, Registry: "ns3/registry/private"}).registryAuth()
	assert.ErrorContains(t, err, "does not share with the ns1 namespace")
	_, err = (&BT{Path: web, Registry: "./registry/none"}).registryAuth()
	assert.ErrorContains(t, err, "does not exist")
	_, err = (&BT{Path: web, Registry: "./registry/corp", RegistryCreds: "creds"}).registryAuth()
	assert.ErrorContains(t, err, "both set")

	checked = nil
	_, err = (&BT{Path: web, Registry: "system/registry/mirror"}).registryAuth()
	assert.NoError(t, err)
	assert.Empty(t, checked, "a registry of the system namespace is root's")

	checkRegistryEndpoint = func(string, naming.Path, []string) error { return errors.New("address 10.0.0.1 refused") }
	_, err = (&BT{Path: web, Registry: "./registry/corp"}).registryAuth()
	assert.ErrorContains(t, err, "refused")
}

// The identity of the credentials of a pull is the path of the registry,
// or of the sec of registry_creds.
func TestRegistryIdentity(t *testing.T) {
	web := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "web"}
	assert.Equal(t, "ns1/registry/corp", registryIdentity("./registry/corp", "", web))
	assert.Equal(t, "system/registry/mirror", registryIdentity("system/registry/mirror", "", web))
	assert.Equal(t, "ns1/sec/creds", registryIdentity("", "creds", web))
	assert.Equal(t, "", registryIdentity("", "", web))
	assert.NoError(t, ValidRegistryRef("./registry/corp"))
	assert.NoError(t, ValidRegistryRef("system/registry/mirror"))
	assert.Error(t, ValidRegistryRef("./sec/corp"))
	assert.Error(t, ValidRegistryRef("corp"))
	assert.NoError(t, ValidRegistryRef(".//corp"))
	assert.NoError(t, ValidRegistryRef("system//mirror"))
	p, err := registryPath("prod//corp", "test")
	require.NoError(t, err)
	assert.Equal(t, "prod/registry/corp", p.String())
}

// The registry the image names is the one the engine connects to, and a
// reference naming none is resolved by the configuration of the node.
func TestImageRegistry(t *testing.T) {
	for image, want := range map[string]string{
		"nginx":                              "",
		"library/nginx:1.27":                 "",
		"registry.example.com/app:1.0":       "registry.example.com",
		"127.0.0.1:5000/x":                   "127.0.0.1:5000",
		"docker://localhost:5000/x":          "localhost:5000",
		"[fd01::5]:5000/x@sha256:" + sha256h: "[fd01::5]:5000",
	} {
		got, err := imageRegistry(image)
		assert.NoError(t, err, image)
		assert.Equal(t, want, got, image)
	}
	for _, image := range []string{"oci-archive:/root/x.tar", "dir:/etc", ""} {
		_, err := imageRegistry(image)
		assert.ErrorContains(t, err, "no image of a registry", image)
	}
}

const sha256h = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// The registry of the image of a resource of a namespace is held to the
// endpoint rules, whatever the credentials, except the server of the
// registry object the resource names: the one of the system namespace is
// root's, and the one of a namespace is held with its share.
func TestCheckImageEndpoint(t *testing.T) {
	setupRegistryEnv(t)
	var checked []string
	saved := checkRegistryEndpoint
	t.Cleanup(func() { checkRegistryEndpoint = saved })
	checkRegistryEndpoint = func(server string, owner naming.Path, _ []string) error {
		checked = append(checked, server+" "+owner.String())
		if strings.HasPrefix(server, "127.") {
			return errors.New("address 127.0.0.1 refused")
		}
		return nil
	}
	setupRegistry(t, naming.Path{Namespace: "system", Kind: naming.KindRegistry, Name: "mirror"}, "*")
	web := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "web"}

	assert.ErrorContains(t, (&BT{Path: web, Image: "127.0.0.1:5000/x"}).checkImageEndpoint(), "refused")
	assert.ErrorContains(t, (&BT{Path: web, Image: "docker://127.0.0.1:5000/x", RegistryCreds: "creds"}).checkImageEndpoint(), "refused")
	assert.ErrorContains(t, (&BT{Path: web, Image: "oci-archive:/root/x.tar"}).checkImageEndpoint(), "no image of a registry")
	assert.NoError(t, (&BT{Path: web, Image: "nginx"}).checkImageEndpoint())
	assert.Equal(t, []string{"127.0.0.1:5000 ns1/svc/web", "127.0.0.1:5000 ns1/svc/web"}, checked)

	checked = nil
	assert.NoError(t, (&BT{Path: web, Image: "registry.example.com:5000/app", Registry: "system/registry/mirror"}).checkImageEndpoint())
	assert.Empty(t, checked, "the server of the registry named")
	assert.NoError(t, (&BT{Path: web, Image: "other.example.com/app", Registry: "system/registry/mirror"}).checkImageEndpoint())
	assert.Equal(t, []string{"other.example.com ns1/svc/web"}, checked, "another server")

	checked = nil
	sys := naming.Path{Namespace: "system", Kind: naming.KindSvc, Name: "web"}
	assert.NoError(t, (&BT{Path: sys, Image: "127.0.0.1:5000/x"}).checkImageEndpoint())
	assert.Empty(t, checked, "root's")
}

type runArgs struct {
	ExecutorArgser
	script  string
	environ map[string]string
}

func (a runArgs) RunArgsBase(context.Context) (*args.T, error) {
	return args.New("-c", a.script, "sh"), nil
}

func (a runArgs) RunCmdEnv() (map[string]string, error) { return a.environ, nil }

func (a runArgs) RunArgsImage() (*args.T, error) { return args.New("img"), nil }

func (a runArgs) RunArgsCommand() (*args.T, error) { return args.New(), nil }

// The variables whose values are secrets are given to the engine in an env
// file of the run alone, readable by its owner, and removed after it: the
// engine command does not have them in its environment, where it, or the
// loader, would read DOCKER_HOST or LD_PRELOAD. A value of a line break,
// which an env file can not hold, is refused.
func TestRunGivesTheSecretsInAnEnvFile(t *testing.T) {
	setupRegistryEnv(t)
	out := filepath.Join(t.TempDir(), "out")
	script := `test "$1" = --env-file || exit 3
{ echo "$2"; stat -c %a "$(dirname "$2")" "$2"; cat "$2"; echo "host=${DOCKER_HOST:-none}"; } >` + out
	environ := map[string]string{"DOCKER_HOST": "tcp://10.0.0.1:2375", "PASSWORD": "s3cr3t=x"}
	e := NewExecutor("/bin/sh", runArgs{script: script, environ: environ}, testLogger{})
	require.NoError(t, e.Run(context.Background()))
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	require.Len(t, lines, 6)
	assert.Equal(t, []string{"700", "600", "DOCKER_HOST=tcp://10.0.0.1:2375", "PASSWORD=s3cr3t=x", "host=none"}, lines[1:])
	_, err = os.Stat(filepath.Dir(lines[0]))
	assert.ErrorIs(t, err, os.ErrNotExist, "removed after the run")

	e = NewExecutor("/bin/sh", runArgs{script: "exit 0", environ: map[string]string{"KEY": "line1\nline2"}}, testLogger{})
	assert.ErrorContains(t, e.Run(context.Background()), "KEY holds a line break")
	require.NoError(t, NewExecutor("/bin/sh", runArgs{script: `test "$1" = img`}, testLogger{}).Run(context.Background()), "no secret, no env file")
}
