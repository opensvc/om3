// Package arrayceph is the ceph array: a ceph cluster the nodes reach as a
// client, by its monitors, its client id and its keyring, for the rados
// pools resting on it and the rados disks of their volumes.
//
// Its arrays are namespaced: an administrator of a namespace writes the one
// of the cluster the namespace owns, and the nodes reach its monitors at the
// addresses om checked against the endpoint rules, with the keyring of the
// array, and not the ceph configuration of the node.
package arrayceph

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/array"
	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/httppolicy"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	// Array is the driver of a ceph array, which has no command of its
	// own: the rados pools and disks reach the cluster through it.
	Array struct {
		*array.Array
	}

	// Conn is what a rbd or ceph command needs to reach the cluster of a
	// ceph array: the addresses of its monitors, checked, its client id
	// and the file of its keyring.
	Conn struct {
		// Path is the array object.
		Path naming.Path

		// Monitors are the addresses of the monitors, with their
		// port when the array says one, as -m takes them.
		Monitors []string

		ClientID string

		// Keyring is the file holding the keyring, read by root
		// alone.
		Keyring string
	}
)

var (
	drvID = driver.NewID(driver.GroupArray, "ceph")

	// clientIDRegexp is the client ids a command line takes as one
	// argument, and never as an option.
	clientIDRegexp = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

	// keyNameRegexp is the names of a key holding a keyring, which name
	// the file root installs it to, and match that key alone.
	keyNameRegexp = clientIDRegexp

	// resolveMonitor returns the addresses of a monitor of the array p,
	// checked for a namespace other than system. It is replaced by the
	// tests.
	resolveMonitor = func(host string, p naming.Path, share []string) ([]net.IP, error) {
		if p.Namespace == naming.NsSys {
			// Root's, as the other arrays of the system namespace.
			return net.LookupIP(host)
		}
		return object.ResolveNamespaceEndpoint(httppolicy.UseCeph, host, p, share)
	}

	// keyringFile returns the file of the keyring a keyword of the array
	// p names. It is replaced by the tests.
	keyringFile = func(s string, p naming.Path) (string, error) {
		km, err := datarecv.ParseKeyMetaRel(datarecv.SelfRef(s, p), p.Namespace)
		if err != nil {
			return "", err
		}
		if !keyNameRegexp.MatchString(km.Key) {
			// The key names the file root writes the keyring to.
			return "", fmt.Errorf("key %q: a key of a keyring is named with letters, digits, dots, dashes and underscores, as keyring", km.Key)
		}
		return km.CacheFile()
	}
)

func init() {
	driver.Register(drvID, NewDriver)
	driver.SetDoc(drvID, "Reaches a ceph cluster as a client, for the rados pools resting on it.")
	driver.SetNamespaced(drvID)
}

func NewDriver() array.Driver {
	return &Array{Array: array.New()}
}

// Run says a ceph array has no command: om reaches it for its pools.
func (t *Array) Run(args []string) error {
	return fmt.Errorf("a ceph array has no command: its rados pools and their volumes reach the cluster through it")
}

// Connect returns what reaches the cluster of the ceph array ref names, as
// an object of the namespace of reader uses it: ./array/<name> an array of
// that namespace, system/array/<name> or <namespace>/array/<name> one whose
// share admits it. A namespace learns nothing of an array not shared with
// it, not even whether it exists.
func Connect(ref string, reader naming.Path) (*Conn, error) {
	namespace := reader.Namespace
	if namespace == "" {
		namespace = naming.NsSys
	}
	p, err := naming.ParseRef(ref, naming.KindArray, namespace)
	if err != nil {
		return nil, fmt.Errorf("array %q: %w", ref, err)
	}
	notUsable := fmt.Errorf("array %q: no ceph array usable from the %s namespace", ref, namespace)
	if !p.Exists() {
		if p.Namespace != namespace {
			return nil, notUsable
		}
		return nil, fmt.Errorf("array %q: %s does not exist", ref, p)
	}
	o, err := object.NewArray(p, object.WithVolatile(true))
	if err != nil {
		return nil, fmt.Errorf("array %q: %w", ref, err)
	}
	if p.Namespace != namespace && !o.Allow(namespace) {
		return nil, notUsable
	}
	return connect(p, o.Config(), o.Shares())
}

// connect returns what reaches the cluster of the ceph array p, whose
// configuration is cfg, and whose share is share.
func connect(p naming.Path, cfg *xconfig.T, share []string) (*Conn, error) {
	get := func(option string) string {
		return cfg.GetString(key.New("DEFAULT", option))
	}
	if typ := get("type"); typ != drvID.Name {
		return nil, fmt.Errorf("%s: a %s array, not a ceph one", p, typ)
	}
	c := Conn{Path: p, ClientID: get("client_id")}
	if !clientIDRegexp.MatchString(c.ClientID) {
		return nil, fmt.Errorf("%s: client_id %q: letters, digits, dots, dashes and underscores, as tenant1", p, c.ClientID)
	}
	hosts := cfg.GetStrings(key.New("DEFAULT", "mon_host"))
	if len(hosts) == 0 {
		return nil, fmt.Errorf("%s: no mon_host", p)
	}
	for _, s := range hosts {
		host, port, err := splitMonitor(s)
		if err != nil {
			return nil, fmt.Errorf("%s: mon_host %q: %w", p, s, err)
		}
		ips, err := resolveMonitor(host, p, share)
		if err != nil {
			return nil, fmt.Errorf("%s: mon_host %q: %w", p, s, err)
		}
		for _, ip := range ips {
			addr := ip.String()
			if ip.To4() == nil {
				addr = "[" + addr + "]"
			}
			if port != "" {
				addr += ":" + port
			}
			if !slices.Contains(c.Monitors, addr) {
				c.Monitors = append(c.Monitors, addr)
			}
		}
	}
	keyring := get("keyring")
	if keyring == "" {
		return nil, fmt.Errorf("%s: no keyring", p)
	}
	file, err := keyringFile(keyring, p)
	if err != nil {
		return nil, fmt.Errorf("%s: keyring: %w", p, err)
	}
	c.Keyring = file
	return &c, nil
}

// splitMonitor returns the host and the port of a monitor, as host,
// host:port, [ipv6] or [ipv6]:port, the port "" when none is said.
func splitMonitor(s string) (string, string, error) {
	if host, port, err := net.SplitHostPort(s); err == nil {
		if port == "" || strings.Trim(port, "0123456789") != "" {
			return "", "", fmt.Errorf("port %q is no number", port)
		}
		return host, port, nil
	}
	host := strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	if host == "" || strings.ContainsAny(host, "[]/, ") || (strings.Contains(host, ":") && net.ParseIP(host) == nil) {
		return "", "", fmt.Errorf("a monitor is <host> or <host>:<port>")
	}
	return host, "", nil
}

// Args returns the arguments of a rbd or ceph command reaching the cluster:
// no configuration file, so that the one of the node says nothing, the
// monitors checked, the client and its keyring.
func (t Conn) Args() []string {
	return []string{
		"--conf", "/dev/null",
		"--mon_host", strings.Join(t.Monitors, ","),
		"--id", t.ClientID,
		"--keyring", t.Keyring,
	}
}
