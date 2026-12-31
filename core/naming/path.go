package naming

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/danwakefield/fnmatch"

	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/xmap"
)

type (
	// Path represents an opensvc object path-like identifier. Ex: ns1/svc/svc1
	Path struct {
		// Name is the name part of the path
		Name string
		// Namespace is the namespace part of the path
		Namespace string
		// Kind is the kind part of the path
		Kind Kind
	}

	// Paths is a list of object paths.
	Paths []Path

	// M is a map indexed by path string representation.
	M map[string]interface{}

	// Metadata is the parsed representation of a path, used by api handlers to ease dumb clients access to individual path fields.
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		Kind      Kind   `json:"kind"`
	}
)

const (
	// Separator is the character separating a path's namespace, kind and name
	Separator = "/"
)

const (
	NsRoot = "root"
	NsSys  = "system"
)

var (
	Cluster = Path{Name: "cluster", Namespace: NsRoot, Kind: KindCcfg}
	SecCa   = Path{Name: "ca", Namespace: NsSys, Kind: KindSec}
	SecCert = Path{Name: "cert", Namespace: NsSys, Kind: KindSec}
	SecHb   = Path{Name: "hb", Namespace: NsSys, Kind: KindSec}

	// ErrInvalid is raised when the path allocator can not return a path
	// because one of the path element is not valid.
	ErrInvalid = errors.New("invalid path")

	// forbiddenNames are the names no object takes: the kinds of v2, and
	// node, which name command trees of their own, as om sec and om
	// node. The kinds added since are not: an object named after one of
	// them, as prod/svc/registry, existed before the kind, and is named by
	// its path, om registry being the command tree of the kind.
	forbiddenNames = []string{
		string(KindSvc),
		string(KindVol),
		string(KindCfg),
		string(KindSec),
		string(KindUsr),
		string(KindCcfg),
		string(KindNscfg),
		"node",
	}
)

// NewPath allocates a new path type from its elements
func NewPath(namespace string, kind Kind, name string) (Path, error) {
	return NewPathFromStrings(namespace, kind.String(), name)
}

func NewPathFromStrings(namespace, kind, name string) (Path, error) {
	var path Path

	// letter casing checks
	if name != strings.ToLower(name) {
		return path, fmt.Errorf("%w: uppercase letters are not allowed in path name: %s", ErrInvalid, name)
	}
	if namespace != strings.ToLower(namespace) {
		return path, fmt.Errorf("%w: uppercase letters are not allowed in path namespace: %s", ErrInvalid, namespace)
	}

	// apply defaults
	if kind == "" {
		kind = "svc"
	}
	if namespace == "" {
		namespace = NsRoot
	}

	k := ParseKind(kind)
	switch k {
	case KindInvalid:
		return path, fmt.Errorf("%w: invalid kind %s", ErrInvalid, kind)
	case KindNscfg:
		name = "namespace"
	case KindSvc:
		if namespace == NsRoot && name == "namespace" {
			return path, fmt.Errorf("%w: the 'namespace' svc name is reserved in the root ns", ErrInvalid)
		}
	}

	if name == "" {
		return path, fmt.Errorf("%w: name is empty", ErrInvalid)
	}
	validatedName := strings.TrimLeft(name, "0123456789.") // trim the slice number from the validated name
	if !hostname.IsValid(validatedName) {
		return path, fmt.Errorf("%w: invalid name %s (rfc952)", ErrInvalid, name)
	}
	if !hostname.IsValid(namespace) {
		return path, fmt.Errorf("%w: invalid namespace %s (rfc952)", ErrInvalid, namespace)
	}
	for _, reserved := range forbiddenNames {
		if reserved == name {
			return path, fmt.Errorf("%w: reserved name '%s'", ErrInvalid, name)
		}
	}
	path.Namespace = namespace
	path.Name = name
	path.Kind = k
	return path, nil
}

// ScalerSliceIndex returns the <i> int from a scaler slice name like <i>.<scalerName>
// Return -1 if not a scaler slice.
func (t Path) ScalerSliceIndex() int {
	l := strings.SplitN(t.Name, ".", 2)
	if len(l) != 2 {
		return -1
	}
	if i, err := strconv.Atoi(l[0]); err != nil {
		return -1
	} else {
		return i
	}
}

