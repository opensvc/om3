package storeplakar

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kballard/go-shellquote"
	"gopkg.in/yaml.v3"

	"github.com/opensvc/om3/v3/core/backup"
	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/executable"
)

const (
	dirPerm = 0700
)

type (
	// dirs are the private directories of the store on this node: the
	// plakar configuration (stores.yml) and the credential files under the
	// run directory, a memory filesystem commands are not run from, the
	// cache, the ssh command of a sftp store and the packages under var.
	dirs struct {
		config, cache, bin, data string
	}
)

// schemeRE matches the scheme opening a url, as plakar names its backends.
var schemeRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)

// name returns the section declaring the store, without its prefix.
func (t *T) name() string {
	return strings.TrimPrefix(t.Key("").Section, backup.SectionPrefix)
}

// validName refuses a store name that is not one path element of its own:
// the name makes a directory of the private directories of the store, which
// a separator or a parent directory would move elsewhere on the node.
func validName(s string) error {
	switch {
	case s == "", s == ".", s == "..", strings.ContainsAny(s, "/\\\x00"):
		return fmt.Errorf("invalid store name %q: a store is named with one path element", s)
	}
	return nil
}

// dirs returns the directories of the store: node/<name> for a store of the
// cluster configuration, sec/<namespace>/<sec>/<name> for a store of a sec,
// and object/<namespace>/<name> for a store object, so two stores of the
// same name never share their configuration and cache.
// The data directory, where plakar finds its plugins, is the one plakar
// installs them in for the user om runs as: shared by the stores, so the
// backends an operator installed, as sftp or s3, are the stores' too.
func (t *T) dirs() (dirs, error) {
	name := t.name()
	if err := validName(name); err != nil {
		return dirs{}, err
	}
	rel := filepath.Join("node", name)
	switch owner := t.Owner(); {
	case owner.Kind == naming.KindStore:
		rel = filepath.Join("object", owner.Namespace, owner.Name)
	case !owner.IsZero():
		rel = filepath.Join("sec", owner.Namespace, owner.Name, name)
	}
	return dirs{
		config: filepath.Join(rawconfig.Paths.Run, "store", "plakar", rel),
		cache:  filepath.Join(rawconfig.Paths.Var, "plakar", rel, "cache"),
		bin:    filepath.Join(rawconfig.Paths.Var, "plakar", rel, "bin"),
		data:   dataDir(),
	}, nil
}

// location returns the store location plakar understands, a local path
// becoming a fs:// url, and the directory of a store of the node, empty for
// a remote store.
//
// A url is an absolute path, a fs:// url of one, or the <scheme>:// url of a
// location plakar reaches by itself. Anything else is refused: plakar reads
// a relative path from its working directory, the one of the daemon or of
// the command, a directory of the node no keyword named.
func (t *T) location() (string, string, error) {
	s := t.Get("url")
	switch {
	case s == "":
		return "", "", fmt.Errorf("no url")
	case filepath.IsAbs(s):
		dir := filepath.Clean(s)
		return "fs://" + dir, dir, nil
	case strings.HasPrefix(s, "fs://"):
		dir := strings.TrimPrefix(s, "fs://")
		if !filepath.IsAbs(dir) {
			return "", "", fmt.Errorf("url %q is not an absolute path", s)
		}
		dir = filepath.Clean(dir)
		return "fs://" + dir, dir, nil
	case schemeRE.MatchString(s):
		return s, "", nil
	default:
		return "", "", fmt.Errorf("url %q is neither an absolute path nor a <scheme>:// url", s)
	}
}

// IsLocal says whether the store is a directory of the node. A url the
// driver refuses is reported local: the answer guards the stores of a sec,
// which are never a directory of the node, and Localer has no error to say
// the url cannot be judged, so the guard refuses what it cannot tell remote.
func (t *T) IsLocal() bool {
	_, dir, err := t.location()
	return err != nil || dir != ""
}

