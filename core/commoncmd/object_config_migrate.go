package commoncmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clientcontext"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/homedir"
)

type (
	CmdObjectConfigMigrate struct {
		OptsGlobal
		OptsLock
		DryRun bool

		// Networks makes network objects of the network sections of
		// the cluster configuration.
		Networks bool

		// Arrays makes array objects of the array sections of the
		// cluster configuration.
		Arrays bool

		// Pools makes pool objects of the pool sections of the
		// cluster configuration.
		Pools bool

		// Switches makes switch objects of the switch sections of
		// the cluster configuration.
		Switches bool

		// kept are the copies of the configurations this run took.
		kept configCopies
	}

	// configCopies are the configurations a run of a migration kept a
	// copy of, by their name under the backup directory.
	configCopies map[string]struct{}
)

// Run writes the configurations of the selected objects in the shape om reads
// them in.
//
// The changes land through the configuration update path, so a migration is
// weighed like any other write: the same validation, the same policy, the same
// claim on a pool.
func (t *CmdObjectConfigMigrate) Run(kind string) error {
	mergedSelector := MergeSelector("", t.ObjectSelector, kind, "")
	c, err := client.New()
	if err != nil {
		return err
	}
	sel := objectselector.New(mergedSelector, objectselector.WithClient(c))
	paths, err := sel.MustExpand()
	if err != nil {
		return err
	}
	for _, p := range paths {
		if err := t.migratePath(c, p, len(paths) > 1); err != nil {
			return err
		}
	}
	return nil
}

// migratePath migrates the configuration of the object p: its keywords by
// the rules of its kind, and, for the cluster configuration, its sections
// and the listener certificate of v2.
//
// Whether there was nothing to migrate is said once, after the last of
// them: said by the rules alone, it read as the verdict of the command above
// the sections it migrated next.
func (t *CmdObjectConfigMigrate) migratePath(c *client.T, p naming.Path, prefixed bool) error {
	prefix := ""
	if prefixed {
		prefix = p.String() + ": "
	}
	changed, err := t.migrate(c, p, prefix)
	if err != nil {
		return err
	}
	if p.Kind == naming.KindCcfg {
		also, err := t.migrateCluster(c, p)
		if err != nil {
			return err
		}
		changed = changed || also
	}
	if !changed {
		fmt.Printf("%snothing to migrate\n", prefix)
	}
	return nil
}

// migrateCluster makes objects of the sections of the cluster configuration
// p, and lists the listener certificate of v2. It says whether any of them
// had a change to make.
//
// The configuration is read again before each: the one before wrote what it
// changed.
func (t *CmdObjectConfigMigrate) migrateCluster(c *client.T, p naming.Path) (bool, error) {
	phases := []func(b []byte) (bool, error){
		// The stores of the cluster configuration become objects, read
		// after the rules wrote what they changed.
		func(b []byte) (bool, error) { return t.migrateStores(c, b) },
		func(b []byte) (bool, error) { return t.migrateSections(c, b, networkSectionKind, t.Networks) },
		func(b []byte) (bool, error) { return t.migrateSections(c, b, arraySectionKind, t.Arrays) },
		func(b []byte) (bool, error) { return t.migrateSections(c, b, poolSectionKind, t.Pools) },
		func(b []byte) (bool, error) { return t.migrateSections(c, b, switchSectionKind, t.Switches) },
		func(b []byte) (bool, error) { return t.migrateListenerCertV2(c, p, b) },
	}
	changed := false
	for _, phase := range phases {
		b, err := configFile(c, p)
		if err != nil {
			return changed, err
		}
		ok, err := phase(b)
		if err != nil {
			return changed, err
		}
		changed = changed || ok
	}
	return changed, nil
}

