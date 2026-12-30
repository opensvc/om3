package object

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/anmitsu/go-shlex"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	// Migration is what a configuration has to become for om to run what it
	// describes, as the keyword changes a configuration update takes.
	//
	// It is expressed that way so that it lands through the path every other
	// configuration write takes: the same validation, the same policy, the
	// same claim on a pool.
	Migration struct {
		Sets    []keyop.T
		Unsets  []key.T
		Deletes []string

		// Notes is what changed, in the words of whoever has to read the
		// configuration afterwards, one line per change.
		Notes []string

		// Refusals is what a rule recognized and could not write, with the
		// reason. A configuration keeps what nothing can migrate for it.
		Refusals []string

		// Waiting is what a rule would change once every node runs an agent
		// reading the result, in the words of whoever has to upgrade them.
		Waiting []string

		// Compat is the level of the configurations the agent of every
		// node has to read for the changes to be written, 0 for any.
		Compat uint64

		// maxCompat is the highest level the rules may ask, 0 for any.
		maxCompat uint64

		// cluster is the cluster configuration a node configuration is
		// migrated beside, which om reads with it, merged: nil when it is
		// not known, or when the configuration migrated is the cluster
		// one.
		cluster *xconfig.T
	}

	// MigrationRule is one change of shape a configuration written for an
	// older agent takes.
	MigrationRule struct {
		// Doc says what the rule rewrites, in the words of the help of the
		// command applying it: one paragraph, wrapped where it is shown.
		Doc string

		apply func(cfg *xconfig.T, m *Migration)
	}

	// MigrationRules is the rules a kind of configuration is migrated by,
	// in the order they apply.
	MigrationRules []MigrationRule
)

// ObjectMigrationRules is the rules the configuration of an object is
// migrated by.
var ObjectMigrationRules = MigrationRules{
	{
		Doc: "A filesystem that made the volume it mounts, its vg and size keywords set, " +
			"becomes a disk.lv resource and a filesystem resting on it. " +
			"A size written as a share of a volume group becomes arithmetic on what om reports of that group, " +
			"where the group is a resource of the object, and is kept as it is where it is not.",
		apply: migrateFilesystemVolumes,
	},
	{
		Doc: "The size and the mode options of the mnt_opt of a tmpfs become its size and mode keywords, " +
			"the size being what a resize records. " +
			"The tmpfs of a volume is sized {DEFAULT.size}, the size the volume is claimed with. " +
			"A size written as a share of the memory is kept in mnt_opt: om cannot say how big it is.",
		apply: migrateTmpfsMountOptions,
	},
	{
		Doc: "The secrets_environment and configs_environment keywords become lines of the environment keyword, " +
			"and the create_secrets_environment and create_configs_environment of a lxc container lines of its " +
			"create_environment: NAME=sec1/key becomes NAME from ./sec/sec1 key key, " +
			"and sec1/pattern becomes * from ./sec/sec1 key pattern, the variables named after the keys.",
		apply: migrateEnvironmentKeywords,
	},
	{
		Doc: "The presnap_trigger and postsnap_trigger keywords are removed: " +
			"om runs no hook around the snapshots the sync resources take, as with sync.zfs " +
			"or sync.rsync with snap set.",
		apply: migrateSnapTriggers,
	},
	{
		Doc: "The delay_snap tag of a sync.rsync, sync.zfs or sync.btrfs resource becomes its delay_snap keyword, set to true, " +
			"and is removed from its tags: the resource takes its snapshot just before its own transfer, " +
			"rather than with the other sync resources of the action, before the first transfer.",
		apply: migrateDelaySnapTag,
	},
	{
		Doc: "The registry_creds of a container or a task is reported and kept: it still works, and " +
			"a registry object per server of the config.json of its sec, named with the registry keyword, replaces it. " +
			"Creating those objects, with their username and password, is a decision the rule leaves to the administrator.",
		apply: reportRegistryCreds,
	},
	{
		Doc: "A task setting no log keyword is given log = true, the default of v2: " +
			"the outputs of its runs are logged, and so are its scheduled runs. " +
			"om defaults log to false, so a task meant to run quiet sets log = false. " +
			"A task is left alone when the DEFAULT section sets log, the value its tasks read.",
		apply: migrateTaskLog,
	},
	{
		Doc: "The drpnode keyword of v2, which om does not read, is written first in drpnodes, " +
			"moved there when drpnodes lists it already: the collector reads the first of the drpnodes as the drpnode. " +
			"A drpnode set for a node is reported and kept: drpnodes reads the node the scope gives it.",
		apply: migrateDRPNode,
	},
	{
		Doc: "A sync resource of type symsrdfs becomes a disk one, the group of the other array replications: " +
			"sync#1 becomes disk#1, or the first free name when the object has a disk#1, and so do the references to it and the requirements naming it. " +
			"Its status is n/a, which the requirements naming it accept too. " +
			"Its max_delay is removed, which nothing reads. " +
			"The commands run with --rid sync#1, the triggers included, have to be changed by hand: they may be for another object. " +
			"The rule waits for every node to run an agent knowing the disk driver: until then, the sync one does the same.",
		apply: migrateSymsrdfs,
	},
}

