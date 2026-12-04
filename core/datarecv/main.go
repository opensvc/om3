package datarecv

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/anmitsu/go-shlex"
	"golang.org/x/sys/unix"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/volsignal"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/confined"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/uri"
)

// buildEnvTemplateData builds a map of environment variables from the config's env section,
// the data of the templates an install renders.
func buildEnvTemplateData(config *xconfig.T) map[string]string {
	data := make(map[string]string)

	// Get all keys from the env section
	keyNames := config.Keys("env")
	for _, keyName := range keyNames {
		data[keyName] = config.GetString(key.New("env", keyName))
	}

	return data
}

// certificateKeys are the keys of a sec holding its certificate, as a
// certificate create writes them.
var certificateKeys = []string{"fullpem", "certificate", "certificate_chain", "private_key"}

// generateCertificate makes the certificate of a sec an install line created
// for a key of its certificate: a self-signed one, as certificate create
// makes, so what reads the file has one to start with, as a proxy whose tls
// listener refuses to start without, until a renewal replaces it.
func generateCertificate(ds object.DataStore, key string, log *plog.Logger) error {
	if !slices.Contains(certificateKeys, key) {
		return nil
	}
	ks, ok := ds.(object.KeyStore)
	if !ok {
		return nil
	}
	if err := ks.GenCert(); err != nil {
		return err
	}
	log.Infof("%s: generated a self-signed certificate, for the key %s to install", ds.Path(), key)
	return nil
}

type (
	DataRecv struct {
		// Install is the list of files or directories to install in the data receiver.
		Install []string `json:"install"`

		// User is the default owner user of the installed items.
		User string `json:"user"`

		// Group is the default owner group of the installed items.
		Group string `json:"group"`

		// Perm is the default permission of the installed files.
		Perm *os.FileMode `json:"perm"`

		// DirPerm is the default permission of the installed directories.
		// If not set, DirPerm defaults to Perm with execution bit over read bits (e.g. 0640 => 0750).
		DirPerm *os.FileMode `json:"dirperm"`

		// Deprecated by Install
		Configs     []string `json:"configs"`
		Secrets     []string `json:"secrets"`
		Directories []string `json:"directories"`
		Signal      string   `json:"signal"`

		to receiver

		// report logs what an install leaves as it is, and why, for the
		// install asked by the user. A start installs quietly what has not
		// changed.
		report bool

		// sourceErrs are the lines of the last parse whose source the
		// grammar refuses, see sourceLineErr and fetchLineErr.
		sourceErrs []error

		// fetches are the lines of the last parse fetching a file from a
		// url, naming no datastore.
		fetches []fetchDefinition
	}

	// SigRoute is a relation between a signal number and the id of a resource supporting signaling
	SigRoute struct {
		Signum syscall.Signal
		RID    string
	}

	dirDefinition struct {
		Path     string
		Perm     os.FileMode
		User     string
		Group    string
		Required bool
	}

	receiver interface {
		Head() string
		Log() *plog.Logger
		StatusLog() resource.StatusLogger
		GetObject() any
	}

	signaler interface {
		SignalResource(context.Context, string, syscall.Signal) error
		Path() naming.Path
	}
)

var (
	//go:embed text
	fs embed.FS

	// defaultSecPerm is the default KVInstall.AccessControl.Perm for
	// secrets parseReference when driver perm is undefined.
	defaultSecPerm = os.FileMode(0600)

	// defaultPerm is the default KVInstall.AccessControl.Perm for
	// configs parseReference when driver perm is undefined.
	defaultPerm = os.FileMode(0644)

	// defaultSecDirPerm
	defaultSecDirPerm = os.FileMode(0700)

	// defaultSecPerm
	defaultDirPerm = os.FileMode(0755)
)

// Pop returns "a", "b c d" from "a b c d".
// This function is used in a loop to iterate all words of a line until Pop returns "", "".
func Pop(words []string) (string, []string) {
	if len(words) == 0 {
		return "", words
	}
	return words[0], words[1:]
}

func Keywords(prefix string) []*keywords.Keyword {
	return []*keywords.Keyword{
		{
			Attr:      prefix + "Install",
			Converter: converters.Shlex,
			Example: `
		/etc/ mode 0750 user 1000 group 1000
		/etc/ssl/ mode 0700 user 1000 group 1000
		/etc/ from test/cfg/haproxy key haproxy.cfg mode 0640 user 1000 group 1000 signal HUP:container#haproxy
		/etc/ssl/front.pem from ./sec/d key fullpem mode 0640 user 1000 group 1001 required
		/etc/ssl/front.chain from ./sec/d key certificate_chain required
		/etc/profile.d/ from ./sec/d key etc/profile.d/*
		/etc/ssl/certs/*.pem from ./sec/web-* key fullpem signal HUP:container#haproxy
		/init/nfs from ./cfg/{name} key init/nfs mode 0755 source https://raw.githubusercontent.com/opensvc/opensvc_templates/refs/heads/main/nfs/script
		/init/backup from ./cfg/{name} key init/backup mode 0755 source /tmp/scripts/backup.sh
		/run/secrets/db_password from ./sec/{name} key db_password source random
		/init/config.sh from ./cfg/{name} key init/config.sh mode 0755 source https://example.com/templates/config.sh template
		/web/html/index.html.gz required source https://github.com/opensvc/oc3-frontend/releases/latest/download/index.html.gz
		/data/`,
			Option:     "install",
			Group:      GroupInstall.ID,
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/install"),
			Validate:   ValidateInstall,
			KeySources: InstallKeySources,
		},
		{
			Attr:       prefix + "Configs",
			Converter:  converters.Shlex,
			Example:    "conf/mycnf:/etc/mysql/my.cnf:ro conf/sysctl:/etc/sysctl.d/01-db.conf",
			Deprecated: "v3.0.0-rc62",
			ReplacedBy: "install",
			Option:     "configs",
			Group:      GroupInstall.ID,
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/configs"),
		},
		{
			Attr:       prefix + "Secrets",
			Converter:  converters.Shlex,
			Default:    "",
			Example:    "cert/pem:server.pem cert/key:server.key",
			Deprecated: "v3.0.0-rc62",
			ReplacedBy: "install",
			Option:     "secrets",
			Group:      GroupInstall.ID,
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/secrets"),
			Types:      []string{"shm"},
		},
		{
			Attr:       prefix + "Directories",
			Converter:  converters.List,
			Default:    "",
			Example:    "a/b/c d /e",
			Deprecated: "v3.0.0-rc62",
			ReplacedBy: "install",
			Option:     "directories",
			Group:      GroupInstall.ID,
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/directories"),
		},
		{
			Attr:     prefix + "User",
			Example:  "1001",
			Option:   "user",
			Group:    GroupPermissions.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/user"),
		},
		{
			Attr:     prefix + "Group",
			Example:  "1001",
			Option:   "group",
			Group:    GroupPermissions.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/group"),
		},
		{
			Attr:        prefix + "Perm",
			Converter:   converters.FileMode,
			DefaultText: keywords.NewText(fs, "text/kw/perm.default"),
			Example:     "660",
			Option:      "perm",
			Group:       GroupPermissions.ID,
			Scopable:    true,
			Text:        keywords.NewText(fs, "text/kw/perm"),
		},
		{
			Attr:        prefix + "DirPerm",
			Converter:   converters.FileMode,
			DefaultText: keywords.NewText(fs, "text/kw/dirperm.default"),
			Example:     "750",
			Option:      "dirperm",
			Group:       GroupPermissions.ID,
			Scopable:    true,
			Text:        keywords.NewText(fs, "text/kw/dirperm"),
		},
		{
			Attr:       prefix + "Signal",
			Example:    "hup:container#1",
			Deprecated: "v3.0.0-rc62",
			ReplacedBy: "install",
			Option:     "signal",
			Group:      GroupInstall.ID,
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/signal"),
		},
	}
}

