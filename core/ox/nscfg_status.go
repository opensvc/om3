package ox

import (
	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/commoncmd"
	commands "github.com/opensvc/om3/v3/core/oxcmd"
)

// newCmdNamespaceStatus is the status command of the namespace
// configurations, whose status is what their namespace holds of the cluster.
func newCmdNamespaceStatus(kind string) *cobra.Command {
	var options commands.CmdObjectStatus
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "status",
		Aliases: []string{"stat", "st"},
		Short:   "show what the namespace holds of the cluster, and its limits",
		Long:    commoncmd.NamespaceStatusLong,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	addFlagsGlobal(cmd.Flags(), &options.OptsGlobal)
	return cmd
}
