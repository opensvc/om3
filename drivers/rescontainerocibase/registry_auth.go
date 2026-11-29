package rescontainerocibase

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

// registryAuthKey is the key of the sec registry_creds names: a docker
// config.json, whose auths podman reads too.
const registryAuthKey = "config.json"

// registryAuth returns what the engine logs in to the registry with for the
// pull of the image: the config.json key of the sec registry_creds names, in
// the namespace of the object, and nil with no registry_creds, the engine
// then logging in with the credentials of the node.
func (t *BT) registryAuth() ([]byte, error) {
	if t.RegistryCreds == "" {
		return nil, nil
	}
	p, err := naming.NewPath(t.Path.Namespace, naming.KindSec, t.RegistryCreds)
	if err != nil {
		return nil, fmt.Errorf("registry_creds %s: %w", t.RegistryCreds, err)
	}
	sec, err := object.NewSec(p, object.WithVolatile(true))
	if err != nil {
		return nil, fmt.Errorf("registry_creds %s: %w", p, err)
	}
	b, err := sec.DecodeKey(registryAuthKey)
	if err != nil {
		return nil, fmt.Errorf("registry_creds %s: %w", p, err)
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("registry_creds %s: the %s key is not json", p, registryAuthKey)
	}
	return b, nil
}

// writeRegistryAuth writes auth in a directory of its own, for the engine
// command run as cred to log in with, and returns the environment naming
// it, with the function removing it.
//
// The directory is made under the temporary directory of the agent, and
// under the runtime directory of the user a command runs as otherwise, which
// that user can reach and the agent's is not. It is made with a name of its
// own, and written through the directory opened, which no link of the user
// leads out of. The directory is given to the user once the file is
// written: until then, the user can not put a link of theirs in its place.
//
// Both engines are named the file: DOCKER_CONFIG is the directory docker
// reads its config.json from, and REGISTRY_AUTH_FILE the file podman reads
// first, in the same format.
func writeRegistryAuth(auth []byte, cred *Credential) (map[string]string, func(), error) {
	base := rawconfig.Paths.Tmp
	uid, gid := -1, -1
	if cred != nil {
		base = credentialEnv(cred, "XDG_RUNTIME_DIR")
		if base == "" {
			return nil, nil, fmt.Errorf("no runtime directory for uid %d", cred.UID)
		}
		uid, gid = int(cred.UID), int(cred.GID)
	} else if err := rawconfig.MkdirTmp(base); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, nil, err
	}
	name := "registry-auth-" + strings.ToLower(rand.Text())
	if err := root.Mkdir(name, 0o700); err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	cleanup := func() {
		_ = root.RemoveAll(name)
		_ = root.Close()
	}
	file := filepath.Join(name, registryAuthKey)
	if err := writeOwnedFile(root, file, auth, uid, gid); err != nil {
		cleanup()
		return nil, nil, err
	}
	if uid >= 0 {
		if err := root.Lchown(name, uid, gid); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	dir := filepath.Join(base, name)
	env := map[string]string{
		"DOCKER_CONFIG":      dir,
		"REGISTRY_AUTH_FILE": filepath.Join(dir, registryAuthKey),
	}
	return env, cleanup, nil
}

// writeOwnedFile creates the file name under root with b, readable by its
// owner alone, given to uid and gid when uid is not -1.
func writeOwnedFile(root *os.Root, name string, b []byte, uid, gid int) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if uid >= 0 {
		if err := f.Chown(uid, gid); err != nil {
			_ = f.Close()
			return err
		}
	}
	return f.Close()
}

// credentialEnv returns the value of the variable k in the environment of
// the credential, empty when it is not set.
func credentialEnv(cred *Credential, k string) string {
	for _, s := range cred.Env {
		if v, ok := strings.CutPrefix(s, k+"="); ok {
			return v
		}
	}
	return ""
}