func (t *DataRecv) SetReceiver(to receiver) {
	t.to = to
}

func (t *DataRecv) RootDirPerm() *os.FileMode {
	if t.DirPerm != nil {
		return t.DirPerm
	} else if t.Perm != nil {
		perm := file.DirPermFromFilePerm(*t.Perm)
		return &perm
	} else {
		return nil
	}
}

// getDirPerm returns the driver dir perm value. When t.DirPerm is nil (when kw
// has no default value or unexpected value) the defaultDirPerm is returned.
func (t *DataRecv) getDirPerm() os.FileMode {
	if t.DirPerm != nil {
		return *t.DirPerm
	}
	if t.Perm != nil {
		return file.DirPermFromFilePerm(*t.Perm)
	}
	return defaultDirPerm
}

func (t *DataRecv) getPerm(kind naming.Kind) os.FileMode {
	if t.Perm == nil {
		switch kind {
		case naming.KindSec, naming.KindUsr:
			// A usr key is the password or the certificate private
			// key of a user, as secret as a sec key.
			return defaultSecPerm
		default:
			return defaultPerm
		}
	}
	return *t.Perm
}

func (t *DataRecv) getRefs() []string {
	refs := make([]string, 0)
	refs = append(refs, t.getRefsByKind(naming.KindSec)...)
	refs = append(refs, t.getRefsByKind(naming.KindCfg)...)
	return refs
}

func (t *DataRecv) getRefsByKind(kind naming.Kind) []string {
	refs := make([]string, 0)
	switch kind {
	case naming.KindSec:
		refs = append(refs, t.Secrets...)
	case naming.KindCfg:
		refs = append(refs, t.Configs...)
	}
	return refs
}

func (t *DataRecv) getMetadata() []object.KVInstall {
	head := t.to.Head()
	l := make([]object.KVInstall, 0)
	_, files := t.getInstallMetadata(head)
	l = append(l, files...)
	l = append(l, t.getMetadataByKind(head, naming.KindSec, naming.KindCfg)...)
	return l
}

// DatastoreList returns the datastores the resource installs from, each once,
// in the order the install lines and references name them first: several
// lines installing from the same datastore name it once.
func (t *DataRecv) DatastoreList(_ context.Context) naming.Paths {
	files := t.getMetadata()
	l := make(naming.Paths, 0, len(files))
	for _, f := range files {
		if !slices.Contains(l, f.FromStore) {
			l = append(l, f.FromStore)
		}
	}
	return l
}

func (t *DataRecv) getMetadataByKind(head string, kinds ...naming.Kind) []object.KVInstall {
	l := make([]object.KVInstall, 0)
	if head == "" {
		return l
	}
	for _, kind := range kinds {
		refs := t.getRefsByKind(kind)
		for _, ref := range refs {
			md := t.parseReference(ref, kind, head)
			if md.IsZero() {
				continue
			}
			l = append(l, md)
		}
	}
	return l
}

// HasMetadata returns true if the volume has a configs or secrets reference to
// <namespace>/<kind>/<name>[/<key>]
func (t *DataRecv) HasMetadata(path naming.Path, k string) bool {
	head := t.to.Head()
	_, installMetadata, patterns := t.getInstallLines(head)
	for _, md := range installMetadata {
		if md.FromStore != path {
			continue
		}
		if k == "" || md.FromPattern == k {
			return true
		}
	}
	// A datastore a pattern names, deleted, has no item, and its files
	// are to be removed.
	for _, l := range patterns {
		if !l.pattern.MatchPath(path) {
			continue
		}
		if k == "" || l.fromPattern == k {
			return true
		}
	}
	// The secrets keyword names the users too, usr/<name>.
	refKind := path.Kind
	if refKind == naming.KindUsr {
		refKind = naming.KindSec
	}
	for _, md := range t.getMetadataByKind(head, refKind) {
		if md.FromStore != path {
			continue
		}
		if k == "" || md.FromPattern == k {
			return true
		}
	}
	// A template reading the key at its last render is to be rendered
	// again.
	return readTemplateKeys(t.templateKeysFile()).readsFrom(path, k)
}

func (t *DataRecv) parseReference(s string, withKind naming.Kind, head string) object.KVInstall {
	path := t.to.GetObject().(object.Core).Path()
	if head == "" {
		return object.KVInstall{}
	}

	// s = "sec/s1/k[12]:/here/"
	l := strings.SplitN(s, ":", 2)
	if len(l) != 2 {
		return object.KVInstall{}
	}
	toPath := filepath.Join(head, l[1])
	// toPath = "/here"

	if strings.HasSuffix(l[1], "/") {
		// BEWARE: do not drop the trailing /, as it's the directory marker
		//         filepath.Join() drops it, so let's restore it.
		toPath = toPath + "/"
	}

	p, keyPattern, ok := referenceStore(l[0], withKind, path.Namespace)
	if !ok {
		return object.KVInstall{}
	}
	perm := t.getPerm(p.Kind)
	dirPerm := t.getDirPerm()
	return object.KVInstall{
		ToPath:      toPath, // /here
		ToHead:      head,
		FromPattern: keyPattern, // k[12]
		FromStore:   p,          // <volns>/sec/s1
		AccessControl: object.KVInstallAccessControl{
			User:         t.User,
			Group:        t.Group,
			Perm:         perm,
			DirUser:      t.User,
			DirGroup:     t.Group,
			DirPerm:      dirPerm,
			MakedirUser:  t.User,
			MakedirGroup: t.Group,
			MakedirPerm:  dirPerm,
		},
	}
}

