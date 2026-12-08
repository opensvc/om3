package commoncmd

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/backup"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/key"
)

// storeMigrationDoc says what the migration of the cluster configuration
// does of its stores, in the words of the help of the command.
const storeMigrationDoc = "A store#<name> section of the cluster configuration becomes the store object system/store/<name>, " +
	"its keywords in the DEFAULT section and share = * added, and a store#<name> section of a sec the store object " +
	"<namespace>/store/<name> of the namespace of the sec, its keywords in the DEFAULT section, the share of the sec, " +
	"and the keys of the sec its keywords read from . key <key> copied into it. " +
	"The store keyword of the sync resources and the restore_from naming a store of a sec are written as the path of its store object " +
	"in every object, ./store/<name> in the namespace of the store, and the sections are deleted. " +
	"A bare name, a store of the cluster configuration, is kept: it names the system/store/<name> object once it exists. " +
	"It waits for every node to run an agent knowing the store kind: until then, the sections stay where every node reads them."

// cutStoreSection returns the name of the store a store#<name> section
// declares, and false for another section.
func cutStoreSection(section string) (string, bool) {
	return strings.CutPrefix(section, backup.SectionPrefix)
}

// storeSource is a store section the migration makes a store object of:
// one of the cluster configuration, from zero, or one of the sec from.
type storeSource struct {
	from    naming.Path
	section string
	cfg     *xconfig.T
	target  naming.Path

	// raw is the configuration holding the section, as it was read: what
	// is kept before the section is deleted from it.
	raw []byte
}

// describe is the section of the source, as the messages of the migration
// say it.
func (t storeSource) describe() string {
	if t.from.IsZero() {
		return fmt.Sprintf("the %s section of the cluster configuration", t.section)
	}
	return fmt.Sprintf("the %s section of %s", t.section, t.from)
}

// ref is how a sync names the store of the source, as the cluster
// configuration or the sec declares it.
func (t storeSource) ref() string {
	if t.from.IsZero() {
		return strings.TrimPrefix(t.section, backup.SectionPrefix)
	}
	return fmt.Sprintf("from %s %s", t.from, t.section)
}

// migrateStores writes the stores of the cluster configuration and of the
// secs as store objects, rewrites the references of the objects to them, and
// deletes the sections. It says whether it had a store to migrate.
//
// It is refused while a node of the cluster runs an agent that does not
// know the store kind: that node reads the sections, and a section deleted
// under it would leave its syncs with no store. The objects are created
// first, the references written next, the sections deleted last: a node
// reads a store, by its section or by its object, at every step.
func (t *CmdObjectConfigMigrate) migrateStores(c *client.T, cluster []byte) (bool, error) {
	clusterCfg, err := xconfig.NewObject("", cluster)
	if err != nil {
		return false, fmt.Errorf("cluster: %w", err)
	}
	paths, err := objectselector.New("**", objectselector.WithClient(c)).MustExpand()
	if err != nil {
		return false, err
	}
	sources := make([]storeSource, 0)
	for _, section := range clusterCfg.SectionStrings() {
		if name, ok := cutStoreSection(section); ok {
			sources = append(sources, storeSource{section: section, cfg: clusterCfg, raw: cluster, target: naming.Path{Namespace: naming.NsSys, Kind: naming.KindStore, Name: name}})
		}
	}
	for _, p := range paths {
		if p.Kind != naming.KindSec {
			continue
		}
		b, err := configFile(c, p)
		if err != nil {
			continue
		}
		cfg, err := xconfig.NewObject("", b)
		if err != nil {
			continue
		}
		for _, section := range cfg.SectionStrings() {
			if name, ok := cutStoreSection(section); ok {
				sources = append(sources, storeSource{from: p, section: section, cfg: cfg, raw: b, target: naming.Path{Namespace: p.Namespace, Kind: naming.KindStore, Name: name}})
			}
		}
	}
	if len(sources) == 0 {
		return false, nil
	}
	refs := make([]string, len(sources))
	for i, src := range sources {
		refs[i] = src.ref()
	}
	if behind, err := nodesBehindCompat(c, agentinfo.ConfigCompatStoreKind); err != nil {
		return false, err
	} else if len(behind) > 0 {
		fmt.Printf("the stores %s are kept as sections: the nodes %s run an agent not knowing the store kind, upgrade them and migrate again\n", strings.Join(refs, ", "), strings.Join(behind, ", "))
		return false, nil
	}
	migrated := make([]storeSource, 0, len(sources))
	targets := make(map[naming.Path]storeSource)
	for _, src := range sources {
		if other, ok := targets[src.target]; ok {
			fmt.Printf("%s: %s is kept: %s makes the same store object, rename one of the sections and migrate again\n", src.target, src.ref(), other.ref())
			continue
		}
		targets[src.target] = src
		ok, err := t.createStoreObject(c, src)
		if err != nil {
			return len(migrated) > 0, err
		}
		if ok {
			migrated = append(migrated, src)
		}
	}
	for _, p := range paths {
		if p.Kind != naming.KindSvc && p.Kind != naming.KindVol {
			continue
		}
		if err := t.rewriteStoreReferences(c, p, migrated); err != nil {
			return len(migrated) > 0, err
		}
	}
	deletes := make(map[naming.Path][]string)
	raws := make(map[naming.Path][]byte)
	for _, src := range migrated {
		owner := src.from
		if owner.IsZero() {
			owner = naming.Cluster
		}
		deletes[owner] = append(deletes[owner], src.section)
		raws[owner] = src.raw
	}
	for owner, sections := range deletes {
		for _, section := range sections {
			fmt.Printf("%s: delete %s\n", owner, section)
		}
		if t.DryRun {
			continue
		}
		// A section deleted is gone from the configuration holding it,
		// the cluster one or a sec: a copy is kept first.
		if err := t.kept.keep(objectBackupName(owner), owner.String(), owner.String()+": ", raws[owner]); err != nil {
			return len(migrated) > 0, err
		}
		if err := patchConfig(c, owner, nil, sections); err != nil {
			return len(migrated) > 0, err
		}
	}
	return len(migrated) > 0, nil
}

