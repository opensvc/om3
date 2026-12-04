package object

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/backup"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/httppolicy"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/sshnode"
)

// The keywords of a store section are the ones of the cluster configuration,
// in a sec too, where they are in the store group of the objects, and the
// ones of the DEFAULT section of a store object.
func init() {
	for _, kw := range []*keywords.Keyword{&kwNodeStoreType, &kwNodeStoreURL, &kwNodeStoreHostKey, &kwNodeStoreSSHPrivateKey, &kwNodeStorePlakarPassphrase, &kwNodeStorePlakarSSHPrivateKey, &kwNodeStorePlakarHostKey, &kwNodeStorePlakarAccessKey, &kwNodeStorePlakarSecretKey, &kwNodeStorePlakarRegion, &kwNodeStorePlakarDisableTLS, &kwNodeStorePlakarToken, &kwNodeStorePlakarCA, &kwNodeStorePlakarURL, &kwNodeStoreKeep} {
		c := kw.Clone()
		c.Kind = naming.NewKinds(naming.KindSec)
		c.Group = objectGroupStore.ID
		keywordStore = append(keywordStore, c)
	}
	for _, kw := range []*keywords.Keyword{&kwNodeStoreType, &kwNodeStoreURL, &kwNodeStoreHostKey, &kwNodeStoreShared, &kwNodeStoreSSHPrivateKey, &kwNodeStorePlakarPassphrase, &kwNodeStorePlakarSSHPrivateKey, &kwNodeStorePlakarHostKey, &kwNodeStorePlakarAccessKey, &kwNodeStorePlakarSecretKey, &kwNodeStorePlakarRegion, &kwNodeStorePlakarDisableTLS, &kwNodeStorePlakarToken, &kwNodeStorePlakarCA, &kwNodeStorePlakarURL, &kwNodeStoreKeep, &kwNodeStoreSchedule} {
		c := kw.Clone()
		c.Kind = naming.NewKinds(naming.KindStore)
		c.Section = "DEFAULT"
		c.Group = objectGroupStore.ID
		keywordStore = append(keywordStore, c)
	}
}

// StoreItem is a store declared in the cluster configuration, a store
// object, or a store declared in a sec.
type StoreItem struct {
	// Store is the reference to the store, as the store keyword of a
	// sync.store resource and the --store flag of the commands name it.
	Store string `json:"store"`
	Type  string `json:"type"`
	URL   string `json:"url"`

	// Path is the store object, empty for a store section of the
	// cluster configuration or of a sec.
	Path string `json:"path,omitempty"`

	// Share are the namespaces whose objects may use the store: every
	// one for a store of the cluster configuration, the namespace of the
	// sec and the ones it shares with otherwise.
	Share []string `json:"share"`
}

// Store returns the driver of the store ref names, as the object at reader
// uses it, zero for a node command, configured from its section.
//
// A bare name is the store the cluster offers, the system/store/<name>
// object, or the store#<name> section of the cluster configuration while no
// such object exists: om cluster config migrate makes the object of the
// section, and a bare name keeps naming the same store across. A store of a
// sec is named from <sec> store#<name>, a ./ path naming a sec of the
// namespace of reader: the stores never clash, a bare name never meaning a
// store of a sec.
//
// A store of a sec is one its namespace, or one it shares with, uses, its
// keys read as the object using it, and a store the daemon reaches over the
// network: a namespace does not choose a directory of the node, which the
// daemon would read and write as root.
func (t *Node) Store(ref string, reader naming.Path) (backup.Driver, error) {
	if ref == "" {
		return nil, fmt.Errorf("no store named")
	}
	if fields := strings.Fields(ref); len(fields) > 1 {
		return t.secStore(fields, reader)
	}
	if strings.Contains(ref, "/") {
		return t.objectStore(ref, reader)
	}
	name := strings.TrimPrefix(ref, backup.SectionPrefix)
	if p, err := naming.ParseRef(name, naming.KindStore, reader.Namespace); err == nil && p.Exists() {
		return t.objectStoreAt(ref, p, reader)
	}
	// A bare name is a section of its own, DEFAULT included: the DEFAULT
	// section of the configuration of a store object is not one of the
	// cluster configuration.
	section := backup.SectionPrefix + name
	config := t.MergedConfig()
	if !config.HasSectionString(section) {
		return nil, fmt.Errorf("store %q: no system/store/%s object, nor %s section in the cluster configuration", ref, name, section)
	}
	storeType := config.GetString(key.New(section, "type"))
	drv, err := storeDriver(ref, storeType)
	if err != nil {
		return nil, err
	}
	drv.SetName(section)
	drv.SetConfig(config)
	if sharer, ok := drv.(backup.Sharer); ok && !sharer.IsShared() {
		return t.nodesStore(drv, ref, section, storeType, config, naming.Path{}), nil
	}
	return drv, nil
}