// referenceStore returns the datastore and the key pattern the source of a
// configs or secrets reference names, "s1/k[12]" or "sec/s1/k[12]", of the
// namespace given: a reference of the configs keyword names a cfg, one of the
// secrets keyword a sec, or a usr of the system namespace when it says so.
func referenceStore(from string, withKind naming.Kind, namespace string) (naming.Path, string, bool) {
	from = strings.TrimLeft(from, "/")
	// from = "sec/s1/k[12]"

	kind := withKind

	switch {
	case strings.HasPrefix(from, "usr/"):
		// A user lives in the system namespace, where the daemon
		// authenticates it: usr/<name> is system/usr/<name>, a service
		// account whose share admits the namespace of the object.
		kind = naming.KindUsr
		from = from[4:]
		if withKind == naming.KindCfg {
			return naming.Path{}, "", false
		}
		namespace = naming.NsSys
	case strings.HasPrefix(from, "sec/"):
		kind = naming.KindSec
		from = from[4:]
		if withKind == naming.KindCfg {
			return naming.Path{}, "", false
		}
	case strings.HasPrefix(from, "cfg/"):
		kind = naming.KindCfg
		from = from[4:]
		if withKind == naming.KindSec {
			return naming.Path{}, "", false
		}
	}
	// kind = path.KindSec
	// from = s1/k[12]

	l := strings.SplitN(from, "/", 2)
	if len(l) != 2 {
		return naming.Path{}, "", false
	}
	p, err := naming.NewPath(namespace, kind, l[0])
	if err != nil {
		return naming.Path{}, "", false
	}
	return p, l[1], true
}

func (t *DataRecv) statusDirs(head string, dirs []dirDefinition) {
	var rootDirDone bool
	for _, dir := range dirs {
		if dir.Path == "/" {
			rootDirDone = true
		}
		t.statusDir(dir.Path, head, dir.Perm, dir.User, dir.Group)
	}

	if !rootDirDone {
		perm := t.RootDirPerm()
		if perm != nil {
			t.statusDir("/", head, *perm, t.User, t.Group)
		} else {
			t.statusRootOwner(head)
		}
	}
}

// statusRootOwner warns of a volume root not owned by the user or the group
// set, with neither dirperm nor perm set.
func (t *DataRecv) statusRootOwner(head string) {
	if head == "" {
		return
	}
	uid, gid, set, err := t.rootOwner()
	if err != nil || !set {
		return
	}
	tree, err := confined.Open(head)
	if err != nil {
		return
	}
	defer func() { _ = tree.Close() }()
	info, err := tree.Lstat(head)
	if err != nil {
		return
	}
	if currentUID, currentGID, differs := ownerDiffers(info, uid, gid); differs {
		t.to.StatusLog().Warn("%s owner is %d:%d instead of %s:%s", head, currentUID, currentGID, t.User, t.Group)
	}
}

func (t *DataRecv) Status() {
	path := t.to.GetObject().(object.Core).Path()
	head := t.to.Head()
	dirs, _, patterns := t.getInstallLines(head)
	t.statusDirs(head, dirs)
	t.statusFetches(head)
	for _, l := range patterns {
		if l.required && l.matched == 0 {
			t.to.StatusLog().Warn("no datastore matches %s: missing ...%s", l.pattern, l.dest)
		}
	}
	for _, md := range t.getMetadata() {
		if !md.FromStore.Exists() {
			t.to.StatusLog().Warn("store %s does not exist: missing key %s", md.FromStore, md.FromPattern)
			continue
		}
		dataStore, err := object.NewDataStore(md.FromStore, object.WithVolatile(true))
		if err != nil {
			t.to.StatusLog().Warn("store %s init error: %s", md.FromStore, err)
			continue
		}
		shares := dataStore.Shares()
		if !slices.Contains(shares, "*") && !slices.Contains(shares, path.Namespace) {
			path := strings.TrimPrefix(md.ToPath, md.ToHead)
			t.to.StatusLog().Warn("unauthorized install ...%s from %s key %s", path, md.FromStore, md.FromPattern)
			continue
		}
		matches, err := dataStore.MatchingKeys(md.FromPattern)
		if err != nil {
			t.to.StatusLog().Error("store %s keymatch %s: %s", md.FromStore, md.FromPattern, err)
			continue
		}
		if len(matches) == 0 {
			t.to.StatusLog().Warn("store %s has no keys matching %s", md.FromStore, md.FromPattern)
		}
	}
}