// migrate applies the migration rules of its kind to the configuration of
// the object p. It says whether they had a change to make.
func (t *CmdObjectConfigMigrate) migrate(c *client.T, p naming.Path, prefix string) (bool, error) {
	b, err := configFile(c, p)
	if err != nil {
		return false, err
	}
	o, err := object.New(p, object.WithConfigData(b), object.WithVolatile(true))
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	configurer, ok := o.(object.Configurer)
	if !ok {
		return false, fmt.Errorf("%s: a %s has no configuration to migrate", p, p.Kind)
	}
	rules := object.MigrationRulesOf(p.Kind)
	m := rules.Apply(configurer.Config())
	if m.Compat > 0 {
		// What the rules write is read by the agents of that level: the
		// other rules apply alone while a node runs an older one.
		behind, err := nodesBehindCompat(c, m.Compat)
		if err != nil {
			return false, err
		}
		if len(behind) > 0 {
			m = rules.ApplyUpTo(configurer.Config(), m.Compat-1)
			for _, s := range m.Waiting {
				fmt.Printf("%s%s: upgrade %s, and migrate again\n", prefix, s, strings.Join(behind, ", "))
			}
		}
	}
	sets, unsets, deletes, ok := showMigration(prefix, m)
	if !ok || t.DryRun {
		return ok, nil
	}
	if err := t.kept.keep(objectBackupName(p), p.String(), prefix, b); err != nil {
		return true, err
	}
	params := api.PatchObjectConfigParams{}
	params.Set = &sets
	params.Unset = &unsets
	params.Delete = &deletes
	response, err := c.PatchObjectConfigWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &params)
	if err != nil {
		return true, err
	}
	switch response.StatusCode() {
	case 200:
		committed, err := response.JSON200.AsCommitted()
		if err != nil {
			return true, fmt.Errorf("%s: %w", p, err)
		}
		if committed.IsChanged {
			fmt.Printf("%scommitted\n", prefix)
		} else {
			fmt.Printf("%sunchanged\n", prefix)
		}
	case 400:
		return true, fmt.Errorf("%s: %s", p, *response.JSON400)
	case 401:
		return true, fmt.Errorf("%s: %s", p, *response.JSON401)
	case 403:
		return true, fmt.Errorf("%s: %s", p, *response.JSON403)
	case 404:
		return true, fmt.Errorf("%s: %s", p, *response.JSON404)
	case 409:
		return true, fmt.Errorf("%s: %s", p, *response.JSON409)
	case 500:
		return true, fmt.Errorf("%s: %s", p, *response.JSON500)
	default:
		return true, fmt.Errorf("%s: unexpected response: %s", p, response.Status())
	}
	return true, nil
}

// errConfigNotFound is the error of configFile for an object the node has
// no configuration of.
var errConfigNotFound = errors.New("no such object")

// configFile is the configuration of an object, as the node holding it has
// it.
func configFile(c *client.T, p naming.Path) ([]byte, error) {
	params := api.GetObjectConfigFileParams{}
	resp, err := c.GetObjectConfigFileWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &params)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	switch resp.StatusCode() {
	case 200:
		return resp.Body, nil
	case 404:
		return nil, fmt.Errorf("%s: read the configuration: %w: %s", p, errConfigNotFound, strings.TrimSpace(string(resp.Body)))
	default:
		return nil, fmt.Errorf("%s: read the configuration: %s: %s", p, resp.Status(), strings.TrimSpace(string(resp.Body)))
	}
}

// showMigration prints what a migration changes, and what it refuses, and
// returns the changes as the parameters of a configuration update. It
// returns false when there is nothing to change, which its caller says once
// it knows nothing else of the command has a change to make.
func showMigration(prefix string, m object.Migration) (sets, unsets, deletes []string, ok bool) {
	for _, s := range m.Refusals {
		fmt.Printf("%s%s\n", prefix, s)
	}
	if len(m.Sets) == 0 && len(m.Unsets) == 0 && len(m.Deletes) == 0 {
		return nil, nil, nil, false
	}
	for _, s := range m.Notes {
		fmt.Printf("%s%s\n", prefix, s)
	}
	sets = make([]string, 0, len(m.Sets))
	for _, op := range m.Sets {
		sets = append(sets, fmt.Sprintf("%s=%s", op.Key, op.Value))
	}
	unsets = make([]string, 0, len(m.Unsets))
	for _, k := range m.Unsets {
		unsets = append(unsets, k.String())
	}
	deletes = append(make([]string, 0, len(m.Deletes)), m.Deletes...)
	for _, s := range sets {
		fmt.Printf("%sset %s\n", prefix, s)
	}
	for _, s := range unsets {
		fmt.Printf("%sunset %s\n", prefix, s)
	}
	for _, s := range deletes {
		fmt.Printf("%sdelete %s\n", prefix, s)
	}
	return sets, unsets, deletes, true
}

