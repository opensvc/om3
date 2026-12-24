package ox

import (
	// Necessary to use go:embed
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/console"
	"github.com/opensvc/om3/v3/core/naming"
	commands "github.com/opensvc/om3/v3/core/oxcmd"
	"github.com/opensvc/om3/v3/core/tui"
	"github.com/opensvc/om3/v3/util/duration"
)

func newCmdArrayList() *cobra.Command {
	var options commands.CmdArrayList
	cmd := commoncmd.NewCmdArrayList()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdDaemonEvents() *cobra.Command {
	var options commands.CmdDaemonEvents
	cmd := commoncmd.NewCmdDaemonEvents()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options.Quiet = quietFlag
		if options.Wait && !cmd.Flags().Changed("limit") {
			options.Limit = 1
		}
		return options.Run()
	}
	flags := cmd.Flags()
	commoncmd.FlagColor(flags, &options.Color)
	commoncmd.FlagDuration(flags, &options.Duration)
	commoncmd.FlagEventReplay(flags, &options.Replay)
	commoncmd.FlagEventFilters(flags, &options.Filters)
	commoncmd.FlagEventOutput(flags, &options.Output)
	commoncmd.FlagEventTemplate(flags, &options.Template)
	commoncmd.FlagEventWait(flags, &options.Wait)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagObjectSelector(flags, &options.ObjectSelector)
	commoncmd.FlagEventLimit(flags, &options.Limit)
	cmd.AddCommand(commoncmd.NewCmdDaemonEventsDoc())
	return cmd
}