// InstallFromDatastore installs the keys of the datastore from, the refresh
// a write of it runs.
func (t *DataRecv) InstallFromDatastore(ctx context.Context, from object.DataStore) (bool, error) {
	if len(t.Install) == 0 {
		return false, nil
	}

	changed := false
	head := t.to.Head()
	path := t.to.GetObject().(object.Core).Path()
	dirs, files, patterns := t.getInstallLines(head)

	if len(dirs) == 0 && len(files) == 0 && len(patterns) == 0 {
		return false, nil
	}

	if head == "" {
		return false, fmt.Errorf("refuse to install in empty (ie /) head")
	}

	for _, dir := range dirs {
		if err := t.installDir(dir.Path, head, dir.Perm, dir.User, dir.Group); err != nil && dir.Required {
			return false, err
		}
	}

	signals := volsignal.New()
	installed := make([]string, 0)
	// The files written are recorded whatever ends the install, an error
	// of a required item included: what reads them is to read them again.
	defer func() { t.recordInstalled(installed) }()
	readKeys := readTemplateKeys(t.templateKeysFile())

	// A datastore deleted installs nothing more: the items of a line
	// naming it by a pattern are gone with it, and their files are removed
	// with the lines no longer configured.
	gone := !from.Path().Exists()
	// A refresh fetches nothing: the files of the lines fetching them stay
	// as they are.
	ids := t.fetchIDs()

	for _, md := range files {
		ids = append(ids, installLineID(md))
		store := from
		if md.FromStore == from.Path() && gone {
			continue
		}
		if md.FromStore != from.Path() {
			// A template of another datastore reading a key of
			// from renders again. The key changed is not known,
			// and a file rendered the same is left as it is.
			if md.Render == nil || !readKeys.reads(md.FromStore, from.Path(), "") {
				continue
			}
			if !md.FromStore.Exists() {
				continue
			}
			var err error
			if store, err = object.NewDataStore(md.FromStore, object.WithVolatile(true)); err != nil {
				t.to.Log().Warnf("store %s init error: %s", md.FromStore, err)
				continue
			}
		}
		if !md.FromStore.Exists() {
			err := fmt.Errorf("store %s does not exist: key %s data can not be installed in the volume", md.FromStore, md.FromPattern)
			if md.Required {
				return false, err
			} else {
				t.to.Log().Warnf("%s", err)
				continue
			}
		}
		shares := store.Shares()
		if !slices.Contains(shares, "*") && !slices.Contains(shares, path.Namespace) {
			path := strings.TrimPrefix(md.ToPath, md.ToHead)
			return false, fmt.Errorf("unauthorized install ...%s from %s key %s", path, md.FromStore, md.FromPattern)
		}
		// A refresh installs what the datastore holds: a key is seeded
		// from its source by the install of the resource, at its start,
		// provision or task run, and not by the write of another key.
		md.ToLog = t.to.Log()
		md.LogUnchanged = t.report
		md.Wrote = func(p string) { installed = appendNew(installed, p) }
		held := make([]string, 0)
		md.Holds = func(p string) { held = append(held, p) }
		// A file whose content did not change gives what reads it nothing
		// to reload: its signals are sent for a change only.
		fileChanged, err := store.InstallKeyTo(md)
		if err != nil && md.Required {
			return false, err
		}
		// The file of a key gone is removed, a change of the line too.
		if err == nil {
			if removed := t.pruneInstallLine(head, installLineID(md), held); len(removed) > 0 {
				installed = appendNew(installed, removed...)
				fileChanged = true
			}
		}
		if fileChanged {
			signals.Merge(md.Signals)
			changed = true
		}
	}

	if t.pruneStaleLines(head, ids, patterns, signals, &installed) {
		changed = true
	}

	t.SendSignals(ctx, signals)

	return changed, nil
}

func (t *DataRecv) install(ctx context.Context) (bool, error) {
	t.to.Log().Tracef("install: def: %s", t.Install)

	changed := false
	head := t.to.Head()
	t.to.Log().Tracef("install: head: %s", head)

	path := t.to.GetObject().(object.Core).Path()
	dirs, files, patterns := t.getInstallLines(head)
	if len(t.sourceErrs) > 0 {
		return false, errors.Join(t.sourceErrs...)
	}
	t.to.Log().Tracef("install: dirs: %s", dirs)
	t.to.Log().Tracef("install: files: %s", files)

	if head == "" {
		if len(dirs)+len(files)+len(t.fetches) == 0 {
			// ignore empty head when nothing to install
			// example: volume on pool loop
			t.to.Log().Tracef("install skipped (empty head)")
			return false, nil
		} else {
			return false, fmt.Errorf("refuse to install in empty (ie /) head")
		}
	}

	// rootDirDone tracks if `install` contains a / directory definition.
	// If not, apply the default user, group and mode to the / directory, with required=true.
	var rootDirDone bool

	for _, dir := range dirs {
		if dir.Path == "/" {
			rootDirDone = true
		}
		if err := t.installDir(dir.Path, head, dir.Perm, dir.User, dir.Group); err != nil && dir.Required {
			return false, err
		}
	}

	if !rootDirDone {
		if err := t.installRootDir("/", head, t.User, t.Group); err != nil {
			return false, err
		}
	}
	signals := volsignal.New()
	installed := make([]string, 0)
	// The files written are recorded whatever ends the install, an error
	// of a required item included: what reads them is to read them again.
	defer func() { t.recordInstalled(installed) }()

	// A line naming its datastores by a pattern has no item when none
	// matches, and nothing tells its install failed but this.
	for _, l := range patterns {
		if l.required && l.matched == 0 {
			return false, fmt.Errorf("install ...%s: no datastore matches %s", l.dest, l.pattern)
		}
	}

	// ids are the lines configured, whose files are kept: the files of a
	// line no longer configured are removed once they are all done.
	ids := make([]string, 0, len(files))

	for _, md := range files {
		ids = append(ids, installLineID(md))
		var dataStore object.DataStore
		var err error
		// A key generated is the provision's to write, on its leader node:
		// one missing is an error at every install, as a password made
		// here would differ from the one each other node makes, and from
		// the one what reads it already holds.
		if md.Source == keywords.SourceRandom && !object.HasDataStoreKey(md.FromStore, md.FromPattern) {
			return false, object.ErrRandomKeyMissing{Path: md.FromStore, Key: md.FromPattern}
		}
		// If datastore doesn't exist, try to create it if namespace matches
		if !md.FromStore.Exists() {
			var created bool
			dataStore, created, err = object.EnsureDataStore(md.FromStore, path.Namespace)
			if err != nil {
				err := fmt.Errorf("store %s does not exist: key %s data can not be installed in the volume: %w", md.FromStore, md.FromPattern, err)
				if md.Required {
					return false, err
				} else {
					t.to.Log().Warnf("%s", err)
					continue
				}
			}
			if created {
				t.to.Log().Infof("created datastore %s for seeding", md.FromStore)
				// A line naming a source seeds the key from it: a
				// certificate generated first would hold the key,
				// and the source would never be read.
				if md.Source == "" {
					if err := generateCertificate(dataStore, md.FromPattern, t.to.Log()); err != nil {
						t.to.Log().Warnf("%s: generate a self-signed certificate: %s", md.FromStore, err)
					}
				}
			}
		} else {
			dataStore, err = object.NewDataStore(md.FromStore)
			if err != nil {
				t.to.Log().Warnf("store %s init error: %s", md.FromStore, err)
				continue
			}
		}
		shares := dataStore.Shares()
		if !slices.Contains(shares, "*") && !slices.Contains(shares, path.Namespace) {
			path := strings.TrimPrefix(md.ToPath, md.ToHead)
			return false, fmt.Errorf("unauthorized install ...%s from %s key %s", path, md.FromStore, md.FromPattern)
		}
		// Seed the datastore key from source URI if provided and key
		// doesn't exist. A datastore of another namespace sharing its
		// keys lets the object read them, and is not seeded.
		if md.Source != "" && md.FromPattern != "" {
			if !dataStore.HasKey(md.FromPattern) {
				if err := object.SeedKey(ctx, dataStore, md.FromPattern, md.Source, t.to.Log(), path, t.rid()); err != nil {
					if md.Required {
						return false, fmt.Errorf("failed to seed key %s from source %s: %w", md.FromPattern, md.Source, err)
					} else {
						t.to.Log().Warnf("failed to seed key %s from source %s: %v", md.FromPattern, md.Source, err)
					}
				} else {
					t.to.Log().Infof("seeded key %s from source %s", md.FromPattern, md.Source)
				}
			}
		}
		md.ToLog = t.to.Log()
		md.LogUnchanged = t.report
		md.Wrote = func(p string) { installed = appendNew(installed, p) }
		held := make([]string, 0)
		md.Holds = func(p string) { held = append(held, p) }
		fileChanged, err := dataStore.InstallKeyTo(md)
		if err != nil && md.Required {
			return false, err
		}
		// The file of a key gone is removed, a change of the line too.
		if err == nil {
			if removed := t.pruneInstallLine(head, installLineID(md), held); len(removed) > 0 {
				installed = appendNew(installed, removed...)
				fileChanged = true
			}
		}
		if fileChanged {
			signals.Merge(md.Signals)
			changed = true
		}
	}

	for _, fd := range t.fetches {
		ids = append(ids, fd.lineID())
		fetched, err := t.installFetch(ctx, head, fd)
		if err != nil {
			if fd.Required {
				return false, err
			}
			t.to.Log().Warnf("%s", err)
			// The file of the url the line named before, the url
			// changed, stays until one of the new url replaces it.
			ids = append(ids, t.linesHolding(fd.Path)...)
			continue
		}
		t.pruneInstallLine(head, fd.lineID(), []string{fd.Path})
		if fetched {
			installed = appendNew(installed, fd.Path)
			signals.Merge(fd.Signals)
			changed = true
		}
	}

	if t.pruneStaleLines(head, ids, patterns, signals, &installed) {
		changed = true
	}

	t.SendSignals(ctx, signals)

	return changed, nil
}