func (t Path) FQN() string {
	var s string
	if t.Kind == KindInvalid {
		return ""
	}
	if t.Namespace == "" {
		s += NsRoot + Separator
	} else {
		s += t.Namespace + Separator
	}
	s += t.Kind.String() + Separator
	return s + t.Name
}

// NamespaceConfigPath returns the path of the configuration of a namespace.
func NamespaceConfigPath(namespace string) Path {
	return Path{Namespace: namespace, Kind: KindNscfg, Name: "namespace"}
}

func (t Path) String() string {
	var s string
	if t.Kind == KindInvalid {
		return ""
	}
	if t.Kind == KindNscfg {
		if t.Namespace == NsRoot {
			return Separator
		} else {
			return t.Namespace + Separator
		}
	}
	if t.Namespace != "" && t.Namespace != NsRoot {
		s += t.Namespace + Separator
	}
	if (t.Kind != KindSvc && t.Kind != KindCcfg) || s != "" {
		s += t.Kind.String() + Separator
	}
	return s + t.Name
}

func (t Path) Equal(o Path) bool {
	if t.Namespace != o.Namespace || t.Kind != o.Kind || t.Name != o.Name {
		return false
	}
	return true
}

// ToMetadata returns the parsed representation of the path
func (t Path) ToMetadata() *Metadata {
	return &Metadata{
		Name:      t.Name,
		Namespace: t.Namespace,
		Kind:      t.Kind,
	}
}

