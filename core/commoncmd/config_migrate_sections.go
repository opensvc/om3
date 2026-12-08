package commoncmd

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/key"
)

// sectionKind is a kind of object made of a section of the cluster
// configuration v2 had, <kind>#<name>, which om reads as it is: the
// migration makes the system/<kind>/<name> objects of the sections when the
// user opts in with its flag, and lists them otherwise.
type sectionKind struct {
	kind naming.Kind

	// plural names the sections in the messages, as "the networks".
	plural string

	// flag is the option of the migrate command opting in.
	flag string

	// compat is the level of the agent knowing the kind.
	compat uint64

	// share adds share = * to the objects: a network or a pool of the
	// cluster configuration is every namespace's.
	share bool
}

var (
	networkSectionKind = sectionKind{kind: naming.KindNetwork, plural: "networks", flag: "--networks", compat: agentinfo.ConfigCompatNetworkKind, share: true}
	arraySectionKind   = sectionKind{kind: naming.KindArray, plural: "arrays", flag: "--arrays", compat: agentinfo.ConfigCompatArrayKind}
	poolSectionKind    = sectionKind{kind: naming.KindPool, plural: "pools", flag: "--pools", compat: agentinfo.ConfigCompatArrayKind, share: true}
	switchSectionKind  = sectionKind{kind: naming.KindSwitch, plural: "switches", flag: "--switches", compat: agentinfo.ConfigCompatSwitchKind}
)

// networkMigrationDoc says what the migration of the cluster configuration
// does of its networks, in the words of the help of the command.
const networkMigrationDoc = "With --networks, a network#<name> section of the cluster configuration becomes the network object " +
	"system/network/<name>, its keywords, the subnets allocated to the nodes included, in the DEFAULT section and share = * added, " +
	"and the section is deleted. The network keyword of the resources, naming a network by its name, is kept. " +
	"It waits for every node to run an agent knowing the network kind: until then, the sections stay where every node reads them. " +
	"Without --networks, the sections are kept and listed."

// arrayMigrationDoc says what the migration of the cluster configuration
// does of its arrays, in the words of the help of the command.
const arrayMigrationDoc = "With --arrays, an array#<name> section of the cluster configuration becomes the array object " +
	"system/array/<name>, its keywords in the DEFAULT section, and the section is deleted. " +
	"The keywords naming a key of a sec, from <sec> key <key>, are kept as written. " +
	"The array keyword of the pools and of the disks, naming an array by its name, is kept. " +
	"It waits for every node to run an agent knowing the array kind: until then, the sections stay where every node reads them. " +
	"Without --arrays, the sections are kept and listed."

// poolMigrationDoc says what the migration of the cluster configuration
// does of its pools, in the words of the help of the command.
const poolMigrationDoc = "With --pools, a pool#<name> section of the cluster configuration becomes the pool object " +
	"system/pool/<name>, its keywords in the DEFAULT section and share = * added, and the section is deleted. " +
	"The pool keyword of the volumes, naming a pool by its name, is kept. " +
	"It waits for every node to run an agent knowing the pool kind: until then, the sections stay where every node reads them. " +
	"Without --pools, the sections are kept and listed."

// switchMigrationDoc says what the migration of the cluster configuration
// does of its switches, in the words of the help of the command.
const switchMigrationDoc = "With --switches, a switch#<name> section of the cluster configuration becomes the switch object " +
	"system/switch/<name>, its keywords in the DEFAULT section, and the section is deleted. " +
	"The keywords naming a key of a sec, from <sec> key <key>, and the path of a private key file are kept as written. " +
	"Its push is then the job of the object, which one node runs. " +
	"It waits for every node to run an agent knowing the switch kind: until then, the sections stay where every node reads them. " +
	"Without --switches, the sections are kept and listed."