// pruneStaleLines removes the files of the install lines recorded and no
// longer configured, adds them to installed, and the signals of the line of
// a pattern the item of a datastore gone is of to signals. It says whether
// it removed a file.
func (t *DataRecv) pruneStaleLines(head string, ids []string, patterns patternLines, signals *volsignal.T, installed *[]string) bool {
	removed := t.pruneInstallLines(head, ids)
	for _, id := range slices.Sorted(maps.Keys(removed)) {
		*installed = appendNew(*installed, removed[id]...)
		if l, ok := patterns.line(id); ok {
			signals.Merge(l.signals)
		}
	}
	return len(removed) > 0
}

func isSep(text []string, word string, i int) bool {
	if !strings.HasPrefix(word, "/") {
		return false
	}
	if i == 0 {
		return true
	}
	prevWord := text[i-1]
	switch prevWord {
	case "key", "source":
		return false
	}
	return true
}

func Split(text []string) [][]string {
	var line []string
	lines := make([][]string, 0)
	in := false
	for i, word := range text {
		if isSep(text, word, i) {
			if in {
				lines = append(lines, line)
				line = []string{word}
			} else {
				line = []string{word}
				in = true
			}
		} else {
			if in {
				line = append(line, word)
			} else {
				// ignore heading garbage
			}
		}
	}
	if len(line) >= 1 {
		lines = append(lines, line)
	}
	return lines
}

func (t *DataRecv) getInstallMetadata(head string) ([]dirDefinition, []object.KVInstall) {
	return t.parseInstall(head, t.to.GetObject().(object.Core).Path())
}

// getInstallLines returns what getInstallMetadata does, and the lines
// installing from the datastores of a pattern, whose items are among the
// files.
func (t *DataRecv) getInstallLines(head string) ([]dirDefinition, []object.KVInstall, patternLines) {
	return t.parseInstallLines(head, t.to.GetObject().(object.Core).Path())
}

// parseInstall reads the install keyword of the object at path, whose
// relative datastore paths are in its namespace.
func (t *DataRecv) parseInstall(head string, path naming.Path) ([]dirDefinition, []object.KVInstall) {
	dirs, files, _ := t.parseInstallLines(head, path)
	return dirs, files
}