func newCmdDaemonRestart() *cobra.Command {
	var options commands.CmdDaemonRestart
	cmd := commoncmd.NewCmdDaemonRestart()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdDaemonShutdown() *cobra.Command {
	var options commands.CmdDaemonShutdown
	cmd := commoncmd.NewCmdDaemonShutdown()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagDaemonShutdownDuration(flags, &options.Timeout)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdDaemonStop() *cobra.Command {
	var options commands.CmdDaemonStop
	cmd := commoncmd.NewCmdDaemonStop()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectKeyAdd(kind string) *cobra.Command {
	var options commands.CmdObjectKeyAdd
	var from, value string
	cmd := commoncmd.NewCmdObjectKeyAdd(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flag("from").Changed {
			options.From = &from
		}
		if cmd.Flag("value").Changed {
			options.Value = &value
		}
		if len(args) > 0 {
			options.Name = args[0]
		}
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagConfigWait(flags, &options.Wait)
	commoncmd.FlagTime(flags, &options.Time)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagFrom(flags, &from)
	commoncmd.FlagKeyName(flags, &options.Name)
	commoncmd.FlagKeyValue(flags, &value)
	cmd.MarkFlagsMutuallyExclusive("from", "value")
	flags.MarkHidden("name")
	flags.Bool("quiet", true, "")
	flags.MarkHidden("quiet")
	return cmd
}

func newCmdObjectKeyChange(kind string) *cobra.Command {
	var options commands.CmdObjectKeyChange
	var from, value string
	cmd := commoncmd.NewCmdObjectKeyChange(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flag("from").Changed {
			options.From = &from
		}
		if cmd.Flag("value").Changed {
			options.Value = &value
		}
		if len(args) > 0 {
			options.Name = args[0]
		}
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagConfigWait(flags, &options.Wait)
	commoncmd.FlagTime(flags, &options.Time)
	commoncmd.FlagFrom(flags, &from)
	commoncmd.FlagKeyName(flags, &options.Name)
	commoncmd.FlagKeyValue(flags, &value)
	cmd.MarkFlagsMutuallyExclusive("from", "value")
	flags.MarkHidden("name")
	flags.Bool("quiet", true, "")
	flags.MarkHidden("quiet")
	return cmd
}

func newCmdObjectKeyDecode(kind string) *cobra.Command {
	var options commands.CmdObjectKeyDecode
	cmd := commoncmd.NewCmdObjectKeyDecode(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			options.Name = args[0]
		}
		return options.Run(kind)
	}
	commoncmd.CmdWithArg(cmd, "NAME  The key name.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagKeyName(flags, &options.Name)
	flags.MarkHidden("name")
	return cmd
}

func newCmdObjectKeyEdit(kind string) *cobra.Command {
	var options commands.CmdObjectKeyEdit
	cmd := commoncmd.NewCmdObjectKeyEdit(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			options.Name = args[0]
		}
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagKeyName(flags, &options.Name)
	flags.MarkHidden("name")
	return cmd
}

func newCmdObjectKeyInstall(kind string) *cobra.Command {
	var options commands.CmdObjectKeyInstall
	cmd := commoncmd.NewCmdObjectKeyInstall(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			options.Name = args[0]
		}
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagKeyName(flags, &options.Name)
	flags.MarkHidden("name")
	return cmd
}

func newCmdObjectKeyList(kind string) *cobra.Command {
	var options commands.CmdObjectKeyList
	cmd := commoncmd.NewCmdObjectKeyList(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			options.Match = args[0]
		}
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagMatch(flags, &options.Match)
	flags.MarkHidden("match")
	return cmd
}

func newCmdObjectKeyRemove(kind string) *cobra.Command {
	var options commands.CmdObjectKeyRemove
	cmd := commoncmd.NewCmdObjectKeyRemove(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			options.Names = args
		}
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagConfigWait(flags, &options.Wait)
	commoncmd.FlagTime(flags, &options.Time)
	commoncmd.FlagKeyNames(flags, &options.Names)
	flags.MarkHidden("name")
	return cmd
}

func newCmdObjectKeyRename(kind string) *cobra.Command {
	var options commands.CmdObjectKeyRename
	cmd := commoncmd.NewCmdObjectKeyRename(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options.Name = args[0]
		options.To = args[1]
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagConfigWait(flags, &options.Wait)
	commoncmd.FlagTime(flags, &options.Time)
	commoncmd.FlagKeyName(flags, &options.Name)
	commoncmd.FlagKeyTo(flags, &options.To)
	flags.MarkHidden("name")
	flags.MarkHidden("to")
	return cmd
}

func newCmdNetworkList() *cobra.Command {
	var options commands.CmdNetworkList
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "list",
		Short:   "list the cluster networks",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdNetworkSetup() *cobra.Command {
	var options commands.CmdNetworkSetup
	cmd := &cobra.Command{
		Use:     "setup",
		Short:   "configure the cluster networks on the node",
		Long:    "Most cluster network drivers need ip routes, ip rules, tunnels and firewall rules. This command sets them up, the same as done on daemon startup and daemon reconfiguration via configuration change.",
		Aliases: []string{"set"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNetworkName(flags, &options.Names)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNetworkIPList() *cobra.Command {
	var options commands.CmdNetworkIPList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list the ip in the cluster networks",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNetworkStatusName(flags, &options.Name)
	return cmd
}

func newCmdNodeAbort() *cobra.Command {
	var options commands.CmdNodeAbort
	cmd := &cobra.Command{
		Use:   "abort",
		Short: "abort the running orchestration",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeCapabilitiesList() *cobra.Command {
	var options commands.CmdNodeCapabilitiesList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list the node capabilities",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeCapabilitiesScan() *cobra.Command {
	var options commands.CmdNodeCapabilitiesScan
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "scan the node capabilities",
		Long: `Scan the node for capabilities.

Capabilities are normally scanned at daemon startup and when the installed 
system packages change, so admins only have to use this when they want manually 
installed software to be discovered without restarting the daemon.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagFollow(flags, &options.Follow)
	return cmd
}

func newCmdNodeSCSIScan() *cobra.Command {
	var options commands.CmdNodeSCSIScan
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "scan the scsi hosts in search of new disks",
		Long: `Scan the scsi hosts in search of new disks.

This command scans SCSI hosts for new block devices. You can specify specific HBA, target, and LUN to scan.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagFollow(flags, &options.Follow)
	commoncmd.FlagSCSIHBA(flags, &options.HBA)
	commoncmd.FlagSCSITarget(flags, &options.Target)
	commoncmd.FlagSCSILUN(flags, &options.LUN)
	return cmd
}

func newCmdNodeChecks() *cobra.Command {
	var options commands.CmdNodeChecks
	cmd := &cobra.Command{
		Use:     "checks",
		Short:   "run the checks, push and print the result",
		Aliases: []string{"check", "chk"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeClear() *cobra.Command {
	var options commands.CmdNodeClear
	cmd := &cobra.Command{
		Use:   "clear",
		Short: "reset the monitor state to idle",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeCollectorTagAttach() *cobra.Command {
	var attachData string
	var options commands.CmdNodeCollectorTagAttach
	cmd := &cobra.Command{
		Use:   "attach",
		Short: "attach a tag to this node",
		Long:  "The tag must already exist in the collector.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flag("attach-data").Changed {
				options.AttachData = &attachData
			}
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flags.StringVar(&options.Name, "name", "", "the tag name")
	flags.StringVar(&attachData, "attach-data", "", "the data stored with the tag attachment")
	return cmd
}

func newCmdNodeCollectorTagCreate() *cobra.Command {
	var (
		data    string
		exclude string
	)
	var options commands.CmdNodeCollectorTagCreate
	cmd := &cobra.Command{
		Use:   "create",
		Short: "create a new tag",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flag("data").Changed {
				options.Data = &data
			}
			if cmd.Flag("exclude").Changed {
				options.Exclude = &exclude
			}
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Name, "name", "", "the tag name")
	flags.StringVar(&data, "data", "", "the data stored with the tag")
	flags.StringVar(&exclude, "exclude", "", "a pattern to prevent attachment of incompatible tags")
	return cmd
}

func newCmdNodeCollectorTagDetach() *cobra.Command {
	var options commands.CmdNodeCollectorTagDetach
	cmd := &cobra.Command{
		Use:   "detach",
		Short: "detach a tag from this node",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flags.StringVar(&options.Name, "name", "", "the tag name")
	return cmd
}

func newCmdNodeCollectorTagList() *cobra.Command {
	var options commands.CmdNodeCollectorTagList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list available tags",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdNodeCollectorTagShow() *cobra.Command {
	var options commands.CmdNodeCollectorTagShow
	cmd := &cobra.Command{
		Use:   "show",
		Short: "show tags attached to this node",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flags.BoolVar(&options.Verbose, "verbose", false, "also show the attach data")
	return cmd
}

func newCmdNodeComplianceAttachModuleset() *cobra.Command {
	var options commands.CmdNodeComplianceAttachModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "attach modulesets to this node",
		Long:    "Modules of all attached modulesets are checked on schedule.",
		Aliases: []string{"modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceAttachRuleset() *cobra.Command {
	var options commands.CmdNodeComplianceAttachRuleset
	cmd := &cobra.Command{
		Use:   "ruleset",
		Short: "attach rulesets to this node",
		Long:  "Rules of attached rulesets are exposed to modules.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRuleset(flags, &options.Ruleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceAuto() *cobra.Command {
	var options commands.CmdNodeComplianceAuto
	cmd := &cobra.Command{
		Use:   "auto",
		Short: "run modules fixes or checks",
		Long:  "If the module is has the 'autofix' property set, do a fix, else do a check.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdNodeComplianceCheck() *cobra.Command {
	var options commands.CmdNodeComplianceCheck
	cmd := &cobra.Command{
		Use:     "check",
		Short:   "run modules checks",
		Aliases: []string{"chk"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdNodeComplianceFix() *cobra.Command {
	var options commands.CmdNodeComplianceFix
	cmd := &cobra.Command{
		Use:   "fix",
		Short: "run modules fixes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdNodeComplianceFixable() *cobra.Command {
	var options commands.CmdNodeComplianceFixable
	cmd := &cobra.Command{
		Use:   "fixable",
		Short: "run modules fixable-tests",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdNodeComplianceDetachModuleset() *cobra.Command {
	var options commands.CmdNodeComplianceDetachModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "detach modulesets from this node",
		Long:    "Modules of attached modulesets are checked on schedule.",
		Aliases: []string{"modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceDetachRuleset() *cobra.Command {
	var options commands.CmdNodeComplianceDetachRuleset
	cmd := &cobra.Command{
		Use:   "ruleset",
		Short: "detach rulesets from this node",
		Long:  "Rules of attached rulesets are made available to their module.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRuleset(flags, &options.Ruleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceEnv() *cobra.Command {
	var options commands.CmdNodeComplianceEnv
	cmd := &cobra.Command{
		Use:   "env",
		Short: "show the env variables set for modules run",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceListModules() *cobra.Command {
	var options commands.CmdNodeComplianceListModules
	cmd := &cobra.Command{
		Use:     "module",
		Short:   "list modules available on this node",
		Aliases: []string{"mod", "modules"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceListModuleset() *cobra.Command {
	var options commands.CmdNodeComplianceListModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "list modulesets available to this node",
		Aliases: []string{"modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceListRuleset() *cobra.Command {
	var options commands.CmdNodeComplianceListRuleset
	cmd := &cobra.Command{
		Use:   "ruleset",
		Short: "list rulesets available to this node",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRuleset(flags, &options.Ruleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceShowModuleset() *cobra.Command {
	var options commands.CmdNodeComplianceShowModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "show modulesets and modules attached to this node",
		Aliases: []string{"modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeComplianceShowRuleset() *cobra.Command {
	var options commands.CmdNodeComplianceShowRuleset
	cmd := &cobra.Command{
		Use:   "ruleset",
		Short: "show rules contextualized for this node",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeDrain() *cobra.Command {
	var options commands.CmdNodeDrain
	cmd := &cobra.Command{
		Use:   "drain",
		Short: "freeze node and shutdown all its object instances",
		Long:  "If not specified with --node, the local node is selected for drain.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeDrivers() *cobra.Command {
	var options commands.CmdNodeDrivers
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "drivers",
		Short:   "list builtin drivers",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodePing() *cobra.Command {
	var options commands.CmdNodePing
	cmd := &cobra.Command{
		Use:   "ping",
		Short: "ask node to ping all cluster nodes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdDaemonOrchestrationWait() *cobra.Command {
	var options commands.CmdDaemonOrchestrationList
	cmd := &cobra.Command{
		Use:   "wait ORCHESTRATION_ID",
		Short: "wait for the end of an orchestration",
		Long: `The daemon holds the request until the orchestration ends, and answers how it
went, so this neither polls nor keeps an event stream open.

Any node answers for any orchestration, because the instance monitors carrying
its id reach every node, so this needs no node to be named, and a client that
reached the cluster through a floating address follows an orchestration the
address has since moved away from.

An orchestration that has already ended is answered at once: the daemon
remembers it for a while, which is what lets a client that lost its
connection, or that asks late, still be told how it went.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.OrchestrationID = args[0]
			if err := commoncmd.SetWait(cmd, &options.Wait, &options.Unbounded); err != nil {
				return err
			}
			return options.RunWait()
		},
	}
	commoncmd.CmdWithArg(cmd, `ORCHESTRATION_ID  The orchestration id the submitter of the action was handed.`)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	flags.DurationVar(&options.Wait, "duration", 0, "give up waiting after this duration")
	return cmd
}

func newCmdDaemonOrchestrationList() *cobra.Command {
	var options commands.CmdDaemonOrchestrationList
	cmd := &cobra.Command{
		Use:   "list [ORCHESTRATION_ID]",
		Short: "list the orchestrations the monitor accepted, and is running",
		Long: `Naming an orchestration id reports that one orchestration, and says so when
the daemon no longer holds it, which is not the same answer as never having
run it.

Any node answers for any orchestration, so this needs no node to be named,
which is what lets a client reaching the cluster through a floating address
follow one.`,
		Aliases: []string{"ls"},
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				options.OrchestrationID = args[0]
			}
			return options.Run()
		},
	}
	commoncmd.CmdWithArg(cmd, `ORCHESTRATION_ID  The orchestration id the submitter of the action was handed.`)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	flags.StringSliceVar(&options.States, "state", nil, "list the orchestrations in these states, every state when not set")
	return cmd
}

func newCmdNodeScheduleList() *cobra.Command {
	var options commands.CmdNodeScheduleList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list the node scheduler entries",
		Long:    `The entries listed are the ones of every node. Naming nodes lists theirs.`,
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystem() *cobra.Command {
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "system",
		Short:   "node system commands",
	}
	return cmd
}

func newCmdNodeSystemDisk() *cobra.Command {
	var options commands.CmdNodeSystemDisk
	cmd := &cobra.Command{
		Use:   "disk",
		Short: "show node system disks",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemGroup() *cobra.Command {
	var options commands.CmdNodeSystemGroup
	cmd := &cobra.Command{
		Use:   "group",
		Short: "show node system groups",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemHardware() *cobra.Command {
	var options commands.CmdNodeSystemHardware
	cmd := &cobra.Command{
		Use:     "hardware",
		Short:   "show node system hardware",
		Aliases: []string{"device", "hard"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemIPAddress() *cobra.Command {
	var options commands.CmdNodeSystemIPAddress
	cmd := &cobra.Command{
		Use:     "ipaddress",
		Short:   "show node system IP address",
		Aliases: []string{"addr", "ipaddr"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemPackage() *cobra.Command {
	var options commands.CmdNodeSystemPackage
	cmd := &cobra.Command{
		Use:     "package",
		Short:   "show node system package",
		Aliases: []string{"pkg"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemProperty() *cobra.Command {
	var options commands.CmdNodeSystemProperty
	cmd := &cobra.Command{
		Use:     "property",
		Short:   "show node system property",
		Aliases: []string{"proper", "prop"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemSAN() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "san",
		Short: "node system san commands",
	}
	return cmd
}

func newCmdNodeSystemSANPathInitiator() *cobra.Command {
	var options commands.CmdNodeSystemInitiator
	cmd := &cobra.Command{
		Use:     "initiator",
		Short:   "show node system san initiator",
		Aliases: []string{"init", "ini"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemSANPath() *cobra.Command {
	var options commands.CmdNodeSystemSANPath
	cmd := &cobra.Command{
		Use:     "path",
		Short:   "show node system san path",
		Aliases: []string{"pa"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSystemUser() *cobra.Command {
	var options commands.CmdNodeSystemUser
	cmd := &cobra.Command{
		Use:     "user",
		Short:   "show node system users",
		Aliases: []string{"usr", "us"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeConfigEdit() *cobra.Command {
	var options commands.CmdNodeConfigEdit
	cmd := &cobra.Command{
		Use:     "edit",
		Short:   "edit the node configuration",
		Aliases: []string{"ed"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagDiscard(flags, &options.Discard)
	commoncmd.FlagRecover(flags, &options.Recover)
	cmd.MarkFlagsMutuallyExclusive("discard", "recover")
	return cmd
}

func newCmdNodeConfigEval() *cobra.Command {
	var options commands.CmdNodeConfigGet
	cmd := &cobra.Command{
		Use:   "eval [KEYWORD]...",
		Short: "evaluate a configuration key value",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetKeywordsFromArgs(&options.Keywords, args)
			options.Eval = true
			return options.Run()
		},
	}
	commoncmd.CmdWithArg(cmd, "KEYWORD  A configuration keyword, as [<section>.]<option>. Every keyword when none is named.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagImpersonate(flags, &options.Impersonate)
	commoncmd.FlagKeywordSelection(flags, &options.Keywords)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeConfigGet() *cobra.Command {
	var options commands.CmdNodeConfigGet
	cmd := &cobra.Command{
		Use:   "get [KEYWORD]...",
		Short: "get a configuration key value",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetKeywordsFromArgs(&options.Keywords, args)
			return options.Run()
		},
	}
	commoncmd.CmdWithArg(cmd, "KEYWORD  A configuration keyword, as [<section>.]<option>. Every keyword when none is named.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagEval(flags, &options.Eval)
	commoncmd.FlagImpersonate(flags, &options.Impersonate)
	commoncmd.FlagKeywordSelection(flags, &options.Keywords)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeConfigMigrate() *cobra.Command {
	var options commoncmd.CmdNodeConfigMigrate
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "write the configuration in the shape om reads it in",
		Long:  commoncmd.NodeConfigMigrateLong(),
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	commoncmd.FlagMigrateSwitches(flags, &options.Switches)
	return cmd
}

func newCmdNodeConfigShow() *cobra.Command {
	var options commands.CmdNodeConfigShow
	cmd := &cobra.Command{
		Use:   "show [SECTION]...",
		Short: "show the node configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetSectionsFromArgs(&options.Sections, args)
			return options.Run()
		},
	}
	commoncmd.CmdWithArg(cmd, "SECTION  A configuration section, as DEFAULT or <driver group>#<index>. Every section when none is named.")
	flags := cmd.Flags()
	commoncmd.FlagSections(flags, &options.Sections)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagRedactSecrets(flags, &options.RedactSecrets)
	return cmd
}

func newCmdNodeConfigUpdate() *cobra.Command {
	var options commands.CmdNodeConfigUpdate
	cmd := commoncmd.NewCmdAnyConfigUpdate()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagUpdateDelete(flags, &options.Delete)
	commoncmd.FlagUpdateSet(flags, &options.Set)
	commoncmd.FlagUpdateUnset(flags, &options.Unset)
	return cmd
}

func newCmdNodeConfigValidate() *cobra.Command {
	var options commands.CmdNodeConfigValidate
	cmd := &cobra.Command{
		Use:     "validate",
		Short:   "verify the node configuration syntax",
		Aliases: []string{"valid", "val"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeDequeue() *cobra.Command {
	var options commands.CmdNodeDequeue
	cmd := &cobra.Command{
		Use:   "dequeue",
		Short: "Dequeue and execute actions from the collector's action queue.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	commoncmd.AddFlagsNodeGlobal(flags, &options.OptsNodeGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	return cmd
}

func newCmdNodeEvents() *cobra.Command {
	cmd := newCmdDaemonEvents()
	cmd.Hidden = true
	cmd.Deprecated = "deprecated: 'node events' replaced by 'daemon events'"
	return cmd
}

func newCmdNodeFreeze() *cobra.Command {
	var options commands.CmdNodeFreeze
	cmd := &cobra.Command{
		Use:   "freeze",
		Short: "block ha automatic start and split action",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeLogs() *cobra.Command {
	var options commands.CmdNodeLogs
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "logs",
		Aliases: []string{"log"},
		Short:   "show this node logs",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLogs(flags, &options.OptsLogs)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeList() *cobra.Command {
	var options commands.CmdNodeList
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Aliases: []string{"ls"},
		Use:     "list",
		Short:   "list the cluster nodes",
		Long:    "The list can be filtered using the --node selector. This command can be used to validate node selector expressions.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSCSIPRKey() *cobra.Command {
	var options commands.CmdNodePRKey
	cmd := &cobra.Command{
		Use:   "prkey",
		Short: "show the scsi3 persistent reservation key of this node",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectSchedule(kind string) *cobra.Command {
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "schedule",
		Short:   "object scheduler commands",
		Aliases: []string{"sched"},
	}
	return cmd
}

func newCmdObjectScheduleList(kind string) *cobra.Command {
	var options commands.CmdObjectScheduleList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list the object scheduler entries",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodePushAsset() *cobra.Command {
	var options commands.CmdNodePushAsset
	cmd := &cobra.Command{
		Use:   "asset",
		Short: "run the node discovery, push and print the result",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagFollow(flags, &options.Follow)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodePushDisk() *cobra.Command {
	var options commands.CmdNodePushDisks
	cmd := &cobra.Command{
		Use:     "disk",
		Short:   "run the disk discovery, push and print the result",
		Aliases: []string{"disks"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagFollow(flags, &options.Follow)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodePushPkg() *cobra.Command {
	var options commands.CmdNodePushPkg
	cmd := &cobra.Command{
		Use:   "pkg",
		Short: "run the node installed packages discovery, push and print the result",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagFollow(flags, &options.Follow)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodeRegister() *cobra.Command {
	var options commands.CmdNodeRegister
	cmd := &cobra.Command{
		Use:     "register",
		Short:   "initial login on the collector",
		Long:    "Obtain a registration id from the collector, store it in the node configuration node.uuid keyword. This uuid is then used to authenticate the node in collector communications.",
		Aliases: []string{"reg"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagCollectorCredential(flags, &options.CredentialFile)
	commoncmd.FlagCollectorUser(flags, &options.User)
	commoncmd.FlagCollectorPassword(flags, &options.Password)
	commoncmd.FlagCollectorApp(flags, &options.App)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagFollow(flags, &options.Follow)

	return cmd
}

func newCmdNodeRelayList() *cobra.Command {
	var options commands.CmdNodeRelayList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list the clients of the configured relays and their last data update time",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flagSet := cmd.Flags()
	addFlagsGlobal(flagSet, &options.OptsGlobal)
	commoncmd.FlagRelay(flagSet, &options.Relays)
	commoncmd.FlagRelaySince(flagSet, &options.Since)
	return cmd
}

// newCmdNodeRelayStatus is the name the list command answered to before the
// listings were named after what they render: a row per relay client. It is
// kept for the readers whose fingers and scripts type it.
func newCmdNodeRelayStatus() *cobra.Command {
	cmd := newCmdNodeRelayList()
	cmd.Use = "status"
	cmd.Aliases = nil
	cmd.Hidden = true
	return cmd
}

func newCmdNodeReboot() *cobra.Command {
	var options commands.CmdNodeReboot
	cmd := &cobra.Command{
		Use:   "reboot",
		Short: "reboot the node",
		Long:  "Reboot the node, after the reboot.pre trigger, whose errors are ignored, and the reboot.blocking_pre trigger, whose errors abort the reboot. The services are not drained first: the init system stops the daemon and the services it runs on the way down, use om node drain before to move them to a peer. With --node, the answer is sent before the node goes down, and does not tell it went down.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeShutdown() *cobra.Command {
	var options commands.CmdNodeShutdown
	cmd := &cobra.Command{
		Use:   "shutdown",
		Short: "power off the node",
		Long:  "Power off the node. The services are not drained first: the init system stops the daemon and the services it runs on the way down, use om node drain before to move them to a peer. With --node, the answer is sent before the node goes down, and does not tell it went down.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeSysreport() *cobra.Command {
	var options commands.CmdNodeSysreport
	cmd := &cobra.Command{
		Use:   "sysreport",
		Short: "collect system data and push it to the collector",
		Long:  "Push system report to the collector for archiving and diff analysis. The --force option resend all monitored files and outputs to the collector instead of only those that changed since the last sysreport.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagFollow(flags, &options.Follow)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodeUnfreeze() *cobra.Command {
	var options commands.CmdNodeUnfreeze
	cmd := &cobra.Command{
		Use:     "unfreeze",
		Short:   "unblock ha automatic start and split action",
		Aliases: []string{"thaw"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectAbort(kind string) *cobra.Command {
	var options commands.CmdObjectAbort
	cmd := &cobra.Command{
		Use:   "abort",
		Short: "abort the running orchestration",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdNodeSSHTrust() *cobra.Command {
	var options commands.CmdNodeSSHTrust
	cmd := &cobra.Command{
		Use:   "trust",
		Short: "ssh-trust node peers",
		Long: "Configure the nodes specified by the --node flag to allow SSH communication from their peers." +
			" By default, the trusted SSH key is opensvc, but this can be customized using the node.sshkey setting." +
			" If the key does not exist, OpenSVC automatically generates it.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdObjectCertificate(kind string) *cobra.Command {
	return &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Aliases: []string{"cert", "crt"},
		Use:     "certificate",
		Short:   "create, renew, delete certificates",
	}
}

func newCmdObjectCertificateCreate(kind string) *cobra.Command {
	var options commands.CmdSecGenCert
	cmd := &cobra.Command{
		Use:   "create",
		Short: "create a certificate and store as a keyset",
		Long:  "Never change an existing private key. Only create a new certificate and renew the certificate chain.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdObjectCertificateRenew(kind string) *cobra.Command {
	var options commands.CmdObjectCertificateRenew
	cmd := &cobra.Command{
		Use:   "renew",
		Short: "renew the certificate, when due",
		Long: `Renew the certificate of the sec, when it is due: there is none, it names
other domains than the sec asks, it expires within acme.renew_before, or,
where an ACME directory is asked, it is self-signed or issued by another
directory. A renewal not due does nothing.

A sec naming an acme.directory obtains its certificate there, the domains
proved with the http-01 challenge: its token is written under
.well-known/acme-challenge/ in the acme.webroot of the sec, or answered by the
listener on listener.acme_port for a sec of listener.tls_secs.

A sec naming no directory has its certificate generated as certificate create
does, self-signed or signed by its ca.

The renewal runs on a node holding the sec, as the daemon of that node.`,
		Example: `  # renew the certificate of a sec, when due
  ox ns1/sec/web certificate renew

  # obtain a new certificate now
  ox ns1/sec/web certificate renew --force`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.BoolVar(&options.Force, "force", false, "obtain a certificate even when the current one is not due")
	return cmd
}

func newCmdObjectCertificatePKCS(kind string) *cobra.Command {
	var options commands.CmdObjectCertificatePKCS
	cmd := &cobra.Command{
		Aliases: []string{"pkcs"},
		Use:     "pkcs12",
		Short:   "dump the x509 private key and certificate chain in PKCS#12 format",
		Long:    "A sec can contain a certificate, created by the `certificate create` command. The private_key, certificate and certificate_chain are stored as sec keys. The pkcs12 command decodes the private_key and certificate_chain keys, prepares and print the encrypted, password-protected PKCS#12 format. As this result is bytes-formatted, the stream should be redirected to a file.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdObjectCollectorTag(kind string) *cobra.Command {
	return &cobra.Command{
		Use:   "tag",
		Short: "collector tags management commands",
	}
}

func newCmdObjectCollectorTagAttach(kind string) *cobra.Command {
	var attachData string
	var options commands.CmdObjectCollectorTagAttach
	cmd := &cobra.Command{
		Use:   "attach",
		Short: "attach a tag to this node",
		Long:  "The tag must already exist in the collector.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flag("attach-data").Changed {
				options.AttachData = &attachData
			}
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Name, "name", "", "the tag name")
	flags.StringVar(&attachData, "attach-data", "", "the data stored with the tag attachment")
	return cmd
}

func newCmdObjectCollectorTagDetach(kind string) *cobra.Command {
	var options commands.CmdObjectCollectorTagDetach
	cmd := &cobra.Command{
		Use:   "detach",
		Short: "detach a tag from this node",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Name, "name", "", "the tag name")
	return cmd
}

func newCmdObjectCollectorTagShow(kind string) *cobra.Command {
	var options commands.CmdObjectCollectorTagShow
	cmd := &cobra.Command{
		Use:     "show",
		Short:   "show tags attached to this node",
		Aliases: []string{"sho", "sh", "s"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.BoolVar(&options.Verbose, "verbose", false, "also show the attach data")
	return cmd
}

func newCmdObjectComplianceAttach(kind string) *cobra.Command {
	return &cobra.Command{
		Use:   "attach",
		Short: "attach modulesets and rulesets to the node",
	}
}

func newCmdObjectComplianceDetach(kind string) *cobra.Command {
	return &cobra.Command{
		Use:   "detach",
		Short: "detach modulesets and rulesets from the node",
	}
}

func newCmdObjectComplianceList(kind string) *cobra.Command {
	return &cobra.Command{
		Aliases: []string{"ls"},
		Use:     "list",
		Short:   "list modules, modulesets and rulesets available",
	}
}

func newCmdObjectComplianceShow(kind string) *cobra.Command {
	return &cobra.Command{
		Use:     "show",
		Short:   "show current modulesets and rulesets attachments, modules last check",
		Aliases: []string{"sho", "sh", "s"},
	}
}

func newCmdObjectConfigEdit(kind string) *cobra.Command {
	var options commands.CmdObjectConfigEdit
	cmd := &cobra.Command{
		Use:     "edit",
		Short:   "edit selected object and instance configuration",
		Aliases: []string{"ed"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagDiscard(flags, &options.Discard)
	commoncmd.FlagRecover(flags, &options.Recover)
	cmd.MarkFlagsMutuallyExclusive("discard", "recover")
	commoncmd.FlagConfigForce(flags, &options.Force)
	return cmd
}

func newCmdObjectConfigEval(kind string) *cobra.Command {
	var options commands.CmdObjectConfigGet
	cmd := &cobra.Command{
		Use:   "eval [KEYWORD]...",
		Short: "evaluate a configuration key value",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetKeywordsFromArgs(&options.Keywords, args)
			options.Eval = true
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "KEYWORD  A configuration keyword, as [<section>.]<option>. Every keyword when none is named.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagKeywordSelection(flags, &options.Keywords)
	commoncmd.FlagImpersonate(flags, &options.Impersonate)
	return cmd
}

func newCmdObjectConfigGet(kind string) *cobra.Command {
	var options commands.CmdObjectConfigGet
	cmd := &cobra.Command{
		Use:   "get [KEYWORD]...",
		Short: "get a configuration key value",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetKeywordsFromArgs(&options.Keywords, args)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "KEYWORD  A configuration keyword, as [<section>.]<option>. Every keyword when none is named.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagEval(flags, &options.Eval)
	commoncmd.FlagImpersonate(flags, &options.Impersonate)
	commoncmd.FlagKeywordSelection(flags, &options.Keywords)
	return cmd
}

func newCmdObjectConfigShow(kind string) *cobra.Command {
	var options commands.CmdObjectConfigShow
	cmd := &cobra.Command{
		Use:   "show [SECTION]...",
		Short: "show the object configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetSectionsFromArgs(&options.Sections, args)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "SECTION  A configuration section, as DEFAULT or <driver group>#<index>. Every section when none is named.")
	flags := cmd.Flags()
	commoncmd.FlagObjectSelector(flags, &options.ObjectSelector)
	commoncmd.FlagSections(flags, &options.Sections)
	commoncmd.FlagRedactSecrets(flags, &options.RedactSecrets)
	return cmd
}

func newCmdObjectConfigUpdate(kind string) *cobra.Command {
	var options commands.CmdObjectConfigUpdate
	cmd := commoncmd.NewCmdAnyConfigUpdate()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagUpdateDelete(flags, &options.Delete)
	commoncmd.FlagUpdateSet(flags, &options.Set)
	commoncmd.FlagUpdateUnset(flags, &options.Unset)
	commoncmd.FlagConfigWait(flags, &options.Wait)
	commoncmd.FlagTime(flags, &options.Time)
	commoncmd.FlagConfigForce(flags, &options.Force)
	commoncmd.FlagConfigDryRun(flags, &options.DryRun)
	return cmd
}

func newCmdObjectConfigMigrate(kind string) *cobra.Command {
	var options commoncmd.CmdObjectConfigMigrate
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "write the configuration in the shape om reads it in",
		Long:  commoncmd.ObjectConfigMigrateLong(kind),
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	commoncmd.FlagColor(flags, &options.Color)
	commoncmd.FlagOutput(flags, &options.Output)
	commoncmd.FlagSort(flags, &options.Sort)
	commoncmd.FlagObjectSelector(flags, &options.ObjectSelector)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	if naming.Kind(kind) == naming.KindCcfg {
		commoncmd.FlagMigrateNetworks(flags, &options.Networks)
		commoncmd.FlagMigrateArrays(flags, &options.Arrays)
		commoncmd.FlagMigratePools(flags, &options.Pools)
		commoncmd.FlagMigrateSwitches(flags, &options.Switches)
	}
	return cmd
}

func newCmdObjectConfigValidate(kind string) *cobra.Command {
	var options commands.CmdObjectConfigValidate
	cmd := &cobra.Command{
		Use:     "validate",
		Short:   "verify the object configuration syntax",
		Aliases: []string{"val"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrAll(flags, &options.NodeSelector)
	commoncmd.FlagDraftConfig(flags, &options.Config)
	return cmd
}

func newCmdObjectComplianceAttachModuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceAttachModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "attach modulesets to this object",
		Long:    "Modules of attached modulesets are checked on schedule.",
		Aliases: []string{"modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	return cmd
}

func newCmdObjectComplianceAttachRuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceAttachRuleset
	cmd := &cobra.Command{
		Use:   "ruleset",
		Short: "attach rulesets to this object",
		Long:  "Rules of attached rulesets are exposed to modules.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRuleset(flags, &options.Ruleset)
	return cmd
}

func newCmdObjectComplianceAuto(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceAuto
	cmd := &cobra.Command{
		Use:   "auto",
		Short: "run modules fixes or checks",
		Long:  "If the module is has the 'autofix' property set, do a fix, else do a check.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdObjectComplianceCheck(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceCheck
	cmd := &cobra.Command{
		Use:     "check",
		Short:   "run modules checks",
		Aliases: []string{"chk"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdObjectComplianceFix(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceFix
	cmd := &cobra.Command{
		Use:   "fix",
		Short: "run modules fixes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdObjectComplianceFixable(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceFixable
	cmd := &cobra.Command{
		Use:     "fixable",
		Short:   "run modules fixable-tests",
		Aliases: []string{"fixabl", "fixab", "fixa"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagComplianceAttach(flags, &options.Attach)
	commoncmd.FlagComplianceForce(flags, &options.Force)
	return cmd
}

func newCmdObjectComplianceDetachModuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceDetachModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "detach modulesets from this object",
		Long:    "Modules of attached modulesets are checked on schedule.",
		Aliases: []string{"modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	return cmd
}

func newCmdObjectComplianceDetachRuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceDetachRuleset
	cmd := &cobra.Command{
		Use:   "ruleset",
		Short: "detach rulesets from this object",
		Long:  "Rules of attached rulesets are made available to their module.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRuleset(flags, &options.Ruleset)
	return cmd
}

func newCmdObjectComplianceEnv(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceEnv
	cmd := &cobra.Command{
		Use:   "env",
		Short: "show the env variables set for a module run",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	commoncmd.FlagModule(flags, &options.Module)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectComplianceListModules(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceListModules
	cmd := &cobra.Command{
		Use:     "modules",
		Short:   "list modules available on this object",
		Aliases: []string{"mod"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdObjectComplianceListModuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceListModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "list modulesets available to this object",
		Aliases: []string{"modulesets", "modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	return cmd
}

func newCmdObjectComplianceListRuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceListRuleset
	cmd := &cobra.Command{
		Use:     "ruleset",
		Short:   "list rulesets available to this object",
		Aliases: []string{"rulesets"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRuleset(flags, &options.Ruleset)
	return cmd
}

func newCmdObjectComplianceShowModuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceShowModuleset
	cmd := &cobra.Command{
		Use:     "moduleset",
		Short:   "show modulesets and modules attached to this object",
		Aliases: []string{"modset"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagModuleset(flags, &options.Moduleset)
	return cmd
}

func newCmdObjectComplianceShowRuleset(kind string) *cobra.Command {
	var options commands.CmdObjectComplianceShowRuleset
	cmd := &cobra.Command{
		Use:     "ruleset",
		Short:   "show rules contextualized for to this object",
		Aliases: []string{"rulese", "rules", "rule", "rul", "ru"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectContainerLogs(kind string) *cobra.Command {
	var options commands.CmdObjectContainerLogs
	cmd := &cobra.Command{
		Use:     "logs [PATTERN]...",
		Aliases: []string{"log"},
		Short:   "show container logs",
		Long:    "Show container logs.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "container", "container")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagRIDWithCompletion(cmd, &options.RID)
	flags.BoolVarP(&options.Follow, "follow", "f", false, "follow log output")
	flags.IntVar(&options.Lines, "lines", 100, "number of lines to show")
	return cmd
}

func newCmdObjectIP(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectIP(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "ip"),
		newCmdObjectGroupInfo(kind, "ip"),
		newCmdObjectGroupStart(kind, "ip"),
		newCmdObjectGroupStartStandby(kind, "ip"),
		newCmdObjectGroupShutdown(kind, "ip"),
		newCmdObjectGroupStop(kind, "ip"),
		newCmdObjectGroupUnstop(kind, "ip"),
		newCmdObjectGroupRestart(kind, "ip"),
		newCmdObjectGroupProvision(kind, "ip"),
		newCmdObjectGroupUnprovision(kind, "ip"),
	)
	return cmd
}

func newCmdObjectFS(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectFS(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "fs"),
		newCmdObjectGroupInfo(kind, "fs"),
		newCmdObjectGroupProvision(kind, "fs"),
		newCmdObjectGroupInstall(kind, "fs"),
		newCmdObjectGroupPRStart(kind, "fs"),
		newCmdObjectGroupPRStop(kind, "fs"),
		newCmdObjectGroupRestart(kind, "fs"),
		newCmdObjectGroupShutdown(kind, "fs"),
		newCmdObjectGroupStart(kind, "fs"),
		newCmdObjectGroupStartStandby(kind, "fs"),
		newCmdObjectGroupStop(kind, "fs"),
		newCmdObjectGroupUnstop(kind, "fs"),
		newCmdObjectGroupUnprovision(kind, "fs"),
	)
	return cmd
}

func newCmdObjectVolume(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectVolume(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "volume"),
		newCmdObjectGroupInfo(kind, "volume"),
		newCmdObjectGroupProvision(kind, "volume"),
		newCmdObjectGroupInstall(kind, "volume"),
		newCmdObjectGroupPRStart(kind, "volume"),
		newCmdObjectGroupPRStop(kind, "volume"),
		newCmdObjectGroupRestart(kind, "volume"),
		newCmdObjectGroupShutdown(kind, "volume"),
		newCmdObjectGroupStart(kind, "volume"),
		newCmdObjectGroupStartStandby(kind, "volume"),
		newCmdObjectGroupStop(kind, "volume"),
		newCmdObjectGroupUnstop(kind, "volume"),
		newCmdObjectGroupUnprovision(kind, "volume"),
	)
	return cmd
}

func newCmdObjectDisk(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectDisk(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "disk"),
		newCmdObjectGroupInfo(kind, "disk"),
		newCmdObjectGroupProvision(kind, "disk"),
		newCmdObjectGroupPRStart(kind, "disk"),
		newCmdObjectGroupPRStop(kind, "disk"),
		newCmdObjectGroupShutdown(kind, "disk"),
		newCmdObjectGroupStart(kind, "disk"),
		newCmdObjectGroupStartStandby(kind, "disk"),
		newCmdObjectGroupStop(kind, "disk"),
		newCmdObjectGroupUnstop(kind, "disk"),
		newCmdObjectGroupRestart(kind, "disk"),
		newCmdObjectGroupUnprovision(kind, "disk"),
		newCmdObjectGroupFull(kind, "disk"),
		newCmdObjectGroupIngest(kind, "disk"),
		newCmdObjectGroupResync(kind, "disk"),
		newCmdObjectGroupSplit(kind, "disk"),
		newCmdObjectGroupUpdate(kind, "disk"),
	)
	return cmd
}

func newCmdObjectResource(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectResource(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, ""),
		newCmdObjectGroupInfo(kind, ""),
		newCmdObjectGroupProvision(kind, ""),
		newCmdObjectGroupUnprovision(kind, ""),
		newCmdObjectGroupInstall(kind, ""),
		newCmdObjectGroupPRStart(kind, ""),
		newCmdObjectGroupPRStop(kind, ""),
		newCmdObjectGroupRestart(kind, ""),
		newCmdObjectGroupRun(kind, ""),
		newCmdObjectGroupStart(kind, ""),
		newCmdObjectGroupStartStandby(kind, ""),
		newCmdObjectGroupShutdown(kind, ""),
		newCmdObjectGroupStop(kind, ""),
		newCmdObjectGroupUnstop(kind, ""),

		// sync
		newCmdObjectGroupFull(kind, ""),
		newCmdObjectGroupIngest(kind, ""),
		newCmdObjectGroupResync(kind, ""),
		newCmdObjectGroupSplit(kind, ""),
		newCmdObjectGroupUpdate(kind, ""),
	)
	return cmd
}

func newCmdObjectDriverList(kind string) *cobra.Command {
	var options commands.CmdObjectResourceList
	options.RID = "driver"
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "list driver resources",
		Long:    "List driver resources. Equivalent to 'resource ls --rid driver'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupsList(kind string) *cobra.Command {
	var options commands.CmdObjectResourceList
	options.RID = "groups"
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "list groups resources",
		Long:    "List groups resources. Equivalent to 'resource ls --rid groups'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupStart(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceStart
	cmd := commoncmd.NewCmdObjectGroupStart(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectGroupStop(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceStop
	cmd := commoncmd.NewCmdObjectGroupStop(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	commoncmd.FlagMoveTo(flags, &options.MoveTo)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectGroupUnstop(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceUnstop
	cmd := commoncmd.NewCmdObjectGroupUnstop(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupRestart(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceRestart
	cmd := commoncmd.NewCmdObjectGroupRestart(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectGroupProvision(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceProvision
	cmd := commoncmd.NewCmdObjectGroupProvision(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagLeader(flags, &options.Leader)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.HiddenFlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagStateOnly(flags, &options.StateOnly)
	commoncmd.FlagAdopt(flags, &options.Adopt)
	return cmd
}

func newCmdObjectGroupUnprovision(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceUnprovision
	cmd := commoncmd.NewCmdObjectGroupUnprovision(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagLeader(flags, &options.Leader)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagStateOnly(flags, &options.StateOnly)
	return cmd
}

func newCmdObjectGroupStartStandby(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceStartStandby
	cmd := commoncmd.NewCmdObjectGroupStartStandby(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectGroupShutdown(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceShutdown
	cmd := commoncmd.NewCmdObjectGroupShutdown(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectGroupPRStart(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstancePRStart
	cmd := &cobra.Command{
		Use:   "prstart [PATTERN]...",
		Short: fmt.Sprintf("preempt devices exclusive write access reservation for a %s resource", group),
		Long:  fmt.Sprintf("Preempt devices exclusive write access reservation for a %s resource. Equivalent to 'instance prstart --rid %s#<ID>'.", group, group),
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupPRStop(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstancePRStop
	cmd := &cobra.Command{
		Use:   "prstop [PATTERN]...",
		Short: fmt.Sprintf("release devices exclusive write access reservation for a %s resource", group),
		Long:  fmt.Sprintf("Release devices exclusive write access reservation for a %s resource. Equivalent to 'instance prstop --rid %s#<ID>'.", group, group),
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectVolumeShutdown(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceShutdown
	cmd := &cobra.Command{
		Use:   "shutdown [PATTERN]...",
		Short: "shutdown a volume resource",
		Long:  "Shutdown a volume resource. Equivalent to 'instance shutdown --rid volume#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "volume", "volume")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectVolumeStartStandby(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStartStandby
	cmd := &cobra.Command{
		Use:   "startstandby [PATTERN]...",
		Short: "start a volume resource in standby mode",
		Long:  "Start a volume resource in standby mode. Equivalent to 'instance startstandby --rid volume#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "volume", "volume")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectDiskStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStart
	cmd := &cobra.Command{
		Use:   "start [PATTERN]...",
		Short: "start a disk resource",
		Long:  "Start a disk resource. Equivalent to 'instance start --rid disk#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "disk", "disk")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectDiskStop(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStop
	cmd := &cobra.Command{
		Use:   "stop [PATTERN]...",
		Short: "stop a disk resource",
		Long:  "Stop a disk resource. Equivalent to 'instance stop --rid disk#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "disk", "disk")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	commoncmd.FlagMoveTo(flags, &options.MoveTo)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectDiskRestart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceRestart
	cmd := &cobra.Command{
		Use:   "restart [PATTERN]...",
		Short: "restart a disk resource",
		Long:  "Restart a disk resource. Equivalent to 'instance restart --rid disk#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "disk", "disk")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectDiskPRStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePRStart
	cmd := &cobra.Command{
		Use:   "prstart [PATTERN]...",
		Short: "preempt devices exclusive write access reservation for a disk resource",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "disk", "disk")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectDiskPRStop(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePRStop
	cmd := &cobra.Command{
		Use:   "prstop [PATTERN]...",
		Short: "release devices exclusive write access reservation for a disk resource",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "disk", "disk")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectDiskShutdown(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceShutdown
	cmd := &cobra.Command{
		Use:   "shutdown [PATTERN]...",
		Short: "shutdown a disk resource",
		Long:  "Shutdown a disk resource. Equivalent to 'instance shutdown --rid disk#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "disk", "disk")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectDiskStartStandby(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStartStandby
	cmd := &cobra.Command{
		Use:   "startstandby [PATTERN]...",
		Short: "start a disk resource in standby mode",
		Long:  "Start a disk resource in standby mode. Equivalent to 'instance startstandby --rid disk#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "disk", "disk")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectShare(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectShare(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "share"),
		newCmdObjectGroupInfo(kind, "share"),
		newCmdObjectShareShutdown(kind),
		newCmdObjectShareStart(kind),
		newCmdObjectShareStartStandby(kind),
		newCmdObjectShareStop(kind),
		newCmdObjectGroupUnstop(kind, "share"),
		newCmdObjectShareRestart(kind),
		newCmdObjectGroupProvision(kind, "share"),
		newCmdObjectGroupUnprovision(kind, "share"),
	)
	return cmd
}

func newCmdObjectShareStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStart
	cmd := &cobra.Command{
		Use:   "start [PATTERN]...",
		Short: "start a share resource",
		Long:  "Start a share resource. Equivalent to 'instance start --rid share#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "share", "share")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectShareStop(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStop
	cmd := &cobra.Command{
		Use:   "stop [PATTERN]...",
		Short: "stop a share resource",
		Long:  "Stop a share resource. Equivalent to 'instance stop --rid share#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "share", "share")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	commoncmd.FlagMoveTo(flags, &options.MoveTo)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectShareRestart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceRestart
	cmd := &cobra.Command{
		Use:   "restart [PATTERN]...",
		Short: "restart a share resource",
		Long:  "Restart a share resource. Equivalent to 'instance restart --rid share#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "share", "share")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectShareShutdown(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceShutdown
	cmd := &cobra.Command{
		Use:   "shutdown [PATTERN]...",
		Short: "shutdown a share resource",
		Long:  "Shutdown a share resource. Equivalent to 'instance shutdown --rid share#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "share", "share")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectShareStartStandby(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStartStandby
	cmd := &cobra.Command{
		Use:   "startstandby [PATTERN]...",
		Short: "start a share resource in standby mode",
		Long:  "Start a share resource in standby mode. Equivalent to 'instance startstandby --rid share#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "share", "share")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectApp(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectApp(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "app"),
		newCmdObjectGroupInfo(kind, "app"),
		newCmdObjectAppRestart(kind),
		newCmdObjectAppShutdown(kind),
		newCmdObjectAppStart(kind),
		newCmdObjectAppStartStandby(kind),
		newCmdObjectAppStop(kind),
		newCmdObjectGroupUnstop(kind, "app"),
	)
	return cmd
}

func newCmdObjectAppStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStart
	cmd := &cobra.Command{
		Use:   "start [PATTERN]...",
		Short: "start an app resource",
		Long:  "Start an app resource. Equivalent to 'instance start --rid app#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "app", "app")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectAppStop(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStop
	cmd := &cobra.Command{
		Use:   "stop [PATTERN]...",
		Short: "stop an app resource",
		Long:  "Stop an app resource. Equivalent to 'instance stop --rid app#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "app", "app")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	commoncmd.FlagMoveTo(flags, &options.MoveTo)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectAppRestart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceRestart
	cmd := &cobra.Command{
		Use:   "restart [PATTERN]...",
		Short: "restart an app resource",
		Long:  "Restart an app resource. Equivalent to 'instance restart --rid app#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "app", "app")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectAppShutdown(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceShutdown
	cmd := &cobra.Command{
		Use:   "shutdown [PATTERN]...",
		Short: "shutdown an app resource",
		Long:  "Shutdown an app resource. Equivalent to 'instance shutdown --rid app#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "app", "app")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectAppStartStandby(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStartStandby
	cmd := &cobra.Command{
		Use:   "startstandby [PATTERN]...",
		Short: "start an app resource in standby mode",
		Long:  "Start an app resource in standby mode. Equivalent to 'instance startstandby --rid app#<ID>'.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "app", "app")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectTask(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectTask(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "task"),
		newCmdObjectGroupInfo(kind, "task"),
		newCmdObjectGroupRun(kind, "task"),
	)
	return cmd
}

func newCmdObjectGroupRun(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceRun
	cmd := commoncmd.NewCmdObjectGroupRun(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagConfirm(flags, &options.Confirm)
	commoncmd.FlagCron(flags, &options.Cron)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagEnv(flags, &options.Env)
	return cmd
}

func newCmdObjectSync(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectSync(kind)
	cmd.AddCommand(
		newCmdObjectGroupFull(kind, "sync"),
		newCmdObjectGroupIngest(kind, "sync"),
		newCmdObjectGroupList(kind, "sync"),
		newCmdObjectGroupInfo(kind, "sync"),
		newCmdObjectGroupResync(kind, "sync"),
		newCmdObjectSyncRestore(kind),
		newCmdObjectSyncSnapshot(kind),
		newCmdObjectGroupSplit(kind, "sync"),
		newCmdObjectGroupUpdate(kind, "sync"),
	)
	return cmd
}

func newCmdObjectSyncRestore(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceRestore
	cmd := commoncmd.NewCmdObjectSyncRestore(kind)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, "sync", "sync")
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagsRestore(flags, &options.OptsRestore)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectSyncSnapshot(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectSyncSnapshot()
	cmd.AddCommand(newCmdObjectSyncSnapshotList(kind))
	return cmd
}

func newCmdObjectSyncSnapshotList(kind string) *cobra.Command {
	var options commands.CmdObjectSyncSnapshots
	cmd := commoncmd.NewCmdObjectSyncSnapshotList()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, "sync", "sync")
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupUpdate(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceUpdate
	cmd := &cobra.Command{
		Use:   "update [PATTERN]...",
		Short: "synchronize the copy of the local dataset on peers",
		Long:  fmt.Sprintf("Execute a %s update action.", group),
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagTarget(flags, &options.Target)
	if group == "sync" {
		commoncmd.FlagsRunMarks(flags, &options.Protect, &options.Note)
	}
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupFull(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceFull
	cmd := &cobra.Command{
		Use:   "full [PATTERN]...",
		Short: "full copy of the local dataset on peers",
		Long:  fmt.Sprintf("Execute a %s full action.", group),
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagTarget(flags, &options.Target)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupIngest(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceIngest
	cmd := &cobra.Command{
		Use:   "ingest [PATTERN]...",
		Short: "ingest files received from the active instance",
		Long:  fmt.Sprintf("Execute a %s ingest action.", group),
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupResync(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceResync
	cmd := &cobra.Command{
		Use:   "resync [PATTERN]...",
		Short: "restore optimal synchronization",
		Long:  fmt.Sprintf("Execute a %s resync action.", group),
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupSplit(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceSplit
	cmd := &cobra.Command{
		Use:   "split [PATTERN]...",
		Short: "make both ends of a replicated pair read-write",
		Long:  fmt.Sprintf("Execute a %s split action.", group),
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectCreate(kind string) *cobra.Command {
	var options commands.CmdObjectCreate
	cmd := &cobra.Command{
		Use:   "create",
		Short: "create a new object",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagCreateConfig(flags, &options.Config)
	commoncmd.FlagCreateEnv(flags, &options.Env)
	commoncmd.FlagCreateForce(flags, &options.Force)
	commoncmd.FlagCreateNamespace(flags, &options.Namespace)
	commoncmd.FlagCreateRestore(flags, &options.Restore)
	commoncmd.FlagKeywords(flags, &options.Keywords)
	commoncmd.FlagProvision(flags, &options.Provision)
	commoncmd.FlagAdopt(flags, &options.Adopt)
	commoncmd.FlagsCreateFromStore(flags, &options.Store, &options.Snapshot)
	commoncmd.FlagConfigDryRun(flags, &options.DryRun)
	return cmd
}

func newCmdObjectDelete(kind string) *cobra.Command {
	var options commands.CmdObjectDelete
	cmd := &cobra.Command{
		Use:     "delete",
		Aliases: []string{"del"},
		Short:   "delete object configuration",
		Long: "Delete object configuration.\n\n" +
			"Beware:" +
			" The delete is orchestrated so all instance configurations" +
			" are deleted. The delete command is not responsible for stopping or unprovisioning." +
			" The deletion happens whatever the object status.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagForceAway(flags, &options.Force)
	commoncmd.HiddenFlagsLock(flags, &options.OptsLock)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectDeploy(kind string) *cobra.Command {
	var options commands.CmdObjectCreate
	cmd := &cobra.Command{
		Use:   "deploy",
		Short: "create a new object and orchestrate provision",
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Provision = true
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagCreateConfig(flags, &options.Config)
	commoncmd.FlagCreateEnv(flags, &options.Env)
	commoncmd.FlagCreateForce(flags, &options.Force)
	commoncmd.FlagCreateNamespace(flags, &options.Namespace)
	commoncmd.FlagCreateRestore(flags, &options.Restore)
	commoncmd.FlagKeywords(flags, &options.Keywords)
	commoncmd.FlagAdopt(flags, &options.Adopt)
	commoncmd.FlagsCreateFromStore(flags, &options.Store, &options.Snapshot)
	return cmd
}

func newCmdObjectDisable(kind string) *cobra.Command {
	var options commands.CmdObjectDisable
	cmd := &cobra.Command{
		Use:   "disable",
		Short: "disable a svc or resources",
		Long:  "Disabled svc or resources are skipped on actions.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	return cmd
}

func newCmdObjectEnable(kind string) *cobra.Command {
	var options commands.CmdObjectEnable
	cmd := &cobra.Command{
		Use:   "enable",
		Short: "enable a svc or resources",
		Long:  "Disabled svc or resources are skipped on actions.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	return cmd
}

func newCmdObjectGroupList(kind, group string) *cobra.Command {
	var options commands.CmdObjectResourceList
	cmd := commoncmd.NewCmdObjectGroupList(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectContainer(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectContainer(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "container"),
		newCmdObjectGroupInfo(kind, "container"),
		newCmdObjectContainerEnter(kind),
		newCmdObjectContainerLogs(kind),
		newCmdObjectGroupPRStart(kind, "container"),
		newCmdObjectGroupPRStop(kind, "container"),
		newCmdObjectGroupStart(kind, "container"),
		newCmdObjectGroupStartStandby(kind, "container"),
		newCmdObjectGroupShutdown(kind, "container"),
		newCmdObjectGroupStop(kind, "container"),
		newCmdObjectGroupUnstop(kind, "container"),
		newCmdObjectGroupRestart(kind, "container"),
		newCmdObjectGroupProvision(kind, "container"),
		newCmdObjectGroupUnprovision(kind, "container"),
	)
	return cmd
}

// quietExitStatus keeps the exit status of the shell of a console session
// from being reported as an error of the command: it is the exit status of
// the command, as it is of ssh, and nothing is printed about it.
func quietExitStatus(cmd *cobra.Command, err error) error {
	var exitStatus console.ExitStatus
	if errors.As(err, &exitStatus) {
		cmd.SilenceErrors = true
	}
	return err
}

func newCmdObjectContainerEnter(kind string) *cobra.Command {
	var options commands.CmdObjectContainerEnter
	cmd := &cobra.Command{
		Use:   "enter [PATTERN]...",
		Short: "open a shell in a container resource",
		Long: `Enter any container resource.

Without --node, the container is entered on the node it runs on, when it runs
on one node only. A container running on several nodes is entered on the node
--node names.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "container", "container")
			return quietExitStatus(cmd, options.Run(kind))
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagObject(flags, &options.ObjectSelector)
	commoncmd.FlagRIDWithCompletion(cmd, &options.RID)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectFreeze(kind string) *cobra.Command {
	var options commands.CmdObjectFreeze
	cmd := &cobra.Command{
		Use:   "freeze",
		Short: "orchestrate block ha automatic start and monitor action",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	return cmd
}

func newCmdObjectGiveback(kind string) *cobra.Command {
	var options commands.CmdObjectGiveback
	cmd := &cobra.Command{
		Use:   "giveback",
		Short: "orchestrate to reach optimal placement",
		Long:  "Stop the misplaced service instances and start on the preferred nodes.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	return cmd
}

func newCmdObjectLogs(kind string) *cobra.Command {
	var options commands.CmdObjectLogs
	cmd := &cobra.Command{
		Use:     "logs",
		Aliases: []string{"logs", "log", "lo"},
		GroupID: commoncmd.GroupIDQuery,
		Short:   "show object logs",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLogs(flags, &options.OptsLogs)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectList(kind string) *cobra.Command {
	var options commands.CmdObjectList
	cmd := &cobra.Command{
		Aliases: []string{"ls"},
		GroupID: commoncmd.GroupIDQuery,
		Use:     "list",
		Short:   "print the selected objects path",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdObjectPrintResourceInfo(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceResourceInfo
	cmd := &cobra.Command{
		Use:    "resinfo",
		Short:  "list the key-values reported by resources",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceBoot(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceBoot
	cmd := &cobra.Command{
		Use:    "boot",
		Hidden: true,
		Short:  "clean up actions executed on boot only",
		Long:   "SCSI reservation release, vg tags removal, ... Never execute this action manually.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceDelete(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceDelete
	cmd := &cobra.Command{
		Use:     "delete",
		Aliases: []string{"del"},
		Short:   "delete the instance configuration",
		Long: "Delete the instance configuration\n\n" +
			"Beware: this command only removes the selected instances configuration and states." +
			" The config may be recreated by the daemon from a remote instance copy." +
			" The delete command is not responsible for stopping or unprovisioning." +
			" The deletion happens whatever the object status.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceDeviceList(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceDeviceList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "print the object's exposed, used, base and claimed block devices",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagDevRoles(flags, &options.Roles)
	return cmd
}

func newCmdObjectInstanceFreeze(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceFreeze
	cmd := &cobra.Command{
		Use:   "freeze",
		Short: "block ha automatic start and monitor action",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceList(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceList
	cmd := &cobra.Command{
		Aliases: []string{"ls"},
		Use:     "list",
		Short:   "object instances list",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceProvision(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceProvision
	cmd := &cobra.Command{
		Use:     "provision",
		Short:   "allocate the system resources of the instance resources",
		Long:    "Allocate the system resources required by the object instance resources.\n\nFor example, provision a fs.ext3 resource means format the device with the mkfs.ext3 command.\n\nOperate on a selection of instances asynchronously using --node=<selector>.",
		Aliases: []string{"prov"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagLeader(flags, &options.Leader)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagStateOnly(flags, &options.StateOnly)
	commoncmd.FlagAdopt(flags, &options.Adopt)
	commoncmd.FlagPreflight(flags, &options.Preflight)
	return cmd
}

func newCmdObjectInstanceInstall(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceInstall
	cmd := &cobra.Command{
		Use:   "install",
		Short: "install again the data of the volumes and filesystems",
		Long: `Install again what the volumes and the filesystems of the instance declare
(the install, configs, secrets and directories keywords), as their start does,
without starting anything, and send the signals of their install lines for the
files whose content changed.

As opposed to a start, it says what it leaves as it is too, and why: a
directory in place, a file up to date, a key the store does not hold, a
store that does not exist, a resource not up here, a resource installing
nothing.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectGroupInstall(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceInstall
	use, arg, long := "install [PATTERN]...", "PATTERN  A fnmatch resource index filter.", fmt.Sprintf("Install again the data of the %s resources, as their start does, without starting anything. Equivalent to 'instance install --rid %s#<ID>'.", group, group)
	if group == "" {
		use, arg, long = "install [RID]...", "RID  A resource id, or a resource selector expression.", "Install again the data of the resources, as their start does, without starting anything. Equivalent to 'instance install --rid <RID>'."
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: "install again the data of the resources",
		Long: long + `

It says what it leaves as it is too, and why: a directory in place, a file up
to date, a key the store does not hold, a store that does not exist, a
resource not up here, a resource installing nothing.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, arg)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstancePRStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePRStart
	cmd := &cobra.Command{
		Use:   "prstart",
		Short: "preempt devices exclusive write access reservation",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagForce(flags, &options.Force)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectInstancePRStop(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePRStop
	cmd := &cobra.Command{
		Use:   "prstop",
		Short: "release devices exclusive write access reservation",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectInstanceRestart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceRestart
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "restart the selected instances or resources",
		Long:  "Restart the local instance inline, or a selection of instances asynchronously using --node=<selector>.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectInstanceStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStart
	cmd := &cobra.Command{
		Use:   "start",
		Short: "bring up instance resources",
		Long:  "Start a selection of instances asynchronously using --node=<selector>.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagForceAffinity(flags, &options.ForceAffinity)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectInstanceStop(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStop
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "bring down instance resources",
		Long:  "Stop a selection of instances asynchronously using --node=<selector>.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	commoncmd.FlagMoveTo(flags, &options.MoveTo)
	commoncmd.FlagSyncTo(flags, &options.SyncTo)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	for _, name := range []string{"rid", "subset", "tag", "to", "master", "slave", "slaves"} {
		cmd.MarkFlagsMutuallyExclusive("sync-to", name)
	}
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectInstanceUnfreeze(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceUnfreeze
	cmd := &cobra.Command{
		Use:   "unfreeze",
		Short: "unblock ha automatic start and monitor action",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceUnstop(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceUnstop
	cmd := commoncmd.NewCmdObjectInstanceUnstop()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceUnprovision(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceUnprovision
	cmd := &cobra.Command{
		Use:     "unprovision",
		Short:   "free the system resources of the instance resources (data-loss danger)",
		Long:    "Free the system resources required by the object instance resources.\n\nOperate on a selection of instances asynchronously using --node=<selector>.",
		Aliases: []string{"unprov"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagLeader(flags, &options.Leader)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagStateOnly(flags, &options.StateOnly)
	return cmd
}

func newCmdObjectInstancePGReset(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePGReset
	cmd := &cobra.Command{
		Use:   "reset",
		Short: "lift the instance process group cappings",
		Long: `Put the process group cappings of the instance back where a node that never
capped anything leaves them, whatever the pg_* keywords say and whoever wrote
the capping being lifted.

This is the way out of a capping the configuration does not know about: one
left by an older agent, by systemd, or by hand. A capping the configuration
does name comes back at the next "pg update", and at the next start. Lifting
one for good is a pg_* keyword set to "default".`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}
func newCmdObjectInstancePGUpdate(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePGUpdate
	cmd := &cobra.Command{
		Use:   "update",
		Short: "update instance process group settings",
		Long:  "Update the process group settings (pg_* keywords) for the instance resources.\n\nThis is usually done automatically on start, but can be run manually after changing pg_* keyword values.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceStatus(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStatus
	cmd := &cobra.Command{
		Use:     "status",
		Aliases: []string{"stat"},
		Short:   "print the object instances status",
		Long: `Resources Flags:

(1) R   Running,           . Not Running
(2) M   Monitored,         . Not Monitored
(3) D   Disabled,          . Enabled
(4) O   Optional,          . Not Optional
(5) E   Encap,             . Not Encap
(6) P   Not Provisioned,   . Provisioned
(7) S   Standby,           . Not Standby
(8) <n> Remaining Restart, + if more than 10,   . No Restart

`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagRefresh(flags, &options.Refresh)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectProvision(kind string) *cobra.Command {
	var options commands.CmdObjectProvision
	cmd := &cobra.Command{
		Use:     "provision",
		Short:   "orchestrate provision",
		Long:    "Allocate the system resources required by the object instance resources.\n\nFor example, provision a fs.ext3 resource means format the device with the mkfs.ext3 command.\n\nOperate on a selection of instances asynchronously using --node=<selector>.",
		Aliases: []string{"prov"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagAdopt(flags, &options.Adopt)
	return cmd
}

func newCmdObjectPRStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePRStart
	cmd := &cobra.Command{
		Use:        "prstart",
		Hidden:     true,
		Deprecated: "use \"instance prstart\"",
		Short:      "preempt devices exclusive write access reservation",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectPRStop(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePRStop
	cmd := &cobra.Command{
		Use:        "prstop",
		Hidden:     true,
		Deprecated: "use \"instance prstop\"",
		Short:      "release devices exclusive write access reservation",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectPurge(kind string) *cobra.Command {
	var options commands.CmdObjectPurge
	cmd := &cobra.Command{
		Use:   "purge",
		Short: "orchestrate unprovision and delete",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagForceAway(flags, &options.Force)
	return cmd
}

func newCmdObjectResize(kind string) *cobra.Command {
	var options commands.CmdObjectResize
	cmd := &cobra.Command{
		Use:   "resize SIZE",
		Short: "grow the volume on every node holding an instance",
		Long: `Grow the volume on every node holding an instance, to SIZE.

SIZE is the size of the volume as its pool and the claims of its namespace
count it, which is the size of the bottom of its chain: the loop file, the
logical volume or the zvol the pool made. The resources above it keep a cut
of what they rest on for their metadata, so the filesystem mounted on the
volume head holds less, and is grown to what the bottom hands up once it holds
SIZE.

SIZE is written to the volume configuration, which is the size every node
converges to, and is what a listing like "ox pool volume list" reports. It can
be a size to reach, as "11g", "11GB" or "12Gi", or an amount to add, as "+1g".

The work runs in two phases, because a replicated resource offers only what
its smallest replica holds: every node first grows the links under the
replicated one, and only then does the node holding the volume up grow the
replicated link and the filesystem resting on it.

A resize that fails is final on the instance it failed on. Nothing is retried,
and asking again is how it is finished: the size already configured is the
target, and every link that holds what it leaves it is left alone. Asking for
the size already configured changes nothing once the volume holds it.

A resize only grows. A SIZE that grows nothing, the links handing out whole
units of what they rest on, is refused with the smallest SIZE that does grow
the volume, before anything is written.

The filesystem counts as the device it takes up, so a filesystem left short of
its device, by a grow that failed or by a device grown by hand, is not seen
from the size of the volume. It is grown onto its device by a resize of the
filesystem itself, on the node holding the volume up: "om <path> fs resize fs#1 <its size>".`,
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if options.Size == "" && len(args) > 0 {
				options.Size = args[0]
			}
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	commoncmd.CmdWithArg(cmd, "SIZE  The size of the bottom of the volume chain to reach, or the amount to add.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	flags.StringVar(&options.Size, "size", "", "the size of the bottom of the volume chain to reach, or the amount to add (ex: 11g, +1g)")
	return cmd
}

func newCmdObjectRestart(kind string) *cobra.Command {
	var options commands.CmdObjectRestart
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "orchestrate restart",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagRestartForce(flags, &options.Force)
	return cmd
}

func newCmdObjectInstanceIngest(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceIngest
	cmd := &cobra.Command{
		Use:     "ingest",
		Short:   "ingest files received from the active instance",
		Long:    "Resource drivers can send files from the active instance to the stand-by instances via the update action.",
		GroupID: commoncmd.GroupIDReplication,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceFull(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceFull
	cmd := &cobra.Command{
		Use:     "full",
		Short:   "full copy of the local dataset on peers",
		Long:    "This update can use only full copy.",
		GroupID: commoncmd.GroupIDReplication,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagTarget(flags, &options.Target)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceResync(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceResync
	cmd := &cobra.Command{
		Use:     "resync",
		Short:   "restore optimal synchronization",
		Long:    "Only a subset of drivers support this interface. For example, the disk.md driver re-adds removed disks.",
		GroupID: commoncmd.GroupIDReplication,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceSplit(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceSplit
	cmd := &cobra.Command{
		Use:     "split",
		Short:   "make both ends of a replicated pair read-write",
		Long:    "Only a subset of drivers support this interface.",
		GroupID: commoncmd.GroupIDReplication,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceUpdate(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceUpdate
	cmd := &cobra.Command{
		Use:     "update",
		Short:   "synchronize the copy of the local dataset on peers",
		Long:    "This update can use either full or incremental copy, depending on the resource drivers and host capabilities. This is the action executed by the scheduler.",
		GroupID: commoncmd.GroupIDReplication,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagTarget(flags, &options.Target)
	commoncmd.FlagsRunMarks(flags, &options.Protect, &options.Note)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupInfo(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceResourceInfo
	cmd := commoncmd.NewCmdObjectGroupInfo(kind, group)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagRefreshResInfo(flags, &options.Refresh)
	return cmd
}

func newCmdObjectResourceList(kind string) *cobra.Command {
	var options commands.CmdObjectResourceList
	cmd := &cobra.Command{
		Aliases: []string{"ls"},
		Use:     "list",
		Short:   "list the selected resource (config, monitor, status)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRIDWithCompletion(cmd, &options.RID)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceRun(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceRun
	cmd := &cobra.Command{
		Use:   "run [PATTERN]...",
		Short: "execute instance tasks",
		Long:  "The svc and vol objects can define task resources. Tasks are usually run on a schedule, but this command can trigger a run now.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "task", "")
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch task resource index filter. Every task when none is given.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagConfirm(flags, &options.Confirm)
	commoncmd.FlagCron(flags, &options.Cron)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagEnv(flags, &options.Env)
	return cmd
}

func newCmdObjectSetProvisioned(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceProvision
	cmd := &cobra.Command{
		Use:        "provisioned",
		Short:      "set the resources provisioned property",
		Long:       "This action does not provision the resources (fs are not formatted, disk not allocated, ...). This is just a resources provisioned flag create. Necessary to allow the unprovision action, which is bypassed if the provisioned flag is not set.",
		Aliases:    []string{"provision", "prov"},
		Deprecated: "use instance provision --state-only.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	options.StateOnly = true
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectSetUnprovisioned(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceUnprovision
	cmd := &cobra.Command{
		Use:        "unprovisioned",
		Short:      "unset the resources provisioned property",
		Long:       "This action does not unprovision the resources (fs are not wiped, disk not removed, ...). This is just a resources provisioned flag remove. Necessary to allow the provision action, which is bypassed if the provisioned flag is set.",
		Deprecated: "use instance unprovision --state-only.",
		Aliases:    []string{"unprovision", "unprov"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceShutdown(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceShutdown
	cmd := &cobra.Command{
		Use:   "shutdown",
		Short: "shutdown the object or instance",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectStart(kind string) *cobra.Command {
	var options commands.CmdObjectStart
	cmd := &cobra.Command{
		Use:   "start",
		Short: "orchestrate start",
		Long:  "Request the daemon to orchestrate object start.\n\nUse the `instance start` command to start a specific instance.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagColor(flags, &options.OptsGlobal.Color)
	commoncmd.FlagOutput(flags, &options.OptsGlobal.Output)
	commoncmd.FlagSort(flags, &options.OptsGlobal.Sort)
	commoncmd.FlagObjectSelector(flags, &options.OptsGlobal.ObjectSelector)
	commoncmd.FlagIgnoreNotFound(flags, &options.IgnoreNotFound)
	return cmd
}

func newCmdObjectInstanceStartStandby(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStartStandby
	cmd := &cobra.Command{
		Use:   "startstandby",
		Short: "activate resources for standby",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectStop(kind string) *cobra.Command {
	var options commands.CmdObjectStop
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "orchestrate stop",
		Long:  "Request the daemon to orchestrate object stop.\n\nUse the `instance stop` command to stop a specific instance.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)

	flags := cmd.Flags()
	commoncmd.FlagColor(flags, &options.OptsGlobal.Color)
	commoncmd.FlagOutput(flags, &options.OptsGlobal.Output)
	commoncmd.FlagSort(flags, &options.OptsGlobal.Sort)
	commoncmd.FlagObjectSelector(flags, &options.OptsGlobal.ObjectSelector)
	commoncmd.FlagIgnoreNotFound(flags, &options.IgnoreNotFound)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	return cmd
}

func newCmdObjectSwitch(kind string) *cobra.Command {
	var options commands.CmdObjectSwitch
	cmd := &cobra.Command{
		Use:   "switch",
		Short: "orchestrate a running instance move-out",
		Long:  "Stop the running object instance and start on the next preferred node.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagSwitchTo(flags, &options.To)
	commoncmd.FlagLive(flags, &options.Live)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	return cmd
}

func newCmdObjectUnfreeze(kind string) *cobra.Command {
	var options commands.CmdObjectUnfreeze
	cmd := &cobra.Command{
		Use:   "unfreeze",
		Short: "orchestrate unblock ha automatic start and monitor action",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	return cmd
}

func newCmdObjectTakeover(kind string) *cobra.Command {
	var options commands.CmdObjectTakeover
	cmd := &cobra.Command{
		Use:   "takeover",
		Short: "orchestrate a running instance move-in",
		Long:  "Stop a object instance and start one on the local node.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagLive(flags, &options.Live)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	return cmd
}

func newCmdObjectThaw(kind string) *cobra.Command {
	cmd := newCmdObjectUnfreeze(kind)
	cmd.Use = "thaw"
	cmd.Hidden = true
	return cmd
}

func newCmdObjectUnprovision(kind string) *cobra.Command {
	var options commands.CmdObjectUnprovision
	cmd := &cobra.Command{
		Use:     "unprovision",
		Short:   "orchestrate free system resources (data-loss danger)",
		Long:    "Free the system resources required by the object instances resources.",
		Aliases: []string{"unprov"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagForceAway(flags, &options.Force)
	return cmd
}

func newCmdPoolList() *cobra.Command {
	var options commoncmd.CmdPoolList
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "list",
		Short:   "list the storage pools",
		Long: `List the storage pools.

The sizes shown are what a pool can still hand out to volumes, which is the
size a volume is asked for, the size a claim on the pool rations, and what
"om pool volume list" reports. A pool whose nodes each hold a copy of every
volume hands out what the node with the least room can take, not the sum of
what its nodes hold. Use --physical for the storage behind the pool.

With --node, each pool shows one line per node, and the sizes are that node's.`,
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	commoncmd.FlagColor(flags, &options.Color)
	commoncmd.FlagOutput(flags, &options.Output)
	commoncmd.FlagSort(flags, &options.Sort)
	commoncmd.FlagPoolName(flags, &options.Name)
	commoncmd.FlagObjectSelector(flags, &options.ObjectSelector)
	commoncmd.FlagPoolPhysical(flags, &options.Physical)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdPoolVolumeList() *cobra.Command {
	var options commands.CmdPoolVolumeList
	cmd := &cobra.Command{
		Aliases: []string{"ls"},
		Use:     "list",
		Short:   "list the pool volumes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagPoolName(flags, &options.Name)
	return cmd
}

func newCmdTUI(kind string) *cobra.Command {
	var options tui.Options
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "tui",
		Short:   "interactive terminal user interface",
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Selector = mergeSelector("", kind, "")
			return tui.Run(&options)
		},
	}
	return cmd
}

// Hidden commands. Kept for backward compatibility.
func newCmdNodeEdit() *cobra.Command {
	cmd := newCmdNodeConfigEdit()
	cmd.Hidden = true
	return cmd
}

func newCmdNodeEditConfig() *cobra.Command {
	cmd := newCmdNodeConfigEdit()
	cmd.Hidden = true
	cmd.Use = "config"
	cmd.Aliases = []string{"conf", "cf", "cfg"}
	return cmd
}

func newCmdNodeEval() *cobra.Command {
	cmd := newCmdNodeConfigEval()
	cmd.Hidden = true
	return cmd
}

func newCmdNodeGet() *cobra.Command {
	cmd := newCmdNodeConfigGet()
	cmd.Hidden = true
	return cmd
}

func newCmdNodePrintConfig() *cobra.Command {
	cmd := newCmdNodeConfigShow()
	cmd.Hidden = true
	cmd.Use = "config"
	cmd.Aliases = []string{"conf", "cf", "cfg"}
	return cmd
}

func newCmdNodePrintSchedule() *cobra.Command {
	cmd := newCmdNodeScheduleList()
	cmd.Hidden = true
	cmd.Use = "schedule"
	cmd.Aliases = []string{"sched"}
	return cmd
}

func newCmdNodeUpdate() *cobra.Command {
	cmd := newCmdNodeConfigUpdate()
	cmd.Hidden = true
	return cmd
}

func newCmdNodeSet() *cobra.Command {
	var options commands.CmdNodeSet
	cmd := &cobra.Command{
		Use:    "set",
		Short:  "set a configuration key value",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagKeywordOps(flags, &options.KeywordOps)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdNodeUnset() *cobra.Command {
	var options commands.CmdNodeUnset
	cmd := &cobra.Command{
		Use:    "unset",
		Short:  "unset configuration keywords or sections",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagKeywords(flags, &options.Keywords)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagSections(flags, &options.Sections)
	return cmd
}

func newCmdNodeValidate() *cobra.Command {
	cmd := newCmdNodeConfigValidate()
	cmd.Hidden = true
	return cmd
}

func newCmdNodeValidateConfig() *cobra.Command {
	cmd := newCmdNodeConfigValidate()
	cmd.Hidden = true
	cmd.Use = "config"
	cmd.Aliases = []string{"conf", "cf", "cfg"}
	return cmd
}

func newCmdObjectEval(kind string) *cobra.Command {
	cmd := newCmdObjectConfigEval(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdObjectGet(kind string) *cobra.Command {
	cmd := newCmdObjectConfigGet(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdObjectPrintConfig(kind string) *cobra.Command {
	cmd := newCmdObjectConfigShow(kind)
	cmd.Hidden = true
	cmd.Use = "config"
	cmd.Aliases = []string{"conf", "cf", "cfg"}
	return cmd
}

func newCmdObjectEdit(kind string) *cobra.Command {
	var optionsGlobal commands.OptsGlobal
	var optionsConfig commands.CmdObjectConfigEdit
	var optionsKey commands.CmdObjectKeyEdit
	cmd := &cobra.Command{
		Use:     "edit",
		Short:   "edit object configuration or data key",
		Aliases: []string{"ed"},
		Hidden:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if optionsKey.Name != "" {
				optionsKey.OptsGlobal = optionsGlobal
				return optionsKey.Run(kind)
			} else {
				optionsConfig.OptsGlobal = optionsGlobal
				return optionsConfig.Run(kind)
			}
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &optionsGlobal)
	commoncmd.FlagDiscard(flags, &optionsConfig.Discard)
	commoncmd.FlagRecover(flags, &optionsConfig.Recover)
	commoncmd.FlagKey(flags, &optionsKey.Name)
	cmd.MarkFlagsMutuallyExclusive("discard", "recover")
	cmd.MarkFlagsMutuallyExclusive("discard", "key")
	cmd.MarkFlagsMutuallyExclusive("recover", "key")
	return cmd
}

func newCmdObjectEditConfig(kind string) *cobra.Command {
	cmd := newCmdObjectConfigEdit(kind)
	cmd.Hidden = true
	cmd.Aliases = []string{"ed"}
	return cmd
}

func newCmdObjectSet(kind string) *cobra.Command {
	var options commands.CmdObjectSet
	cmd := &cobra.Command{
		Use:    "set",
		Short:  "set a configuration key value",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagKeywordOps(flags, &options.KeywordOps)
	commoncmd.FlagConfigForce(flags, &options.Force)
	return cmd
}

func newCmdObjectUnset(kind string) *cobra.Command {
	var options commands.CmdObjectUnset
	cmd := &cobra.Command{
		Use:    "unset",
		Short:  "unset configuration keywords or sections",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagKeywords(flags, &options.Keywords)
	commoncmd.FlagSections(flags, &options.Sections)
	commoncmd.FlagConfigForce(flags, &options.Force)
	return cmd
}

func newCmdObjectUpdate(kind string) *cobra.Command {
	cmd := newCmdObjectConfigUpdate(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdObjectValidate(kind string) *cobra.Command {
	cmd := newCmdObjectConfigValidate(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdObjectValidateConfig(kind string) *cobra.Command {
	cmd := newCmdObjectConfigValidate(kind)
	cmd.Hidden = true
	cmd.Use = "config"
	cmd.Aliases = []string{"confi", "conf", "con", "co", "c"}
	return cmd
}

func newCmdObjectStatus(kind string) *cobra.Command {
	var options commands.CmdObjectStatus
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "status",
		Aliases: []string{"stat", "st"},
		Short:   "show the object status cluster-wide",
		Long: `Show a board of the resources of the object by node, the instance states
above it, and below it the notes saying what needs attention.

The resources come in the order the actions run them, grouped by subset, a
subset marked // when its resources run in parallel. A cell holds the status
of a resource on a node as the om mon icon says it, its flags departing from
the usual, and the markers of the notes about it.

Status icons, of the instances and the resources:

  O  up                  X  down              o  standby
  x  standby down        !  warn              /  n/a
  ?  undefined

An instance is standby with its standby resources up and the others down, a
resource in a passive role, as a secondary drbd. A standby resource down, and
an instance down with one, are x.

A down or a standby is gray where the object runs the instances it
expects, and red where it misses some. An instance icon is followed by the om
mon marks: ! when its overall is warn, R when a resource runs, L when a copy
breaches its rpo, # on a drp node, ^ on its ha leader, the instance the
daemon starts on its own, red when the placement is not optimal, * when
frozen, = when stopped, and P when not provisioned. A node name is followed
by * when the node is frozen.

Resource flags:

  R  running             M  monitored         D  disabled
  O  optional            E  encap             P  not provisioned
  S  standby             X  stopped           n  restarts remaining, + if 10 or more

The notes are marked ¹ to ⁹, then ᴬ to ᵂ, then ²⁹ on, so the markers of a
cell read apart. OSVC_BOARD_LETTERS=false, in the environment or in
/etc/sysconfig/opensvc or /etc/default/opensvc, marks them with numbers
only.

With --refresh, every node evaluates again the status of its instances
first, and the board waits for them to show the fresh ones. A node not
answering within 30s has its last known status shown, and the command
fails after the board.

The exit code is 0 whatever the status shown, and non-zero only when the
command fails to get the status.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRefresh(flags, &options.Refresh)
	return cmd
}

func newCmdObjectPrintStatus(kind string) *cobra.Command {
	cmd := newCmdObjectInstanceStatus(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdObjectPrintSchedule(kind string) *cobra.Command {
	cmd := newCmdObjectScheduleList(kind)
	cmd.Hidden = true
	cmd.Use = "schedule"
	cmd.Aliases = []string{"sched"}
	return cmd
}

func newCmdObjectKey(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectKey(kind)
	cmd.AddCommand(
		newCmdObjectKeyAdd(kind),
		newCmdObjectKeyChange(kind),
		newCmdObjectKeyDecode(kind),
		newCmdObjectKeyEdit(kind),
		newCmdObjectKeyInstall(kind),
		newCmdObjectKeyList(kind),
		newCmdObjectKeyRemove(kind),
		newCmdObjectKeyRename(kind),
	)
	return cmd
}

func newCmdDataStoreAdd(kind string) *cobra.Command {
	var options commands.CmdObjectKeyAdd
	var from, value string
	cmd := &cobra.Command{
		Hidden: true,
		Use:    "add",
		Short:  "add new key",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flag("from").Changed {
				options.From = &from
			}
			if cmd.Flag("value").Changed {
				options.Value = &value
			}
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagFrom(flags, &from)
	commoncmd.FlagKey(flags, &options.Name)
	commoncmd.FlagKeyValue(flags, &value)
	cmd.MarkFlagsMutuallyExclusive("from", "value")
	return cmd
}

func newCmdDataStoreChange(kind string) *cobra.Command {
	var options commands.CmdObjectKeyChange
	var from, value string
	cmd := &cobra.Command{
		Hidden: true,
		Use:    "change",
		Short:  "change key value",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flag("from").Changed {
				options.From = &from
			}
			if cmd.Flag("value").Changed {
				options.Value = &value
			}
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagFrom(flags, &from)
	commoncmd.FlagKey(flags, &options.Name)
	commoncmd.FlagKeyValue(flags, &value)
	cmd.MarkFlagsMutuallyExclusive("from", "value")
	return cmd
}

func newCmdDataStoreDecode(kind string) *cobra.Command {
	var options commands.CmdObjectKeyDecode
	cmd := &cobra.Command{
		Hidden: true,
		Use:    "decode",
		Short:  "decode key value",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagKey(flags, &options.Name)
	return cmd
}

func newCmdDataStoreInstall(kind string) *cobra.Command {
	var options commands.CmdObjectKeyInstall
	cmd := &cobra.Command{
		Hidden: true,
		Use:    "install",
		Short:  "install keys as files in volumes",
		Long:   "Keys of sec and cfg can be projected to volumes via the configs and secrets keywords of volume resources. When a key value change all projections are automatically refreshed. This command triggers manually the same operations.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagKey(flags, &options.Name)
	return cmd
}

func newCmdDataStoreKeys(kind string) *cobra.Command {
	var options commands.CmdObjectKeyList
	cmd := &cobra.Command{
		Hidden: true,
		Use:    "keys",
		Short:  "list the keys",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagMatch(flags, &options.Match)
	return cmd
}

func newCmdDataStoreRemove(kind string) *cobra.Command {
	var options commands.CmdObjectKeyRemove
	cmd := &cobra.Command{
		Hidden: true,
		Use:    "remove",
		Short:  "remove key",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagKeys(flags, &options.Names)
	return cmd
}

func newCmdObjectGenCert(kind string) *cobra.Command {
	cmd := newCmdObjectCertificateCreate(kind)
	cmd.Use = "cert"
	cmd.Hidden = true
	cmd.Aliases = []string{"crt"}
	return cmd
}

func newCmdObjectPKCS(kind string) *cobra.Command {
	cmd := newCmdObjectCertificatePKCS(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdObjectGen(kind string) *cobra.Command {
	return &cobra.Command{
		Hidden: true,
		Use:    "gen",
	}
}

func NewCmdContext() *cobra.Command {
	return &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "context",
		Long: `A context groups the namespace, authentication and endpoint metadata needed to connect and manage a remote cluster.

Once configured, you can login and logout from this context.`,
		Short:   "manage client contexts",
		Aliases: []string{"ctx"},
	}
}

func NewCmdContextCluster() *cobra.Command {
	return &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "cluster",
		Long:    "A cluster is a reusable profile to store communication metadata, preventing property duplication across contexts.",
		Short:   "manage context cluster endpoints",
	}
}

func NewCmdContextUser() *cobra.Command {
	return &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "user",
		Long:    "A user is a reusable profile to store authentication metadata, preventing property duplication across contexts.\nUses the --name as the default login name when the optional --username property is omitted.",
		Short:   "manage context user authentication",
	}
}

func NewCmdContextAdd() *cobra.Command {
	var options commands.ContextAddCmd

	cmd := &cobra.Command{
		Use:   "add",
		Short: "add a context",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&options.Name, "name", "", "Context name")
	flags.StringVar(&options.User, "user", "", "User name, needed by a password login; a context without a user logs in at the openid issuer of its cluster")
	flags.StringVar(&options.Cluster, "cluster", "", "Cluster name")
	flags.StringVar(&options.Namespace, "namespace", "", "Namespace")
	flags.Var(duration.NewFlag(&options.AccessTokenDuration), "access-token-duration", "Access token duration, for example 1h or 1d")
	flags.Var(duration.NewFlag(&options.RefreshTokenDuration), "refresh-token-duration", "Refresh token duration, for example 1h or 1d")

	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("cluster")

	return cmd
}

func NewCmdContextChange() *cobra.Command {
	var options commands.ContextChangeCmd

	cmd := &cobra.Command{
		Use:   "change",
		Short: "change a context",
		Long:  "Change the context named by --name: only the flags given are changed. --user \"\" removes the user, for a context logging in at the openid issuer of its cluster.",
		RunE: func(cmd *cobra.Command, args []string) error {
			options.UserChanged = cmd.Flags().Changed("user")
			options.ClusterChanged = cmd.Flags().Changed("cluster")
			return options.Run()
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&options.Name, "name", "", "Context name")
	flags.StringVar(&options.User, "user", "", "User name, empty for a context logging in at the openid issuer of its cluster")
	flags.StringVar(&options.Cluster, "cluster", "", "Cluster name")
	flags.StringVar(&options.Namespace, "namespace", "", "Namespace")
	flags.Var(duration.NewFlag(&options.AccessTokenDuration), "access-token-duration", "Access token duration, for example 1h or 1d")
	flags.Var(duration.NewFlag(&options.RefreshTokenDuration), "refresh-token-duration", "Refresh token duration, for example 1h or 1d")

	_ = cmd.MarkFlagRequired("name")

	return cmd
}

func NewCmdContextRemove() *cobra.Command {
	var options commands.ContextRemoveCmd

	cmd := &cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "remove a context",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&options.Name, "name", "", "Context name")

	_ = cmd.MarkFlagRequired("name")

	return cmd
}

func NewCmdContextClusterAdd() *cobra.Command {
	var options commands.ContextClusterAddCmd

	cmd := &cobra.Command{
		Use:   "add",
		Short: "add a cluster context endpoint",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&options.Name, "name", "", "Cluster name")
	flags.StringVar(&options.Server, "server", "", "Cluster server address")
	flags.BoolVar(&options.Insecure, "insecure", false, "Skip TLS certificate verification")
	flags.StringVar(&options.CertificateAuthority, "certificate-authority", "", "Path to the certificate authority file")

	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("server")

	return cmd
}

func NewCmdContextClusterChange() *cobra.Command {
	var options commands.ContextClusterChangeCmd

	cmd := &cobra.Command{
		Use:   "change",
		Short: "change a cluster context endpoint",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&options.Name, "name", "", "Cluster name")
	flags.StringVar(&options.Server, "server", "", "Cluster server address")
	flags.BoolVar(&options.Insecure, "insecure", false, "Skip TLS certificate verification")
	flags.StringVar(&options.CertificateAuthority, "certificate-authority", "", "Path to the certificate authority file")

	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("server")

	return cmd
}

func NewCmdContextClusterRemove() *cobra.Command {
	var options commands.ContextClusterRemoveCmd

	cmd := &cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "remove a cluster context endpoint",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&options.Name, "name", "", "Cluster name")
	flags.BoolVar(&options.Force, "force", false, "Force removal even if the cluster is used in a context")

	_ = cmd.MarkFlagRequired("name")

	return cmd
}

func NewCmdContextUserAdd() *cobra.Command {
	var options commands.ContextUserAddCmd

	cmd := &cobra.Command{
		Use:   "add",
		Short: "add a context user",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()

	flags.StringVar(&options.Name, "name", "", "Name of the user element")
	flags.StringVar(&options.Username, "username", "", "Username associated with the user")
	flags.StringVar(&options.ClientKey, "client-key", "", "Path to the client key file")
	flags.StringVar(&options.ClientCertificate, "client-certificate", "", "Path to the client certificate file")

	_ = cmd.MarkFlagRequired("name")

	return cmd
}

func NewCmdContextUserChange() *cobra.Command {
	var options commands.ContextUserChangeCmd

	cmd := &cobra.Command{
		Use:   "change",
		Short: "change a context user",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()

	flags.StringVar(&options.Name, "name", "", "Name of the user element")
	flags.StringVar(&options.Username, "username", "", "Username associated with the user")
	flags.StringVar(&options.ClientKey, "client-key", "", "Path to the client key file")
	flags.StringVar(&options.ClientCertificate, "client-certificate", "", "Path to the client certificate file")

	_ = cmd.MarkFlagRequired("name")

	return cmd
}

func NewCmdContextUserRemove() *cobra.Command {
	var options commands.ContextUserRemoveCmd

	cmd := &cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "remove a context user",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&options.Name, "name", "", "User name")
	flags.BoolVar(&options.Force, "force", false, "Force removal even if the user is used in a context")

	_ = cmd.MarkFlagRequired("name")

	return cmd
}

func NewCmdContextEdit() *cobra.Command {
	var options commands.CmdContextEdit

	cmd := &cobra.Command{
		Use:   "edit",
		Short: "edit a context",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()

	commoncmd.FlagDiscard(flags, &options.Discard)
	commoncmd.FlagRecover(flags, &options.Recover)
	return cmd
}

func NewCmdContextList() *cobra.Command {
	var options commands.CmdContextList
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "list configured contexts",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	commoncmd.FlagColor(flags, &options.Color)
	commoncmd.FlagOutput(flags, &options.Output)
	commoncmd.FlagSort(flags, &options.Sort)

	return cmd
}

func NewCmdContextLogin() *cobra.Command {
	var options commands.CmdContextLogin
	cmd := &cobra.Command{
		Use:   "login",
		Short: "request and cache authentication tokens",
		Long: `Request and cache the authentication tokens of a context.

When the cluster of the context trusts an openid issuer, the login is made
there: in the browser of this machine, the issuer redirecting to a listener of
127.0.0.1, or with a device code from a browser anywhere when this machine has
no browser, or with --device. The issuer must allow the redirect uri
http://127.0.0.1:<any port>/callback for the client the cluster names.

The openid tokens are shared by the contexts whose clusters trust the same
issuer and client: logging in one of them logs the others in, and a context
logging in where a valid refresh token is cached needs no challenge. They are
kept in the keyring of the session, else in a file encrypted with a key of
the ssh-agent, else in a file only the user reads; --cache chooses.

--auth password logs in with the password of the context user, as when the
cluster trusts no openid issuer.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(cmd)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&options.Context, "context", "", "The context to use to login")
	flags.Var(duration.NewFlag(&options.RefreshDuration), "refresh-duration", "refresh_token duration of a password login, for example 1h or 1d.")
	flags.Var(duration.NewFlag(&options.AccessDuration), "duration", "access_token duration of a password login, for example 1h or 1d.")
	flags.StringVar(&options.Auth, "auth", "", "the login method, openid or password; openid when the cluster offers it, password otherwise")
	flags.BoolVar(&options.Device, "device", false, "log in at the openid issuer with a device code, from a browser anywhere, rather than with the browser of this machine")
	flags.StringVar(&options.Cache, "cache", "", "where the openid tokens are kept: keyring, agent (a file encrypted with a key of the ssh-agent) or file; the first usable one by default")

	return cmd
}

func NewCmdContextLogout() *cobra.Command {
	var options commands.CmdContextLogout
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "clear cached authentication tokens",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(cmd)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&options.Context, "context", "", "The context to use to logout")
	flags.BoolVar(&options.All, "all", false, "Logout from all contexts")
	return cmd
}

func NewCmdContextWhoAmI() *cobra.Command {
	var options commands.CmdContextWhoAmI
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "show the user the cluster of the context authenticates, and their grants",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(cmd)
		},
	}
	flags := cmd.Flags()
	commoncmd.FlagColor(flags, &options.Color)
	commoncmd.FlagOutput(flags, &options.Output)
	commoncmd.FlagSort(flags, &options.Sort)
	flags.StringVar(&options.Context, "context", "", "The context to ask, instead of the one OSVC_CONTEXT names")
	return cmd
}

func NewCmdContextShow() *cobra.Command {
	var options commands.CmdContextShow

	cmd := &cobra.Command{
		Use:   "show",
		Short: "show the context configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}

	return cmd
}

func newCmdObjectEnter(kind string) *cobra.Command {
	var options commands.CmdObjectContainerEnter
	cmd := &cobra.Command{
		Use:   "enter",
		Short: "open a shell in a container resource",
		Long:  "Enter any container resource. Use --rid to specify which container to enter.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return quietExitStatus(cmd, options.Run(kind))
		},
	}
	flags := cmd.Flags()
	addFlagObject(flags, &options.ObjectSelector)
	commoncmd.FlagRIDWithCompletion(cmd, &options.RID)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.Hidden = true
	return cmd
}

func newCmdTemplate() *cobra.Command {
	var options commands.CmdTemplate
	cmd := commoncmd.NewCmdTemplate()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	flags.StringVar(&options.In, "in", "", "the template file, - for the standard input")
	flags.StringVar(&options.Out, "out", "", "the file to write, - for the standard output. A symbolic link is refused")
	flags.StringVar(&options.Config, "config", "", "a yaml file naming several templates, rendered by one process, instead of --in and --out")
	flags.BoolVarP(&options.Watch, "watch", "w", false, "render again each time something the template read changes")
	flags.StringVar(&options.ReloadCommand, "reload-command", "", "the path of an executable file to run after the file changes, with no argument and no shell")
	cmd.MarkFlagsMutuallyExclusive("config", "in")
	cmd.MarkFlagsMutuallyExclusive("config", "out")
	flags.DurationVar(&options.Delay, "delay", 2*time.Second, "with --watch, the quiet period after a change before a render")
	flags.DurationVar(&options.MaxDelay, "max-delay", 30*time.Second, "with --watch, the longest wait after a change before a render")
	flags.DurationVar(&options.ReloadTimeout, "reload-timeout", time.Minute, "kill the reload command after this duration")
	flags.StringVar(&options.Mode, "mode", "", "the octal mode of the file (default: the mode of the file replaced, or 0600)")
	flags.StringVar(&options.User, "user", "", "the owner of the file, by name or id (default: the owner of the file replaced)")
	flags.StringVar(&options.Group, "group", "", "the group of the file, by name or id (default: the group of the file replaced)")
	flags.StringVar(&options.Namespace, "namespace", "", "the namespace of the paths of the \".\" namespace, as ./cfg/db")
	flags.StringVar(&options.Node, "node", "", "with --watch, the node serving the events, whose cluster data the files are written from (default: the node serving the api)")
	flags.StringArrayVar(&options.Vars, "var", nil, "a template data key=value, read as .key (repeatable)")
	flags.BoolVar(&options.Debug, "debug", false, "log the events subscribed, the events leading to a render, and the api calls")
	return cmd
}
