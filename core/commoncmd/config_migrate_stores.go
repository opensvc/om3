package commoncmd

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/opensvc/om3/v3/core/backup"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/key"
)

// storeMigrationDoc says what the migration of the cluster configuration
// does of its stores, in the words of the help of the command.
const storeMigrationDoc = "A store#<name> section becomes the store object system/store/<name>, " +
	"its keywords in the DEFAULT section and share = * added, " +
	"the store keyword of the sync resources and the restore_from naming it bare are written system/store/<name> in every object, " +
	"and the section is deleted. It waits for every node to run an agent knowing the store kind: " +
	"until then, the sections stay where every node reads them. " +
	"A store declared in a sec is reported and kept: it still works, and a store object of its namespace replaces it."

// migrateStores writes the stores of the cluster configuration as store
// objects of the system namespace, rewrites the references of the objects
// to them, and deletes the sections.
//
// It is refused while a node of the cluster runs an agent that does not
// know the store kind: that node reads the sections, and a section deleted
// under it would leave its syncs with no store. The objects are created
// first, the references written next, the sections deleted last: a node
// reads a store, by its section or by its object, at every step.
func (t *CmdObjectConfigMigrate) migrateStores(c *client.T, cluster []byte) error {
	prefix := "cluster: "
	cfg, err := xconfig.NewObject("", cluster)
	if err != nil {
		return fmt.Errorf("cluster: %w", err)
	}
	names := make([]string, 0)
	for _, section := range cfg.SectionStrings() {
		if name, ok := strings.CutPrefix(section, backup.SectionPrefix); ok {
			names = append(names, name)
		}
	}
	paths, err := objectselector.New("**", objectselector.WithClient(c)).MustExpand()
	if err != nil {
		return err
	}
	t.reportSecStores(c, paths)
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	if behind, err := nodesBehindCompat(c); err != nil {
		return err
	} else if len(behind) > 0 {
		fmt.Printf("%sthe stores %s are kept as sections: the nodes %s run an agent not knowing the store kind, upgrade them and migrate again\n", prefix, strings.Join(names, ", "), strings.Join(behind, ", "))
		return nil
	}
	for _, name := range names {
		p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindStore, Name: name}
		if err := t.createStoreObject(c, cfg, name, p); err != nil {
			return err
		}
	}
	for _, p := range paths {
		if p.Kind != naming.KindSvc && p.Kind != naming.KindVol {
			continue
		}
		if err := t.rewriteStoreReferences(c, p, names); err != nil {
			return err
		}
	}
	deletes := make([]string, 0, len(names))
	for _, name := range names {
		deletes = append(deletes, backup.SectionName(name))
		fmt.Printf("%sdelete %s\n", prefix, backup.SectionName(name))
	}
	if t.DryRun {
		return nil
	}
	return patchConfig(c, naming.Cluster, nil, deletes)
}

// nodesBehindCompat returns the nodes whose agent says a compatibility level
// lower than the one of the store kind, or says none, as an agent before it.
func nodesBehindCompat(c *client.T) ([]string, error) {
	resp, err := c.GetNodesWithResponse(context.Background(), &api.GetNodesParams{})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("get the nodes: %s", resp.Status())
	}
	l := make([]string, 0)
	for _, item := range resp.JSON200.Items {
		if item.Data.Status == nil || item.Data.Status.Compat < node.Compat {
			l = append(l, item.Meta.Node)
		}
	}
	sort.Strings(l)
	return l, nil
}

// storeObjectConfig returns the configuration of the store object of the
// section of the cluster configuration: its options, scopes included, as
// written, in the DEFAULT section, and share = * when the section says no
// share, a store of the cluster configuration being every namespace's.
func storeObjectConfig(cfg *xconfig.T, name string) []byte {
	section := backup.SectionName(name)
	var buf bytes.Buffer
	buf.WriteString("[DEFAULT]\n")
	options := cfg.Keys(section)
	hasShare := false
	for _, option := range options {
		base, _, _ := strings.Cut(option, "@")
		if base == "share" {
			hasShare = true
		}
		v, _ := cfg.GetStrict(key.New(section, option))
		fmt.Fprintf(&buf, "%s = %s\n", option, strings.ReplaceAll(v, "\n", "\n    "))
	}
	if !hasShare {
		buf.WriteString("share = *\n")
	}
	return buf.Bytes()
}