// migrateDRPNode writes the drpnode of v2 first in drpnodes, moved there
// when the drp nodes list it already: the collector is posted the first of
// the drp nodes as the drp node, as v2 posted its drpnode. om reads no
// drpnode: kept, it would only be reported as unknown, and its node would no
// longer be a drp node. The order of the drp nodes changes nothing else om
// does.
func migrateDRPNode(cfg *xconfig.T, m *Migration) {
	for _, option := range cfg.Keys("DEFAULT") {
		base, scope := cutScope(option)
		if base != "drpnode" {
			continue
		}
		k := key.New("DEFAULT", option)
		if scope != "" {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s is kept: om reads no drpnode, set drpnodes@%s with the node first", k, scope))
			continue
		}
		m.Unsets = append(m.Unsets, k)
		node := strings.TrimSpace(rawValue(cfg, k))
		drpnodesKey := key.New("DEFAULT", "drpnodes")
		drpnodes := strings.Fields(rawValue(cfg, drpnodesKey))
		switch {
		case node == "":
			m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: it names no node", k))
		case len(drpnodes) > 0 && drpnodes[0] == node:
			m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: %s lists %s first already", k, drpnodesKey, node))
		default:
			others := slices.DeleteFunc(drpnodes, func(s string) bool { return s == node })
			value := strings.Join(append([]string{node}, others...), " ")
			m.Sets = append(m.Sets, set("DEFAULT", "drpnodes", value))
			m.Notes = append(m.Notes, fmt.Sprintf("%s becomes %s = %s", k, drpnodesKey, value))
		}
	}
}

// reportRegistryCreds reports the containers and the tasks pulling with the
// config.json of a sec, which a registry object describes: its server, its
// username and its password key. A config.json may hold several servers, and
// the objects hold credentials: the rule writes none, and says what to make.
func reportRegistryCreds(cfg *xconfig.T, m *Migration) {
	for _, section := range cfg.SectionStrings() {
		group, _, _ := strings.Cut(section, "#")
		if group != "container" && group != "task" {
			continue
		}
		for _, option := range cfg.Keys(section) {
			if base, _ := cutScope(option); base != "registry_creds" {
				continue
			}
			k := key.New(section, option)
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s = %s is kept: a registry object replaces it, "+
				"om ./registry/<name> create --kw server=<host:port> --kw username=<user>, its password key added, "+
				"then %s.registry = ./registry/<name> set and %s unset", k, rawValue(cfg, k), section, k))
		}
	}
}

// delaySnapTypes are the sync drivers reading the delay_snap keyword, the
// ones v2 read the delay_snap tag of: an unset type is the rsync one.
var delaySnapTypes = []string{"", "rsync", "zfs", "btrfs"}

// migrateDelaySnapTag turns the delay_snap tag v2 read on a sync.rsync,
// sync.zfs or sync.btrfs resource into the delay_snap keyword om reads, for
// the scope the tags were written for, and removes it from the tags, unset
// when it was the only one. A sync resource of another type keeps the tag,
// which v2 did not read on it, and has no such keyword.
func migrateDelaySnapTag(cfg *xconfig.T, m *Migration) {
	for _, section := range cfg.SectionStrings() {
		if !strings.HasPrefix(section, "sync#") {
			continue
		}
		if !slices.Contains(delaySnapTypes, cfg.Get(key.T{Section: section, Option: "type"})) {
			continue
		}
		for _, option := range cfg.Keys(section) {
			base, scope := cutScope(option)
			if base != "tags" {
				continue
			}
			k := key.New(section, option)
			tags := strings.Fields(cfg.Get(k))
			if !slices.Contains(tags, "delay_snap") {
				continue
			}
			kept := slices.DeleteFunc(tags, func(s string) bool { return s == "delay_snap" })
			delaySnap := "delay_snap"
			if scope != "" {
				delaySnap += "@" + scope
			}
			m.Sets = append(m.Sets, set(section, delaySnap, "true"))
			if len(kept) == 0 {
				m.Unsets = append(m.Unsets, k)
			} else {
				m.Sets = append(m.Sets, set(section, option, strings.Join(kept, " ")))
			}
			m.Notes = append(m.Notes, fmt.Sprintf("%s: the delay_snap tag becomes %s = true", section, delaySnap))
		}
	}
}