// objectStore returns the driver of the store object ref names, a path, as
// the object at reader uses it, zero for a node command: ./store/<name> for
// a store of the namespace of reader, <namespace>/store/<name> for one of
// another namespace, whose share admits the namespace of reader, or the
// same with the kind implied, .//<name> and <namespace>//<name>.
//
// A store object of a namespace is reached over the network, its address
// held to the node.endpoint_rules for its scheme: the namespace chose it,
// and the daemon connects to it as root. The ones of the system namespace
// are root's, and may be a directory of each node, as a store of the cluster
// configuration.
func (t *Node) objectStore(ref string, reader naming.Path) (backup.Driver, error) {
	var p naming.Path
	var err error
	if _, _, ok := naming.CutKindRef(ref); ok {
		// <namespace>//<name>, or .//<name> for one of the namespace
		// of reader.
		p, err = naming.ParseRef(ref, naming.KindStore, reader.Namespace)
	} else if reader.IsZero() {
		p, err = naming.ParsePath(ref)
	} else {
		p, err = naming.ParsePathRel(ref, reader.Namespace)
	}
	if err != nil {
		return nil, fmt.Errorf("store %q: %w", ref, err)
	}
	if p.Kind != naming.KindStore {
		return nil, fmt.Errorf("store %q: %s is not a store, as ./store/<name> or system/store/<name>", ref, p)
	}
	return t.objectStoreAt(ref, p, reader)
}

// objectStoreAt returns the driver of the store object p, which ref names,
// as the object at reader uses it: see objectStore.
func (t *Node) objectStoreAt(ref string, p naming.Path, reader naming.Path) (backup.Driver, error) {
	// A namespace other than the one of the store learns nothing of a
	// store not shared with it, not even whether it exists.
	foreign := !reader.IsZero() && p.Namespace != reader.Namespace
	notUsable := func(detail error) error {
		if foreign {
			return fmt.Errorf("store %q: %w from the %s namespace", ref, ErrStoreNotUsable, reader.Namespace)
		}
		return detail
	}
	if !p.Exists() {
		return nil, notUsable(fmt.Errorf("store %q: %s does not exist", ref, p))
	}
	obj, err := NewStore(p, WithVolatile(true))
	if err != nil {
		return nil, notUsable(fmt.Errorf("store %q: %w", ref, err))
	}
	if !reader.IsZero() && !obj.Allow(reader.Namespace) {
		return nil, notUsable(fmt.Errorf("store %q: %s does not share with the %s namespace", ref, p, reader.Namespace))
	}
	config := obj.Config()
	storeType := config.GetString(key.New(backup.ObjectSection, "type"))
	drv, err := storeDriver(ref, storeType)
	if err != nil {
		return nil, err
	}
	drv.SetName(backup.ObjectSection)
	drv.SetConfig(config)
	drv.SetOwner(p)
	drv.SetReader(reader.Namespace)
	if p.Namespace == naming.NsSys {
		if sharer, ok := drv.(backup.Sharer); ok && !sharer.IsShared() {
			return t.nodesStore(drv, ref, backup.ObjectSection, storeType, config, p), nil
		}
		return drv, nil
	}
	if l, ok := drv.(backup.Localer); ok && l.IsLocal() {
		return nil, fmt.Errorf("store %q: a store of a namespace is reached over the network, as an sftp server: the daemon would read and write a directory of the node as root", ref)
	}
	if err := checkStoreEndpoint(config.GetString(key.New(backup.ObjectSection, "url")), p, obj.Shares()); err != nil {
		return nil, fmt.Errorf("store %q: %w", ref, err)
	}
	return drv, nil
}

