package commoncmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/key"
)

// nodeSwitchMigrationDoc says what the migration of a node configuration
// does of its switches, in the words of the help of the command.
const nodeSwitchMigrationDoc = "With --switches, a switch#<name> section of the node configuration becomes the switch object " +
	"system/switch/<name>, its keywords in the DEFAULT section and nodes = <node> added, and the section is deleted: " +
	"the node is the one reaching the switch. A switch object of that name saying the same keywords already, " +
	"as the one another node's section made, gets the node added to its nodes; one saying other keywords is kept, " +
	"and so is the section. Its push is then the job of the object, which one of its nodes runs. " +
	"It waits for every node to run an agent knowing the switch kind. " +
	"Without --switches, the sections are kept and listed."

// migrateNodeSwitches writes the switch#<name> sections of the configuration
// b of the node as switch objects of the system namespace, whose nodes
// keyword names the node, and deletes the sections, when the user opts in.
// Otherwise it lists them. It says whether it had a section to migrate.
//
// The nodes of v2 each declared, in their own configuration, the switches
// they reached, the same switch in several of them: the first section makes
// the object, and the next ones, saying the same keywords, add their node to
// it. A section saying other keywords is kept, as it names another switch
// under the same name, or the same one differently, which the user sorts.
func (t *CmdNodeConfigMigrate) migrateNodeSwitches(c *client.T, nodename, prefix string, b []byte) (bool, error) {
	cfg, err := xconfig.NewObject("", b)
	if err != nil {
		return false, fmt.Errorf("%s: %w", nodename, err)
	}
	sections := make([]string, 0)
	names := make([]string, 0)
	for _, section := range cfg.SectionStrings() {
		if name, ok := strings.CutPrefix(section, "switch#"); ok {
			sections = append(sections, section)
			names = append(names, name)
		}
	}
	if len(sections) == 0 {
		return false, nil
	}
	k := switchSectionKind
	if !t.Switches {
		fmt.Printf("%sthe switches %s are kept as sections of the node configuration: %s makes them system/switch objects\n", prefix, strings.Join(names, ", "), k.flag)
		return false, nil
	}
	if behind, err := nodesBehindCompat(c, k.compat); err != nil {
		return false, err
	} else if len(behind) > 0 {
		fmt.Printf("%sthe switches %s are kept as sections: the nodes %s run an agent not knowing the switch kind, upgrade them and migrate again\n", prefix, strings.Join(names, ", "), strings.Join(behind, ", "))
		return false, nil
	}
	deletes := make([]string, 0, len(sections))
	for i, section := range sections {
		p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindSwitch, Name: names[i]}
		ok, err := t.nodeSwitchObject(c, nodename, p, cfg, section)
		if err != nil {
			return false, err
		}
		if ok {
			deletes = append(deletes, section)
		}
	}
	if len(deletes) == 0 {
		return false, nil
	}
	for _, section := range deletes {
		fmt.Printf("%s: delete %s\n", nodename, section)
	}
	if t.DryRun {
		return true, nil
	}
	// A section deleted is gone from the node configuration as a keyword
	// the rules rewrite is: the same copy is kept first.
	if err := t.kept.keep(nodeBackupName(nodename), nodename, nodename+": ", b); err != nil {
		return true, err
	}
	resp, err := c.PatchNodeConfigWithResponse(context.Background(), nodename, &api.PatchNodeConfigParams{Delete: &deletes})
	if err != nil {
		return true, fmt.Errorf("%s: %w", nodename, err)
	}
	if resp.StatusCode() != 200 {
		return true, fmt.Errorf("%s: %s: %s", nodename, resp.Status(), strings.TrimSpace(string(resp.Body)))
	}
	fmt.Printf("%s: committed\n", nodename)
	return true, nil
}

// nodeSwitchObject makes the switch object p of the section of the node
// configuration, with nodes = <node>, or adds the node to the nodes of the
// object of that name saying the same keywords. It says whether the section
// is migrated.
func (t *CmdNodeConfigMigrate) nodeSwitchObject(c *client.T, nodename string, p naming.Path, cfg *xconfig.T, section string) (bool, error) {
	prefix := p.String() + ": "
	want := nodeSwitchObjectConfig(cfg, section, nodename)
	current, err := configFile(c, p)
	if err != nil && !errors.Is(err, errConfigNotFound) {
		return false, err
	}
	if err != nil {
		fmt.Printf("%screate from the %s section of the %s configuration:\n%s", prefix, section, nodename, indent(string(want)))
		if t.DryRun {
			return true, nil
		}
		waitLocal := true
		resp, err := c.PostObjectConfigFileWithBodyWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &api.PostObjectConfigFileParams{WaitLocal: &waitLocal}, "application/octet-stream", bytes.NewReader(want))
		if err != nil {
			return false, fmt.Errorf("%s: %w", p, err)
		}
		if resp.StatusCode() != 204 && resp.StatusCode() != 200 {
			return false, fmt.Errorf("%s: create: %s: %s", p, resp.Status(), strings.TrimSpace(string(resp.Body)))
		}
		fmt.Printf("%screated\n", prefix)
		return true, nil
	}
	have, err := xconfig.NewObject("", current)
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	wantCfg, err := xconfig.NewObject("", want)
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	if !maps.Equal(switchOptions(have), switchOptions(wantCfg)) {
		fmt.Printf("%sexists with other keywords: the %s section of %s is kept, unset what you do not mean and migrate again\n", prefix, section, nodename)
		fmt.Printf("%sa bare name reads the object meanwhile, not the %s section\n", prefix, section)
		return false, nil
	}
	nodes, _ := have.GetStrict(key.New("DEFAULT", "nodes"))
	words := strings.Fields(nodes)
	if nodes == "" || slices.Contains(words, "*") || slices.Contains(words, nodename) {
		fmt.Printf("%sexists with the same keywords and %s in its nodes: the %s section is migrated to it\n", prefix, nodename, section)
		return true, nil
	}
	set := "nodes=" + strings.Join(append(words, nodename), " ")
	fmt.Printf("%sexists with the same keywords: set %s, the %s section of %s migrated to it\n", prefix, set, section, nodename)
	if t.DryRun {
		return true, nil
	}
	if err := t.kept.keep(objectBackupName(p), p.String(), prefix, current); err != nil {
		return false, err
	}
	if err := patchConfig(c, p, []string{set}, nil); err != nil {
		return false, err
	}
	return true, nil
}

// nodeSwitchObjectConfig returns the configuration of the switch object of
// the section of the node configuration: the options of the section, scopes
// included, as written, in the DEFAULT section, and nodes = <node>, the node
// reaching the switch.
func nodeSwitchObjectConfig(cfg *xconfig.T, section, nodename string) []byte {
	b := switchSectionKind.objectConfig(cfg, section)
	return append(b, []byte("nodes = "+nodename+"\n")...)
}

// switchOptions returns the keywords of the DEFAULT section of a switch
// object, but its id and its nodes: two nodes declaring the same switch
// differ by their names alone.
func switchOptions(c *xconfig.T) map[string]string {
	m := make(map[string]string)
	for _, option := range c.Keys("DEFAULT") {
		if option == "id" || option == "nodes" {
			continue
		}
		v, _ := c.GetStrict(key.New("DEFAULT", option))
		m[option] = v
	}
	return m
}