// createStoreObject creates the store object p of the section of the store
// name, unless it exists: a store object written before, by hand or by a
// former migration, is kept as it is.
func (t *CmdObjectConfigMigrate) createStoreObject(c *client.T, cfg *xconfig.T, name string, p naming.Path) error {
	prefix := p.String() + ": "
	if _, err := configFile(c, p); err == nil {
		fmt.Printf("%sexists, kept as it is: the %s section is deleted all the same\n", prefix, backup.SectionName(name))
		return nil
	}
	b := storeObjectConfig(cfg, name)
	fmt.Printf("%screate from the %s section of the cluster configuration:\n%s", prefix, backup.SectionName(name), indent(string(b)))
	if t.DryRun {
		return nil
	}
	resp, err := c.PostObjectConfigFileWithBodyWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &api.PostObjectConfigFileParams{}, "application/octet-stream", bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	if resp.StatusCode() != 204 && resp.StatusCode() != 200 {
		return fmt.Errorf("%s: create: %s: %s", p, resp.Status(), strings.TrimSpace(string(resp.Body)))
	}
	fmt.Printf("%screated\n", prefix)
	return nil
}

// rewriteStoreReferences writes, in the configuration of the object, the
// store keyword of its sync resources and its restore_from naming one of the
// stores bare as the path of its store object, scopes included.
func (t *CmdObjectConfigMigrate) rewriteStoreReferences(c *client.T, p naming.Path, names []string) error {
	b, err := configFile(c, p)
	if err != nil {
		return err
	}
	cfg, err := xconfig.NewObject("", b)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	sets := storeReferenceSets(cfg, names)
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
	backup, err := backupConfig(objectBackupName(p), b)
	if err != nil {
		return fmt.Errorf("%s: keep a copy of the configuration before changing it: %w", p, err)
	}
	fmt.Printf("%sthe configuration as it was is kept in %s\n", prefix, backup)
	return patchConfig(c, p, sets, nil)
}

// storeReferenceSets returns the keyword updates writing the references of
// the configuration to the stores named bare as the paths of their store
// objects.
func storeReferenceSets(cfg *xconfig.T, names []string) []string {
	objectRef := func(name string) string {
		return naming.Path{Namespace: naming.NsSys, Kind: naming.KindStore, Name: name}.String()
	}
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
				if len(fields) == 3 && slices.Contains(names, fields[0]) {
					fields[0] = objectRef(fields[0])
					sets = append(sets, fmt.Sprintf("%s.%s=%s", section, option, strings.Join(fields, " ")))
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
				if name := strings.TrimSpace(v); slices.Contains(names, name) {
					sets = append(sets, fmt.Sprintf("%s.%s=%s", section, option, objectRef(name)))
				}
			}
		}
	}
	return sets
}

// reportSecStores reports the stores declared in the secs: they still work,
// and a store object of the namespace of the sec replaces each, its keys
// copied from the sec, which a migration leaves to the administrator of the
// namespace.
func (t *CmdObjectConfigMigrate) reportSecStores(c *client.T, paths naming.Paths) {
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
			name, ok := strings.CutPrefix(section, backup.SectionPrefix)
			if !ok {
				continue
			}
			target := naming.Path{Namespace: p.Namespace, Kind: naming.KindStore, Name: name}
			fmt.Printf("%s: %s is kept: the store object %s replaces it, its keywords in its DEFAULT section and the keys they read added to it, the syncs naming it from %s %s written ./store/%s\n", p, section, target, p, section, name)
		}
	}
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
