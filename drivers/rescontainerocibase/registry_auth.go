package rescontainerocibase

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/distribution/reference"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/httppolicy"
)

// registryAuthKey is the key of the sec registry_creds names: a docker
// config.json, whose auths podman reads too.
const registryAuthKey = "config.json"

// registryAuth returns what the engine logs in to the registry with for the
// pull of the image: the auth config of the registry object the registry
// keyword names, or the config.json key of the sec registry_creds names, in
// the namespace of the object, and nil with neither, the engine then logging
// in with the credentials of the node.
func (t *BT) registryAuth() ([]byte, error) {
	if t.Registry != "" {
		if t.RegistryCreds != "" {
			return nil, fmt.Errorf("registry and registry_creds are both set: the registry object names the credentials, unset registry_creds")
		}
		return t.registryObjectAuth()
	}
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

// registryObjectAuth returns the auth config of the registry object the
// registry keyword names.
//
// A registry of another namespace is used when its share admits the
// namespace of the object: the consent of its administrator, read at each
// pull, so a share taken back stops the pulls. The server of a registry of
// a namespace is held to the node.endpoint_rules for registry, as the
// administrator of the namespace chose it, and the node connects to it: the
// ones of the system namespace are root's, and are not.
func (t *BT) registryObjectAuth() ([]byte, error) {
	p, err := registryPath(t.Registry, t.Path.Namespace)
	if err != nil {
		return nil, fmt.Errorf("registry %s: %w", t.Registry, err)
	}
	if !p.Exists() {
		return nil, fmt.Errorf("registry %s does not exist", p)
	}
	reg, err := object.NewRegistry(p, object.WithVolatile(true))
	if err != nil {
		return nil, fmt.Errorf("registry %s: %w", p, err)
	}
	if p.Namespace != t.Path.Namespace && !reg.Allow(t.Path.Namespace) {
		return nil, fmt.Errorf("registry %s does not share with the %s namespace", p, t.Path.Namespace)
	}
	if p.Namespace != naming.NsSys {
		if err := checkRegistryEndpoint(reg.Server(), p, reg.Shares()); err != nil {
			return nil, fmt.Errorf("registry %s: %w", p, err)
		}
	}
	return reg.AuthConfig()
}

// checkRegistryEndpoint holds the server of a registry of a namespace to
// the rules of the endpoints a namespace chooses, for registry: see
// object.CheckNamespaceEndpoint. The engine resolves the name again when it
// pulls: the check is the one of the name as it resolves now.
var checkRegistryEndpoint = func(server string, owner naming.Path, share []string) error {
	host := server
	if h, _, err := net.SplitHostPort(server); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	return object.CheckNamespaceEndpoint(httppolicy.UseRegistry, host, owner, share)
}

// imageRegistry returns the registry the engine pulls image from, as
// host[:port], and empty for a reference naming none, which the engine
// resolves with the configuration of the node: the docker hub for docker,
// the search registries of registries.conf for podman, both root's.
//
// The docker:// transport of podman names a registry as a reference with
// none does. A reference of another transport, as oci-archive: or dir:,
// reads files of the node, and is refused.
func imageRegistry(image string) (string, error) {
	s := strings.TrimPrefix(strings.TrimSpace(image), "docker://")
	named, err := reference.ParseDockerRef(s)
	if err != nil {
		return "", fmt.Errorf("%s is no image of a registry, as registry.example.com/app:1.0", image)
	}
	if !resource.ImageNamesRegistry(s) {
		return "", nil
	}
	return reference.Domain(named), nil
}

// checkImageEndpoint holds the registry the image of a resource of a
// namespace is pulled from to the rules of the endpoints a namespace
// chooses, for registry, whatever the credentials: the node connects to it.
// The image of a resource of the system namespace is root's, and is not
// held, nor the one of the server of the registry object the resource
// names: the server of a registry of the system namespace is root's, and
// the one of a registry of a namespace is held with its share by
// registryObjectAuth.
func (t *BT) checkImageEndpoint() error {
	if t.Path.Namespace == naming.NsSys {
		return nil
	}
	server, err := imageRegistry(t.Image)
	if err != nil || server == "" {
		return err
	}
	if t.Registry != "" {
		if p, err := registryPath(t.Registry, t.Path.Namespace); err == nil && p.Exists() {
			if reg, err := object.NewRegistry(p, object.WithVolatile(true)); err == nil && strings.EqualFold(reg.Server(), server) {
				return nil
			}
		}
	}
	if err := checkRegistryEndpoint(server, t.Path, nil); err != nil {
		return fmt.Errorf("registry %s: %w", server, err)
	}
	return nil
}

// registryPath returns the path of the registry object a registry keyword
// names for an object of the namespace ns: ./registry/<name> for one of its
// namespace, <namespace>/registry/<name> for another.
func registryPath(s, ns string) (naming.Path, error) {
	p, err := naming.ParsePathRel(s, ns)
	if err != nil {
		return p, err
	}
	if p.Kind != naming.KindRegistry {
		return p, fmt.Errorf("%s is no registry, as ./registry/corp or system/registry/mirror", s)
	}
	return p, nil
}

// ValidRegistryRef refuses a registry keyword value naming no registry
// object.
func ValidRegistryRef(s string) error {
	if strings.Count(s, naming.Separator) != 2 {
		return fmt.Errorf("%s is no registry path, as ./registry/corp or system/registry/mirror", s)
	}
	_, err := registryPath(s, "ns")
	return err
}

// registryIdentity is the identity of the credentials the pulls of the
// resource log in with, as resource.Pull.Creds says it: the path of the
// registry object, or of the sec of registry_creds, and empty for the
// credentials of the node. A value naming nothing is its own identity, as
// written: the pull fails on it anyway.
func registryIdentity(registry, registryCreds string, p naming.Path) string {
	if registry != "" {
		if rp, err := registryPath(registry, p.Namespace); err == nil {
			return rp.String()
		}
		return registry
	}
	if registryCreds != "" {
		// The secret is one of the namespace of the object: the same
		// name in another namespace is another secret.
		return naming.Path{Namespace: p.Namespace, Kind: naming.KindSec, Name: registryCreds}.String()
	}
	return ""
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
