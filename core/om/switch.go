package om

import (
	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/commoncmd"
	commands "github.com/opensvc/om3/v3/core/omcmd"
)

func init() {
	cmd := commoncmd.NewCmdSwitch()
	cmd.Example = `  om switch list
  om switch -s sansw1 push
  om system/switch/sansw1 push
  om switch push`
	commoncmd.FlagSelectorNamespace(cmd.PersistentFlags())
	cmd.AddGroup(
		commoncmd.NewGroupQuery(),
		commoncmd.NewGroupOrchestrated(),
		commoncmd.NewGroupSubsystems(),
	)
	cmd.AddCommand(
		newCmdSwitchList(),
		newCmdSwitchPush(),
	)
	addKindObjectCommands(cmd, "switch")
	root.AddCommand(cmd)
}

func newCmdSwitchList() *cobra.Command {
	var options commands.CmdSwitchList
	cmd := commoncmd.NewCmdSwitchList()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	addFlagsGlobal(cmd.Flags(), &options.OptsGlobal)
	return cmd
}

// newCmdSwitchPush returns the command inventorying the switches -s
// selects and pushing their configuration to the collector, every switch
// when it is not set.
func newCmdSwitchPush() *cobra.Command {
	var options commands.CmdSwitchPush
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "push",
		Short:   "push the SAN switch configurations to the collector",
		Long: `Inventory the switches -s selects with the driver of their type, and push
their configuration to the collector, which indexes their ports, zones and
aliases. Every switch when -s is not set.`,
		Example: `  om switch -s sansw1 push
  om system/switch/sansw1 push
  om switch push`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	addFlagsGlobal(cmd.Flags(), &options.OptsGlobal)
	return cmd
}