func (t Path) ModTime() (time.Time, error) {
	info, err := os.Stat(t.ConfigFile())
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

func (t Path) IsZero() bool {
	return t.Name == "" && t.Namespace == "" && t.Kind == KindInvalid
}

// ParsePaths returns a new naming.Paths from a []string path list.
func ParsePaths(l ...string) (Paths, error) {
	var errs error
	paths := make(Paths, 0)
	for _, s := range l {
		if p, err := ParsePath(s); err != nil {
			errs = errors.Join(errs, err)
		} else {
			paths = append(paths, p)
		}
	}
	return paths, errs
}

// ParsePath returns a new path struct from a path string representation
func ParsePath(s string) (Path, error) {
	namespace, kind, name := splitPath(s)
	return NewPathFromStrings(namespace, kind, name)
}

func ParsePathRel(s, ns string) (Path, error) {
	namespace, kind, name := splitPath(s)
	if namespace == "." {
		namespace = ns
	}
	return NewPathFromStrings(namespace, kind, name)
}

// ParsePathOf returns the path s names for an object of the namespace ns:
// a name alone is a svc of ns, as is a path of the "." namespace.
func ParsePathOf(s, ns string) (Path, error) {
	if !strings.Contains(s, Separator) {
		s = "." + Separator + "svc" + Separator + s
	}
	return ParsePathRel(s, ns)
}

// ParseRef returns the path of the object of kind a keyword referencing that
// kind names for an object of the namespace ns. A name alone is the one the
// cluster offers, system/<kind>/<name>, as it named a section of the cluster
// configuration before the kind; <namespace>//<name> is one of the
// namespace, the kind implied, .//<name> one of ns, and ./<kind>/<name> and
// <namespace>/<kind>/<name> are the same written as paths.
//
// The object selectors mix kinds, so a name alone there is still a svc of
// the root namespace: only a keyword fixing the kind defaults to system.
func ParseRef(s string, kind Kind, ns string) (Path, error) {
	if !strings.Contains(s, Separator) {
		return NewPath(NsSys, kind, s)
	}
	if namespace, name, ok := CutKindRef(s); ok {
		if namespace == "." {
			namespace = ns
		}
		return NewPath(namespace, kind, name)
	}
	p, err := ParsePathRel(s, ns)
	if err != nil {
		return p, err
	}
	if p.Kind != kind {
		return p, fmt.Errorf("%s is no %s, as <name>, <namespace>//<name> or <namespace>/%s/<name>", s, kind, kind)
	}
	return p, nil
}

// KindRefSeparator separates the namespace and the name of an object whose
// kind is implied, as by a keyword or a command of the kind: test//tar1 is
// the store tar1 of the namespace test for a store keyword. No path holds
// it, no element of a path being empty.
const KindRefSeparator = Separator + Separator

// CutKindRef returns the namespace and the name of s written
// <namespace>//<name>, false when it is not.
func CutKindRef(s string) (namespace, name string, ok bool) {
	namespace, name, ok = strings.Cut(s, KindRefSeparator)
	if !ok || namespace == "" || name == "" || strings.Contains(name, Separator) || strings.Contains(namespace, Separator) {
		return "", "", false
	}
	return namespace, name, true
}

// KindRef returns the name a keyword names the object at p by, its kind
// implied: its name alone in the system namespace, <namespace>//<name> in
// another.
func KindRef(p Path) string {
	if p.Namespace == NsSys {
		return p.Name
	}
	return p.Namespace + KindRefSeparator + p.Name
}

// KindRefOf returns the name a keyword names the object at the path s by,
// as KindRef says, false for a value naming no object path, as a name alone,
// which a path would read as a svc of the root namespace, or a network
// address. The root namespace is named, root//corp, the path form
// registry/corp being no name of a registry.
func KindRefOf(s string) (string, bool) {
	if !strings.Contains(s, Separator) {
		return "", false
	}
	p, err := ParsePath(s)
	if err != nil || p.Kind == KindNscfg {
		return "", false
	}
	return KindRef(p), true
}

// IsOfferedBySystem says a name alone of an object of the kind, in a
// keyword or a command of the kind, is the one of the system namespace,
// which the cluster offers its namespaces.
func (t Kind) IsOfferedBySystem() bool {
	switch t {
	case KindArray, KindNetwork, KindPool, KindRegistry, KindStore, KindSwitch, KindUsr:
		return true
	}
	return false
}

func splitPath(s string) (namespace, kind, name string) {
	l := strings.Split(s, Separator)
	switch len(l) {
	case 3:
		namespace = l[0]
		kind = l[1]
		name = l[2]
	case 2:
		switch l[1] {
		case "": // ex: ns1/
			namespace = l[0]
			kind = "nscfg"
			name = "namespace"
		default: // ex: cfg/c1
			namespace = NsRoot
			kind = l[0]
			name = l[1]
		}
	case 1:
		switch l[0] {
		case "cluster":
			namespace = NsRoot
			kind = "ccfg"
			name = l[0]
		default:
			namespace = NsRoot
			kind = "svc"
			name = l[0]
		}
	}
	return
}

// MarshalText implements the json interface
func (t Path) MarshalText() ([]byte, error) {
	return []byte(t.String()), nil
}

// UnmarshalText implements the json interface
func (t *Path) UnmarshalText(b []byte) error {
	s := string(b)
	if p, err := ParsePath(s); err != nil {
		return err
	} else {
		*t = p
		return nil
	}
}

// Match returns true if the object matches the pattern, using a fnmatch
// matching algorithm with a few special cases to mask the root namespace
// tricks and the svc object kind as default.
//
// Trick:
// The 'f*' pattern matches all svc objects in the root namespace.
// The '*' pattern matches all svc objects in all namespaces.
func (t Path) Match(pattern string) bool {
	if pattern == "**" {
		return true
	}
	if pattern == "*" {
		return t.Kind == KindSvc
	}
	l := strings.Split(pattern, "/")
	f := 0
	if strings.Contains(pattern, "**") {
		s := t.FQN()
		if fnmatch.Match(pattern, s, f) {
			return true
		}
		return false
	}
	switch len(l) {
	case 1:
		s := t.FQN()
		if fnmatch.Match(NsRoot+"/svc/"+pattern, s, f) {
			return true
		}
	case 2:
		s := t.FQN()
		if fnmatch.Match(NsRoot+"/"+pattern, s, f) {
			return true
		}
	case 3:
		s := t.FQN()
		if fnmatch.Match(pattern, s, f) {
			return true
		}
	}
	return false
}

// MatchPatterns says whether the object path p, as a record of an exec or an
// orchestration names it, matches one of the comma-separated path patterns,
// each matched as Path.Match does. A path no longer parsed, as the one of an
// object of a removed kind, matches a pattern equal to it.
//
// The records outlive their objects: the patterns are matched against their
// paths, not expanded against the objects of the cluster.
func MatchPatterns(patterns, p string) bool {
	if patterns == "" {
		return true
	}
	path, err := ParsePath(p)
	for _, pattern := range strings.Split(patterns, ",") {
		if pattern == p {
			return true
		}
		if err == nil && path.Match(pattern) {
			return true
		}
	}
	return false
}

// Path implements the Pather interface
func (t Path) Path() Path {
	return t
}

func (t Paths) String() string {
	l := make([]string, len(t))
	for i, p := range t {
		l[i] = p.String()
	}
	return strings.Join(l, ",")
}

func (t Paths) Existing() Paths {
	l := make(Paths, 0)
	for _, p := range t {
		if p.Exists() {
			l = append(l, p)
		}
	}
	return l
}

func (t Paths) Filter(pattern string) Paths {
	l := make(Paths, 0)
	for _, p := range t {
		if p.Match(pattern) {
			l = append(l, p)
		}
	}
	return l
}

// StrMap converts Paths into a map indexed by path string representation.
// This format is useful for fast Has(string) bool functions.
func (t Paths) StrMap() M {
	m := make(M)
	for _, p := range t {
		m[p.String()] = nil
		m[p.FQN()] = nil
	}
	return m
}

// StrSlice converts Paths into a string slice.
// This format is useful to prepare api handlers parameters.
func (t Paths) StrSlice() []string {
	l := make([]string, len(t))
	for i, p := range t {
		l[i] = p.String()
	}
	return l
}

// Namespaces return the list of unique namespaces in Paths
func (t Paths) Namespaces() []string {
	m := make(map[string]interface{})
	for _, p := range t {
		m[p.Namespace] = nil
	}
	return xmap.Keys(m)
}

func (t M) HasPath(path Path) bool {
	_, ok := t[path.String()]
	return ok
}

func (t M) Has(s string) bool {
	_, ok := t[s]
	return ok
}

func (t Paths) Merge(other Paths) Paths {
	m := make(map[Path]interface{})
	l := make(Paths, 0)
	for _, p := range t {
		m[p] = nil
		l = append(l, p)
	}
	for _, p := range other {
		if _, ok := m[p]; !ok {
			l = append(l, p)
		}
	}
	return l
}

// VarDir returns the directory on the local filesystem where the object
// variable persistent data is stored as files.
func (t Path) VarDir() string {
	var s string
	if t.IsZero() {
		return filepath.Join(rawconfig.Paths.Var, "node")
	}
	switch t.Namespace {
	case "", NsRoot:
		s = filepath.Join(rawconfig.Paths.Var, t.Kind.String(), t.Name)
	default:
		if t.Kind == KindNscfg {
			s = filepath.Join(rawconfig.Paths.VarNs, t.FQN())
		} else {

			s = filepath.Join(rawconfig.Paths.VarNs, t.String())
		}
	}
	return s
}

// TmpDir returns the directory on the local filesystem where the object
// stores its temporary files.
func (t Path) TmpDir() string {
	var s string
	switch {
	case t.Namespace != "" && t.Namespace != NsRoot:
		s = fmt.Sprintf("%s/%s/%s", rawconfig.Paths.TmpNs, t.Namespace, t.Kind)
	case t.Kind == KindSvc, t.Kind == KindCcfg:
		s = fmt.Sprintf("%s", rawconfig.Paths.Tmp)
	default:
		s = fmt.Sprintf("%s/%s", rawconfig.Paths.Tmp, t.Kind)
	}
	return filepath.FromSlash(s)
}

// LogDir returns the directory on the local filesystem where the object
// stores its temporary files.
func (t Path) LogDir() string {
	var s string
	switch {
	case t.Namespace != "", t.Namespace != NsRoot:
		s = fmt.Sprintf("%s/%s/%s", rawconfig.Paths.LogNs, t.Namespace, t.Kind)
	case t.Kind == KindSvc, t.Kind == KindCcfg:
		s = fmt.Sprintf("%s", rawconfig.Paths.Log)
	default:
		s = fmt.Sprintf("%s/%s", rawconfig.Paths.Log, t.Kind)
	}
	return filepath.FromSlash(s)
}

// LogFile returns the object log file path on the local filesystem.
func (t Path) LogFile() string {
	return filepath.Join(t.LogDir(), t.Name+".log")
}

// FrozenFile returns the path of the flag file blocking orchestrations and resource restart.
func (t Path) FrozenFile() string {
	return filepath.Join(t.VarDir(), "frozen")
}

// StoppedFile returns the path of the flag file saying the instance was
// stopped on purpose, so the daemon does not start it back on its own.
//
// This is a flag file, and not a monitor state, because the decision has to
// survive a daemon restart and a reboot: a node that comes back up must not
// start what an operator asked to be down.
func (t Path) StoppedFile() string {
	return filepath.Join(t.VarDir(), "stopped")
}

// Initd returns a path-private directory that can contain app scripts.
func (t Path) Initd() string {
	p := t.ConfigFile()
	return filepath.Join(filepath.Dir(p), t.Name+".d")
}

// ConfigFile returns the object configuration file path on the local filesystem.
func (t Path) ConfigFile() string {
	s := t.String()
	if s == "" {
		return ""
	}
	switch t.Kind {
	case KindCcfg:
		s = fmt.Sprintf("%s/cluster.conf", rawconfig.Paths.Etc)
	case KindNscfg:
		if t.Namespace == "" || t.Namespace == NsRoot {
			s = fmt.Sprintf("%s/namespace.conf", rawconfig.Paths.Etc)
		} else {
			s = fmt.Sprintf("%s/%s/namespace.conf", rawconfig.Paths.EtcNs, t.Namespace)
		}
	default:
		if t.Namespace == "" || t.Namespace == NsRoot {
			s = fmt.Sprintf("%s/%s.conf", rawconfig.Paths.Etc, s)
		} else {
			s = fmt.Sprintf("%s/%s.conf", rawconfig.Paths.EtcNs, s)
		}
	}
	return filepath.FromSlash(s)
}

// Exists returns true if the object configuration file exists.
func (t Path) Exists() bool {
	return file.Exists(t.ConfigFile())
}

// InstalledPaths returns a list of every object path with a locally installed configuration file.
func InstalledPaths() (Paths, error) {
	l := make(Paths, 0)
	matches := make([]string, 0)
	patterns := []string{
		fmt.Sprintf("%s/*.conf", rawconfig.Paths.Etc),       // root svc
		fmt.Sprintf("%s/*/*.conf", rawconfig.Paths.Etc),     // root other-kind
		fmt.Sprintf("%s/*/*.conf", rawconfig.Paths.EtcNs),   // namespaces nscfg
		fmt.Sprintf("%s/*/*/*.conf", rawconfig.Paths.EtcNs), // namespaces other-kind
	}
	for _, pattern := range patterns {
		m, err := filepath.Glob(pattern)
		if err != nil {
			return l, err
		}
		matches = append(matches, m...)
	}

	envNamespace := env.Namespace()
	envKind := ParseKind(env.Kind())

	for _, ps := range matches {
		p, err := ConfigFilePath(ps)
		if err != nil {
			// A file of the configuration directory no object owns,
			// as node.conf. It used to be listed, twice, as the zero
			// path, which a selector matching all, as "**", selected,
			// and no object of no kind could be made of.
			continue
		}
		if envKind != KindInvalid && envKind != p.Kind {
			continue
		}
		if envNamespace != "" && envNamespace != p.Namespace {
			continue
		}
		l = append(l, p)
	}
	return l, nil
}

// ConfigFilePath return the object path owning the config file pass as
// argument.
//
// e.g.
// * /etc/opensvc/namespace.conf => path.T{Namespace: "root", Kind: KindNscfg, Name: "namespace"}
// * /etc/opensvc/sec/namespace.conf => path.T{Namespace: "root", Kind: KindSec, Name: "namespace"}
// * /etc/opensvc/namespaces/test/namespace.conf => path.T{Namespace: "test", Kind: KindNscfg, Name: "namespace"}
// * /etc/opensvc/namespaces/test/svc/namespace.conf => path.T{Namespace: "test", Kind: KindSvc, Name: "namespace"}
func ConfigFilePath(filename string) (Path, error) {
	svcName := strings.TrimPrefix(filename, rawconfig.Paths.Etc+"/")
	if svcName == "namespace.conf" {
		return Path{
			Namespace: NsRoot, Kind: KindNscfg, Name: "namespace"}, nil
	}
	if svcName == "cluster.conf" {
		return Path{Namespace: NsRoot, Kind: KindCcfg, Name: "cluster"}, nil
	}
	svcName = strings.TrimPrefix(svcName, "namespaces/")
	svcName = strings.TrimSuffix(svcName, ".conf")
	elements := strings.Split(svcName, "/")
	if len(elements) == 2 && elements[1] == "namespace" {
		if ParseKind(elements[0]) == KindInvalid {
			// ns1/namespace => ns1/
			svcName = strings.TrimSuffix(svcName, "namespace")
		}
	}
	if len(svcName) == 0 {
		return Path{}, fmt.Errorf("skipped null filename")
	}
	return ParsePath(svcName)
}