// checkStoreEndpoint holds the host of the url of a store of a namespace
// to the rules of the endpoints a namespace chooses, for its scheme, sftp or
// s3: see CheckNamespaceEndpoint. It is replaced by the tests.
var checkStoreEndpoint = func(s string, owner naming.Path, share []string) error {
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("url %q: %w", s, err)
	}
	var use string
	switch u.Scheme {
	case "sftp":
		use = httppolicy.UseSFTP
	case "s3":
		use = httppolicy.UseS3
	default:
		return fmt.Errorf("url %q: a store of a namespace is reached at a sftp:// or s3:// url", s)
	}
	if err := CheckNamespaceEndpoint(use, u.Hostname(), owner, share); err != nil {
		return fmt.Errorf("url %q: %w", s, err)
	}
	return nil
}

// nodesStore spreads the store drv, a directory of each node, over the
// directories of the cluster nodes: the ones of the peers reached over ssh,
// as root, through the trust om cluster ssh trust sets up. The section of
// the store is in config, of the store object owner, zero for a store of the
// cluster configuration.
func (t *Node) nodesStore(drv backup.Driver, ref, section, storeType string, storeConfig *xconfig.T, owner naming.Path) backup.Driver {
	config := t.MergedConfig()
	local := hostname.Hostname()
	peers := make([]string, 0)
	for _, node := range config.GetStrings(key.New("cluster", "nodes")) {
		if node != local {
			peers = append(peers, node)
		}
	}
	keyFile := ""
	if home, err := os.UserHomeDir(); err == nil {
		keyFile = filepath.Join(home, ".ssh", config.GetString(key.New("node", "sshkey")))
	}
	newPeer := func(node string) (backup.Driver, error) {
		peer, err := storeDriver(ref, storeType)
		if err != nil {
			return nil, err
		}
		peer.SetName(section)
		peer.SetConfig(storeConfig)
		if !owner.IsZero() {
			peer.SetOwner(owner)
		}
		conn, err := sshnode.NewClient(node, sshnode.WithPrivateKeyFiles(keyFile), sshnode.WithTimeout(storePeerTimeout))
		if err != nil {
			return nil, fmt.Errorf("ssh as root: %w: is the trust of 'om cluster ssh trust' in place?", err)
		}
		if err := peer.(backup.Sharer).OverSSH(conn); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return peer, nil
	}
	return backup.NewNodesStore(drv, local, peers, newPeer, t.Log().Warnf)
}

// storePeerTimeout is how long a node waits for the ssh connection to the
// directory of a store on a peer.
const storePeerTimeout = 10 * time.Second

// ErrStoreNotUsable is the refusal of a store of a sec to a namespace other
// than the sec's, which the sec does not share with, or which names a sec,
// or a store of it, that does not exist: the api answers it 403.
var ErrStoreNotUsable = errors.New("not usable")

