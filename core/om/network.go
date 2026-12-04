package om

import (
	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/commoncmd"
	commands "github.com/opensvc/om3/v3/core/omcmd"
)

var (
	cmdNetwork   = commoncmd.NewCmdNetwork()
	cmdNetworkIP = commoncmd.NewCmdNetworkIP()
)

func init() {
	root.AddCommand(
		cmdNetwork,
	)
	cmdNetworkNode := commoncmd.NewCmdNetworkNode()
	cmdNetworkNode.AddCommand(commoncmd.NewCmdNetworkNodeList())
	cmdNetworkPeer := commoncmd.NewCmdNetworkPeer()
	cmdNetworkPeer.AddCommand(commoncmd.NewCmdNetworkPeerList())
	cmdNetwork.AddCommand(
		cmdNetworkIP,
		cmdNetworkNode,
		cmdNetworkPeer,
		newCmdNetworkList(),
		newCmdNetworkSetup(),
	)
	cmdNetworkIP.AddCommand(
		newCmdNetworkIPList(),
	)
	addKindObjectCommands(cmdNetwork, "network")
}

// addKindObjectCommands adds to the command of a kind the commands of its
// objects, system/<kind>/<name>, named by their path: the ones of a
// registry, the key commands for an array, which holds keys.
func addKindObjectCommands(cmd *cobra.Command, kind string) {
	if !cmd.ContainsGroup(commoncmd.GroupIDOrchestrated) {
		cmd.AddGroup(commoncmd.NewGroupOrchestrated())
	}
	if !cmd.ContainsGroup(commoncmd.GroupIDQuery) {
		cmd.AddGroup(commoncmd.NewGroupQuery())
	}
	if !cmd.ContainsGroup(commoncmd.GroupIDSubsystems) {
		cmd.AddGroup(commoncmd.NewGroupSubsystems())
	}
	cmdObjectConfig := commoncmd.NewCmdObjectConfig(kind)
	cmdObjectInstance := commoncmd.NewCmdObjectInstance(kind)
	cmdObjectPrint := commoncmd.NewCmdObjectPrint(kind)
	cmdObjectPrintConfig := newCmdObjectPrintConfig(kind)
	cmdObjectValidate := newCmdObjectValidate(kind)
	cmd.AddCommand(
		cmdObjectConfig,
		cmdObjectInstance,
		cmdObjectPrint,
		cmdObjectValidate,
		newCmdObjectCreate(kind),
		newCmdObjectDelete(kind),
		newCmdObjectLogs(kind),
		commoncmd.NewCmdObjectMonitor("", kind),
		newCmdObjectPurge(kind),
	)
	if kind == "array" || kind == "switch" {
		// The push of an array or a switch to the collector is a job
		// of the object, on its schedule keyword, and the object holds
		// the keys logging in it.
		cmdObjectSchedule := commoncmd.NewCmdObjectSchedule(kind)
		cmdObjectSchedule.AddCommand(
			newCmdObjectScheduleList(kind),
		)
		cmd.AddCommand(
			newCmdRegistryKey(kind),
			cmdObjectSchedule,
		)
	}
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
}