// parseInstallLines reads the install keyword as parseInstall does, a line
// installing from the datastores of a pattern being an item per datastore
// matching, and returns these lines too.
func (t *DataRecv) parseInstallLines(head string, path naming.Path) ([]dirDefinition, []object.KVInstall, patternLines) {
	t.sourceErrs = nil
	t.fetches = nil
	files := make([]object.KVInstall, 0)
	dirs := make([]dirDefinition, 0)
	patterns := make(patternLines, 0)
	if head == "" {
		return dirs, files, patterns
	}

	// The mode is read as the perm keyword is, as chmod does: the leading
	// digit of a 4 digit mode sets the setuid, setgid and sticky bits,
	// which os.FileMode keeps apart from the permission bits.
	parseFileMode := func(s string) (*os.FileMode, error) {
		v, err := converters.FileMode.Convert(s)
		if err != nil {
			return nil, err
		}
		mode, _ := v.(*os.FileMode)
		return mode, nil
	}

	parseDir := func(line []string) {
		item := dirDefinition{
			User:  t.User,
			Group: t.Group,
			Perm:  t.getDirPerm(),
		}
		var word string

		word, line = Pop(line)
		item.Path = word

		for {
			word, line = Pop(line)
			if word == "" {
				break
			}
			switch word {
			case "user":
				word, line = Pop(line)
				item.User = word
			case "group":
				word, line = Pop(line)
				item.Group = word
			case "mode", "perm":
				word, line = Pop(line)
				perm, _ := parseFileMode(word)
				if perm != nil {
					item.Perm = *perm
				}
			case "required":
				item.Required = true
			}
		}
		dirs = append(dirs, item)
	}

	parseFile := func(line []string) {
		item := object.KVInstall{
			Required:    false,
			ToHead:      head,
			ToPath:      head,
			FromPattern: "",
			AccessControl: object.KVInstallAccessControl{
				User:         t.User,
				Group:        t.Group,
				MakedirUser:  t.User,
				MakedirGroup: t.Group,
				MakedirPerm:  t.getDirPerm(),
			},
			Signals: volsignal.New(),
		}

		var (
			word       string
			pattern    *naming.PathPattern
			isTemplate bool
		)

		word, line = Pop(line)
		dest := word

		// Set a default value for the "key" field.
		// e.g. the /a/b file default key is a/b
		item.FromPattern = strings.TrimLeft(word, "/")

		// Forge the fullpath of the file to install.
		toPath := func(dest string) string {
			s := filepath.Join(head, dest)
			if strings.HasSuffix(dest, "/") {
				s += "/"
			}
			return s
		}
		item.ToPath = toPath(dest)

		word, line = Pop(line)
		if word != "from" {
			return
		}

		word, line = Pop(line)
		var kind naming.Kind
		if naming.IsPathPattern(word) {
			p, err := parseStorePattern(word, path.Namespace)
			if err != nil || strings.Count(dest, "*") != 1 {
				return
			}
			pattern = &p
			kind = p.Kind
		} else {
			fromStore, err := naming.ParsePathRel(word, path.Namespace)
			if err != nil {
				return
			}
			item.FromStore = fromStore
			kind = fromStore.Kind
		}

		switch {
		case kind == naming.KindSec, kind == naming.KindCfg:
		case kind == naming.KindUsr && pattern == nil:
			// A service account, a user of the system namespace
			// whose share admits the namespace of the object, its
			// certificate opening the api to the object.
		default:
			return
		}
		// The perm keyword, as the configs and secrets keywords read it,
		// else the default of the kind of datastore.
		item.AccessControl.Perm = t.getPerm(kind)

		for {
			word, line = Pop(line)
			if word == "" {
				break
			}
			switch word {
			case "key":
				word, line = Pop(line)
				item.FromPattern = word
			case "user":
				word, line = Pop(line)
				item.AccessControl.User = word
			case "group":
				word, line = Pop(line)
				item.AccessControl.Group = word
			case "mode", "perm":
				word, line = Pop(line)
				perm, _ := parseFileMode(word)
				if perm != nil {
					item.AccessControl.Perm = *perm
				}
			case "required":
				item.Required = true
			case "signal":
				word, line = Pop(line)
				item.Signals.Parse(word)
			case "source":
				word, line = Pop(line)
				item.Source = word
			case "template":
				isTemplate = true
			}
		}

		if err := sourceLineErr(item, pattern); err != nil {
			t.sourceErrs = append(t.sourceErrs, err)
			return
		}

		if pattern == nil {
			if isTemplate {
				item.Render = t.renderer(item.FromStore)
			}
			files = append(files, item)
			return
		}

		// An item per datastore of the pattern, its file named after the
		// part of the datastore name the pattern matched.
		pl := patternLine{
			pattern:     *pattern,
			fromPattern: item.FromPattern,
			dest:        dest,
			required:    item.Required,
			signals:     item.Signals,
		}
		pl.id = pattern.String() + ":" + item.FromPattern + ":" + strings.TrimPrefix(item.ToPath, head)
		item.Line = pl.id
		for _, p := range storePaths(*pattern, path.Namespace) {
			match, _ := pattern.Match(p.Name)
			d, ok := expandDest(dest, match)
			if !ok {
				continue
			}
			it := item
			it.FromStore = p
			it.ToPath = toPath(d)
			if isTemplate {
				it.Render = t.renderer(p)
			}
			files = append(files, it)
			pl.matched++
		}
		patterns = append(patterns, pl)
	}

	// A line naming a datastore installs its keys, one naming a source and
	// no datastore fetches its file from the url, and any other is a
	// directory.
	for _, line := range Split(t.Install) {
		switch {
		case slices.Contains(line, "from"):
			parseFile(line)
		case isFetchLine(line):
			if fd, err := t.parseFetchLine(line); err != nil {
				t.sourceErrs = append(t.sourceErrs, err)
			} else {
				t.fetches = append(t.fetches, fd)
			}
		default:
			parseDir(line)
		}
	}
	return dirs, files, patterns
}

// sourceLineErr refuses a source on a line it can not seed a key of:
//
//   - a key pattern names no key to seed: it matches the keys a datastore
//     holds, and a key the source would make has no name until written.
//
//   - a generated key, "source random", in the datastores of a pattern: the
//     provision generates the keys it knows of, in the datastores that
//     match then, and a datastore made later would never have one, its
//     install failing at each start. Its key is added with the datastore.
//     An url or a file seeds, at each install, the datastores matching.
func sourceLineErr(item object.KVInstall, pattern *naming.PathPattern) error {
	switch {
	case item.Source == "":
		return nil
	case strings.ContainsAny(item.FromPattern, "*?["):
		return fmt.Errorf("install from %s key %s source %s: a source seeds a key named, not the keys of a pattern", item.FromStore, item.FromPattern, item.Source)
	case pattern != nil && item.Source == keywords.SourceRandom:
		return fmt.Errorf("install from %s key %s source random: a key generated is not seeded in the datastores of a pattern, add it with each datastore", pattern, item.FromPattern)
	default:
		return nil
	}
}

// InstallKeySources returns the keys the lines of an install value seed from
// a source, the value evaluated, its relative datastore paths being of the
// namespace given. A line installing from the datastores of a pattern seeds
// the key of each one matching, as its install does.
func InstallKeySources(value []string, namespace string) ([]keywords.KeySource, error) {
	t := &DataRecv{Install: value}
	_, files, _ := t.parseInstallLines("/", naming.Path{Namespace: namespace})
	if len(t.sourceErrs) > 0 {
		return nil, errors.Join(t.sourceErrs...)
	}
	l := make([]keywords.KeySource, 0)
	for _, md := range files {
		if md.Source == "" || md.FromPattern == "" {
			continue
		}
		l = append(l, keywords.KeySource{Path: md.FromStore, Key: md.FromPattern, Source: md.Source})
	}
	return l, nil
}

// RunInstall installs what the data receiver declares, as a start does, and
// logs what it leaves as it is too, and why: a directory in place, a file up
// to date, a key the store does not hold, a store that does not exist.
func (t *DataRecv) RunInstall(ctx context.Context) error {
	t.report = true
	defer func() { t.report = false }()
	return t.Do(ctx)
}

