package om

import (
	// Necessary to use go:embed
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/console"
	"github.com/opensvc/om3/v3/core/naming"
	commands "github.com/opensvc/om3/v3/core/omcmd"
	daemonconsole "github.com/opensvc/om3/v3/daemon/console"
	"github.com/opensvc/om3/v3/util/hostname"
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

// newCmdClusterCA returns the parent of the cluster ca commands.
func newCmdClusterCA() *cobra.Command {
	return &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "ca",
		Short:   "cluster certificate authority commands",
		Long: `The cluster certificate authority, system/sec/ca, signs the certificate of
system/sec/cert the nodes present to each other and to the clients, and the
certificates of the users. The daemon renews its certificate with its key
before it expires. The cluster ca keyword lists the other authorities trusted.`,
	}
}

func newCmdClusterCARotate() *cobra.Command {
	var options commands.CmdClusterCARotate
	cmd := &cobra.Command{
		Use:   "rotate",
		Short: "replace the key of the cluster certificate authority",
		Long: `Replace the key of system/sec/ca, as when it was disclosed, with no node
refusing another meanwhile:

1. A new ca is created as system/sec/ca-next, and the certificate of the
   current one kept as system/sec/ca-former-<yyyymmdd-hhmm>, both added to
   the cluster ca keyword, until every node has them.
2. system/sec/ca takes the key and the certificate of the new ca, and
   system/sec/cert is issued again by it, until every node has them.
3. system/sec/ca-next is deleted, and the former ca too with --drop-former.

Every cluster node is waited for at each step, a node down among them. A
rotation interrupted is resumed by running it again.

The former ca stays trusted unless --drop-former, for the certificates it
signed, as the ones of the users, until they are renewed: the end of the
rotation says, of each former ca trusted, the certificates it signed, and how
to stop trusting one that signed none in use. The api tokens it signed stay
valid until they expire.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	flags.DurationVar(&options.Timeout, "timeout", 5*time.Minute, "maximum duration to wait for every node to have the configurations of a step")
	flags.BoolVar(&options.DropFormer, "drop-former", false, "stop trusting the former ca, refused while it signed a certificate in use")
	commoncmd.CmdWithPlainConsoleLog(cmd)
	return cmd
}

func newCmdClusterJoin() *cobra.Command {
	var options commands.CmdClusterJoin
	cmd := &cobra.Command{
		Use:    "join",
		Hidden: true,
		Short:  "internal: add this node to a cluster, as 'om cluster enroll' orders",
		Long: "This is an internal command: the daemon runs it for an 'om cluster enroll' or 'ox cluster enroll'," +
			" run on a node of the cluster to join, which is the command to use.\n\n" +
			"Join the cluster of the node specified by '--node <node>'.\n" +
			"The remote node expects the joiner to provide a join token, named by '--token <path>'.\n" +
			"The join token can be created on the remote node by the 'daemon auth token --role join' command or by getting /auth/token with a user having the joiner or root role.\n" +
			"The node keeps the frozen state it had before the join.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&options.Node, "node", "", "the name of the cluster node we want to join")

	if err := cmd.MarkFlagRequired("node"); err != nil {
		panic(err)
	}
	flags.StringVar(&options.Addr, "addr", "", "the location of the --node api, in the [<scheme>://]<addr>[:<port>]"+
		" format (default: the --node value). Set it when this node can not resolve the --node name")
	commoncmd.FlagToken(flags, &options.TokenFile)
	flags.DurationVar(&options.Timeout, "timeout", 5*time.Second, "maximum duration to wait for local node added to cluster")
	commoncmd.FlagKeepBackup(flags, &options.KeepBackup)
	commoncmd.CmdWithPlainConsoleLog(cmd)
	return cmd
}

func newCmdClusterLeave() *cobra.Command {
	var options commands.CmdClusterLeave
	cmd := &cobra.Command{
		Use:    "leave",
		Hidden: true,
		Short:  "internal: remove this node from its cluster, as 'om cluster evict' orders",
		Long: "This is an internal command: the daemon runs it for an 'om cluster evict' or 'ox cluster evict'," +
			" run on a node of the cluster, which is the command to use.\n\n" +
			"Inform peer nodes we leave the cluster. Make sure the leaving node is no longer in the objects nodes list.\n" +
			"Once alone, this node has a cluster secret of its own, so no user, token or certificate of the cluster" +
			" it left can reach its api anymore. Use '--credential' to have a user created to reach it with.\n" +
			"The node keeps the frozen state it had before the leave.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	flags.DurationVar(&options.Timeout, "timeout", 0, "maximum duration to wait for local node removed from cluster")
	commoncmd.FlagCredential(flags, &options.CredentialFile)
	commoncmd.FlagKeepBackup(flags, &options.KeepBackup)
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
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
	commoncmd.FlagCPUProfile(flags, &options.CPUProfile)
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	// Set by the daemon forking the command to serve a restart its api
	// received: the restart is queued from outside of the systemd unit,
	// and done only if that daemon still runs.
	flags.IntVar(&options.APIDaemonPid, "api-daemon-pid", 0, "the pid of the daemon which forked the command to serve its api")
	_ = flags.MarkHidden("api-daemon-pid")
	commoncmd.CmdWithPlainConsoleLog(cmd)
	return cmd
}

// newCmdDaemonConsole is the command the daemon hands a console connection
// to. It is run by the daemon, with the connection as an inherited file
// descriptor, and is of no use run by hand.
func newCmdDaemonConsole() *cobra.Command {
	return &cobra.Command{
		Use:    "console",
		Short:  "serve the console session of a connection inherited from the daemon",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return daemonconsole.ServeInherited()
		},
	}
}

func newCmdDaemonRun() *cobra.Command {
	var options commands.CmdDaemonRun
	cmd := commoncmd.NewCmdDaemonRun()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagCPUProfile(flags, &options.CPUProfile)
	return cmd
}

func newCmdDaemonRunning() *cobra.Command {
	var options commands.CmdDaemonRunning
	cmd := commoncmd.NewCmdDaemonRunning()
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	return cmd
}

func newCmdDaemonStart() *cobra.Command {
	var options commands.CmdDaemonStart
	cmd := commoncmd.NewCmdDaemonStart()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return options.Run()
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagCPUProfile(flags, &options.CPUProfile)
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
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
	flagLocal(flags, &options.Local)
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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

func newCmdNodeComplianceUpdate() *cobra.Command {
	var options commands.CmdNodeComplianceUpdate
	cmd := &cobra.Command{
		Use:   "update",
		Short: "install the compliance modules of the collector",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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

func newCmdNodeDiscard() *cobra.Command {
	var options commands.CmdNodeDiscard
	cmd := &cobra.Command{
		Use:    "discard <device>",
		Hidden: true,
		Short:  "discard the extents of a block device read on stdin",
		Long:   "Internal: a sync.lv runs it on the node it sends a volume to. The data of the extents is lost.",
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Device = args[0]
			options.Stdin = cmd.InOrStdin()
			return options.Run(cmd.Context())
		},
	}
	commoncmd.CmdWithArg(cmd, "<device>: the path of the block device")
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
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
	commoncmd.FlagColor(flags, &options.Color)
	commoncmd.FlagOutput(flags, &options.Output)
	commoncmd.FlagSort(flags, &options.Sort)
	return cmd
}

func newCmdNodeEdit() *cobra.Command {
	var options commands.CmdNodeConfigEdit
	cmd := &cobra.Command{
		Use:     "edit",
		Short:   "edit the node configuration",
		Hidden:  true,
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

func newCmdNodeEditConfig() *cobra.Command {
	var options commands.CmdNodeConfigEdit
	cmd := &cobra.Command{
		Use:     "config",
		Short:   "edit the node configuration",
		Aliases: []string{"conf", "cf", "cfg"},
		Hidden:  true,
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
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdNodeDequeue() *cobra.Command {
	var options commands.CmdNodeDequeue
	cmd := &cobra.Command{
		Use:   "dequeue",
		Short: "Dequeue and execute actions from the collector's action queue.",
		Long:  nodeActionLong,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	commoncmd.AddFlagsNodeGlobal(flags, &options.OptsNodeGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.CmdWithPlainConsoleLog(cmd)
	return cmd
}

func newCmdNodeEvents() *cobra.Command {
	cmd := newCmdDaemonEvents()
	cmd.Hidden = true
	cmd.Deprecated = "deprecated: 'node events' replaced by 'daemon events'"
	return cmd
}

// nodeActionLong says where a node freeze, unfreeze and dequeue run, and what
// the options of an action submitted to daemons do there.
const nodeActionLong = "With --node, the daemons of the selected nodes run the action, and the command prints the session and the exec of each node. --wait waits for the end of these execs and --follow prints their logs.\n\n" +
	"With no --node, the action is done on this node directly, with or without the daemon. It is done when the command returns: --wait, --time and --follow change nothing. --watch starts the monitor once the action succeeded."

func newCmdNodeFreeze() *cobra.Command {
	var options commands.CmdNodeFreeze
	cmd := &cobra.Command{
		Use:   "freeze",
		Short: "block ha automatic start and split action",
		Long:  nodeActionLong,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	var local bool // backward compat
	hiddenFlagLocal(flags, &local)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdNodeList() *cobra.Command {
	var options commands.CmdNodeList
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "list",
		Short:   "list the cluster nodes",
		Long:    "The list can be filtered using the --node selector. This command can be used to validate node selector expressions.",
		Aliases: []string{"ls"},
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
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagSections(flags, &options.Sections)
	commoncmd.FlagRedactSecrets(flags, &options.RedactSecrets)
	return cmd
}

func newCmdObjectPrintResourceInfo(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceResourceInfo
	cmd := &cobra.Command{
		Hidden: true,
		Use:    "resinfo",
		Short:  "list the key-values reported by the resources",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	flags.StringSliceVar(&options.States, "state", nil, "list the orchestrations in these states, every state when not set")
	return cmd
}

func newCmdNodeScheduleList() *cobra.Command {
	var options commands.CmdNodeScheduleList
	cmd := &cobra.Command{
		Use:   "list",
		Short: "list the node scheduler entries",
		Long: `The entries listed are the ones of this node. Naming other nodes, or all of
them with "*", lists theirs.`,
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdNodePushasset() *cobra.Command {
	var options commands.CmdNodePushAsset
	cmd := &cobra.Command{
		Use:    "pushasset",
		Hidden: true,
		Short:  "run the node discovery, push and print the result",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodePushdisk() *cobra.Command {
	var options commands.CmdNodePushDisks
	cmd := &cobra.Command{
		Use:     "pushdisk",
		Hidden:  true,
		Short:   "run the disk discovery, push and print the result",
		Aliases: []string{"pushdisks"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdNodePushArray() *cobra.Command {
	var options commands.CmdNodePushArrays
	cmd := &cobra.Command{
		// Deprecated by "om array [-s <array>] push", the command every
		// array has: kept for the command lines and the schedules written
		// for it, and not offered.
		Hidden: true,
		Use:    "array [NAME]",
		Short:  "push the storage array configurations to the collector",
		Long: `The arrays are the ones the node and cluster configuration name. Each is
pushed with the collector method exported for its type.`,
		Example: `  om node push array freenas
  om node push array array#freenas
  om node push array`,
		Aliases: []string{"arrays"},
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
			case options.Array != "":
				// Naming the array twice can only be a mistake, and picking
				// one of the two would push an array the operator did not
				// read on the command line.
				return fmt.Errorf("the array is named twice: as an argument and with --array")
			default:
				options.Array = args[0]
			}
			return options.Run()
		},
	}
	commoncmd.CmdWithArg(cmd, `NAME  The array to push, named by its section with or without the "array#" prefix. Every array when not set.`)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flagLocal(flags, &options.Local)

	// The array used to be named with this option and no other. The argument
	// is the form to write and to document, and this one keeps a command line
	// written for the older agent working. It is hidden for the same reason
	// the array command sets hide theirs: it names what the argument names,
	// and naming the array twice is refused.
	flags.StringVar(&options.Array, "array", "", "the array to push, deprecated by the NAME argument")
	flags.MarkHidden("array")
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodePushSwitch() *cobra.Command {
	var options commands.CmdNodePushSwitches
	cmd := &cobra.Command{
		// Deprecated by "om switch [-s <switch>] push": kept for the
		// command lines and the schedules written for it, and not
		// offered.
		Hidden: true,
		Use:    "switch [NAME]",
		Short:  "push the SAN switch configurations to the collector",
		Long: `The switches are the ones the node and cluster configuration name, in
"switch#<name>" sections. Each is inventoried with the driver of its type, and
its configuration reported to the collector, which indexes its ports, zones
and aliases.`,
		Example: `  om node push switch sansw1
  om node push switch switch#sansw1
  om node push switch`,
		Aliases: []string{"switches"},
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				options.Switch = args[0]
			}
			return options.Run()
		},
	}
	commoncmd.CmdWithArg(cmd, `NAME  The switch to push, named by its section with or without the "switch#" prefix. Every switch when not set.`)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodePushpkg() *cobra.Command {
	var options commands.CmdNodePushPkg
	cmd := &cobra.Command{
		Use:    "pushpkg",
		Hidden: true,
		Short:  "run the node installed packages discovery, push and print the result",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func addFlagsNodePushStats(flags *pflag.FlagSet, options *commands.CmdNodePushStats) {
	flags.StringVar(&options.Begin, "begin", "", "the start of the statistics to push: a time ago as -1d2h, RFC 3339, YYYY-MM-DD[ HH:MM[:SS]], or HH:MM[:SS] for today, in local time; by default, where the last scheduled push left, within 21 minutes and a day")
	flags.StringVar(&options.End, "end", "", "the end of the statistics to push, in the --begin forms; now by default")
	flags.StringVar(&options.StatsDir, "stats-dir", "", "the sysstat data directory; /var/log/sysstat, else /var/log/sa, by default")
}

func newCmdNodePushStats() *cobra.Command {
	var options commands.CmdNodePushStats
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "push the node performance statistics to the collector",
		Long: `Read the cpu, memory, swap, load, block and network i/o statistics sysstat
collected on the node, and the file system usage, and push them to the
collector, which keeps their history. The stats.disable keyword lists the
groups not to push. The sysstat collection must be enabled on the node.

A range is read and pushed a day at a time, so a push of months holds a day
of statistics in memory, and a push stopped by an error has stored the days
before the one the error names.`,
		Example: `  om node push stats
  om node push stats --begin -1d2h
  om node push stats --begin 02:00 --end 06:00
  om node push stats --begin "2026-10-01 00:00" --end "2026-10-01 12:00"
  om node push stats --begin 2025-10-01 --dry-run`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	addFlagsNodePushStats(flags, &options)
	flags.BoolVar(&options.DryRun, "dry-run", false, "read the statistics and print what would be pushed, without pushing")
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodePushstats() *cobra.Command {
	var options commands.CmdNodePushStats
	cmd := &cobra.Command{
		Use:    "pushstats",
		Hidden: true,
		Short:  "push the node performance statistics to the collector",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	addFlagsNodePushStats(flags, &options)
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
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRelay(flags, &options.Relays)
	commoncmd.FlagRelaySince(flags, &options.Since)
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
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdNodeStonith() *cobra.Command {
	var options commands.CmdNodeStonith
	cmd := &cobra.Command{
		Use:   "stonith",
		Short: "fence a peer node (danger)",
		Long: `This command is executed by the daemon before taking
over a service declaring stonith=true`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	flagStonithNode(flags, &options.Node)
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
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
	commoncmd.FlagIgnoreNoCollectorConfigured(flags, &options.IgnoreNoCollectorConfigured)
	return cmd
}

func newCmdNodeUnfreeze() *cobra.Command {
	var options commands.CmdNodeUnfreeze
	cmd := &cobra.Command{
		Use:     "unfreeze",
		Short:   "unblock ha automatic start and split action",
		Long:    nodeActionLong,
		Aliases: []string{"thaw"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	var local bool // backward compat
	flagLocal(flags, &local)
	return cmd
}

func newCmdNodeConfigValidate() *cobra.Command {
	var options commands.CmdNodeConfigValidate
	cmd := &cobra.Command{
		Use:     "validate",
		Short:   "verify the node configuration syntax",
		Aliases: []string{"val", "valid"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdNodeValidateConfig() *cobra.Command {
	var options commands.CmdNodeConfigValidate
	cmd := &cobra.Command{
		Use:     "config",
		Short:   "verify the node configuration syntax",
		Aliases: []string{"conf", "cf", "cfg"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdNodeUpdatePkg() *cobra.Command {
	var options commands.CmdNodeUpdatePkg
	cmd := &cobra.Command{
		Use:   "pkg",
		Short: "upgrade the opensvc packages installed",
		Long: `Upgrade the opensvc packages installed: opensvc-server, opensvc-client and
opensvc-webapp.

From the repositories the package manager (apt-get, dnf, yum or zypper) has
configured when they offer them. Else the latest version of each package is
downloaded from the opensvc package repository (node.repopkg, or
https://packages.opensvc.com), of the branch node.branch (prod by default)
and of the distribution of the node, checked against the sha256 of the
repository metadata, and installed with the package manager when newer than
the one installed.

Under systemd, the package manager runs in a scope of its own: the restart of
opensvc-server the upgrade causes does not stop it halfway.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagDryRun(flags, &options.DryRun)
	return cmd
}

// newCmdNodeUpdatepkg is the name of the command in the historical agent, the
// one the collector queues.
func newCmdNodeUpdatepkg() *cobra.Command {
	cmd := newCmdNodeUpdatePkg()
	cmd.Use = "updatepkg"
	cmd.Hidden = true
	return cmd
}

func newCmdNodeUpdateSSHKeys() *cobra.Command {
	cmd := newCmdNodeSSHTrust()
	cmd.Use = "keys"
	program := os.Args[0]
	cmd.Deprecated = fmt.Sprintf("use the \"%s node ssh trust\" or \"%s cluster ssh trust\" command instead.", program, program)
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
	var options commands.CmdObjectCertificateCreate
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
directory. A renewal not due does nothing, so the command can run on a
schedule.

A sec naming an acme.directory obtains its certificate there. The domains are
the cn and the alt_names of the sec, proved with the http-01 challenge: its
token is written under .well-known/acme-challenge/ in acme.webroot, or in
--webroot, which the http server of the domains must serve. The account is
registered on the first renewal, with the email of the sec as its contact
when it has one, and kept in the sec.

A sec of listener.tls_secs, the certificate the listener presents for its
names, is proved through the listener when no webroot is given: the token is
stored in the sec, which the daemon replicates, and every node answers it on
listener.acme_port, so the domains may resolve to any node.

A sec naming no directory has its certificate generated as certificate create
does, self-signed or signed by its ca.

The certificate is kept in the sec as certificate create keeps it:
private_key, certificate, certificate_chain, and fullpem, the private key
followed by the chain. The volumes installing these keys get the new ones,
and the signals of their install lines are sent, on every node running them.

To renew from the service publishing the domains, writing the challenge token
in one of its volumes, configure a task.acme resource there rather than run
this command.`,
		Example: `  # renew the certificate of a sec, when due
  om ns1/sec/web certificate renew

  # the certificate the listener presents for its public names
  om cluster set --kw listener.tls_secs=system/sec/public --kw listener.acme_port=80
  om system/sec/public certificate renew

  # try a setup out against the staging directory of Let's Encrypt
  om ns1/sec/web set --kw acme.directory=letsencrypt-staging
  om ns1/sec/web certificate renew --webroot /var/www/html

  # as a task of the service publishing the domains, where it runs
  [task#acme]
  type = acme
  secs = web
  webroot = volume#1:/acme-challenges
  schedule = @1d`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.BoolVar(&options.Force, "force", false, "obtain a certificate even when the current one is not due")
	flags.StringVar(&options.Webroot, "webroot", "", "the directory the http-01 challenge token is written in, acme.webroot by default")
	commoncmd.CmdWithPlainConsoleLog(cmd)
	return cmd
}

func newCmdObjectCertificateSigningRequest(kind string) *cobra.Command {
	var options commands.CmdObjectCertificateSigningRequest
	cmd := &cobra.Command{
		Use:     "signing-request",
		Aliases: []string{"sr"},
		Short:   "format a certificate signing request",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdObjectCertificatePKCS(kind string) *cobra.Command {
	var options commands.CmdObjectCertificatePKCS
	cmd := &cobra.Command{
		Aliases: []string{"pkcs"},
		Use:     "pkcs12",
		Short:   "dump the private key and certificate chain in PKCS#12 format",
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

func newCmdObjectCollectorTagCreate(kind string) *cobra.Command {
	var (
		data    string
		exclude string
	)
	var options commands.CmdObjectCollectorTagCreate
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
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Name, "name", "", "the tag name")
	flags.StringVar(&data, "data", "", "the data stored with the tag")
	flags.StringVar(&exclude, "exclude", "", "a pattern to prevent attachment of incompatible tags")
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

func newCmdObjectCollectorTagList(kind string) *cobra.Command {
	var options commands.CmdObjectCollectorTagList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list available tags",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

func newCmdObjectCollectorTagShow(kind string) *cobra.Command {
	var options commands.CmdObjectCollectorTagShow
	cmd := &cobra.Command{
		Use:   "show",
		Short: "show tags attached to this node",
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
		Use:     "list",
		Short:   "list modules, modulesets and rulesets available",
		Aliases: []string{"ls"},
	}
}

func newCmdObjectComplianceShow(kind string) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "show current modulesets and rulesets attachments, modules last check",
	}
}

func newCmdObjectInstanceClear(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectClear(kind)
	cmd.Flags().Lookup("node").DefValue = hostname.Hostname()
	return cmd
}

func newCmdObjectEdit(kind string) *cobra.Command {
	var optionsGlobal commands.OptsGlobal
	var optionsConfig commands.CmdObjectConfigEdit
	var optionsKey commands.CmdObjectKeyEdit
	cmd := &cobra.Command{
		Use:     "edit",
		Short:   "edit object configuration or data key",
		Hidden:  true,
		Aliases: []string{"ed"},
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

func newCmdObjectEditConfig(kind string) *cobra.Command {
	var options commands.CmdObjectConfigEdit
	cmd := &cobra.Command{
		Use:     "config",
		Short:   "edit selected object and instance configuration",
		Hidden:  true,
		Aliases: []string{"conf", "cf", "cfg"},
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
		Use:   "fixable",
		Short: "run modules fixable-tests",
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
	commoncmd.CmdWithPlainConsoleLog(cmd)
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
		Use:   "ruleset",
		Short: "show rules contextualized for to this object",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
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
	commoncmd.FlagsCreateFromStore(flags, &options.Store, &options.Snapshot)
	flags.BoolVar(&options.WaitLocal, "wait-local", false, "wait for the local daemon to know the object, listed and watched by an instance monitor, for the command run next to find it")
	commoncmd.FlagAdopt(flags, &options.Adopt)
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
	hiddenFlagLocal(flags, &options.Local)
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
		Short: "create and provision a new object",
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Provision = true
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flagLocal(flags, &options.Local)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagCreateConfig(flags, &options.Config)
	commoncmd.FlagCreateEnv(flags, &options.Env)
	commoncmd.FlagCreateForce(flags, &options.Force)
	commoncmd.FlagCreateNamespace(flags, &options.Namespace)
	commoncmd.FlagCreateRestore(flags, &options.Restore)
	commoncmd.FlagKeywords(flags, &options.Keywords)
	commoncmd.FlagsCreateFromStore(flags, &options.Store, &options.Snapshot)
	commoncmd.FlagAdopt(flags, &options.Adopt)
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
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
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

func newCmdObjectContainerEnter(kind string) *cobra.Command {
	var options commands.CmdObjectContainerEnter
	cmd := &cobra.Command{
		Use:   "enter [PATTERN]...",
		Short: "open a shell in a container resource",
		Long:  "Enter any container resource.",
		RunE: func(cmd *cobra.Command, args []string) error {
			commoncmd.SetRIDFromArgs(&options.RID, args, "container", "container")
			return quietExitStatus(cmd, options.Run(kind))
		},
	}
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagObject(flags, &options.ObjectSelector)
	commoncmd.FlagRIDWithCompletion(cmd, &options.RID)
	return cmd
}

// quietExitStatus keeps the exit status of the shell a command ran from
// being reported as an error of the command.
//
// A shell exits with the status of the last command typed in it, so leaving
// one after a command that failed, or was interrupted, is no failure of
// entering the container. The status is still the exit status of the
// command, as it is of ssh, and nothing is printed about it. An error that is
// not the status of the shell, as a container that is not running, is
// reported as any other.
func quietExitStatus(cmd *cobra.Command, err error) error {
	var (
		exitErr    *exec.ExitError
		exitStatus console.ExitStatus
	)
	if errors.As(err, &exitErr) || errors.As(err, &exitStatus) {
		cmd.SilenceErrors = true
	}
	return err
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
	commoncmd.FlagRIDWithCompletion(cmd, &options.RID)
	flags.BoolVarP(&options.Follow, "follow", "f", false, "follow log output")
	flags.IntVar(&options.Lines, "lines", 100, "number of lines to show")
	return cmd
}

func newCmdObjectContainer(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectContainer(kind)
	cmd.AddCommand(
		newCmdObjectContainerEnter(kind),
		newCmdObjectContainerLogs(kind),
		newCmdObjectGroupList(kind, "container"),
		newCmdObjectGroupInfo(kind, "container"),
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

func newCmdObjectIP(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectIP(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "ip"),
		newCmdObjectGroupInfo(kind, "ip"),
		newCmdObjectGroupProvision(kind, "ip"),
		newCmdObjectGroupStart(kind, "ip"),
		newCmdObjectGroupStartStandby(kind, "ip"),
		newCmdObjectGroupShutdown(kind, "ip"),
		newCmdObjectGroupStop(kind, "ip"),
		newCmdObjectGroupUnstop(kind, "ip"),
		newCmdObjectGroupRestart(kind, "ip"),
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
		newCmdObjectGroupResize(kind, "fs"),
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
		newCmdObjectGroupResize(kind, "volume"),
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
		newCmdObjectGroupResize(kind, "disk"),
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

func newCmdObjectShare(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectShare(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "share"),
		newCmdObjectGroupInfo(kind, "share"),
		newCmdObjectGroupShutdown(kind, "share"),
		newCmdObjectGroupStart(kind, "share"),
		newCmdObjectGroupStartStandby(kind, "share"),
		newCmdObjectGroupStop(kind, "share"),
		newCmdObjectGroupUnstop(kind, "share"),
		newCmdObjectGroupRestart(kind, "share"),
		newCmdObjectGroupProvision(kind, "share"),
		newCmdObjectGroupUnprovision(kind, "share"),
	)
	return cmd
}

func newCmdObjectApp(kind string) *cobra.Command {
	cmd := commoncmd.NewCmdObjectApp(kind)
	cmd.AddCommand(
		newCmdObjectGroupList(kind, "app"),
		newCmdObjectGroupInfo(kind, "app"),
		newCmdObjectGroupRestart(kind, "app"),
		newCmdObjectGroupShutdown(kind, "app"),
		newCmdObjectGroupStart(kind, "app"),
		newCmdObjectGroupStartStandby(kind, "app"),
		newCmdObjectGroupStop(kind, "app"),
		newCmdObjectGroupUnstop(kind, "app"),
	)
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

func newCmdObjectGroupResize(kind, group string) *cobra.Command {
	var options commands.CmdObjectResourceResize
	cmd := commoncmd.NewCmdObjectGroupResize(kind, group)
	cmd.Args = cobra.RangeArgs(1, 2)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		// The size is the last argument when it was not given as an option,
		// so both "resize data +1g" and "resize data --size +1g" read.
		if options.Size == "" {
			options.Size = args[len(args)-1]
			args = args[:len(args)-1]
		}
		commoncmd.SetRIDFromArgs(&options.RID, args, group, group)
		return options.Run(kind)
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Size, "size", "", "the size to reach, or the amount to add or remove (ex: 11g, +1g)")
	flags.BoolVar(&options.DryRun, "dry-run", false, "report the plan, and change nothing")
	flags.BoolVar(&options.Force, "force", false, "grow one replica of a replicated object on its own, stranding the space until the others catch up")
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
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
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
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
	commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch resource index filter.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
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
	return cmd
}

func newCmdObjectGroupPRStart(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstancePRStart
	cmd := &cobra.Command{
		Use:   "prstart [PATTERN]...",
		Short: "preempt devices exclusive write access reservation",
		Long:  "Preempt devices exclusive write access reservation.",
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
	hiddenFlagLocal(flags, &options.Local)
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
	hiddenFlagLocal(flags, &options.Local)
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
	commoncmd.FlagEnv(flags, &options.Env)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
	return cmd
}

func newCmdObjectGroupUpdate(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceUpdate
	cmd := &cobra.Command{
		Use:   "update [PATTERN]...",
		Short: "synchronize the copy of the local dataset on peers",
		Long:  "Synchronize the copy of the local dataset on peers.",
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
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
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
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	// The daemon executing a restore the api asked passes the resource
	// selector as options: the patterns are the command line's.
	commoncmd.FlagRID(flags, &options.RID)
	commoncmd.FlagSubset(flags, &options.Subset)
	commoncmd.FlagTag(flags, &options.Tag)
	for _, name := range []string{"rid", "subset", "tag"} {
		_ = flags.MarkHidden(name)
	}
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
	flagLocal(flags, &options.Local)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupFull(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceFull
	cmd := &cobra.Command{
		Use:     "full [PATTERN]...",
		Short:   "full copy of the local dataset on peers",
		Long:    "Full copy of the local dataset on peers.",
		GroupID: commoncmd.GroupIDReplication,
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
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupIngest(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceIngest
	cmd := &cobra.Command{
		Use:     "ingest [PATTERN]...",
		Short:   "ingest files received from the active instance",
		Long:    "Ingest files received from the active instance.",
		GroupID: commoncmd.GroupIDReplication,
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
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupResync(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceResync
	cmd := &cobra.Command{
		Use:     "resync [PATTERN]...",
		Short:   "restore optimal synchronization",
		Long:    "Restore optimal synchronization.",
		GroupID: commoncmd.GroupIDReplication,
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
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectGroupSplit(kind, group string) *cobra.Command {
	var options commands.CmdObjectInstanceSplit
	cmd := &cobra.Command{
		Use:     "split [PATTERN]...",
		Short:   "make both ends of a replicated pair read-write",
		Long:    "Make both ends of a replicated pair read-write.",
		GroupID: commoncmd.GroupIDReplication,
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
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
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
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdObjectFreeze(kind string) *cobra.Command {
	var options commands.CmdObjectFreeze
	cmd := &cobra.Command{
		Use:   "freeze",
		Short: "block ha automatic start and monitor action",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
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
		GroupID: commoncmd.GroupIDQuery,
		Use:     "logs",
		Aliases: []string{"log"},
		Short:   "show object logs",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLogs(flags, &options.OptsLogs)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdObjectList(kind string) *cobra.Command {
	var options commands.CmdObjectList
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "list",
		Short:   "print the selected objects path",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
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

func newCmdObjectConfigMtime(kind string) *cobra.Command {
	var options commands.CmdObjectConfigMtime
	cmd := &cobra.Command{
		Use:   "mtime",
		Short: "print the object configuration file modification time",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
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
	commoncmd.FlagNodeSelectorOrLocalnode(flags, &options.NodeSelector)
	flagLocal(flags, &options.Local)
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
	// The boot waits for the lock as the other actions do: unset, the
	// lock timeout is zero, and a status evaluation the daemon runs at
	// the same time fails the boot after a single try.
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

// newCmdObjectInstancePrefetch is the command the daemon runs to get the
// images of an instance ahead of a failover, from a node of the object or
// from their registry. It takes no lock flag: it takes no lock.
func newCmdObjectInstancePrefetch(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePrefetch
	cmd := &cobra.Command{
		Use:    "prefetch",
		Hidden: true,
		Short:  "get the missing images of the container resources",
		Long:   "Get the images of the container resources the engine store does not hold, copied from a node of the object holding them, or pulled from their registry, and record the outcome for the resource status. Run by the daemon on the nodes not running the instance.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagRID(flags, &options.RID)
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
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceDeviceList(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceDeviceList
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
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

func newCmdObjectInstanceList(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceList
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
		Use:     "list",
		Aliases: []string{"ls"},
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
	commoncmd.FlagSlave(flags, &options.Slaves)
	commoncmd.FlagSlaves(flags, &options.AllSlaves)
	commoncmd.FlagMaster(flags, &options.Master)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceProvision(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceProvision
	cmd := &cobra.Command{
		Use:     "provision",
		Short:   "allocate and start instance resources",
		Long:    "Allocate the system resources required by the object instance resources.\n\nFor example, provision a fs.ext3 resource means format the device with the mkfs.ext3 command.\n\nOperate on a selection of instances asynchronously using --node=<selector>.",
		Aliases: []string{"prov"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagLeader(flags, &options.Leader)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.HiddenFlagDisableRollback(flags, &options.DisableRollback)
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
	hiddenFlagLocal(flags, &options.Local)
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
	hiddenFlagLocal(flags, &options.Local)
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectInstanceResize(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceResize
	cmd := &cobra.Command{
		Use:   "resize SIZE",
		Short: "change the size of the volume, and of the resources it rests on",
		Long: `Change the size of the volume on this node: the resource the volume exposes to
its consumers, and every resource it rests on.

SIZE is the size of the volume as its pool and the claims of its namespace
count it, which is the size of the bottom of its chain: the loop file, the
logical volume or the zvol the pool made. The resources above it keep a cut
of what they rest on for their metadata, so the filesystem mounted on the
volume head holds less, and is grown to what the bottom hands up once it holds
SIZE. It is the size to reach, as "11g", "11GB" or "12Gi", or the amount to
add to what the bottom holds, as "+1g".

With no SIZE, the volume is resized to the size it is configured to be.

The resized resource is the one the volume exposes: the filesystem mounted on
the volume head, or, when the volume has no filesystem, the device it exposes.
Use "om <path> fs resize" or "om <path> disk resize" to name another resource
of the volume, whose SIZE is then the size of that resource.

A resize only grows. Asking for the size the volume is configured to be
changes nothing once the volume holds it, and finishes a resize that stopped
part way. A SIZE above the configured one that grows nothing, the links
handing out whole units of what they rest on, is refused with the smallest
SIZE that does grow the volume.

The filesystem counts as the device it takes up, so a filesystem left short of
its device, by a grow that failed or by a device grown by hand, is not seen
from the size of the volume. It is grown onto its device by a resize of the
filesystem itself: "om <path> fs resize fs#1 <its size>".

A chain grows from the bottom up, so the space exists before anything is
stretched onto it.

Use --dry-run to see the plan without applying it.`,
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// The size is the argument when it was not given as an option,
			// so both "resize +1g" and "resize --size +1g" read.
			if options.Size == "" && len(args) > 0 {
				options.Size = args[0]
			}
			return options.Run(kind)
		},
	}
	commoncmd.CmdWithArg(cmd, "SIZE  The size of the bottom of the volume chain to reach, or the amount to add. Defaults to the configured size.")
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	flags.StringVar(&options.Size, "size", "", "the size of the bottom of the volume chain to reach, or the amount to add (ex: 11g, +1g)")
	flags.BoolVar(&options.DryRun, "dry-run", false, "report the plan, and change nothing")
	flags.IntVar(&options.Stage, "stage", -1, "grow only this stage of the chain, the others being grown on the nodes and in the order the plan says")
	flags.BoolVar(&options.SkipHeadStage, "skip-head-stage", false, "leave the stage holding the head alone, it growing where the object is up")
	_ = flags.MarkHidden("skip-head-stage")
	flags.BoolVar(&options.Force, "force", false, "grow one replica of a replicated object on its own, stranding the space until the others catch up")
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	cmd.MarkFlagsMutuallyExclusive("no-lock", "node")
	cmd.MarkFlagsMutuallyExclusive("waitlock", "node")
	return cmd
}

func newCmdObjectInstanceRun(kind string) *cobra.Command {
	return newCmdRun(kind, true)
}

// newCmdRun builds the run command, with or without the task arguments.
//
// The deprecated "om <sel> run" spelling takes its tasks from --rid only.
// Taking them as arguments there would silently change what a command like
// "om <sel> run 2*" does, and that spelling is the one the old scripts hold.
// Without the arguments it refuses them instead, which is the answer an
// operator can act on.
func newCmdRun(kind string, withArgs bool) *cobra.Command {
	var options commands.CmdObjectInstanceRun
	cmd := &cobra.Command{
		Use:   "run",
		Short: "execute instance tasks",
		Long:  "The svc and vol objects can define task resources. Tasks are usually run on a schedule, but this command can trigger a run now.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if withArgs {
				commoncmd.SetRIDFromArgs(&options.RID, args, "task", "")
			}
			return options.Run(kind)
		},
	}
	if withArgs {
		cmd.Use = "run [PATTERN]..."
		commoncmd.CmdWithArg(cmd, "PATTERN  A fnmatch task resource index filter. Every task when none is given.")
	} else {
		cmd.Args = cobra.NoArgs
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagConfirm(flags, &options.Confirm)
	commoncmd.FlagCron(flags, &options.Cron)
	commoncmd.FlagEnv(flags, &options.Env)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
	return cmd
}

func newCmdObjectInstanceStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStart
	cmd := &cobra.Command{
		Use:   "start",
		Short: "bring up instance resources",
		Long:  "Start the local instance inline, or a selection of instances asynchronously using --node=<selector>.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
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
		Long:  "Stop the local instance inline, or a selection of instances asynchronously using --node=<selector>.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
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

func newCmdObjectInstanceStatus(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceStatus
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDQuery,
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
(8) <n> Remaining Restart, + if more than 10,   . No Restart, X Stopped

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
	flagLocal(flags, &options.Local)
	addFlagMonitor(flags, &options.Monitor)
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
	commoncmd.FlagSlave(flags, &options.Slaves)
	commoncmd.FlagSlaves(flags, &options.AllSlaves)
	commoncmd.FlagMaster(flags, &options.Master)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagLeader(flags, &options.Leader)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagStateOnly(flags, &options.StateOnly)
	return cmd
}

func newCmdObjectProvision(kind string) *cobra.Command {
	var options commands.CmdObjectProvision
	cmd := &cobra.Command{
		Use:     "provision",
		Short:   "allocate the system resources of the instance resources",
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
	commoncmd.HiddenFlagsLock(flags, &options.OptsLock)
	commoncmd.HiddenFlagsTo(flags, &options.OptTo)
	commoncmd.HiddenFlagsResourceSelectorWithCompletion(cmd, &options.OptsResourceSelector)
	commoncmd.HiddenFlagsEncap(flags, &options.OptsEncap)
	commoncmd.HiddenFlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.HiddenFlagForce(flags, &options.Force)
	commoncmd.HiddenFlagLeader(flags, &options.Leader)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagAdopt(flags, &options.Adopt)
	return cmd
}

func newCmdObjectPRStart(kind string) *cobra.Command {
	var options commands.CmdObjectInstancePRStart
	cmd := &cobra.Command{
		Use:        "prstart",
		Short:      "preempt devices exclusive write access reservation",
		Deprecated: "use \"instance prstart\"",
		Hidden:     true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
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
		Short:      "release devices exclusive write access reservation",
		Deprecated: "use \"instance prstop\"",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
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
		Short: "unprovision and delete",
		Long: `Unprovision and delete every instance of the object, by an orchestration.

To remove the instance of a node only, unprovision it with "instance unprovision
--node <node>", then delete it with "instance delete --node <node>".`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.HiddenFlagsLock(flags, &options.OptsLock)
	commoncmd.HiddenFlagsEncap(flags, &options.OptsEncap)
	commoncmd.HiddenFlagsResourceSelectorWithCompletion(cmd, &options.OptsResourceSelector)
	commoncmd.HiddenFlagsTo(flags, &options.OptTo)
	commoncmd.FlagForceAway(flags, &options.Force)
	commoncmd.HiddenFlagLeader(flags, &options.Leader)
	hiddenFlagLocal(flags, &options.Local)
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
converges to, and is what a listing like "om pool volume list" reports. It can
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
filesystem itself: "om <path> fs resize fs#1 <its size>".`,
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
		Short: "restart the selected objects",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.HiddenFlagsEncap(flags, &options.OptsEncap)
	commoncmd.HiddenFlagsLock(flags, &options.OptsLock)
	commoncmd.HiddenFlagsResourceSelectorWithCompletion(cmd, &options.OptsResourceSelector)
	commoncmd.HiddenFlagsTo(flags, &options.OptTo)
	commoncmd.HiddenFlagForce(flags, &options.Force)
	commoncmd.HiddenFlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	commoncmd.FlagRefreshResInfo(flags, &options.Refresh)
	return cmd
}

func newCmdObjectResourceList(kind string) *cobra.Command {
	var options commands.CmdObjectResourceList
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list the selected resource (config, monitor, status)",
		Aliases: []string{"ls"},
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

func newCmdObjectSetProvisioned(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceProvision
	cmd := &cobra.Command{
		Use:        "provisioned",
		Hidden:     true,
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	return cmd
}

func newCmdObjectSetUnprovisioned(kind string) *cobra.Command {
	var options commands.CmdObjectInstanceUnprovision
	cmd := &cobra.Command{
		Use:        "unprovisioned",
		Hidden:     true,
		Short:      "unset the resources provisioned property",
		Long:       "This action does not unprovision the resources (fs are not wiped, disk not removed, ...). This is just a resources provisioned flag remove. Necessary to allow the provision action, which is bypassed if the provisioned flag is set.",
		Aliases:    []string{"unprovision", "unprov"},
		Deprecated: "use instance unprovision --state-only.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	options.StateOnly = true
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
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
	hiddenFlagLocal(flags, &options.Local)
	return cmd
}

func newCmdObjectStart(kind string) *cobra.Command {
	var options commands.CmdObjectStart
	cmd := &cobra.Command{
		Use:   "start",
		Short: "orchestrate start",
		Long:  "Request the daemon to orchestrate the start of an object.\n\nUse the `instance start` command to start a specific instance directly.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)

	// hidden (backward compat)
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.HiddenFlagsEncap(flags, &options.OptsEncap)
	commoncmd.HiddenFlagsLock(flags, &options.OptsLock)
	commoncmd.HiddenFlagsResourceSelectorWithCompletion(cmd, &options.OptsResourceSelector)
	commoncmd.HiddenFlagsTo(flags, &options.OptTo)
	commoncmd.HiddenFlagForce(flags, &options.Force)
	commoncmd.HiddenFlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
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
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagsEncap(flags, &options.OptsEncap)
	commoncmd.FlagsResourceSelector(cmd, &options.OptsResourceSelector)
	commoncmd.FlagsTo(flags, &options.OptTo)
	commoncmd.FlagForce(flags, &options.Force)
	commoncmd.FlagDisableRollback(flags, &options.DisableRollback)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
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
fails after the board. Without a daemon, the local instance alone is
evaluated again. With --monitor, the local instance is evaluated again.

The exit code is 0 whatever the status shown, and non-zero only when the
command fails to get the status.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagRefresh(flags, &options.Refresh)
	addFlagMonitor(flags, &options.Monitor)
	cmd.MarkFlagsMutuallyExclusive("refresh", "monitor")
	return cmd
}

func newCmdObjectStop(kind string) *cobra.Command {
	var options commands.CmdObjectStop
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "orchestrate stop",
		Long:  "Request the daemon to orchestrate the stop of an object.\n\nUse the `instance stop` command to stop a specific instance directly.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)

	// hidden (backward compat)
	hiddenFlagLocal(flags, &options.Local)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagInterruptSyncs(flags, &options.InterruptSyncs)
	commoncmd.HiddenFlagsEncap(flags, &options.OptsEncap)
	commoncmd.HiddenFlagsLock(flags, &options.OptsLock)
	commoncmd.HiddenFlagsResourceSelectorWithCompletion(cmd, &options.OptsResourceSelector)
	commoncmd.HiddenFlagsTo(flags, &options.OptTo)
	commoncmd.HiddenFlagForce(flags, &options.Force)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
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
		Use:    "unfreeze",
		Hidden: false,
		Short:  "unblock ha automatic start and monitor action",
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.FlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
	return cmd
}

func newCmdObjectTakeover(kind string) *cobra.Command {
	var options commands.CmdObjectTakeover
	cmd := &cobra.Command{
		Use:   "takeover",
		Short: "orchestrate a running instance bring-in",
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

// newCmdObjectThaw creates a hidden 'thaw' subcommand alias for 'unfreeze' (newCmdObjectUnfreeze)
// to unblock ha automatic start.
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
		Short:   "free system resources (data-loss danger)",
		Long:    "Free the system resources required by the object instance resources.\n\nOperate on a selection of instances asynchronously using --node=<selector>.",
		Aliases: []string{"unprov"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	commoncmd.CmdOrchestrated(cmd)
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsAsync(flags, &options.OptsAsync)
	commoncmd.HiddenFlagsEncap(flags, &options.OptsEncap)
	commoncmd.HiddenFlagsLock(flags, &options.OptsLock)
	commoncmd.HiddenFlagsResourceSelectorWithCompletion(cmd, &options.OptsResourceSelector)
	commoncmd.HiddenFlagsTo(flags, &options.OptTo)
	commoncmd.FlagForceAway(flags, &options.Force)
	commoncmd.HiddenFlagLeader(flags, &options.Leader)
	commoncmd.HiddenFlagNodeSelector(flags, &options.NodeSelector)
	hiddenFlagLocal(flags, &options.Local)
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
	hiddenFlagLocal(flags, &options.Local)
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
		Aliases: []string{"val", "valid"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
	commoncmd.FlagDraftConfig(flags, &options.Config)
	return cmd
}

func newCmdObjectValidateConfig(kind string) *cobra.Command {
	var options commands.CmdObjectConfigValidate
	cmd := &cobra.Command{
		Use:     "config",
		Short:   "verify the object configuration syntax",
		Hidden:  true,
		Aliases: []string{"conf", "cf", "cfg"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run(kind)
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagsLock(flags, &options.OptsLock)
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
		Use:     "list",
		Short:   "list the pool volumes",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	commoncmd.FlagPoolName(flags, &options.Name)
	return cmd
}

// Hidden commands. Kept for backward compatibility.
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
	cmd.Use = "config"
	cmd.Hidden = true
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
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
	return cmd
}

func newCmdNodeValidate() *cobra.Command {
	cmd := newCmdNodeConfigValidate()
	cmd.Hidden = true
	cmd.Aliases = []string{"valid", "val"}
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
	flagLocal(flags, &options.Local)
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
	flagLocal(flags, &options.Local)
	commoncmd.FlagConfigForce(flags, &options.Force)
	return cmd
}

func newCmdObjectValidate(kind string) *cobra.Command {
	cmd := newCmdObjectConfigValidate(kind)
	cmd.Hidden = true
	cmd.Aliases = []string{"valid", "val"}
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

func newCmdObjectPrintConfig(kind string) *cobra.Command {
	cmd := newCmdObjectConfigShow(kind)
	cmd.Use = "config"
	cmd.Hidden = true
	cmd.Aliases = []string{"conf", "cf", "cfg"}
	return cmd
}

func newCmdObjectShutdown(kind string) *cobra.Command {
	cmd := newCmdObjectInstanceShutdown(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdObjectStartStandby(kind string) *cobra.Command {
	cmd := newCmdObjectInstanceStartStandby(kind)
	cmd.Hidden = true
	return cmd
}

func newCmdNodePrintCapabilities() *cobra.Command {
	cmd := newCmdNodeCapabilitiesList()
	cmd.Hidden = true
	cmd.Aliases = []string{"cap", "caps", "capa"}
	cmd.Use = "capabilities"
	return cmd
}

func newCmdNodeScanCapabilities() *cobra.Command {
	cmd := newCmdNodeCapabilitiesScan()
	cmd.Hidden = true
	cmd.Aliases = []string{"cap", "caps", "capa"}
	cmd.Use = "capabilities"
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
			options.Legacy = true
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

func newCmdNodePRKey() *cobra.Command {
	cmd := newCmdNodeSCSIPRKey()
	cmd.Hidden = true
	return cmd
}

func newCmdNodeScanscsi() *cobra.Command {
	cmd := newCmdNodeSCSIScan()
	cmd.Use = "scanscsi"
	cmd.Hidden = true
	return cmd
}

func newCmdObjectGen(kind string) *cobra.Command {
	return &cobra.Command{
		Use:    "gen",
		Hidden: true,
	}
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

func newCmdObjectRun(kind string) *cobra.Command {
	cmd := newCmdRun(kind, false)
	cmd.Hidden = true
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
	cmd.Hidden = true
	return cmd
}

func newCmdDaemonJoin() *cobra.Command {
	cmd := newCmdClusterJoin()
	cmd.Hidden = true
	cmd.Deprecated = "use `cluster enroll` on a node of the cluster to join."
	return cmd
}

func newCmdDaemonLeave() *cobra.Command {
	cmd := newCmdClusterLeave()
	cmd.Hidden = true
	cmd.Deprecated = "use `cluster evict` on a node of the cluster."
	return cmd
}
