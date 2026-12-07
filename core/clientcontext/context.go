package clientcontext

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/util/duration"
	"github.com/opensvc/om3/v3/util/homedir"
)

type (
	// config is the structure stored in and loaded from "~/.opensvc/config".
	// It contains the credentials and endpoint information to connect to
	// remote clusters.
	config struct {
		Contexts map[string]Relation `json:"context"`
		Clusters map[string]Cluster  `json:"cluster"`
		Users    map[string]User     `json:"user"`
	}

	// oldConfig is a config saved before its maps were named in the
	// singular, read along with the new names, a save writing them.
	oldConfig struct {
		Contexts map[string]Relation `json:"contexts"`
		Clusters map[string]Cluster  `json:"clusters"`
		Users    map[string]User     `json:"users"`
	}

	// T is a dereferenced Cluster-User relation.
	T struct {
		Cluster   Cluster `json:"cluster"`
		User      User    `json:"user"`
		Namespace string  `json:"namespace"`
	}

	// Relation is a Cluster-User relation.
	Relation struct {
		ClusterRefName       string             `json:"cluster"`
		UserRefName          string             `json:"user"`
		Namespace            *string            `json:"namespace,omitempty"`
		AccessTokenDuration  *duration.Duration `json:"access_token_duration,omitempty"`
		RefreshTokenDuration *duration.Duration `json:"refresh_token_duration,omitempty"`
	}

	// Cluster host the endpoint address or name, and the certificate authority
	// to trust.
	Cluster struct {
		CertificateAuthority *string `json:"certificate_authority,omitempty"`
		Server               string  `json:"server"`
		InsecureSkipVerify   *bool   `json:"insecure,omitempty"`
	}

	// User hosts the certificate and private to use to connect to the remote
	// cluster.
	User struct {
		ClientCertificate *string `json:"client_certificate,omitempty"`
		ClientKey         *string `json:"client_key,omitempty"`
		Name              *string `json:"name,omitempty"`
	}

	TokenInfo struct {
		Name            string `json:"name"`
		AccessExpireAt  string `json:"access_expired_at"`
		RefreshExpireAt string `json:"refresh_expired_at"`
		Authenticated   bool   `json:"authenticated"`
		AuthenticatedAt string `json:"authenticated_at"`

		// Store is where the tokens are kept: the context file for a
		// password login, the token store of an openid one.
		Store string `json:"store"`

		// Issuer is the openid issuer of the tokens, empty for a password
		// login.
		Issuer string `json:"issuer,omitempty"`
	}
)

var (
	// Err is raised when a context definition has issues.
	Err = errors.New("context error")

	ConfigFolder = "~/.config/opensvc/"
	// ConfigFilename is the file where the context information is stored
	ConfigFilename = ConfigFolder + "contexts"
)

// IsSet returns true if the OSVC_CONTEXT environment variable is set
func IsSet() bool {
	return env.Context() != ""
}

// userSocketForNonRoot makes the clients of a caller other than root, with no
// context, reach the user socket rather than the root one, which they can
// not reach.
var userSocketForNonRoot bool

// UseUserSocketForNonRoot makes the clients of a caller other than root,
// with no context, reach the user socket, as ox does: the daemon
// authenticates the local account connected, with the grants the cluster
// configuration and the usr objects give it.
func UseUserSocketForNonRoot() {
	userSocketForNonRoot = true
}

// UsesUserSocket says the clients reach the user socket: a caller other than
// root, with no context, of a command that uses it.
func UsesUserSocket() bool {
	return userSocketForNonRoot && !IsSet() && os.Geteuid() != 0
}

// IsRemote says the command reaches the daemon as a client only, reading
// nothing of the node it runs on: a context names the cluster, or the
// caller, not root, goes through the user socket. A caller that is not
// remote is root on a node, which may read the node files, as the known
// nodes or the installed objects, when the daemon does not answer.
func IsRemote() bool {
	return IsSet() || UsesUserSocket()
}

func Load() (config, error) {
	var errs error
	cfg := config{
		// A configuration nobody has written yet is an empty one, not a
		// broken one: the first cluster, user or context has to be addable to
		// it.
		Clusters: make(map[string]Cluster),
		Users:    make(map[string]User),
		Contexts: make(map[string]Relation),
	}
	filenames := []string{
		ConfigFilename,
		ConfigFilename + ".json",
	}
	for _, filename := range filenames {
		filename, _ := homedir.Expand(filename)
		if err := loadFile(filename, &cfg); err != nil {
			errs = errors.Join(errs, err)
		}
	}
	return cfg, errs
}

func loadFile(name string, cfg *config) error {
	var this config
	b, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &this); err != nil {
		return fmt.Errorf("could not decode %s: %w", name, err)
	}
	var old oldConfig
	if err := json.Unmarshal(b, &old); err != nil {
		return fmt.Errorf("could not decode %s: %w", name, err)
	}
	for k, v := range old.Clusters {
		cfg.Clusters[k] = v
	}
	for k, v := range old.Users {
		cfg.Users[k] = v
	}
	for k, v := range old.Contexts {
		cfg.Contexts[k] = v
	}
	for k, v := range this.Clusters {
		cfg.Clusters[k] = v
	}
	for k, v := range this.Users {
		cfg.Users[k] = v
	}
	for k, v := range this.Contexts {
		cfg.Contexts[k] = v
	}
	return nil
}