// ObjectConfigMigrateLong is the help of the config migrate command of a kind
// of object, listing the rules it applies.
func ObjectConfigMigrateLong(kind string) string {
	rules := object.MigrationRulesOf(naming.Kind(kind))
	if naming.Kind(kind) == naming.KindCcfg {
		rules = append(slices.Clone(rules), object.MigrationRule{Doc: storeMigrationDoc}, object.MigrationRule{Doc: networkMigrationDoc}, object.MigrationRule{Doc: arrayMigrationDoc}, object.MigrationRule{Doc: poolMigrationDoc}, object.MigrationRule{Doc: switchMigrationDoc})
	}
	return configMigrateLong(rules)
}

// NodeConfigMigrateLong is the help of the node config migrate command,
// listing the rules it applies.
func NodeConfigMigrateLong() string {
	return configMigrateLong(append(slices.Clone(object.NodeMigrationRules), object.MigrationRule{Doc: nodeSwitchMigrationDoc}))
}

// configMigrateLong is the help of a config migrate command, listing the
// rules it applies.
func configMigrateLong(rules object.MigrationRules) string {
	return `Write the configuration in the shape om reads it in.

A configuration written for an older agent describes things this one no longer
reads that way. What it asked for is still possible, in another shape, and
this writes that shape: the configuration says the same thing afterwards, in
words om reads. What changes is printed, and what no rule can write is printed
with the reason, and kept.

The rules:

` + rules.Doc(78) + `
The changes land as a configuration update, so they are weighed like any other
write. The configuration as it was is kept under the backup directory of the
node this runs on, or under ~/.config/opensvc/backup for a caller reaching the
cluster through a context or the user socket, and where it was kept is printed.
--dry-run prints the changes and writes nothing.`
}

// objectBackupName is where the configuration of an object is kept under the
// backup directory: where it is under the configuration directory.
func objectBackupName(p naming.Path) string {
	name := p.ConfigFile()
	if rel, err := filepath.Rel(rawconfig.Paths.Etc, name); err == nil {
		return rel
	}
	return filepath.Base(name)
}

// keep keeps a copy of the configuration b of owner, under the backup
// directory at name, before the first change the run makes to it, and
// prints where.
//
// A configuration the run changed already is not copied again: the copy it
// has is the configuration as it was before the migration, where a later
// phase reads it changed, and a copy taken within the same second has the
// same name, which would replace the first.
func (t *configCopies) keep(name, owner, prefix string, b []byte) error {
	if _, ok := (*t)[name]; ok {
		return nil
	}
	backup, err := backupConfig(name, b)
	if err != nil {
		// A change nothing can undo is not one to make: the configuration
		// this rewrites is the only copy of what it was.
		return fmt.Errorf("%s: keep a copy of the configuration before changing it: %w", owner, err)
	}
	if *t == nil {
		*t = make(configCopies)
	}
	(*t)[name] = struct{}{}
	fmt.Printf("%sthe configuration as it was is kept in %s\n", prefix, backup)
	return nil
}

// backupConfig keeps a configuration as it is now, under the backup directory
// at name, and answers where it kept it.
//
// It is written where this command runs, which is where whoever runs it will
// look for it, and under the backup directory of the node, beside what every
// other command that replaces a configuration leaves there. A remote caller,
// which may not write the node directories, keeps it under its own
// configuration directory instead. The time it was taken ends the name: a
// migration asked twice keeps both.
func backupConfig(name string, b []byte) (string, error) {
	dir := rawconfig.Paths.Backup
	if clientcontext.IsRemote() {
		var err error
		if dir, err = homedir.Expand(clientcontext.ConfigFolder + "backup"); err != nil {
			return "", err
		}
	}
	name = filepath.Join(dir, name) + "." + time.Now().Format("2006-01-02T15:04:05")
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return "", err
	}
	if err := os.WriteFile(name, b, 0600); err != nil {
		return "", err
	}
	return name, nil
}
