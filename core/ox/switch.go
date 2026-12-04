package ox

import (
	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/commoncmd"
	commands "github.com/opensvc/om3/v3/core/oxcmd"
)

// The switch commands ox can serve: the listing, which the api answers, and
// the commands of the switch objects, system/switch/<name>. There is no "ox
// switch push": the driver logs in the switch from where it runs, with
// credentials of the node configuration ox must not read. "om switch push"
// is where it lives.
func init() {
	cmd := commoncmd.NewCmdSwitch()
	commoncmd.FlagSelectorNamespace(cmd.PersistentFlags())
	cmd.AddGroup(
		commoncmd.NewGroupQuery(),
	)
	cmd.AddCommand(
		newCmdSwitchList(),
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