// nodesBehindCompat returns the nodes whose agent says a configuration
// level lower than level, or is not known, as an agent saying none or one
// of another data format level.
func nodesBehindCompat(c *client.T, level uint64) ([]string, error) {
	resp, err := c.GetNodesWithResponse(context.Background(), &api.GetNodesParams{})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("get the nodes: %s", resp.Status())
	}
	l := make([]string, 0)
	for _, item := range resp.JSON200.Items {
		if item.Data.Agent == nil || item.Data.Agent.ConfigCompat < level {
			l = append(l, item.Meta.Node)
		}
	}
	sort.Strings(l)
	return l, nil
}

// storeObjectConfig returns the configuration of the store object of the
// source: the options of its section, scopes included, as written, in the
// DEFAULT section. A store of the cluster configuration is every
// namespace's, share = * unless its section says a share, and a store of a
// sec is shared as the sec is, its share copied.
func storeObjectConfig(src storeSource) []byte {
	var buf bytes.Buffer
	buf.WriteString("[DEFAULT]\n")
	hasShare := false
	for _, option := range src.cfg.Keys(src.section) {
		base, _, _ := strings.Cut(option, "@")
		if base == "share" {
			hasShare = true
		}
		v, _ := src.cfg.GetStrict(key.New(src.section, option))
		fmt.Fprintf(&buf, "%s = %s\n", option, strings.ReplaceAll(v, "\n", "\n    "))
	}
	switch {
	case hasShare:
	case src.from.IsZero():
		buf.WriteString("share = *\n")
	default:
		if share, _ := src.cfg.GetStrict(key.New("DEFAULT", "share")); share != "" {
			fmt.Fprintf(&buf, "share = %s\n", share)
		}
	}
	return buf.Bytes()
}

// selfKeys returns the keys of the sec a store section of it reads, from .
// key <key>, which its store object holds once migrated: "." names the
// store object then.
func selfKeys(src storeSource) []string {
	l := make([]string, 0)
	if src.from.IsZero() {
		return l
	}
	for _, option := range src.cfg.Keys(src.section) {
		v, _ := src.cfg.GetStrict(key.New(src.section, option))
		fields := strings.Fields(v)
		if len(fields) == 4 && fields[0] == "from" && fields[1] == "." && fields[2] == "key" && !slices.Contains(l, fields[3]) {
			l = append(l, fields[3])
		}
	}
	sort.Strings(l)
	return l
}