// removedSnapTriggers are the keywords of the commands v2 ran before and
// after the snapshots of the sync resources of an object. om runs no hook
// around them.
var removedSnapTriggers = []string{"presnap_trigger", "postsnap_trigger"}

// migrateSnapTriggers removes the presnap_trigger and postsnap_trigger
// keywords, in any section and for any scope, saying no hook runs around the
// snapshots anymore: kept, they would only be reported as unknown keywords.
func migrateSnapTriggers(cfg *xconfig.T, m *Migration) {
	for _, section := range cfg.SectionStrings() {
		for _, option := range cfg.Keys(section) {
			if base, _ := cutScope(option); slices.Contains(removedSnapTriggers, base) {
				k := key.New(section, option)
				m.Unsets = append(m.Unsets, k)
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: om runs no hook around the snapshots of the sync resources", k))
			}
		}
	}
}

// environmentKeywords are the keywords of the variables read from the keys of
// a datastore, by the keyword the environment lines of which they become, and
// the kind of datastore they read, in the order the variables were set.
var environmentKeywords = []struct {
	target  string
	sources []environmentSource
}{
	{"environment", []environmentSource{{"configs_environment", naming.KindCfg}, {"secrets_environment", naming.KindSec}}},
	// The lxc driver set the secrets before the configs.
	{"create_environment", []environmentSource{{"create_secrets_environment", naming.KindSec}, {"create_configs_environment", naming.KindCfg}}},
}

type environmentSource struct {
	option string
	kind   naming.Kind
}

// migrateEnvironmentKeywords writes the variables the secrets_environment and
// configs_environment keywords read as lines of the environment keyword, which
// says where each is read from: one keyword for every variable, the sec or the
// cfg named by its path. The lines follow the ones the keyword had, in the
// order the driver set the variables, the last of a name winning.
//
// A keyword written for a node or a group of nodes replaces the one of every
// node there, for each of the three: the environment of a scope is written
// whole, from what each keyword says for it as the configuration resolves it,
// its own value, else the one of its group of nodes, else the one of every
// node, so a node keeps the variables it had.
func migrateEnvironmentKeywords(cfg *xconfig.T, m *Migration) {
	for _, section := range cfg.SectionStrings() {
		for _, kw := range environmentKeywords {
			migrateEnvironmentKeyword(cfg, m, section, kw.target, kw.sources)
		}
	}
}