// keyMeta returns the key the option designates, written from <datastore>
// key <key>: a secret is never written in the section. A relative datastore
// of a store declared in a sec is of its namespace, "from ." naming the sec
// itself.
func (t *T) keyMeta(option string) (datarecv.KeyMeta, error) {
	s := t.Get(option)
	if s == "" {
		return datarecv.KeyMeta{}, fmt.Errorf("no %s: set it to from <sec> key <key>", option)
	}
	var km datarecv.KeyMeta
	var err error
	if owner := t.Owner(); !owner.IsZero() {
		km, err = datarecv.ParseKeyMetaRelSelf(s, owner)
	} else {
		km, err = datarecv.ParseKeyMetaRel(s, naming.NsSys)
	}
	if err != nil {
		return datarecv.KeyMeta{}, fmt.Errorf("%s: %w: write it from <sec> key <key>", option, err)
	}
	return km, nil
}

// decodeKey returns the content of the key. The key of a store declared in
// a sec, or of a store object of a namespace, is read as the object reading
// the store, whose namespace the datastore must share with. The key of a
// store of the cluster configuration, or of the system namespace, is read
// as root.
func (t *T) decodeKey(option string, km datarecv.KeyMeta) ([]byte, error) {
	var b []byte
	var err error
	if !t.RootKeys() {
		km.From = t.Reader()
		b, err = km.Decode()
	} else {
		b, err = km.RootDecode()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", option, err)
	}
	return b, nil
}

// checkOneLine refuses a secret plakar cannot read as one line, the one
// passphrase_cmd prints or the value of an option of stores.yml: empty, or
// holding a line break other than a trailing newline. The error never holds
// the secret.
func checkOneLine(option string, b []byte) error {
	b = bytes.TrimSuffix(b, []byte("\n"))
	switch {
	case len(b) == 0:
		return fmt.Errorf("%s: the key is empty", option)
	case bytes.ContainsAny(b, "\r\n"):
		return fmt.Errorf("%s: the key holds a line break: plakar reads one line", option)
	}
	return nil
}

// passphraseCmd is the command plakar runs through /bin/sh to read the
// passphrase: om printing the key, so the passphrase goes through a pipe
// only. The key name follows a --, so a key named as a flag is read as a
// name.
func passphraseCmd(km datarecv.KeyMeta) (string, error) {
	om, err := executable.Path()
	if err != nil {
		return "", err
	}
	return shellquote.Join(om, km.Path.String(), "key", "decode", "--", km.Key), nil
}

// storesYML is what plakar store add writes for one store, its
// passphrase_cmd and the options of its credentials.
func (t *T) storesYML(location string, options map[string]string) ([]byte, error) {
	km, err := t.keyMeta("passphrase")
	if err != nil {
		return nil, err
	}
	cmd, err := passphraseCmd(km)
	if err != nil {
		return nil, err
	}
	entry := map[string]string{
		"location":       location,
		"passphrase_cmd": cmd,
	}
	for k, v := range options {
		entry[k] = v
	}
	return yaml.Marshal(struct {
		Version string                       `yaml:"version"`
		Stores  map[string]map[string]string `yaml:"stores"`
	}{
		Version: "v1.0.0",
		Stores:  map[string]map[string]string{strings.TrimPrefix(alias, "@"): entry},
	})
}

// securityCheckMarker is the file of the cache directory of a store saying
// its plakar has its security check disabled. It lives beside the record
// plakar keeps of it, in the cache, so a cache removed takes both away and
// the check is disabled again, where a marker kept elsewhere would outlive
// the record and leave plakar checking its releases feed.
const securityCheckMarker = "om3.security-check-disabled"

// disableSecurityCheck has plakar stop checking its releases feed for
// security updates, which it does once a day by default from each of its
// configurations, as each store has its own: a node must not call out to the
// plakar site when it backs up. plakar records it in its cache directory,
// so it runs once per store and cache, as securityCheckMarker records. Replaced by
// the tests faking plakar.
var disableSecurityCheck = runDisableSecurityCheck

