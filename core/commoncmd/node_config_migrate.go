package commoncmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clientcontext"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/hostname"
)

type (
	CmdNodeConfigMigrate struct {
		NodeSelector string
		DryRun       bool

		// Switches makes switch objects of the switch sections of the
		// node configuration.
		Switches bool

		// kept are the copies of the configurations this run took.
		kept configCopies
	}
)

// Run writes the configurations of the selected nodes in the shape om reads
// them in, as CmdObjectConfigMigrate does for objects.
func (t *CmdNodeConfigMigrate) Run() error {
	if t.NodeSelector == "" {
		if clientcontext.IsSet() {
			return fmt.Errorf("--node must be set")
		}
		t.NodeSelector = hostname.Hostname()
	}
	c, err := client.New()
	if err != nil {
		return err
	}
	nodenames, err := nodeselector.New(t.NodeSelector, nodeselector.WithClient(c)).Expand()
	if errors.Is(err, nodeselector.ErrClusterNodeCacheEmpty) {
		nodenames = []string{hostname.Hostname()}
	} else if err != nil {
		return err
	}
	var errs error
	for _, nodename := range nodenames {
		errs = errors.Join(errs, t.migrate(c, nodename, len(nodenames) > 1))
	}
	return errs
}

func (t *CmdNodeConfigMigrate) migrate(c *client.T, nodename string, prefixed bool) error {
	prefix := ""
	if prefixed {
		prefix = nodename + ": "
	}
	b, err := nodeConfigFile(c, nodename)
	if err != nil {
		return err
	}
	n, err := object.NewNode(object.WithConfigData(b), object.WithVolatile(true))
	if err != nil {
		return fmt.Errorf("%s: %w", nodename, err)
	}
	// om reads the node configuration merged with the cluster one: the
	// rules read it beside the cluster configuration, not to write a
	// keyword the cluster configuration shadows where om would read it.
	// A cluster with no cluster configuration has none to shadow anything.
	var cluster *xconfig.T
	if cb, err := configFile(c, naming.Cluster); errors.Is(err, errConfigNotFound) {
		// read the node configuration alone
	} else if err != nil {
		return fmt.Errorf("%s: %w", nodename, err)
	} else if ccfg, err := object.NewCluster(object.WithConfigData(cb), object.WithVolatile(true)); err != nil {
		return fmt.Errorf("%s: %w", nodename, err)
	} else {
		cluster = ccfg.Config()
	}
	m := object.MigrateNodeConfigBeside(n.Config(), cluster)
	sets, unsets, deletes, changed := showMigration(prefix, m)
	if changed && !t.DryRun {
		if err := t.patchNode(c, nodename, prefix, b, sets, unsets, deletes); err != nil {
			return err
		}
		if b, err = nodeConfigFile(c, nodename); err != nil {
			return err
		}
	}
	switched, err := t.migrateNodeSwitches(c, nodename, prefix, b)
	if err != nil {
		return err
	}
	if !changed && !switched {
		// Said once the switches are known to have none to migrate either:
		// said by the rules alone, it read as the verdict of the command
		// above the switches it migrated next.
		fmt.Printf("%snothing to migrate\n", prefix)
	}
	return nil
}

// patchNode writes the changes of the migration rules to the configuration
// b of the node, a copy of b kept first.
func (t *CmdNodeConfigMigrate) patchNode(c *client.T, nodename, prefix string, b []byte, sets, unsets, deletes []string) error {
	if err := t.kept.keep(nodeBackupName(nodename), nodename, prefix, b); err != nil {
		return err
	}
	params := api.PatchNodeConfigParams{
		Set:    &sets,
		Unset:  &unsets,
		Delete: &deletes,
	}
	response, err := c.PatchNodeConfigWithResponse(context.Background(), nodename, &params)
	if err != nil {
		return err
	}
	switch response.StatusCode() {
	case 200:
		if response.JSON200.IsChanged {
			fmt.Printf("%scommitted\n", prefix)
		} else {
			fmt.Printf("%sunchanged\n", prefix)
		}
	case 400:
		return fmt.Errorf("%s: %s", nodename, *response.JSON400)
	case 401:
		return fmt.Errorf("%s: %s", nodename, *response.JSON401)
	case 403:
		return fmt.Errorf("%s: %s", nodename, *response.JSON403)
	case 500:
		return fmt.Errorf("%s: %s", nodename, *response.JSON500)
	default:
		return fmt.Errorf("%s: unexpected response: %s", nodename, response.Status())
	}
	return nil
}

// nodeBackupName is where the configuration of a node is kept under the
// backup directory.
func nodeBackupName(nodename string) string {
	return "node.conf." + nodename
}

// nodeConfigFile is the configuration of a node, as the node has it.
func nodeConfigFile(c *client.T, nodename string) ([]byte, error) {
	params := api.GetNodeConfigFileParams{}
	resp, err := c.GetNodeConfigFileWithResponse(context.Background(), nodename, &params)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", nodename, err)
	}
	if resp.StatusCode() != 200 {
		return nil, fmt.Errorf("%s: read the configuration: %s: %s", nodename, resp.Status(), strings.TrimSpace(string(resp.Body)))
	}
	return resp.Body, nil
}