func (t *DataRecv) Do(ctx context.Context) error {
	changed := false

	if v, err := t.install(ctx); err != nil {
		return err
	} else {
		changed = v || changed
	}
	if err := t.installDirs(); err != nil {
		return err
	}
	if v, err := t.InstallDataByKind(naming.KindSec); err != nil {
		return err
	} else {
		changed = v || changed
	}
	if v, err := t.InstallDataByKind(naming.KindCfg); err != nil {
		return err
	} else {
		changed = v || changed
	}
	if changed {
		// Compat with old `signal` keyword.
		// Having signal=HUP:container#1,container#2 inside the `install`
		// keyword is now preferred.
		return t.OldSendSignals(ctx)
	}
	return nil
}

// appendNew appends to l the elements of add it does not hold.
func appendNew(l []string, add ...string) []string {
	for _, s := range add {
		if !slices.Contains(l, s) {
			l = append(l, s)
		}
	}
	return l
}

func (t *DataRecv) OldSendSignals(ctx context.Context) error {
	return t.SendSignals(ctx, volsignal.New(t.Signal))
}

func (t *DataRecv) SendSignals(ctx context.Context, signals *volsignal.T) error {
	if signals == nil {
		return nil
	}
	o, ok := t.to.GetObject().(signaler)
	if !ok {
		return fmt.Errorf("%s does not implement SignalResource()", o.Path())
	}
	for _, sd := range signals.Routes() {
		if err := o.SignalResource(ctx, sd.RID, sd.Signum); err != nil {
			return err
		}
		t.to.Log().Tracef("resource %s has been sent a signal %s", sd.RID, unix.SignalName(sd.Signum))
	}
	return nil
}

func (t *DataRecv) InstallDataByKind(kind naming.Kind) (bool, error) {
	var changed bool
	head := t.to.Head()
	path := t.to.GetObject().(object.Core).Path()
	installed := make([]string, 0)
	// The files written are recorded whatever ends the install, an error
	// of a required item included: what reads them is to read them again.
	defer func() { t.recordInstalled(installed) }()

	for _, md := range t.getMetadataByKind(head, kind) {
		if !md.FromStore.Exists() {
			t.to.Log().Warnf("store %s does not exist: key %s data can not be installed in the volume", md.FromStore, md.FromPattern)
			continue
		}
		dataStore, err := object.NewDataStore(md.FromStore, object.WithVolatile(true))
		if err != nil {
			t.to.Log().Warnf("store %s init error: %s", md.FromStore, err)
		}
		shares := dataStore.Shares()
		if !slices.Contains(shares, "*") && !slices.Contains(shares, path.Namespace) {
			path := strings.TrimPrefix(md.ToPath, md.ToHead)
			return false, fmt.Errorf("unauthorized install ...%s from %s key %s", path, md.FromStore, md.FromPattern)
		}
		md.ToLog = t.to.Log()
		md.LogUnchanged = t.report
		md.Wrote = func(p string) { installed = appendNew(installed, p) }
		fileChanged, err := dataStore.InstallKeyTo(md)
		if err != nil {
			return changed, err
		}
		changed = changed || fileChanged
	}
	return changed, nil
}

func (t *DataRecv) chmod(fs confined.FS, p string, mode *os.FileMode) error {
	if mode == nil {
		return nil
	}
	return fs.Chmod(p, *mode)
}

func (t *DataRecv) uid(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	if i, err := strconv.Atoi(s); err == nil {
		return i, nil
	} else if u, err := user.Lookup(s); err == nil {
		i, _ = strconv.Atoi(u.Uid)
		return i, nil
	}
	return 0, fmt.Errorf("user %s is not numeric and not resolved", s)
}

func (t *DataRecv) gid(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	if i, err := strconv.Atoi(s); err == nil {
		return i, nil
	} else if g, err := user.LookupGroup(s); err == nil {
		i, _ = strconv.Atoi(g.Gid)
		return i, nil
	}
	return 0, fmt.Errorf("group %s is not numeric and not resolved", s)
}

// chown changes the owner of p, never of what a link at p leads to.
func (t *DataRecv) chown(fs confined.FS, p string, usr, grp string, info os.FileInfo) error {
	uid, err := t.uid(usr)
	if err != nil {
		return err
	}
	gid, err := t.gid(grp)
	if err != nil {
		return err
	}
	if info != nil {
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			currentUID := int(stat.Uid)
			currentGID := int(stat.Gid)

			if uid != currentUID || gid != currentGID {
				t.to.Log().Infof("change %s owner from %d:%d to %d:%d", p, currentUID, currentGID, uid, gid)
				return fs.Lchown(p, uid, gid)
			} else {
				return nil
			}
		}
	}

	return fs.Lchown(p, uid, gid)
}

func (t *DataRecv) statusDir(path string, head string, perm os.FileMode, user, group string) {
	p := filepath.Join(head, path)
	if head == "" {
		return
	}
	uid, err := t.uid(user)
	if err != nil {
		return
	}
	gid, err := t.gid(group)
	if err != nil {
		return
	}

	tree, err := confined.Open(head)
	if err != nil {
		return
	}
	defer func() { _ = tree.Close() }()
	info, err := tree.Lstat(p)
	switch {
	case os.IsNotExist(err):
		t.to.StatusLog().Warn("%s does not exist", p)
	case err != nil:
		return
	default:
		if !info.IsDir() {
			t.to.StatusLog().Warn("%s is already occupied by a non-directory", p)
		}
		if info.Mode()&file.ModeBits != perm {
			t.to.StatusLog().Warn("%s permissions are %s instead of %s", p, info.Mode()&file.ModeBits, perm)
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			currentUID := int(stat.Uid)
			currentGID := int(stat.Gid)

			if uid != currentUID || gid != currentGID {
				t.to.StatusLog().Warn("%s owner are %d:%d instead of %d:%d", p, currentUID, currentGID, uid, gid)
			}
		}
	}
}

func (t *DataRecv) installRootDir(path string, head string, user, group string) error {
	perm := t.RootDirPerm()
	if perm == nil {
		// No mode to give the root: its owner, when the user or the
		// group is set, is given alone.
		return t.installRootOwner(head)
	}
	if err := t.installDir("/", head, *perm, t.User, t.Group); err != nil {
		return err
	}
	return nil
}

// rootOwner returns the uid and the gid the user and group keywords give
// the volume root, -1 for one not set, which a chown leaves as it is, and
// whether either is set.
func (t *DataRecv) rootOwner() (uid, gid int, set bool, err error) {
	uid, gid = -1, -1
	if t.User != "" {
		if uid, err = t.uid(t.User); err != nil {
			return
		}
	}
	if t.Group != "" {
		if gid, err = t.gid(t.Group); err != nil {
			return
		}
	}
	return uid, gid, t.User != "" || t.Group != "", nil
}