func migrateEnvironmentKeyword(cfg *xconfig.T, m *Migration, section, target string, sources []environmentSource) {
	options := map[string]bool{target: true}
	for _, src := range sources {
		options[src.option] = true
	}
	// The scopes any of the keywords is written for, every node first.
	scopes := []string{""}
	present := false
	for _, option := range cfg.Keys(section) {
		base, scope := cutScope(option)
		if !options[base] {
			continue
		}
		if base != target {
			present = true
		}
		if scope != "" && !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	if !present {
		return
	}
	// The value of a keyword for a scope, as the configuration resolves it:
	// its own, else for a node the one of a group of nodes it is in, else
	// the one of every node.
	groups := []struct {
		scope string
		in    func(string) (bool, error)
	}{
		{"nodes", cfg.IsInNodes},
		{"drpnodes", cfg.IsInDRPNodes},
		{"encapnodes", cfg.IsInEncapNodes},
	}
	isGroup := func(scope string) bool {
		switch scope {
		case "nodes", "drpnodes", "encapnodes":
			return true
		}
		return false
	}
	valueOf := func(option, scope string) (string, key.T, bool, error) {
		if scope != "" {
			k := key.T{Section: section, Option: option + "@" + scope}
			if cfg.HasKey(k) {
				return cfg.Get(k), k, true, nil
			}
		}
		if scope != "" && !isGroup(scope) {
			for _, g := range groups {
				k := key.T{Section: section, Option: option + "@" + g.scope}
				if !cfg.HasKey(k) {
					continue
				}
				if in, err := g.in(scope); err != nil {
					return "", k, false, err
				} else if in {
					return cfg.Get(k), k, true, nil
				}
			}
		}
		k := key.T{Section: section, Option: option}
		return cfg.Get(k), k, cfg.HasKey(k), nil
	}
	values := make(map[string]string)
	for _, scope := range scopes {
		current, k, _, err := valueOf(target, scope)
		if err != nil {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %s", k, err))
			return
		}
		lines := make([]string, 0)
		if current != "" {
			lines = append(lines, current)
		}
		for _, src := range sources {
			raw, k, ok, err := valueOf(src.option, scope)
			if err != nil {
				m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %s", k, err))
				return
			}
			if !ok {
				continue
			}
			converted, err := environmentLines(raw, src.kind)
			if err != nil {
				m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %s", k, err))
				return
			}
			lines = append(lines, converted...)
		}
		values[scope] = strings.Join(lines, "\n")
	}
	for _, scope := range scopes {
		option := target
		if scope != "" {
			option += "@" + scope
		}
		k := key.T{Section: section, Option: option}
		if values[scope] == "" && !cfg.HasKey(k) && scope == "" {
			continue
		}
		// An empty value written for a scope keeps it from the
		// variables of a wider one, as the keywords did.
		if !cfg.HasKey(k) || values[scope] != cfg.Get(k) {
			m.Sets = append(m.Sets, set(section, option, values[scope]))
		}
	}
	for _, option := range cfg.Keys(section) {
		base, _ := cutScope(option)
		if base == target || !options[base] {
			continue
		}
		k := key.T{Section: section, Option: option}
		m.Unsets = append(m.Unsets, k)
		m.Notes = append(m.Notes, fmt.Sprintf("%s: moved to %s.%s", k, section, target))
	}
}

// envVarNameRegexp is what the environment keyword reads as a variable name.
var envVarNameRegexp = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// environmentLines converts the items of a secrets_environment or
// configs_environment keyword to lines of the environment keyword:
// NAME=store/key and store/pattern.
func environmentLines(value string, kind naming.Kind) ([]string, error) {
	items, err := shlex.Split(value, true)
	if err != nil {
		return nil, err
	}
	l := make([]string, 0, len(items))
	for _, item := range items {
		if item == "[]" {
			continue
		}
		if strings.ContainsAny(item, " \t\"'") {
			return nil, fmt.Errorf("%q: a blank or a quote in an item", item)
		}
		name, ref, isNamed := strings.Cut(item, "=")
		if !isNamed {
			name, ref = "*", item
		}
		store, k, ok := strings.Cut(ref, "/")
		switch {
		case !ok || store == "" || k == "":
			// Read by no agent: a value is not a key reference.
			return nil, fmt.Errorf("%q: not <name>=<store>/<key> nor <store>/<pattern>", item)
		case isNamed && !envVarNameRegexp.MatchString(name):
			return nil, fmt.Errorf("%q: %q is no variable name the environment keyword reads", item, name)
		case isNamed && strings.ContainsAny(k, "*?["):
			// Looked up as a key of that name, which none is.
			return nil, fmt.Errorf("%q: a named variable reads a key, not a pattern", item)
		}
		l = append(l, fmt.Sprintf("%s from ./%s/%s key %s", name, kind, store, k))
	}
	return l, nil
}

// migrateTaskLog gives the tasks setting no log keyword the default v2 read
// for it, true: the outputs of a task run were logged unless the task said
// otherwise, and om logs them, as the scheduled runs of the task, only when
// the task asks it.
//
// The rule can not tell a task written for v2 from one written for om: both
// leave the keyword out. A task meant to run quiet says so, log = false, and
// is left alone. A task setting log for some nodes only is given the
// default for the others, the value of a node winning over it.
//
// A task reads log from the DEFAULT section when it does not set it, as it
// did in v2, and a value written in the task would win over that one on
// every node. So a task is left alone when DEFAULT says log for all nodes,
// and refused when DEFAULT says it for some nodes only: the default of v2
// can not be written in the task without overriding what DEFAULT says for
// those nodes.
func migrateTaskLog(cfg *xconfig.T, m *Migration) {
	var (
		unscoped bool
		scoped   []string
	)
	for _, option := range cfg.Keys("DEFAULT") {
		switch base, scope := cutScope(option); {
		case base != "log":
		case scope == "":
			unscoped = true
		default:
			scoped = append(scoped, "DEFAULT."+option)
		}
	}
	for _, section := range sectionsOf(cfg, "task") {
		if section == "task" {
			continue
		}
		k := key.New(section, "log")
		if cfg.HasKey(k) {
			continue
		}
		if unscoped {
			continue
		}
		if len(scoped) > 0 {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s is not set to true, the default of v2: it would override %s. "+
				"om logs the outputs and the scheduled runs of a task setting log only, so set DEFAULT.log, or %s with the value of each node", k, strings.Join(scoped, ", "), k))
			continue
		}
		m.Sets = append(m.Sets, set(section, "log", "true"))
		m.Notes = append(m.Notes, fmt.Sprintf("%s is true, the default of v2: om logs the outputs and the scheduled runs of a task setting it only", k))
	}
}

// MigrationRulesOf returns the rules the configuration of a kind of object is
// migrated by: the node ones for the cluster configuration, which holds the
// same keywords as the node one.
func MigrationRulesOf(kind naming.Kind) MigrationRules {
	switch kind {
	case naming.KindCcfg, naming.KindInvalid:
		return NodeMigrationRules
	default:
		return ObjectMigrationRules
	}
}

// Apply returns what the configuration has to become by the rules.
func (t MigrationRules) Apply(cfg *xconfig.T) Migration {
	return t.ApplyUpTo(cfg, 0)
}