// New return a remote cluster connection context (endpoint and user)
func New() (T, error) {
	var c T
	n := env.Context()
	if n == "" {
		return c, nil
	}
	cfg, err := Load()
	if err != nil {
		return c, err
	}
	cr, ok := cfg.Contexts[n]
	if !ok {
		return c, fmt.Errorf("%w: context not defined: %s", Err, n)
	}
	c.Cluster, ok = cfg.Clusters[cr.ClusterRefName]
	if !ok {
		return c, fmt.Errorf("%w: cluster not defined: %s", Err, cr.ClusterRefName)
	}
	if c.Cluster.Server == "" {
		// If the cluster server is not specified, use the map key
		c.Cluster.Server = cr.ClusterRefName
	}
	if cr.UserRefName != "" {
		c.User, ok = cfg.Users[cr.UserRefName]
		if !ok {
			return c, fmt.Errorf("%w: user not defined: %s", Err, cr.UserRefName)
		}
	}
	if cr.Namespace != nil {
		c.Namespace = *cr.Namespace
	}
	if c.User.Name == nil || *c.User.Name == "" {
		// If the user name is not specified, use the map key
		c.User.Name = &cr.UserRefName
	}
	return c, nil
}

func (t T) String() string {
	b, _ := json.Marshal(t)
	return string(b)
}

func (t *TokenInfo) Unstructured() map[string]any {
	return map[string]any{
		"name":               t.Name,
		"access_expired_at":  t.AccessExpireAt,
		"refresh_expired_at": t.RefreshExpireAt,
		"authenticated":      t.Authenticated,
		"authenticated_at":   t.AuthenticatedAt,
	}
}

func (c *config) Save() error {
	tempFilename, _ := homedir.Expand(ConfigFilename + ".tmp")
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// The first cluster, user or context added is the first file written
	// in the configuration directory, which nothing has made yet.
	if err := os.MkdirAll(filepath.Dir(tempFilename), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tempFilename, b, 0o600); err != nil {
		return err
	}

	filename, _ := homedir.Expand(ConfigFilename + ".json")
	if err := os.Rename(tempFilename, filename); err != nil {
		return err
	}

	return nil
}

func setItem[V any](m map[string]V, name string, item V, mustExist bool, singular, plural string) error {
	if m == nil {
		return fmt.Errorf("%w: no %s defined", Err, plural)
	}
	_, exists := m[name]
	if mustExist && !exists {
		return fmt.Errorf("%w: %s %s does not exist", Err, singular, name)
	}
	if !mustExist && exists {
		return fmt.Errorf("%w: %s %s already exists", Err, singular, name)
	}
	m[name] = item
	return nil
}

func removeItem[V any](m map[string]V, name string, singular, plural string) error {
	if m == nil {
		return fmt.Errorf("%w: no %s defined", Err, plural)
	}
	_, exists := m[name]
	if !exists {
		return fmt.Errorf("%w: %s %s does not exist", Err, singular, name)
	}
	delete(m, name)
	return nil
}

// Selectable says whether a context can be connected with: its cluster is
// defined, and so is its user, when it names one. A context naming no user
// logs in at the openid issuer of its cluster, who says who the user is.
func (c *config) Selectable(r Relation) bool {
	if _, ok := c.Clusters[r.ClusterRefName]; !ok {
		return false
	}
	if r.UserRefName == "" {
		return true
	}
	_, ok := c.Users[r.UserRefName]
	return ok
}

func (c *config) AddContext(name string, r Relation) error {
	return setItem(c.Contexts, name, r, false, "context", "contexts")
}

func (c *config) ChangeContext(name string, r Relation) error {
	return setItem(c.Contexts, name, r, true, "context", "contexts")
}

func (c *config) RemoveContext(name string) error {
	return removeItem(c.Contexts, name, "context", "contexts")
}

func (c *config) AddCluster(name string, cl Cluster) error {
	return setItem(c.Clusters, name, cl, false, "cluster", "clusters")
}

func (c *config) ChangeCluster(name string, cl Cluster) error {
	return setItem(c.Clusters, name, cl, true, "cluster", "clusters")
}

func (c *config) RemoveCluster(name string) error {
	return removeItem(c.Clusters, name, "cluster", "clusters")
}

func (c *config) ClusterUsed(name string) bool {
	if c.Contexts == nil {
		return false
	}
	for _, r := range c.Contexts {
		if r.ClusterRefName == name {
			return true
		}
	}
	return false
}

func (c *config) AddUser(name string, u User) error {
	return setItem(c.Users, name, u, false, "user", "users")
}

func (c *config) ChangeUser(name string, u User) error {
	return setItem(c.Users, name, u, true, "user", "users")
}

func (c *config) RemoveUser(name string) error {
	return removeItem(c.Users, name, "user", "users")
}

func (c *config) UserUsed(name string) bool {
	if c.Contexts == nil {
		return false
	}
	for _, r := range c.Contexts {
		if r.UserRefName == name {
			return true
		}
	}
	return false
}
