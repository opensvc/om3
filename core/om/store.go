package om

import (
	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/commoncmd"
	commands "github.com/opensvc/om3/v3/core/omcmd"
)

func init() {
	root.AddCommand(newCmdStore())
}

// newCmdStore is the command tree of the stores: the listing of the stores
// and of their snapshots, and the commands of the store objects, the ones
// of a registry, a store object being named by its path.
func newCmdStore() *cobra.Command {
	kind := "store"
	cmd := commoncmd.NewCmdStore()
	commoncmd.FlagSelectorNamespace(cmd.PersistentFlags(), "n")
	cmd.AddGroup(
		commoncmd.NewGroupOrchestrated(),
		commoncmd.NewGroupQuery(),
		commoncmd.NewGroupSubsystems(),
	)
	snapshot := commoncmd.NewCmdStoreSnapshot()
	snapshot.AddCommand(
		newCmdStoreSnapshotList(),
		newCmdStoreSnapshotRm(),
	)
	cmdObjectConfig := commoncmd.NewCmdObjectConfig(kind)
	cmdObjectInstance := commoncmd.NewCmdObjectInstance(kind)
	cmdObjectPrint := commoncmd.NewCmdObjectPrint(kind)
	cmdObjectPrintConfig := newCmdObjectPrintConfig(kind)
	cmdObjectValidate := newCmdObjectValidate(kind)
	cmd.AddCommand(
		newCmdStoreList(),
		snapshot,
		cmdObjectConfig,
		cmdObjectInstance,
		cmdObjectPrint,
		cmdObjectValidate,
		newCmdRegistryKey(kind),
		newCmdObjectCreate(kind),
		newCmdObjectDelete(kind),
		newCmdObjectLogs(kind),
		commoncmd.NewCmdObjectMonitor("", kind),
		newCmdObjectPurge(kind),
	)
	cmdObjectConfig.AddCommand(
		commands.NewCmdObjectConfigDoc(kind),
		newCmdObjectConfigEdit(kind),
		newCmdObjectConfigEval(kind),
		newCmdObjectConfigGet(kind),
		newCmdObjectConfigMtime(kind),
		newCmdObjectConfigShow(kind),
		newCmdObjectConfigUpdate(kind),
		newCmdObjectConfigValidate(kind),
	)
	cmdObjectInstance.AddCommand(
		newCmdObjectInstanceList(kind),
		newCmdObjectInstanceDelete(kind),
	)
	cmdObjectPrint.AddCommand(
		cmdObjectPrintConfig,
	)
	cmdObjectPrintConfig.AddCommand(
		newCmdObjectConfigMtime(kind),
	)
	cmdObjectValidate.AddCommand(
		newCmdObjectValidateConfig(kind),
	)
	return cmd
}

func newCmdStoreList() *cobra.Command {
	var options commands.CmdStoreList
	cmd := commoncmd.NewCmdStoreList()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	addFlagsGlobal(cmd.Flags(), &options.OptsGlobal)
	return cmd
}

func newCmdStoreSnapshotList() *cobra.Command {
	var options commands.CmdStoreSnapshotList
	cmd := commoncmd.NewCmdStoreSnapshotList()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Store, "store", "", "the store to list, every store when not set")
	flags.StringVar(&options.Path, "path", "", "the object whose snapshots to list, by the path the store last recorded for it, every object when not set")
	flags.StringVar(&options.Cluster, "cluster", "", "the cluster whose snapshots to list, by name or id, every cluster when not set")
	return cmd
}

func newCmdStoreSnapshotRm() *cobra.Command {
	var options commands.CmdStoreSnapshotRm
	cmd := commoncmd.NewCmdStoreSnapshotRm()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Store, "store", "", "the store holding the snapshot: a store name, or from <sec> store#<name>")
	flags.StringVar(&options.Snapshot, "snapshot", "", "the snapshot to remove, by id or a prefix of it")
	_ = cmd.MarkFlagRequired("store")
	_ = cmd.MarkFlagRequired("snapshot")
	return cmd
}
