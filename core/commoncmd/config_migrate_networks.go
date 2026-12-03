package commoncmd

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/key"
)

// networkMigrationDoc says what the migration of the cluster configuration
// does of its networks, in the words of the help of the command.
const networkMigrationDoc = "With --networks, a network#<name> section of the cluster configuration becomes the network object " +
	"system/network/<name>, its keywords, the subnets allocated to the nodes included, in the DEFAULT section and share = * added, " +
	"and the section is deleted. The network keyword of the resources, naming a network by its name, is kept. " +
	"It waits for every node to run an agent knowing the network kind: until then, the sections stay where every node reads them. " +
	"Without --networks, the sections are kept and listed."

// networkSectionPrefix is the prefix of the sections of the cluster
// configuration declaring a network.
const networkSectionPrefix = "network#"

// networkObjectConfig returns the configuration of the network object of
// the network#<name> section of the cluster configuration: the options of
// the section, scopes included, as written, in the DEFAULT section, and
// share = *, as a network of the cluster configuration is every
// namespace's.
func networkObjectConfig(cfg *xconfig.T, section string) []byte {
	var buf bytes.Buffer
	buf.WriteString("[DEFAULT]\n")
	for _, option := range cfg.Keys(section) {
		v, _ := cfg.GetStrict(key.New(section, option))
		fmt.Fprintf(&buf, "%s = %s\n", option, strings.ReplaceAll(v, "\n", "\n    "))
	}
	buf.WriteString("share = *\n")
	return buf.Bytes()
}

// sameNetworkOptions says the network object of cfg says what the section
// does, share included, and nothing else, but its id.
func sameNetworkOptions(cfg, cluster *xconfig.T, section string) bool {
	want, err := xconfig.NewObject("", networkObjectConfig(cluster, section))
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

// migrateNetworks writes the networks of the cluster configuration as
// network objects of the system namespace, and deletes their sections,
// when the user opts in with --networks. Otherwise it lists them.
//
// The resources name a network by its name, which names the object once it
// exists, so no reference is written. It is refused while a node runs an
// agent not knowing the network kind: that node reads the sections alone,
// and a section deleted under it would leave its addresses with no network.
// The objects are created first and the sections deleted next: a node sets
// up a network, by its section or by its object, at every step.
func (t *CmdObjectConfigMigrate) migrateNetworks(c *client.T, cluster []byte) error {
	cfg, err := xconfig.NewObject("", cluster)
	if err != nil {
		return fmt.Errorf("cluster: %w", err)
	}
	sections := make([]string, 0)
	names := make([]string, 0)
	for _, section := range cfg.SectionStrings() {
		if name, ok := strings.CutPrefix(section, networkSectionPrefix); ok {
			sections = append(sections, section)
			names = append(names, name)
		}
	}
	if len(sections) == 0 {
		return nil
	}
	if !t.Networks {
		fmt.Printf("the networks %s are kept as sections of the cluster configuration: --networks makes them system/network objects\n", strings.Join(names, ", "))
		return nil
	}
	if behind, err := nodesBehindCompat(c, node.CompatNetworkKind); err != nil {
		return err
	} else if len(behind) > 0 {
		fmt.Printf("the networks %s are kept as sections: the nodes %s run an agent not knowing the network kind, upgrade them and migrate again\n", strings.Join(names, ", "), strings.Join(behind, ", "))
		return nil
	}
	deletes := make([]string, 0, len(sections))
	for i, section := range sections {
		p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindNetwork, Name: names[i]}
		ok, err := t.createNetworkObject(c, p, cfg, section)
		if err != nil {
			return err
		}
		if ok {
			deletes = append(deletes, section)
		}
	}
	if len(deletes) == 0 {
		return nil
	}
	for _, section := range deletes {
		fmt.Printf("%s: delete %s\n", naming.Cluster, section)
	}
	if t.DryRun {
		return nil
	}
	return patchConfig(c, naming.Cluster, nil, deletes)
}

// createNetworkObject creates the network object p of the section, unless
// it exists: a network object written before, by hand or by a former
// migration, is kept as it is, and the section migrated to it when it says
// the same keywords. It says whether the section is migrated.
func (t *CmdObjectConfigMigrate) createNetworkObject(c *client.T, p naming.Path, cluster *xconfig.T, section string) (bool, error) {
	prefix := p.String() + ": "
	if current, err := configFile(c, p); err == nil {
		cfg, err := xconfig.NewObject("", current)
		if err != nil || !sameNetworkOptions(cfg, cluster, section) {
			fmt.Printf("%sexists with other keywords: the %s section is kept, unset what you do not mean and migrate again\n", prefix, section)
			return false, nil
		}
		fmt.Printf("%sexists, kept as it is: the %s section is migrated to it\n", prefix, section)
		return true, nil
	}
	b := networkObjectConfig(cluster, section)
	fmt.Printf("%screate from the %s section of the cluster configuration:\n%s", prefix, section, indent(string(b)))
	if t.DryRun {
		return true, nil
	}
	waitLocal := true
	resp, err := c.PostObjectConfigFileWithBodyWithResponse(context.Background(), p.Namespace, p.Kind, p.Name, &api.PostObjectConfigFileParams{WaitLocal: &waitLocal}, "application/octet-stream", bytes.NewReader(b))
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	if resp.StatusCode() != 204 && resp.StatusCode() != 200 {
		return false, fmt.Errorf("%s: create: %s: %s", p, resp.Status(), strings.TrimSpace(string(resp.Body)))
	}
	fmt.Printf("%screated\n", prefix)
	return true, nil
}
