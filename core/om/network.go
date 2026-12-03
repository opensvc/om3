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
	addNetworkObjectCommands(cmdNetwork)
}

// addNetworkObjectCommands adds to the network command the commands of the
// network objects, system/network/<name>, named by their path: the ones of
// a registry, as a network object holds keywords and no key.
func addNetworkObjectCommands(cmd *cobra.Command) {
	kind := "network"
	cmd.AddGroup(
		commoncmd.NewGroupOrchestrated(),
		commoncmd.NewGroupQuery(),
		commoncmd.NewGroupSubsystems(),
	)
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