// ownerDiffers says the owner of info is not the uid and gid, -1 for one
// not checked.
func ownerDiffers(info os.FileInfo, uid, gid int) (currentUID, currentGID int, differs bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, -1, false
	}
	currentUID, currentGID = int(stat.Uid), int(stat.Gid)
	differs = (uid != -1 && uid != currentUID) || (gid != -1 && gid != currentGID)
	return
}

// installRootOwner gives the volume root the owner the user and group
// keywords set, with neither dirperm nor perm set: a container run as a user
// mounting the volume needs a root that user owns, the mode as it is.
func (t *DataRecv) installRootOwner(head string) error {
	uid, gid, set, err := t.rootOwner()
	if err != nil || !set {
		return err
	}
	tree, err := confined.Open(head)
	if err != nil {
		return err
	}
	defer func() { _ = tree.Close() }()
	info, err := tree.Lstat(head)
	if err != nil {
		return err
	}
	currentUID, currentGID, differs := ownerDiffers(info, uid, gid)
	if !differs {
		return nil
	}
	t.to.Log().Infof("change %s owner from %d:%d to %s:%s", head, currentUID, currentGID, t.User, t.Group)
	return tree.Lchown(head, uid, gid)
}

// installDir makes a directory of the head, and gives it its owner and
// permissions.
//
// It stays in the head: the containers mounting the volume write there too,
// and a link they plant must not lead a mkdir, a chmod or a chown of the
// agent onto a directory of the node. A link where the directory goes is not
// a directory, and is refused as one.
func (t *DataRecv) installDir(path string, head string, perm os.FileMode, user, group string) error {
	if head == "" {
		return fmt.Errorf("refuse to install dir %s in /", path)
	}
	tree, err := confined.Open(head)
	if err != nil {
		return err
	}
	defer func() { _ = tree.Close() }()
	p := filepath.Join(head, path)
	info, err := tree.Lstat(p)
	switch {
	case os.IsNotExist(err):
		t.to.Log().Infof("install directory %s with owner %s:%s and perm %s", p, user, group, perm)
		// Every missing directory on the way gets the configured mode, special
		// bits included, and owner: not the last one only.
		if err := confined.MkdirAllEach(tree, p, perm, func(dir string) error {
			if err := t.chmod(tree, dir, &perm); err != nil {
				return err
			}
			return t.chown(tree, dir, user, group, nil)
		}); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if !info.IsDir() {
			return fmt.Errorf("directory path %s is already occupied by a non-directory", p)
		}
		if t.report && info.Mode()&file.ModeBits == perm {
			t.to.Log().Infof("%s directory is in place", p)
		}
		if info.Mode()&file.ModeBits != perm {
			t.to.Log().Infof("change directory %s permissions from %s to %s", p, info.Mode()&file.ModeBits, perm)
			if err := t.chmod(tree, p, &perm); err != nil {
				return err
			}
		}
		if err := t.chown(tree, p, user, group, info); err != nil {
			return err
		}
	}
	return nil
}

func (t *DataRecv) installDirs() error {
	if len(t.Directories) == 0 {
		return nil
	}
	head := t.to.Head()
	if head == "" {
		return fmt.Errorf("refuse to install dirs in empty (ie /) head")
	}
	dirPerm := t.getDirPerm()
	for _, dir := range t.Directories {
		if err := t.installDir(dir, head, dirPerm, t.User, t.Group); err != nil {
			return err
		}
	}
	return nil
}

// specialBits are the mode bits that make a file run as its owner or its
// group, rather than as whoever runs it.
const specialBits = 0o6000

// ModeHasSpecialBits reports whether a perm or dirperm value asks for the
// setuid or the setgid bit.
//
// A file installed in a volume with one of them, owned by an account of the
// node, runs as that account for whoever executes it: on the node, where the
// volume is mounted, or in a container mounting the volume.
func ModeHasSpecialBits(s string) bool {
	mode, err := converters.FileMode.Convert(s)
	if err != nil {
		return false
	}
	m, ok := mode.(*os.FileMode)
	if !ok || m == nil {
		return false
	}
	return *m&(os.ModeSetuid|os.ModeSetgid) != 0
}

// TextHasSpecialMode reports whether an install text asks for the setuid or
// the setgid bit on one of the files or directories it installs.
//
// Such a mode is not applied today: the mode word is read as permission bits
// alone. It is refused anyway, so a mode that would be applied once the
// grammar honours the bits is not one a user holding no root grant has
// already written.
func TextHasSpecialMode(s string) bool {
	text, _ := shlex.Split(s, true)
	for _, line := range Split(text) {
		var word string
		words := line
		for {
			word, words = Pop(words)
			if word == "" {
				break
			}
			if word != "mode" && word != "perm" {
				continue
			}
			word, words = Pop(words)
			if mode, err := strconv.ParseUint(word, 8, 32); err == nil && mode&specialBits != 0 {
				return true
			}
		}
	}
	return false
}

// TextHasLocalSource reports whether an install text names a source the server
// reads locally, as opposed to one it fetches over http or generates.
//
// It lives here, next to the grammar it parses, so the rbac policy that refuses
// a local source to a user holding no root grant does not have to reimplement
// that grammar and drift from it.
func TextHasLocalSource(s string) bool {
	text, _ := shlex.Split(s, true)
	for _, line := range Split(text) {
		if lineHasLocalSource(line) {
			return true
		}
	}
	return false
}

// lineHasLocalSource reports whether one install line names a local source.
func lineHasLocalSource(words []string) bool {
	var word string
	for {
		word, words = Pop(words)
		if word == "" {
			break
		}
		switch word {
		case "source":
			word, words = Pop(words)
			if IsLocalSource(word) {
				return true
			}
		}
	}
	return false
}

// IsLocalSource reports whether a source is read from the node: any source
// but "random", which is generated, and an http or https url, fetched.
//
// It is the test the seeding runs to choose between a generation, a fetch
// and a local read, so a source it reads locally, as "http:///etc/x" with no
// host, is never taken for a fetch here, and /dev/urandom is a path.
func IsLocalSource(s string) bool {
	return s != keywords.SourceRandom && !uri.IsValidHttp(s)
}

// rid returns the resource id of the resource the data is installed for.
func (t *DataRecv) rid() string {
	if r, ok := t.to.(interface{ RID() string }); ok {
		return r.RID()
	}
	return ""
}