// ApplyUpTo is Apply for a cluster with a node whose agent reads the
// configurations of level compat at most, 0 for no such node: a rule writing
// what that agent does not read says what waits for its upgrade instead.
func (t MigrationRules) ApplyUpTo(cfg *xconfig.T, compat uint64) Migration {
	m := Migration{maxCompat: compat}
	for _, rule := range t {
		rule.apply(cfg, &m)
	}
	return m
}

// Doc lists the rules as the help of a command shows them, a dash heading
// each, wrapped at width.
func (t MigrationRules) Doc(width int) string {
	var b strings.Builder
	for i, rule := range t {
		if i > 0 {
			b.WriteString("\n")
		}
		line := "  -"
		for _, word := range strings.Fields(rule.Doc) {
			if len(line)+1+len(word) > width && line != "  -" {
				b.WriteString(line + "\n")
				line = "   "
			}
			line += " " + word
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// shareRegexp matches the share of a volume group a size can be written as in
// an om2 configuration: "60%FREE", "100%VG", "10%PVS".
var shareRegexp = regexp.MustCompile(`^([0-9]+)%(FREE|VG|PVS)$`)

// MigrateConfig is what a configuration has to become for om to run what it
// describes.
//
// A configuration written for om2 describes things om3 no longer reads that
// way. What it asked for is still possible, in another shape, and the shape
// is what this writes: the configuration says the same thing afterwards, in
// words om3 reads.
//
// It changes nothing by itself. What it answers is what a configuration
// update would take, so that the caller can show it before writing it.
func MigrateConfig(cfg *xconfig.T) Migration {
	return ObjectMigrationRules.Apply(cfg)
}

// MigrateNodeConfig is what a node or cluster configuration has to become for
// om to run what it describes. It changes nothing by itself, as MigrateConfig.
func MigrateNodeConfig(cfg *xconfig.T) Migration {
	return NodeMigrationRules.Apply(cfg)
}

// MigrateNodeConfigBeside returns the migration of the configuration cfg of
// a node read with the cluster configuration cluster, as om reads them,
// merged: a keyword of cfg the cluster configuration shadows is not written
// where om would read it.
func MigrateNodeConfigBeside(cfg, cluster *xconfig.T) Migration {
	m := Migration{cluster: cluster}
	for _, rule := range NodeMigrationRules {
		rule.apply(cfg, &m)
	}
	return m
}

// tmpfsSizeRegexp matches the size option of a tmpfs mount, as the kernel
// parses it: a number of bytes, or of kibi, mebi, gibi, tebi, pebi or exbi
// bytes. A share of the memory, "50%", is a size too, and one om cannot say.
var tmpfsSizeRegexp = regexp.MustCompile(`^([0-9]+)([kKmMgGtTpPeE]?)$`)

// tmpfsModeRegexp matches the mode option of a tmpfs mount, in octal.
var tmpfsModeRegexp = regexp.MustCompile(`^[0-7]{3,4}$`)

// migrateTmpfsMountOptions moves the size and the mode of a tmpfs from its
// mount options to its size and mode keywords.
//
// The size of a tmpfs is what a resize grows, and a resize records the size
// it reached in the size keyword of the resource. Written in mnt_opt, the size
// stayed the one the tmpfs was made with, and the next mount undid the
// resize.
//
// The tmpfs of a volume, which a shm pool made, is sized by reference to
// DEFAULT.size, the size the volume is claimed with, as the pool makes it
// now: a resize of the volume records there. Where the two said different
// sizes, the volume is mounted at DEFAULT.size from then on, which is what a
// resize asked for and a remount did not keep.
func migrateTmpfsMountOptions(cfg *xconfig.T, m *Migration) {
	isVolume := cfg.HasKey(key.T{Section: "DEFAULT", Option: "size"})
	for _, section := range cfg.SectionStrings() {
		rid, err := resourceid.Parse(section)
		if err != nil || rid.DriverGroup() != driver.GroupFS {
			continue
		}
		if cfg.Get(key.T{Section: section, Option: "type"}) != "tmpfs" {
			continue
		}
		for _, option := range cfg.Keys(section) {
			base, scope := cutScope(option)
			if base != "mnt_opt" {
				continue
			}
			migrateTmpfsMountOption(cfg, m, section, scope, isVolume)
		}
	}
}

func migrateTmpfsMountOption(cfg *xconfig.T, m *Migration, section, scope string, isVolume bool) {
	scoped := func(option string) string {
		if scope == "" {
			return option
		}
		return option + "@" + scope
	}
	mntOptKey := key.T{Section: section, Option: scoped("mnt_opt")}
	kept := make([]string, 0)
	var changed bool
	for _, opt := range strings.Split(cfg.Get(mntOptKey), ",") {
		name, value, _ := strings.Cut(opt, "=")
		switch name {
		case "size":
			sizeKey := key.T{Section: section, Option: scoped("size")}
			if cfg.HasKey(sizeKey) {
				m.Notes = append(m.Notes, fmt.Sprintf("%s: %s is dropped from %s: the size keyword sets the size, and the mount ignored it", section, opt, mntOptKey))
				changed = true
				continue
			}
			bytes, ok := tmpfsSize(value)
			if !ok {
				m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %s is kept in %s: om cannot say how big a share of the memory is, so it cannot record a resize in it", section, opt, mntOptKey))
				kept = append(kept, opt)
				continue
			}
			sized := sizeconv.ExactBSizeCompact(float64(bytes))
			if isVolume {
				m.Sets = append(m.Sets, set(section, scoped("size"), "{DEFAULT.size}"))
				if claimed, err := sizeconv.FromSize(cfg.Get(key.T{Section: "DEFAULT", Option: "size"})); err == nil && claimed != bytes {
					m.Notes = append(m.Notes, fmt.Sprintf("%s was mounted at %s, and the volume is configured at %s: it is mounted at %s from now on", section, sized, sizeconv.ExactBSizeCompact(float64(claimed)), sizeconv.ExactBSizeCompact(float64(claimed))))
				}
			} else {
				m.Sets = append(m.Sets, set(section, scoped("size"), sized))
			}
			m.Notes = append(m.Notes, fmt.Sprintf("%s: %s of %s is the size keyword now, which a resize records in", section, opt, mntOptKey))
			changed = true
		case "mode":
			modeKey := key.T{Section: section, Option: scoped("mode")}
			if cfg.HasKey(modeKey) {
				m.Notes = append(m.Notes, fmt.Sprintf("%s: %s is dropped from %s: the mode keyword sets the mode, and the mount ignored it", section, opt, mntOptKey))
				changed = true
				continue
			}
			if !tmpfsModeRegexp.MatchString(value) {
				m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %s is kept in %s: it is not a mode in octal", section, opt, mntOptKey))
				kept = append(kept, opt)
				continue
			}
			m.Sets = append(m.Sets, set(section, scoped("mode"), value))
			m.Notes = append(m.Notes, fmt.Sprintf("%s: %s of %s becomes the mode keyword", section, opt, mntOptKey))
			changed = true
		case "":
		default:
			kept = append(kept, opt)
		}
	}
	if !changed {
		return
	}
	if len(kept) == 0 {
		m.Unsets = append(m.Unsets, mntOptKey)
	} else {
		m.Sets = append(m.Sets, set(section, mntOptKey.Option, strings.Join(kept, ",")))
	}
}

// tmpfsSize is the size in bytes of the size option of a tmpfs mount, false
// for a share of the memory.
func tmpfsSize(s string) (int64, bool) {
	match := tmpfsSizeRegexp.FindStringSubmatch(s)
	if match == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return 0, false
	}
	shift := map[string]uint{"": 0, "k": 10, "m": 20, "g": 30, "t": 40, "p": 50, "e": 60}[strings.ToLower(match[2])]
	return n << shift, true
}

// migrateFilesystemVolumes rewrites a filesystem that made the volume it
// mounts as a logical volume resource and a filesystem resting on it.
//
// The filesystem driver of om2 made the volume it mounted: the volume group
// to carve it from, the size to carve, and the options to carve it with were
// keywords of the filesystem. om3 describes the volume as a resource of its
// own, which is what makes it something the rest of om can see: a size it can
// grow, a device another resource can rest on, a claim a pool can count.
func migrateFilesystemVolumes(cfg *xconfig.T, m *Migration) {
	for _, section := range cfg.SectionStrings() {
		rid, err := resourceid.Parse(section)
		if err != nil || rid.DriverGroup() != driver.GroupFS {
			continue
		}
		moved := movedKeys(cfg, section)
		if !madeItsVolume(moved) {
			continue
		}
		vgValue := cfg.Get(key.T{Section: section, Option: "vg"})
		dev := cfg.Get(key.T{Section: section, Option: "dev"})
		name := filepath.Base(dev)
		// vg is what the disk.lv made is given, and vgName the name the
		// group has in the configuration, which the resources of the
		// object are matched with.
		vg, vgName, ok := resolveVG(cfg, vgValue)
		if !ok {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s.vg is %s, a reference to a resource holding no volume group: write the disk.lv resource by hand", section, vgValue))
			continue
		}
		if vg == "" && strings.HasPrefix(dev, "/dev/") {
			// "/dev/<vg>/<lv>", which is where the volume group is named
			// when the keyword does not name it. Every other path under
			// /dev has two elements too, and says nothing about a volume
			// group: a device mapper name is not one.
			if l := strings.Split(strings.TrimPrefix(dev, "/dev/"), "/"); len(l) == 2 && l[0] != "mapper" {
				vg, vgName = l[0], l[0]
			}
		}
		if vg == "" || name == "" || name == dev {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s makes the volume it mounts, and neither %s.vg nor %s.dev says which volume group and volume: write them, or the disk.lv resource, by hand", section, section, section))
			continue
		}
		// An om2 configuration often declares the volume as a disk.lv
		// resource too, the filesystem still carrying the keywords that
		// made it: the volume is that resource's, and making another
		// would declare it twice, the second failing to create it.
		if lvRID := lvRIDOf(cfg, name, vgName); lvRID != "" {
			// A name, a group or a device a node names otherwise is a
			// volume the unscoped values do not say: matched on them,
			// the filesystem could mount another volume on that node.
			if hasScoped(cfg, lvRID, "name", "vg") || hasScoped(cfg, section, "dev", "vg") {
				m.Refusals = append(m.Refusals, fmt.Sprintf("%s makes the %s volume of the %s group, which %s declares, and one of them names it otherwise on some nodes: point %s.dev to the volume by hand, and drop the keywords making it", section, name, vgName, lvRID, section))
				continue
			}
			for _, option := range moved {
				m.Unsets = append(m.Unsets, key.T{Section: section, Option: option})
			}
			m.Sets = append(m.Sets, set(section, "dev", lvRID))
			m.Notes = append(m.Notes, fmt.Sprintf("%s made the %s volume of the %s group, which %s declares: %s mounts what %s exposes, and its keywords making the volume are dropped", section, name, vgName, lvRID, section, lvRID))
			if fsSize, lvSize := cfg.Get(key.T{Section: section, Option: "size"}), cfg.Get(key.T{Section: lvRID, Option: "size"}); fsSize != "" && !sameSize(fsSize, lvSize) {
				m.Notes = append(m.Notes, fmt.Sprintf("%s.size was %s, and %s.size is %s: the volume is the size of %s", section, fsSize, lvRID, lvSize, lvRID))
			}
			continue
		}
		diskRID := freeDiskRID(cfg, rid.Index())
		m.Sets = append(m.Sets,
			set(diskRID, "type", "lv"),
			set(diskRID, "name", name),
			set(diskRID, "vg", vg),
		)
		for _, option := range moved {
			base, scope := cutScope(option)
			value := cfg.Get(key.T{Section: section, Option: option})
			switch base {
			case "vg":
				// Named on the disk already, and scoped where it was.
				if scope != "" {
					m.Sets = append(m.Sets, set(diskRID, option, value))
				}
			case "create_options":
				m.Sets = append(m.Sets, set(diskRID, option, value))
			case "size":
				converted, note := migrateSize(cfg, vgName, value)
				m.Sets = append(m.Sets, set(diskRID, option, converted))
				if note != "" {
					m.Notes = append(m.Notes, note)
				}
			}
			m.Unsets = append(m.Unsets, key.T{Section: section, Option: option})
		}
		m.Sets = append(m.Sets, set(section, "dev", diskRID))
		m.Notes = append(m.Notes, fmt.Sprintf("%s made the %s volume of the %s group: %s makes it now, and %s mounts what it exposes", section, name, vgName, diskRID, section))
	}
}

// diskRefRegexp matches a keyword value that is a reference to a keyword of
// a disk resource of the object, as {disk#1.name}.
var diskRefRegexp = regexp.MustCompile(`^\{(disk#[^.{}]+)\.[^{}]+\}$`)

// resolveVG returns what the vg keyword of a filesystem names: the value a
// disk.lv is given, and the name the group has in the configuration. A
// reference to a disk.vg resource of the object, whatever keyword of it, as
// {disk#1.exposed_devs[0]}, which is the volumes it exposes rather than a
// group, names the group of that resource, written {disk#1.name}. A
// reference to another disk resource names no group, and is not ok.
func resolveVG(cfg *xconfig.T, value string) (string, string, bool) {
	match := diskRefRegexp.FindStringSubmatch(value)
	if match == nil {
		if strings.Contains(value, "{disk#") {
			return "", "", false
		}
		return value, value, true
	}
	section := match[1]
	if cfg.Get(key.T{Section: section, Option: "type"}) != "vg" {
		return "", "", false
	}
	return fmt.Sprintf("{%s.name}", section), cfg.Get(key.T{Section: section, Option: "name"}), true
}

// lvRIDOf is the disk.lv resource of the object declaring the volume of a
// name in the group of a name, as the configuration names them, and is empty
// when none does.
func lvRIDOf(cfg *xconfig.T, name, vgName string) string {
	for _, section := range cfg.SectionStrings() {
		rid, err := resourceid.Parse(section)
		if err != nil || rid.DriverGroup() != driver.GroupDisk {
			continue
		}
		if cfg.Get(key.T{Section: section, Option: "type"}) != "lv" {
			continue
		}
		if cfg.Get(key.T{Section: section, Option: "name"}) != name {
			continue
		}
		if _, lvVG, ok := resolveVG(cfg, cfg.Get(key.T{Section: section, Option: "vg"})); ok && lvVG == vgName {
			return section
		}
	}
	return ""
}

// hasScoped says a section has one of the options scoped to some nodes, as
// name@n1.
func hasScoped(cfg *xconfig.T, section string, options ...string) bool {
	for _, option := range cfg.Keys(section) {
		base, scope := cutScope(option)
		if scope != "" && slices.Contains(options, base) {
			return true
		}
	}
	return false
}

// sameSize says two sizes are the same, as numbers when both are, or as
// written.
func sameSize(a, b string) bool {
	x, errA := sizeconv.FromSize(a)
	y, errB := sizeconv.FromSize(b)
	if errA == nil && errB == nil {
		return x == y
	}
	return a == b
}

// migrateSize is the size a logical volume resource is given, from the size
// the filesystem was given.
//
// A share of a volume group is a size om cannot count: it is resolved by lvm,
// at create time, and whoever asks om how big the volume is gets no answer.
// Where the group is a resource of this object, the share becomes arithmetic
// on what that resource reports, which om resolves itself and can grow.
// Where it is not, the share is carried over as it stands: it still creates
// the volume it always created, and the configuration says so.
func migrateSize(cfg *xconfig.T, vg, size string) (string, string) {
	match := shareRegexp.FindStringSubmatch(size)
	if match == nil {
		return size, ""
	}
	rid := vgRID(cfg, vg)
	if rid == "" {
		return size, fmt.Sprintf("%s is a share of a volume group om does not hold, so it is kept as it is: om cannot say how big the volume is, and cannot grow it", size)
	}
	switch match[2] {
	case "FREE":
		return fmt.Sprintf("$(%s%% * {%s.free})", match[1], rid), ""
	case "VG":
		return fmt.Sprintf("$(%s%% * {%s.capacity})", match[1], rid), ""
	default:
		return size, fmt.Sprintf("%s is a share of the physical volumes of a group, which om does not report, so it is kept as it is", size)
	}
}

// vgRID is the resource of this object holding the volume group of a name,
// and is empty when no resource holds it.
func vgRID(cfg *xconfig.T, vg string) string {
	for _, section := range cfg.SectionStrings() {
		rid, err := resourceid.Parse(section)
		if err != nil || rid.DriverGroup() != driver.GroupDisk {
			continue
		}
		if cfg.Get(key.T{Section: section, Option: "type"}) != "vg" {
			continue
		}
		if cfg.Get(key.T{Section: section, Option: "name"}) == vg {
			return section
		}
	}
	return ""
}

// madeItsVolume reports whether the keywords of a filesystem say om2 made the
// volume it mounts: a volume group to carve it from, and a size to carve.
//
// It is the condition om2 made a volume on, a volume group being named, and
// the size is what it carved. A size alone is not the om2 one: it is the size
// a tmpfs or a quota-capped directory may hold, which their om3 drivers read
// as their own.
func madeItsVolume(moved []string) bool {
	var hasSize, hasVG bool
	for _, option := range moved {
		switch base, _ := cutScope(option); base {
		case "size":
			hasSize = true
		case "vg":
			hasVG = true
		}
	}
	return hasSize && hasVG
}

// movedKeys is the keywords of a section that the filesystem driver no longer
// reads, in the order they are written.
func movedKeys(cfg *xconfig.T, section string) []string {
	l := make([]string, 0)
	for _, option := range cfg.Keys(section) {
		base, _ := cutScope(option)
		switch base {
		case "vg", "size", "create_options":
			l = append(l, option)
		}
	}
	return l
}

// freeDiskRID is a disk resource identifier this configuration does not use.
//
// The index of the filesystem is tried first, so that what belongs together
// reads together, and the name of the filesystem resource is what is fallen
// back to.
func freeDiskRID(cfg *xconfig.T, index string) string {
	for _, candidate := range []string{"disk#" + index, "disk#fs" + index} {
		if !cfg.HasSectionString(candidate) {
			return candidate
		}
	}
	for i := 0; ; i++ {
		candidate := fmt.Sprintf("disk#fs%s%d", index, i)
		if !cfg.HasSectionString(candidate) {
			return candidate
		}
	}
}

func set(section, option, value string) keyop.T {
	return keyop.T{
		Key:   key.T{Section: section, Option: option},
		Op:    keyop.Set,
		Value: value,
	}
}

// cutScope splits a keyword written for a node into the keyword and the node.
func cutScope(option string) (string, string) {
	base, scope, _ := strings.Cut(option, "@")
	return base, scope
}