// createStoreObject creates the store object of the source, unless it
// exists: a store object written before, by hand or by a former migration,
// is kept as it is. The keys of its sec it reads are copied into it, the
// ones it holds already kept, so a migration cut between the creation and
// the copy completes when run again. It says whether the source is
// migrated, which a store object of other keywords is not.
func (t *CmdObjectConfigMigrate) createStoreObject(c *client.T, src storeSource) (bool, error) {
	p := src.target
	prefix := p.String() + ": "
	b := storeObjectConfig(src)
	exists := false
	if current, err := configFile(c, p); err == nil {
		cfg, err := xconfig.NewObject("", current)
		if err != nil || !sameStoreOptions(cfg, src) {
			fmt.Printf("%sexists with other keywords: %s is kept, unset what you do not mean and migrate again\n", prefix, src.ref())
			if src.from.IsZero() {
				// The object wins over the section of its name.
				fmt.Printf("%sa bare name reads the object meanwhile, not the %s section\n", prefix, src.section)
			}
			return false, nil
		}
		fmt.Printf("%sexists, kept as it is: %s is migrated to it\n", prefix, src.ref())
		exists = true
	} else {
		fmt.Printf("%screate from %s:\n%s", prefix, src.describe(), indent(string(b)))
	}
	if !exists && !t.DryRun {
		waitLocal := true
		resp, err := c.PostObjectConfigFileWithBodyWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &api.PostObjectConfigFileParams{WaitLocal: &waitLocal}, "application/octet-stream", bytes.NewReader(b))
		if err != nil {
			return false, fmt.Errorf("%s: %w", p, err)
		}
		if resp.StatusCode() != 204 && resp.StatusCode() != 200 {
			return false, fmt.Errorf("%s: create: %s: %s", p, resp.Status(), strings.TrimSpace(string(resp.Body)))
		}
		fmt.Printf("%screated\n", prefix)
	}
	if err := t.copyStoreKeys(c, src, exists); err != nil {
		return false, err
	}
	return true, nil
}

// copyStoreKeys copies into the store object of the source the keys of its
// sec it reads from . key, but the ones the store object holds already.
func (t *CmdObjectConfigMigrate) copyStoreKeys(c *client.T, src storeSource, exists bool) error {
	p := src.target
	keys := selfKeys(src)
	if len(keys) == 0 {
		return nil
	}
	if exists {
		resp, err := c.GetObjectDataKeysWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &api.GetObjectDataKeysParams{})
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if resp.JSON200 == nil {
			return fmt.Errorf("%s: list the keys: %s: %s", p, resp.Status(), strings.TrimSpace(string(resp.Body)))
		}
		held := make([]string, 0, len(resp.JSON200.Items))
		for _, item := range resp.JSON200.Items {
			held = append(held, item.Name)
		}
		keys = slices.DeleteFunc(keys, func(k string) bool { return slices.Contains(held, k) })
		if len(keys) == 0 {
			return nil
		}
	}
	for _, k := range keys {
		fmt.Printf("%s: copy the key %s of %s\n", p, k, src.from)
	}
	if t.DryRun {
		return nil
	}
	names := api.Names(keys)
	resp, err := c.GetObjectDataWithResponse(context.Background(), src.from.Namespace, src.from.Kind, src.from.Name, &api.GetObjectDataParams{Names: &names})
	if err != nil {
		return fmt.Errorf("%s: %w", src.from, err)
	}
	if resp.JSON200 == nil {
		return fmt.Errorf("%s: read the keys %s: %s: %s", src.from, strings.Join(keys, ", "), resp.Status(), strings.TrimSpace(string(resp.Body)))
	}
	patch := make(api.PatchDataKeys, 0, len(resp.JSON200.Items))
	for _, v := range resp.JSON200.Items {
		value := v.Bytes
		patch = append(patch, api.PatchDataKey{Action: "add", Name: v.Name, Bytes: &value})
	}
	dresp, err := c.PatchObjectDataWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &api.PatchObjectDataParams{}, patch)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	if dresp.StatusCode() != 204 && dresp.StatusCode() != 200 {
		return fmt.Errorf("%s: add the keys: %s: %s", p, dresp.Status(), strings.TrimSpace(string(dresp.Body)))
	}
	return nil
}

// sameStoreOptions says whether the store object configuration is the one
// the migration makes of the source: the same options with the same values,
// share included, and no other, but the id of the object. A store object
// shared narrower, or of an option the section does not have, is not the
// store of the section, which is kept.
func sameStoreOptions(cfg *xconfig.T, src storeSource) bool {
	want, err := xconfig.NewObject("", storeObjectConfig(src))
	if err != nil {
		return false
	}
	options := func(c *xconfig.T) map[string]string {
		m := make(map[string]string)
		for _, option := range c.Keys("DEFAULT") {
			if option == "id" {
				continue
			}
			v, _ := c.GetStrict(key.New("DEFAULT", option))
			m[option] = v
		}
		return m
	}
	return maps.Equal(options(cfg), options(want))
}