// objectConfig returns the configuration of the object of the section of
// the cluster configuration: the options of the section, scopes included,
// as written, in the DEFAULT section, and share = * for a kind every
// namespace uses.
func (k sectionKind) objectConfig(cfg *xconfig.T, section string) []byte {
	var buf bytes.Buffer
	buf.WriteString("[DEFAULT]\n")
	for _, option := range cfg.Keys(section) {
		v, _ := cfg.GetStrict(key.New(section, option))
		fmt.Fprintf(&buf, "%s = %s\n", option, strings.ReplaceAll(v, "\n", "\n    "))
	}
	if k.share {
		buf.WriteString("share = *\n")
	}
	return buf.Bytes()
}

// sameOptions says the object of cfg says what the section does, share
// included, and nothing else, but its id.
func (k sectionKind) sameOptions(cfg, cluster *xconfig.T, section string) bool {
	want, err := xconfig.NewObject("", k.objectConfig(cluster, section))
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

// migrateSections writes the <kind>#<name> sections of the cluster
// configuration as objects of the system namespace, and deletes the
// sections, when the user opts in. Otherwise it lists them. It says whether
// it had a section to migrate.
//
// The references name the objects by their name, which names the object
// once it exists, so no reference is written. It is refused while a node
// runs an agent not knowing the kind: that node reads the sections alone,
// and a section deleted under it would leave it with nothing. The objects
// are created first and the sections deleted next: a node reads each, by
// its section or by its object, at every step.
func (t *CmdObjectConfigMigrate) migrateSections(c *client.T, cluster []byte, k sectionKind, asked bool) (bool, error) {
	cfg, err := xconfig.NewObject("", cluster)
	if err != nil {
		return false, fmt.Errorf("cluster: %w", err)
	}
	prefix := k.kind.String() + "#"
	sections := make([]string, 0)
	names := make([]string, 0)
	for _, section := range cfg.SectionStrings() {
		if name, ok := strings.CutPrefix(section, prefix); ok {
			sections = append(sections, section)
			names = append(names, name)
		}
	}
	if len(sections) == 0 {
		return false, nil
	}
	if !asked {
		fmt.Printf("the %s %s are kept as sections of the cluster configuration: %s makes them system/%s objects\n", k.plural, strings.Join(names, ", "), k.flag, k.kind)
		return false, nil
	}
	if behind, err := nodesBehindCompat(c, k.compat); err != nil {
		return false, err
	} else if len(behind) > 0 {
		fmt.Printf("the %s %s are kept as sections: the nodes %s run an agent not knowing the %s kind, upgrade them and migrate again\n", k.plural, strings.Join(names, ", "), strings.Join(behind, ", "), k.kind)
		return false, nil
	}
	deletes := make([]string, 0, len(sections))
	for i, section := range sections {
		p := naming.Path{Namespace: naming.NsSys, Kind: k.kind, Name: names[i]}
		ok, err := t.createSectionObject(c, k, p, cfg, section)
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
		fmt.Printf("%s: delete %s\n", naming.Cluster, section)
	}
	if t.DryRun {
		return true, nil
	}
	// A section deleted is gone from the cluster configuration as a keyword
	// the rules rewrite is: the same copy is kept first.
	if err := t.kept.keep(objectBackupName(naming.Cluster), naming.Cluster.String(), naming.Cluster.String()+": ", cluster); err != nil {
		return true, err
	}
	return true, patchConfig(c, naming.Cluster, nil, deletes)
}

// createSectionObject creates the object p of the section, unless it
// exists: an object written before, by hand or by a former migration, is
// kept as it is, and the section migrated to it when it says the same
// keywords. It says whether the section is migrated.
func (t *CmdObjectConfigMigrate) createSectionObject(c *client.T, k sectionKind, p naming.Path, cluster *xconfig.T, section string) (bool, error) {
	prefix := p.String() + ": "
	if current, err := configFile(c, p); err == nil {
		cfg, err := xconfig.NewObject("", current)
		if err != nil || !k.sameOptions(cfg, cluster, section) {
			fmt.Printf("%sexists with other keywords: the %s section is kept, unset what you do not mean and migrate again\n", prefix, section)
			fmt.Printf("%sa bare name reads the object meanwhile, not the %s section\n", prefix, section)
			return false, nil
		}
		fmt.Printf("%sexists, kept as it is: the %s section is migrated to it\n", prefix, section)
		return true, nil
	}
	b := k.objectConfig(cluster, section)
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