func (t *Node) secStore(fields []string, reader naming.Path) (backup.Driver, error) {
	ref := strings.Join(fields, " ")
	if len(fields) != 3 || fields[0] != "from" || !strings.HasPrefix(fields[2], backup.SectionPrefix) {
		return nil, fmt.Errorf("store %q: name a store of a sec from <sec> store#<name>", ref)
	}
	var p naming.Path
	var err error
	if reader.IsZero() {
		p, err = naming.ParsePath(fields[1])
	} else {
		p, err = naming.ParsePathRel(fields[1], reader.Namespace)
	}
	if err != nil {
		return nil, fmt.Errorf("store %q: %w", ref, err)
	}
	if p.Kind != naming.KindSec {
		return nil, fmt.Errorf("store %q: %s is not a sec", ref, p)
	}
	// A namespace other than the one of the sec learns nothing of the
	// sec it is not shared with: whether it exists, the stores it
	// declares, the namespaces it shares with. One refusal answers all
	// of these, the reference alone in it, which the requester wrote.
	foreign := !reader.IsZero() && p.Namespace != reader.Namespace
	notUsable := func(detail error) error {
		if foreign {
			return fmt.Errorf("store %q: %w from the %s namespace", ref, ErrStoreNotUsable, reader.Namespace)
		}
		return detail
	}
	if !p.Exists() {
		return nil, notUsable(fmt.Errorf("store %q: %s does not exist", ref, p))
	}
	sec, err := NewSec(p, WithVolatile(true))
	if err != nil {
		return nil, notUsable(fmt.Errorf("store %q: %w", ref, err))
	}
	if !reader.IsZero() && !sec.Allow(reader.Namespace) {
		return nil, notUsable(fmt.Errorf("store %q: the %s namespace may not use the stores of %s", ref, reader.Namespace, p))
	}
	section := fields[2]
	config := sec.Config()
	if !config.HasSectionString(section) {
		if migrated := (naming.Path{Namespace: p.Namespace, Kind: naming.KindStore, Name: strings.TrimPrefix(section, backup.SectionPrefix)}); migrated.Exists() {
			return nil, fmt.Errorf("store %q: no %s section in %s: om cluster config migrate made the store object %s of it, name it ./store/%s", ref, section, p, migrated, migrated.Name)
		}
		return nil, fmt.Errorf("store %q: no %s section in %s", ref, section, p)
	}
	drv, err := storeDriver(ref, config.GetString(key.New(section, "type")))
	if err != nil {
		return nil, err
	}
	drv.SetName(section)
	drv.SetConfig(config)
	drv.SetOwner(p)
	drv.SetReader(reader.Namespace)
	if l, ok := drv.(backup.Localer); ok && l.IsLocal() {
		return nil, fmt.Errorf("store %q: a store of a sec is reached over the network, as an sftp server: the daemon would read and write a directory of the node as root", ref)
	}
	return drv, nil
}

// Cluster returns the id and the name of the cluster of the node, which the
// runs it writes into a store say: several clusters may write one store.
func (t *Node) Cluster() (id, name string) {
	config := t.MergedConfig()
	return config.GetString(key.New("cluster", "id")), config.GetString(key.New("cluster", "name"))
}

func storeDriver(ref, storeType string) (backup.Driver, error) {
	drv := backup.GetDriver(storeType)
	if drv == nil {
		return nil, fmt.Errorf("store %q: no driver for the store type %q", ref, storeType)
	}
	return drv, nil
}

// ListStores returns the stores declared in the cluster configuration, then
// the store objects and the stores declared in the secs of the node.
func (t *Node) ListStores() []StoreItem {
	l := make([]StoreItem, 0)
	config := t.MergedConfig()
	for _, s := range config.SectionStrings() {
		if !strings.HasPrefix(s, backup.SectionPrefix) {
			continue
		}
		l = append(l, StoreItem{
			Store: strings.TrimPrefix(s, backup.SectionPrefix),
			Type:  config.GetString(key.New(s, "type")),
			URL:   config.GetString(key.New(s, "url")),
			Share: []string{"*"},
		})
	}
	paths, err := naming.InstalledPaths()
	if err != nil {
		return l
	}
	for _, p := range paths {
		if p.Kind == naming.KindStore {
			obj, err := NewStore(p, WithVolatile(true))
			if err != nil {
				continue
			}
			config := obj.Config()
			share := obj.Shares()
			if slices.Contains(share, "*") {
				// Every namespace, the one of the store included.
				share = []string{"*"}
			}
			l = append(l, StoreItem{
				Store: p.String(),
				Path:  p.String(),
				Type:  config.GetString(key.New(backup.ObjectSection, "type")),
				URL:   config.GetString(key.New(backup.ObjectSection, "url")),
				Share: share,
			})
			continue
		}
		if p.Kind != naming.KindSec {
			continue
		}
		sec, err := NewSec(p, WithVolatile(true))
		if err != nil {
			continue
		}
		config := sec.Config()
		for _, s := range config.SectionStrings() {
			if !strings.HasPrefix(s, backup.SectionPrefix) {
				continue
			}
			l = append(l, StoreItem{
				Store: fmt.Sprintf("from %s %s", p, s),
				Type:  config.GetString(key.New(s, "type")),
				URL:   config.GetString(key.New(s, "url")),
				Share: sec.Shares(),
			})
		}
	}
	return l
}
