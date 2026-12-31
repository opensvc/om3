package om

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/omcmd"
)

func init() {
	kind := "nscfg"

	cmdObject := commoncmd.NewCmdNscfg()
	commoncmd.FlagSelectorNamespace(cmdObject.PersistentFlags())
	cmdObjectConfig := commoncmd.NewCmdObjectConfig(kind)
	cmdObjectEdit := newCmdObjectEdit(kind)
	cmdObjectInstance := commoncmd.NewCmdObjectInstance(kind)
	cmdObjectInstancePG := commoncmd.NewCmdObjectInstancePG(kind)
	cmdObjectPG := commoncmd.NewCmdObjectInstancePG(kind)
	cmdObjectPG.Hidden = true

	root.AddCommand(
		cmdObject,
	)
	cmdObject.AddGroup(
		commoncmd.NewGroupOrchestrated(),
		commoncmd.NewGroupQuery(),
		commoncmd.NewGroupSubsystems(),
	)
	cmdObject.AddCommand(
		cmdObjectConfig,
		cmdObjectEdit,
		cmdObjectInstance,
		cmdObjectPG,
		newCmdObjectCreate(kind),
		newCmdObjectDelete(kind),
		newCmdObjectAbort(kind),
		commoncmd.NewCmdObjectCap(kind),
		newCmdObjectList(kind),
		newCmdNamespaceStatus(kind),
		commoncmd.NewCmdObjectMonitor("", kind),
	)
	cmdObjectEdit.AddCommand(
		newCmdObjectEditConfig(kind),
	)
	cmdObjectInstance.AddCommand(
		cmdObjectInstancePG,
		newCmdObjectInstanceBoot(kind),
		newCmdObjectInstanceClear(kind),
		newCmdObjectInstanceList(kind),
		newCmdObjectInstanceDelete(kind),
	)

	cmdObjectConfig.AddCommand(
		omcmd.NewCmdObjectConfigDoc(kind),
		newCmdObjectConfigEdit(kind),
		newCmdObjectConfigEval(kind),
		newCmdObjectConfigGet(kind),
		newCmdObjectConfigMtime(kind),
		newCmdObjectConfigShow(kind),
		newCmdObjectConfigUpdate(kind),
		newCmdObjectConfigValidate(kind),
	)

	cmdObjectInstancePG.AddCommand(
		newCmdObjectInstancePGReset(kind),
		newCmdObjectInstancePGUpdate(kind),
	)
	cmdObjectPG.AddCommand(
		newCmdObjectInstancePGReset(kind),
		newCmdObjectInstancePGUpdate(kind),
	)
}