// rewriteStoreReferences writes, in the configuration of the object, the
// store keyword of its sync resources and its restore_from naming one of the
// stores migrated as the path of its store object, scopes included.
func (t *CmdObjectConfigMigrate) rewriteStoreReferences(c *client.T, p naming.Path, migrated []storeSource) error {
	b, err := configFile(c, p)
	if err != nil {
		return err
	}
	cfg, err := xconfig.NewObject("", b)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	sets := storeReferenceSets(cfg, p, migrated)
	if len(sets) == 0 {
		return nil
	}
	prefix := p.String() + ": "
	for _, s := range sets {
		fmt.Printf("%sset %s\n", prefix, s)
	}
	if t.DryRun {
		return nil
	}
	if err := t.kept.keep(objectBackupName(p), p.String(), prefix, b); err != nil {
		return err
	}
	return patchConfig(c, p, sets, nil)
}

// storeTargetOf returns the store object a store reference of the object p
// names, as a sync or a restore_from writes it, when it names one of the
// stores of a sec migrated: from <sec> store#<name>, the sec relative to the
// namespace of p. A bare name is left as it is written: it names the store
// the cluster offers, the section of the cluster configuration and then the
// system/store/<name> object the migration makes of it.
func storeTargetOf(ref string, p naming.Path, migrated []storeSource) (naming.Path, bool) {
	fields := strings.Fields(ref)
	for _, src := range migrated {
		switch {
		case src.from.IsZero():
			continue
		case len(fields) == 3 && fields[0] == "from" && fields[2] == src.section:
			if sec, err := naming.ParsePathRel(fields[1], p.Namespace); err == nil && sec == src.from {
				return src.target, true
			}
		}
	}
	return naming.Path{}, false
}

// storeObjectRef is how the object p names the store object target: by a
// ./ path in its namespace, by its path in another.
func storeObjectRef(target, p naming.Path) string {
	if target.Namespace == p.Namespace {
		return "." + naming.Separator + target.Kind.String() + naming.Separator + target.Name
	}
	return target.String()
}

// storeReferenceSets returns the keyword updates writing the references of
// the configuration of the object p to the stores migrated as the paths of
// their store objects.
func storeReferenceSets(cfg *xconfig.T, p naming.Path, migrated []storeSource) []string {
	sets := make([]string, 0)
	for _, section := range cfg.SectionStrings() {
		switch {
		case section == "DEFAULT":
			for _, option := range cfg.Keys(section) {
				if base, _, _ := strings.Cut(option, "@"); base != "restore_from" {
					continue
				}
				v, _ := cfg.GetStrict(key.New(section, option))
				fields := strings.Fields(v)
				if len(fields) < 3 {
					continue
				}
				ref := strings.Join(fields[:len(fields)-2], " ")
				if target, ok := storeTargetOf(ref, p, migrated); ok {
					rest := strings.Join(fields[len(fields)-2:], " ")
					sets = append(sets, fmt.Sprintf("%s.%s=%s %s", section, option, storeObjectRef(target, p), rest))
				}
			}
		case strings.HasPrefix(section, "sync#"):
			if v, _ := cfg.GetStrict(key.New(section, "type")); v != "store" {
				continue
			}
			for _, option := range cfg.Keys(section) {
				if base, _, _ := strings.Cut(option, "@"); base != "store" {
					continue
				}
				v, _ := cfg.GetStrict(key.New(section, option))
				if target, ok := storeTargetOf(v, p, migrated); ok {
					sets = append(sets, fmt.Sprintf("%s.%s=%s", section, option, storeObjectRef(target, p)))
				}
			}
		}
	}
	return sets
}

// patchConfig writes the keyword updates and the section deletions in the
// configuration of the object, through the configuration update path.
func patchConfig(c *client.T, p naming.Path, sets, deletes []string) error {
	params := api.PatchObjectConfigParams{}
	if len(sets) > 0 {
		params.Set = &sets
	}
	if len(deletes) > 0 {
		params.Delete = &deletes
	}
	resp, err := c.PatchObjectConfigWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &params)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	if resp.StatusCode() != 200 {
		return fmt.Errorf("%s: %s: %s", p, resp.Status(), strings.TrimSpace(string(resp.Body)))
	}
	fmt.Printf("%s: committed\n", p)
	return nil
}

func indent(s string) string {
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	for i, line := range lines {
		lines[i] = "  " + line
	}
	return strings.Join(lines, "\n") + "\n"
}