func runDisableSecurityCheck(d dirs) error {
	p := getPath("plakar")
	if p == "" {
		return errPlakarNotInstalled
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := command.New(
		command.WithName(p),
		command.WithArgs([]string{"-configdir", d.config, "-cachedir", d.cache, "-datadir", d.data, "-disable-security-check"}),
		command.WithContext(ctx),
		command.WithBufferedStdout(),
		command.WithBufferedStderr(),
	)
	if err := cmd.Run(); err != nil {
		return cmdError("-disable-security-check", cmd, err)
	}
	return nil
}

// warmUp has plakar do, in a call whose output is not the one of a store,
// what it does on the first call finding its cache directory not ready, and
// prints on its standard output: the packages of the data directory unpacked
// into the cache, a line per file, and its welcome. The call after a package
// was installed or upgraded, the cache removed or plakar upgraded would
// otherwise print them before a listing, which is then not read, or before
// the content of a member, which would be restored with them.
//
// plakar alone knows when it has to: no record of the driver, of the
// packages or of the cache, would follow every reason it has. So the call is
// made once per driver, a command or an action, before its first call:
// plakar version, which opens no store and derives no key, a few hundredths
// of a second against the second of each call opening the store. A call
// found printing these lines is not one to run again: a stream is read
// once, and the content of a member is not told from them.
//
// The version it prints, after these lines, is the one the driver is held
// to: see checkVersion. A plakar refused is an errUnsupportedPlakar.
//
// Replaced by the tests faking plakar.
var warmUp = runWarmUp

func runWarmUp(t *T, d dirs) error {
	p := getPath("plakar")
	if p == "" {
		return errPlakarNotInstalled
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := command.New(
		command.WithName(p),
		command.WithArgs([]string{"-configdir", d.config, "-cachedir", d.cache, "-datadir", d.data, "version"}),
		command.WithContext(ctx),
		command.WithEnv(t.env(d)),
		command.WithBufferedStdout(),
		command.WithBufferedStderr(),
	)
	if err := cmd.Run(); err != nil {
		return cmdError("version", cmd, err)
	}
	if err := notRunError("version", cmd); err != nil {
		return err
	}
	return checkVersion(cmd.Stdout())
}

const (
	// The plakar releases the driver supports are the ones of the
	// supportedMajor.supportedMinor line, from its supportedPatch.
	//
	// The driver reads what plakar prints for people, as the lines of
	// plakar ls -uuid -tags and the messages of rm and maintenance, and
	// writes its command lines and its stores.yml: all recorded with plakar
	// 1.1.8, the oldest release tested. The 1.1.9 release candidates leave
	// these as they are. plakar 1.2 parses its command lines with another
	// library and prints the tags of a listing through a filter, so its
	// releases are refused until the driver is tested with them: a
	// listing not read as expected is a run not found, or not deleted.
	supportedMajor = 1
	supportedMinor = 1
	supportedPatch = 8
)

var (
	// errUnsupportedPlakar is the refusal of the plakar of the node, of a
	// release the driver was not tested with.
	errUnsupportedPlakar = errors.New("unsupported plakar")

	// versionRE matches the line plakar version prints, as plakar/v1.1.8
	// or plakar/v1.2.0-beta.1.
	versionRE = regexp.MustCompile(`^plakar/v?(\d+)\.(\d+)\.(\d+)([-+].*)?$`)
)

// supportedVersions names the releases checkVersion accepts in its errors.
func supportedVersions() string {
	return fmt.Sprintf("the driver supports plakar >= %d.%d.%d and < %d.%d.0", supportedMajor, supportedMinor, supportedPatch, supportedMajor, supportedMinor+1)
}

// checkVersion reads the version of plakar in what plakar version printed,
// and refuses a release out of the ones the driver supports, or an output
// naming none, with an errUnsupportedPlakar: a call of a store would
// otherwise fail on the first output it does not read, with a line of a
// listing for only explanation.
//
// The version is the last line of the output naming one: on a cache not
// ready, plakar prints its welcome and a line per file of the packages it
// unpacks before it.
//
// A pre-release is of the line of its numbers, so 1.1.9-rc.2 is accepted and
// 1.2.0-beta.1 refused, where an ordering of versions would have the latter
// before 1.2.0. A pre-release of the oldest release supported is older than
// it, and refused.
func checkVersion(out []byte) error {
	var found []string
	last := ""
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		last = line
		if m := versionRE.FindStringSubmatch(line); m != nil {
			found = m
		}
	}
	if found == nil {
		if len(last) > 80 {
			last = last[:80] + "..."
		}
		return fmt.Errorf("%w: plakar version prints no plakar/v<major>.<minor>.<patch> line, its output ending with %q: %s", errUnsupportedPlakar, last, supportedVersions())
	}
	version := strings.TrimPrefix(found[0], "plakar/")
	// A number too long to convert is of no release supported.
	major, err1 := strconv.Atoi(found[1])
	minor, err2 := strconv.Atoi(found[2])
	patch, err3 := strconv.Atoi(found[3])
	if err1 == nil && err2 == nil && err3 == nil && major == supportedMajor && minor == supportedMinor {
		preRelease := strings.HasPrefix(found[4], "-")
		if patch > supportedPatch || (patch == supportedPatch && !preRelease) {
			return nil
		}
	}
	return fmt.Errorf("%w version %s: %s", errUnsupportedPlakar, version, supportedVersions())
}

// warm runs warmUp before the first plakar call of the driver. A plakar it
// refuses fails this call and the next ones of the driver, without another
// plakar version: the plakar of a node does not change under a command or an
// action. Another failure is logged and tried again by the next call: the
// call it precedes says what is wrong with plakar better than its version
// does.
func (t *T) warm(d dirs) error {
	t.warmMu.Lock()
	defer t.warmMu.Unlock()
	if t.warmed {
		return t.unsupported
	}
	if err := warmUp(t, d); errors.Is(err, errUnsupportedPlakar) {
		t.unsupported = err
	} else if err != nil {
		t.Log().Warnf("warm the cache of plakar up: %s", err)
		return nil
	}
	t.warmed = true
	return t.unsupported
}

// writeFile writes b as the file name of dir, in place once complete.
func writeFile(dir, name string, b []byte) error {
	return writeFileMode(dir, name, b, filePerm)
}

// writeFileMode writes b as the file name of dir, with the mode perm, in
// place once complete. The file is made readable by its owner only, and
// given its mode before it has its name.
func writeFileMode(dir, name string, b []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// mkdirPrivate makes path 0700 whatever the umask, and whether it existed
// or not: MkdirAll applies the umask and leaves an existing directory as is.
// dataDir returns the data directory of plakar, replaced by the tests.
var dataDir = defaultDataDir

// defaultDataDir returns the directory plakar pkg add installs the plugins
// in for the user om runs as, read from the home of that user rather than
// from the environment: the daemon, run by systemd, may have no HOME, and
// the commands and the daemon must find the same plugins. XDG_DATA_HOME is
// not read for the same reason. A user with no home uses a directory of
// the agent.
func defaultDataDir() string {
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return filepath.Join(u.HomeDir, ".local", "share", "plakar")
	}
	return filepath.Join(rawconfig.Paths.Var, "plakar", "data")
}

func mkdirPrivate(path string) error {
	if err := os.MkdirAll(path, dirPerm); err != nil {
		return err
	}
	return os.Chmod(path, dirPerm)
}

// prepare makes the node ready to call plakar on the store: the private
// directories and the plakar configuration, written when missing or stale.
// SetConfig has no error path, so every call runs it first. It returns the
// directory of a store of the node, empty for a remote store.
//
// The passphrase is decoded and checked, then dropped: plakar reads it
// through passphrase_cmd. The credentials of a remote location are decoded
// into the options of stores.yml and the files of the configuration
// directory, and a location missing the ones of its scheme is refused here,
// before any plakar call.
//
// plakar empties stores.yml when it misses sources.yml or destinations.yml
// of its configuration directory, so the three are written.
//
// The first call of the driver has plakar ready its cache, and tell its
// version, a release the driver does not support being refused here too:
// see warmUp.
func (t *T) prepare() (string, error) {
	return t.configure(false)
}

// configure is prepare, writing stores.yml again when rewrite is set, even
// when it holds what it should: plakar said it could not resolve the store.
//
// A store refused, its url, its passphrase or its credentials, keeps none of
// the credentials it had on the node: a key unset or deleted from its sec
// does not stay in its directory until the store is valid again.
func (t *T) configure(rewrite bool) (string, error) {
	d, err := t.dirs()
	if err != nil {
		return "", err
	}
	refuse := func(err error) (string, error) {
		if ferr := forget(d); ferr != nil {
			t.Log().Warnf("remove the credentials of the store refused: %s", ferr)
		}
		return "", err
	}
	location, dir, err := t.location()
	if err != nil {
		return refuse(err)
	}
	km, err := t.keyMeta("passphrase")
	if err != nil {
		return refuse(err)
	}
	passphrase, err := t.decodeKey("passphrase", km)
	if err != nil {
		return refuse(err)
	}
	if err := checkOneLine("passphrase", passphrase); err != nil {
		return refuse(err)
	}
	creds, err := t.credentials(location, d)
	if err != nil {
		return refuse(err)
	}
	stores, err := t.storesYML(location, creds.options)
	if err != nil {
		return "", err
	}
	for _, path := range []string{d.config, d.cache} {
		if err := mkdirPrivate(path); err != nil {
			return "", err
		}
	}
	// The data directory is the user's: made when missing, its mode left
	// as the operator set it.
	if err := os.MkdirAll(d.data, dirPerm); err != nil {
		return "", err
	}
	if err := creds.install(d); err != nil {
		return "", err
	}
	for name, b := range map[string][]byte{
		"stores.yml":       stores,
		"sources.yml":      []byte("version: v1.0.0\nsources: {}\n"),
		"destinations.yml": []byte("version: v1.0.0\ndestinations: {}\n"),
	} {
		if upToDate(filepath.Join(d.config, name), b, filePerm) && !(rewrite && name == "stores.yml") {
			continue
		}
		if err := writeFile(d.config, name, b); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(filepath.Join(d.cache, securityCheckMarker)); errors.Is(err, os.ErrNotExist) {
		if err := disableSecurityCheck(d); err != nil {
			t.Log().Warnf("disable the security check of plakar: %s", err)
		} else if err := writeFile(d.cache, securityCheckMarker, nil); err != nil {
			t.Log().Warnf("record the security check of plakar disabled: %s", err)
		}
	}
	if err := t.warm(d); err != nil {
		return "", err
	}
	return dir, nil
}

// open prepares the node for a call reading the store, or deleting from it,
// and tells whether there is a store to call: a store of the node missing
// or empty holds no run, and is not created to say so. A status on a node
// whose shared mount is not mounted would otherwise create a new store in
// the mount point. A remote store is for plakar to find: a read of a
// location holding none fails with what plakar says, and creates nothing.
func (t *T) open() (bool, error) {
	dir, err := t.prepare()
	if err != nil {
		return false, err
	}
	if dir == "" {
		return true, nil
	}
	return storeExists(dir)
}

// ensure prepares the node for a call writing a member of a run, and
// creates the store when it is a local path not created yet: only such a
// write makes a store. A remote store is created by the write plakar
// answers there is none to, see create.
func (t *T) ensure(ctx context.Context) error {
	dir, err := t.prepare()
	if err != nil {
		return err
	}
	if dir == "" {
		return nil
	}
	if v, err := storeExists(dir); err != nil || v {
		return err
	}
	return t.create(ctx, dir)
}

// storeExists tells whether a local store directory exists and holds
// something: an empty or missing directory is a store to create.
func storeExists(path string) (bool, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(entries) > 0, nil
}
