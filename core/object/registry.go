package object

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	registry struct {
		sec
	}

	// Registry is the registry-kind object.
	//
	// It describes an image registry, its server, and the credentials the
	// pulls of the containers naming it log in with: a username, and the
	// password key, encrypted as the keys of a sec. A namespace
	// administrator declares the ones of the namespace, and the cluster
	// administrator the ones of the system namespace, which their share
	// offers to the namespaces it names.
	Registry interface {
		Sec

		// Server is the server of the registry, as an image reference
		// names it: a host, and a port when not the one of https.
		Server() string

		// AuthConfig is the docker config.json the engines log in to
		// the server with.
		AuthConfig() ([]byte, error)
	}
)

// RegistryPasswordKey is the key of a registry holding the password its
// username logs in with.
const RegistryPasswordKey = "password"

// NewRegistry allocates a registry kind object.
func NewRegistry(path naming.Path, opts ...funcopt.O) (*registry, error) {
	s := &registry{}
	s.path = path
	s.path.Kind = naming.KindRegistry
	if err := s.init(s, path, opts...); err != nil {
		return s, err
	}
	ed, err := GetSecEncryptDecrypter()
	if err != nil {
		return s, err
	}
	s.encodeDecoder = &secEncodeDecode{
		encryptDecrypter: ed,
	}
	s.Config().RegisterPostCommit(s.postCommit)
	return s, nil
}

func (t *registry) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return keywordLookup(keywordStore, k, t.path.Kind, sectionType)
}

// Server implements Registry.
func (t *registry) Server() string {
	return t.config.GetString(key.New("DEFAULT", "server"))
}

// AuthConfig implements Registry: the auths of a docker config.json, as a
// docker login writes it, naming the server alone. A registry with no
// username logs in with none: the pulls are anonymous.
func (t *registry) AuthConfig() ([]byte, error) {
	server := t.Server()
	if err := validRegistryServer(server); err != nil {
		return nil, fmt.Errorf("%s: server: %w", t.path, err)
	}
	username := t.config.GetString(key.New("DEFAULT", "username"))
	auths := map[string]map[string]string{}
	if username != "" {
		password, err := t.DecodeKey(RegistryPasswordKey)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t.path, err)
		}
		auths[server] = map[string]string{
			"auth": base64.StdEncoding.EncodeToString([]byte(username + ":" + string(password))),
		}
	}
	return json.Marshal(map[string]any{"auths": auths})
}

// validRegistryServer refuses a server that is not one an image reference
// names: a host, a port after it, and nothing else, no scheme nor path.
func validRegistryServer(s string) error {
	switch {
	case s == "":
		return errors.New("empty")
	case strings.Contains(s, "://"):
		return fmt.Errorf("%s names a scheme: a registry is named by its host and its port, as registry.example.com:5000", s)
	case strings.ContainsAny(s, "/@ \t"):
		return fmt.Errorf("%s is no host, as registry.example.com:5000", s)
	}
	host := s
	if h, port, err := net.SplitHostPort(s); err == nil {
		if port == "" {
			return fmt.Errorf("%s names an empty port", s)
		}
		host = h
	} else if strings.Count(s, ":") > 0 && !strings.HasPrefix(s, "[") {
		return fmt.Errorf("%s is no host, as registry.example.com:5000", s)
	}
	if host == "" {
		return fmt.Errorf("%s names no host", s)
	}
	return nil
}
