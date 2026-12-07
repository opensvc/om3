package commoncmd

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/opensvc/om3/v3/util/hostname"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/rbac"
)

func AddFlagsNodeGlobal(flagSet *pflag.FlagSet, p *OptsNodeGlobal) {
	flagSet.StringVar(&p.Color, "color", "auto", "output colorization yes|no|auto")
	flagSet.StringVarP(&p.Output, "output", "o", "auto", "output format auto|json|jsonline|yaml|flat|tab=<header>:<jsonpath>,...|template=<go template>")
	FlagSort(flagSet, &p.Sort)
	FlagNodeSelector(flagSet, &p.NodeSelector)
}

func DeprecatedFlagDownTo(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "downto", "", "DEPRECATED: stop down to the specified rid or driver group")
	flags.MarkDeprecated("downto", "Please use --to instead.")
	flags.MarkHidden("downto")
}

func DeprecatedFlagSubsets(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "subsets", "", "DEPRECATED: a subset selector expression (ex: g1,g2)")
	flags.MarkDeprecated("subsets", "Please use --subset instead.")
	flags.MarkHidden("subsets")
}

func DeprecatedFlagTags(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "tags", "", "DEPRECATED: a tag selector expression (ex: t1,t2)")
	flags.MarkDeprecated("tags", "Please use --tag instead.")
	flags.MarkHidden("tags")
}

func DeprecatedFlagUpTo(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "upto", "", "DEPRECATED: start up to the specified rid or driver group")
	flags.MarkDeprecated("upto", "Please use --to instead.")
	flags.MarkHidden("upto")
}

func FlagsAsync(flags *pflag.FlagSet, p *OptsAsync) {
	FlagTime(flags, &p.Time)
	FlagWait(flags, &p.Wait)
	FlagWatch(flags, &p.Watch)
	FlagFollow(flags, &p.Follow)
}

func FlagsLogs(flags *pflag.FlagSet, p *OptsLogs) {
	flags.BoolVarP(&p.Follow, "follow", "f", false, "follow the log feed")
	p.Lines = 50
	flags.Var(linesValue{p: p}, "lines", "report the last n log entries, all of them with --since or --until unless given")
	flags.StringArrayVar(&p.Filter, "filter", []string{}, "report only log entries matching labels (OBJ_PATH=test/svc/svc1)")
	p.Grep = flags.String("grep", "", "report only log entries matching message patterns")
	flags.StringVar(&p.Since, "since", "", "report the log entries logged since this time, a negative duration before now (-1h, -90m) or a RFC3339 time (2026-12-02T10:00:00Z, 2026-12-02T10:00:00+01:00), a duration judged by each node on its clock")
	flags.StringVar(&p.Until, "until", "", "report the log entries logged until this time, as --since, not with --follow")
}

// linesValue is the --lines value, recording it was set.
type linesValue struct {
	p *OptsLogs
}

func (v linesValue) String() string {
	if v.p == nil {
		return ""
	}
	return strconv.Itoa(v.p.Lines)
}

func (v linesValue) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	v.p.Lines = n
	v.p.LinesSet = true
	return nil
}

func (v linesValue) Type() string {
	return "int"
}

func FlagsLock(flags *pflag.FlagSet, p *OptsLock) {
	FlagNoLock(flags, &p.Disable)
	flagWaitLockOpts(flags, p)
}

// waitLockValue is the --waitlock value, recording it was set.
type waitLockValue struct {
	p *OptsLock
}

func (v waitLockValue) String() string {
	if v.p == nil {
		return ""
	}
	return v.p.Timeout.String()
}

func (v waitLockValue) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	v.p.Timeout = d
	v.p.TimeoutSet = true
	return nil
}

func (v waitLockValue) Type() string {
	return "duration"
}

func flagWaitLockOpts(flags *pflag.FlagSet, p *OptsLock) {
	p.Timeout = 30 * time.Second
	flags.Var(waitLockValue{p: p}, "waitlock", "lock acquire timeout")
}

func FlagsEncap(flags *pflag.FlagSet, p *OptsEncap) {
	FlagSlave(flags, &p.Slaves)
	FlagSlaves(flags, &p.AllSlaves)
	FlagMaster(flags, &p.Master)
}

func FlagsResourceSelector(cmd *cobra.Command, p *OptsResourceSelector) {
	flags := cmd.Flags()
	DeprecatedFlagSubsets(flags, &p.Tag)
	DeprecatedFlagTags(flags, &p.Tag)
	FlagRIDWithCompletion(cmd, &p.RID)
	FlagSubset(flags, &p.Subset)
	FlagTag(flags, &p.Tag)
}

func FlagsTo(flags *pflag.FlagSet, p *OptTo) {
	FlagTo(flags, &p.To)
	DeprecatedFlagUpTo(flags, &p.UpTo)
	DeprecatedFlagDownTo(flags, &p.DownTo)
}

func FlagComplianceAttach(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "attach", false, "attach the modulesets selected for the compliance run")
}

func FlagComplianceForce(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "force", false, "don't check before fix")
}

func FlagConfirm(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "confirm", false, "confirm a run action configured to ask for confirmation")
}

func FlagCPUProfile(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "cpuprofile", "", "dump a cpu pprof in this file on exit")
}

// FlagCredential registers the only way a credential reaches a command,
// besides the OSVC_CREDENTIAL environment variable. It names a file rather
// than carrying the value: a command line is readable by any user through the
// process table, and stays in the shell history.
func FlagCredential(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "credential", "", "the path of a file holding the <username>:<password> of a user"+
		" to create on the node once it is alone in its own cluster."+
		" The user is created in the 'system' namespace, with the 'root' grant."+
		" Defaults to the "+env.CredentialVar+" environment variable."+
		" Without either, no user is created")
}

// FlagKeepBackup registers the option keeping the config backup a join or a
// leave makes, removed once the node has joined or left otherwise. The
// backup holds the secrets of the cluster the node was a member of.
func FlagKeepBackup(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "keep-backup", false, "keep the backup of the node config, which holds the secrets of"+
		" the cluster the node was a member of, once the node has joined or left."+
		" It is removed otherwise, and kept anyway when the operation fails")
}

// FlagToken registers the only way a join token reaches a command, besides
// the OSVC_JOIN_TOKEN environment variable. It names a file rather than
// carrying the value, for the reason FlagCredential does.
func FlagToken(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "token", "", "the path of a file holding an auth token with the 'join' role"+
		" (created by 'om daemon auth --role join')."+
		" Defaults to the "+env.JoinTokenVar+" environment variable")
}

func FlagCreateConfig(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "config", "", "the initial configuration source: -, /dev/stdin, file path, http[s] url, object path or template://<name>")
}

func FlagCreateForce(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "force", false, "allow overwriting an existing object, and holding a value another object's resources hold, as a mount point or a device (dangerous, requires the root grant for the latter)")
}

func FlagCreateNamespace(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "namespace", "", "where to create the new objects")
}

func FlagCreateRestore(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "restore", false, "keep what the source configuration recorded of itself: the id it was created with, and the identifiers of the things it holds")
}

func FlagCron(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "cron", false, "run the action as if executed by the daemon")
}

func FlagDaemonHeartbeatFilter(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "name", "", "filter on heartbeat name or stream name (ex: hb#1, hb#1.rx, 1, 1.rx)")
}

func FlagDaemonLogLevel(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "level", "", "info, warn, error, fatal, panic, none")
}

func FlagDepth(flags *pflag.FlagSet, p *int) {
	flags.IntVar(p, "depth", 0, "format markdown titles so they can be rooted inside a chapter nested at the specified depth")
}

func FlagDevRoles(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "roles", "all", "display only devices matching these roles all=exposed,sub,base")
}

func FlagDisableRollback(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "disable-rollback", false, "on action error, do not return activated resources to their previous state")
}

func FlagDiscard(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "discard", false, "discard the stashed, invalid, configuration file leftover of a previous execution")
}

func FlagDriver(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "driver", "", "a driver identifier, <group>.<name> (ex: ip.host)")
}

// FlagMigrateNetworks adds the --networks of the migration of the cluster
// configuration, making network objects of its network sections.
func FlagMigrateNetworks(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "networks", false, "make system/network objects of the network sections")
}

// FlagMigratePools adds the --pools of the migration of the cluster
// configuration, making pool objects of its pool sections.
func FlagMigratePools(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "pools", false, "make system/pool objects of the pool sections")
}

// FlagMigrateSwitches adds the --switches of the migration of the cluster
// or node configuration, making switch objects of its switch sections.
func FlagMigrateSwitches(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "switches", false, "make system/switch objects of the switch sections")
}

// FlagMigrateArrays adds the --arrays of the migration of the cluster
// configuration, making array objects of its array sections.
func FlagMigrateArrays(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "arrays", false, "make system/array objects of the array sections")
}

func FlagDryRun(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "dry-run", false, "show the action execution plan")
}

func FlagDuration(flags *pflag.FlagSet, p *time.Duration) {
	flags.DurationVar(p, "duration", 0*time.Second, "duration")
}

// DaemonShutdownDuration is the default duration of a daemon shutdown, a
// little less than the TimeoutStopSec of the unit, 5m: an instance that
// does not shut down in time fails the shutdown, and is given back its
// local expect, before systemd kills the daemon under it.
const DaemonShutdownDuration = 4*time.Minute + 30*time.Second

// FlagDaemonShutdownDuration is the duration of a daemon shutdown, which
// waits for every instance to shut down, the action running ending first.
func FlagDaemonShutdownDuration(flags *pflag.FlagSet, p *time.Duration) {
	flags.DurationVar(p, "duration", DaemonShutdownDuration, "maximum duration of the shutdown, 0 for none: past it, the shutdown fails, the instances asked are given back their local expect, and the daemon goes on")
}

func FlagEnv(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "env", []string{}, "export the variable in the action environment")
}

func FlagCreateEnv(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "env", []string{}, "set a env section parameter in the service configuration file")
}

func FlagEval(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "eval", false, "dereference and evaluate arythmetic expressions in value")
}

func FlagEventReplay(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "replay", false, "enable replay event from the cluster known state")
}

func FlagEventFilters(flags *pflag.FlagSet, p *[]string) {
	flags.StringArrayVar(p, "filter", []string{}, "filter events on kind, labels and data (see above)")
}

func FlagEventOutput(flags *pflag.FlagSet, p *string) {
	flags.StringVarP(p, "output", "o", "auto", "output format auto|json|jsonline|yaml|flat|diff|tab=<header>:<jsonpath>,...|template=<go template>")
	flags.StringVar(p, "format", "auto", "output format auto|json|jsonline|yaml|flat|diff|tab=<header>:<jsonpath>,...|template=<go template>")
	flags.MarkHidden("format")
}

func FlagEventTemplate(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "template", "", "a go template with custom functions (see above)")
}

func FlagEventWait(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "wait", false, "wait for the event reach its target state. This automatically enables the --replay flag")
}

func FlagInterruptSyncs(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "interrupt-syncs", false, "end the syncs running on the instance before stopping it, instead of waiting for them to end")
}

// FlagForceAffinity lifts the hard affinity checks of a start, and only
// those, where --force lifts every check a start makes.
func FlagForceAffinity(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "force-affinity", false, "start even where the hard affinities of the object are not satisfied")
}

func FlagForce(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "force", false, "allow dangerous operations")
}

// FlagRestartForce is the force of an orchestrated restart, which restarts
// the standby resources too, where a restart leaves them running.
func FlagRestartForce(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "force", false, "restart the standby resources too: shut the instances down rather than stop them, then start them, or start only the standby resources of an instance found stdby up")
}

// FlagForceAway is the force of a purge, a delete or an unprovision to go on
// without the instance a node away holds up or provisioned, which it can
// not reach: that instance is kept stopped on the return of its node, to
// purge or keep there. It also purges or deletes an array object volumes
// leaving their unprovision to the sysadmin use. With --local, it also allows
// the dangerous operations of the action.
func FlagForceAway(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "force", false, "go on without the instance a node away holds up or provisioned, then kept stopped on its return, and purge or delete an array volumes with unprovision=false use; with --local, allow dangerous operations")
}

// FlagConfigForce is the force of a configuration write a resource up on a
// node would leak by.
func FlagConfigForce(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "force", false, "write a change a resource up would leak by, as a new mount point or the removal of its section, or a value another object's resources hold (requires the root grant)")
}

// FlagAdopt is the adoption by a provision of the system resources it finds
// holding what it would take.
func FlagAdopt(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "adopt", false, "take over the system resources found holding what the provision would take, as replicated storage a restored object finds, rather than refusing them")
}

// FlagPreflight is the check alone of what a provision would take.
func FlagPreflight(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "preflight", false, "check only that nothing on the node holds what the provision would take, provisioning nothing")
}

func FlagIgnoreNotFound(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "ignore-not-found", false, "allow empty object selections")
}

func FlagImpersonate(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "impersonate", "", "the name of a peer node to impersonate when evaluating keywords")
}

func FlagKey(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "key", "", "a data key name")
}

func FlagKeys(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "key", nil, "a data key name")
}

func FlagKeyTo(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "to", "", "the new data key name")
}

func FlagKeyword(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "kw", "", "a configuration keyword: [<section>.]<option>, the option a pattern matching several, as task#1.sched*")
}

func FlagKeywordOps(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "kw", []string{}, "a configuration keyword operation: [<section>.]<option><op><value>, with op in = |= += -= ^=")
}

// FlagKeywordSelection declares the --kw of the commands reading keywords,
// which take patterns: see configkeywords.IsPattern.
func FlagKeywordSelection(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "kw", []string{}, "a configuration keyword: [<section>.]<option>. A driver group or a pattern as section, as container or cont*, matches the resources it names, and a pattern as option, as stop_*, the keywords of the section, set or not")
}

func FlagKeywords(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "kw", []string{}, "a configuration keyword: [<section>.]<option>")
}

func FlagLeader(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "leader", false, "provision all resources, including shared resources that must be provisioned only once")
}

func FlagLive(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "live", false, "use live migration if possible")
}

func FlagLocal(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "local", false, "inline action on local instance")
}

func FlagMatch(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "match", "**", "a fnmatch key name filter")
}

func FlagNetworkStatusName(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "name", "", "filter on a network name")
}

func FlagNetworkStatusExtended(flags *pflag.FlagSet, p *bool) {
	flags.BoolVarP(p, "extended", "x", false, "include network addresses")
}

func FlagNetworkName(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "name", []string{}, "a network name to setup")
}

func FlagNodeSelectorFilter(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "node", "", "filter on a list of nodes (ex: *, az=fr1)")
}

func FlagPeerSelectorFilter(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "peer", "", "filter on a list of remote nodes (ex: *, az=fr1)")
}

func FlagNodeSelector(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "node", "", "submit the action to the selected nodes")
}

// FlagNodeSelectorOrLocalnode declares the node selector of a command whose
// subject is this node unless another is named.
//
// The default is the name of the node rather than the word "localhost", which
// the selector has no meaning for: it would look for a node of that name and
// find none.
func FlagNodeSelectorOrLocalnode(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "node", hostname.Hostname(), "submit the action to the selected nodes")
}

func FlagNodeSelectorOrAll(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "node", "*", "submit the action to the selected nodes")
}

// FlagNodeSelectorWithDefault declares the node selector of a command that om
// and ox default differently: om answers for the node it runs on, ox has no
// node of its own to prefer.
func FlagNodeSelectorWithDefault(flags *pflag.FlagSet, p *string, def string) {
	flags.StringVar(p, "node", def, "submit the action to the selected nodes")
}

func FlagNoLock(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "no-lock", false, "don't acquire the action lock (dangerous)")
}

func FlagPoolName(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "name", "", "filter on a pool name")
}

func FlagPoolPhysical(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "physical", false, "show the storage behind the pool instead of what it can hand out")
}

func FlagPoolStatusExtended(flags *pflag.FlagSet, p *bool) {
	flags.BoolVarP(p, "extended", "x", false, "include pool volumes")
}

func FlagProvision(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "provision", false, "provision the object after create")
}

func FlagRefresh(flags *pflag.FlagSet, p *bool) {
	flags.BoolVarP(p, "refresh", "r", false, "refresh the status data")
}

func FlagRefreshResInfo(flags *pflag.FlagSet, p *bool) {
	flags.BoolVarP(p, "refresh", "r", false, "refresh the resource info cache before reporting it")
}

func FlagRecover(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "recover", false, "recover the stashed, invalid, configuration file leftover of a previous execution")
}

func FlagRelay(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "relay", "", "the name of a relay to query")
}

func FlagRelaySince(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "since", "", "list only the relay clients whose data was updated within this duration, as 1h, judged by the relay clock")
}

func FlagRID(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "rid", "", "a resource selector expression (ex: ip#1,app,disk.type=zvol)")
}

// fnmatchExpressionRegex matches selector expressions with wildcards
var fnmatchExpressionRegex = regexp.MustCompile(`[?*\[\]]`)

// getSelectorFromCommand tries to get the selector from the command's flags or arguments
func getSelectorFromCommand(cmd *cobra.Command) string {
	// Try to get from -s or --selector flag on the current command
	if selector, _ := cmd.Flags().GetString("selector"); selector != "" {
		return selector
	}
	if selector, _ := cmd.Flags().GetString("s"); selector != "" {
		return selector
	}

	// If not found in current command's flags, it might be in a parent command's flags
	// Walk up the command tree to find it
	for current := cmd.Parent(); current != nil; current = current.Parent() {
		if selector, _ := current.Flags().GetString("selector"); selector != "" {
			return selector
		}
		if selector, _ := current.Flags().GetString("s"); selector != "" {
			return selector
		}
	}

	return ""
}

// isSimplePath checks if a selector is a simple path (not a filtering expression)
func isSimplePath(selector string) bool {
	// If it contains wildcard characters, it's a filter expression
	if fnmatchExpressionRegex.MatchString(selector) {
		return false
	}
	// Try to parse as a path
	_, err := naming.ParsePath(selector)
	return err == nil
}

// getRIDsFromStatus extracts RIDs from an instance.Status
func getRIDsFromStatus(status instance.Status) []string {
	rids := make([]string, 0, len(status.Resources))
	for rid := range status.Resources {
		rids = append(rids, rid)
	}
	return rids
}

// loadStatusFromFile loads instance.Status from a status.json file
func loadStatusFromFile(statusFile string) (instance.Status, error) {
	var status instance.Status
	data, err := os.ReadFile(statusFile)
	if err != nil {
		return status, err
	}
	err = json.Unmarshal(data, &status)
	return status, err
}

// getRIDsForSelector returns RIDs for a given selector if it's a valid path
func getRIDsForSelector(selector string) []string {
	// Check if selector is a simple path
	if !isSimplePath(selector) {
		return nil
	}

	path, err := naming.ParsePath(selector)
	if err != nil {
		return nil
	}

	// Try to load status from local file first
	var status instance.Status
	var statusFile string

	// Get the var directory for this path
	statusFile = filepath.Join(path.VarDir(), "status.json")

	// Try to read from local status.json
	if _, err := os.Stat(statusFile); err == nil {
		status, err = loadStatusFromFile(statusFile)
		if err == nil && len(status.Resources) > 0 {
			return getRIDsFromStatus(status)
		}
	}

	// Fall back to API
	status, err = getStatusFromAPI(path)
	if err == nil && len(status.Resources) > 0 {
		return getRIDsFromStatus(status)
	}

	return nil
}

// getStatusFromAPI gets instance.Status from the API
func getStatusFromAPI(path naming.Path) (instance.Status, error) {
	var (
		status instance.Status
	)

	// Try to get client
	c, err := client.New()
	if err != nil {
		return status, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := c.GetObjectWithResponse(ctx, path.Namespace, path.Kind, path.Name)
	if err != nil {
		return status, err
	}
	o, err := response.JSON200.Data.AsObjectActor()
	if err != nil {
		return status, err
	}

	for _, instanceData := range o.Instances {
		if instanceData.Status != nil {
			return *instanceData.Status, nil
		}
	}
	return status, nil
}

// FlagRIDWithCompletion adds the --rid flag to the given command and registers
// bash completion for it using the instance.Status resource map.
// Only provides completion if the selector is a valid path (not a filtering expression).
// Gets RIDs from status.json if present in the object's var directory (om only),
// otherwise falls back to the API.
func FlagRIDWithCompletion(cmd *cobra.Command, p *string) {
	flags := cmd.Flags()
	flags.StringVar(p, "rid", "", "a resource selector expression (ex: ip#1,app,disk.type=zvol)")

	// Register completion function for the rid flag
	cmd.RegisterFlagCompletionFunc("rid", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		// Get the selector from the command
		selector := getSelectorFromCommand(cmd)

		// If no selector, try to extract from args
		if selector == "" && len(args) > 0 {
			// The first arg might be the selector
			selector = args[0]
		}

		// Only provide RID completion if selector is a valid simple path
		if !isSimplePath(selector) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		// Get RIDs for the selector from its status
		all := getRIDsForSelector(selector)

		if toComplete == "" {
			return all, cobra.ShellCompDirectiveNoFileComp
		}
		l := make([]string, 0)
		for _, candidate := range all {
			if strings.HasPrefix(candidate, toComplete) {
				l = append(l, candidate)
			}
		}
		return l, cobra.ShellCompDirectiveNoFileComp
	})
}

// HiddenFlagRIDWithCompletion adds the hidden --rid flag to the given command and registers
// bash completion for it using the instance.Status resource map.
func HiddenFlagRIDWithCompletion(cmd *cobra.Command, p *string) {
	FlagRIDWithCompletion(cmd, p)
	cmd.Flags().MarkHidden("rid")
}

func FlagStateOnly(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "state-only", false, "change only internal state")
}

func FlagTime(flags *pflag.FlagSet, p *time.Duration) {
	flags.DurationVar(p, "time", 5*time.Minute, "stop waiting for the object to reach the target state after a duration")
}

// FlagCollectorCredential registers the only way a collector credential
// reaches a command, besides the OSVC_COLLECTOR_CREDENTIAL environment
// variable. It names a file rather than carrying the value, for the reason
// FlagCredential does.
func FlagCollectorCredential(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "credential", "", "the path of a file holding the <username>:<password> of a collector user"+
		" able to register a node."+
		" Defaults to the "+env.CollectorCredentialVar+" environment variable")
}

// FlagCollectorUser registers the deprecated --user option, kept for the
// commands that were typed against the previous release. It is hidden:
// --credential is the documented way in, because it names a file instead of
// carrying the password on a command line.
func FlagCollectorUser(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "user", "", "authenticate with the collector using this user")
	flags.MarkHidden("user")
}

// FlagCollectorPassword registers the deprecated --password option, hidden
// for the reason FlagCollectorUser is.
func FlagCollectorPassword(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "password", "", "authenticate with the collector using this password")
	flags.MarkHidden("password")
}

func FlagCollectorApp(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "app", "", "register the node in the this app (or the collector picks a random app owned by the user)")
}

func FlagMaster(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "master", false, "do not execute on encap nodes")
}

func FlagModule(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "module", "", "the attached modules to limit the action to")
}

func FlagModuleset(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "moduleset", "", "the modulesets to limit the action to (ex: modset1, all)")
}

func FlagOutputSections(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "sections", "", "sections to include in the output (ex: daemon,arbitrators,nodes,objects)")
}

func FlagRoles(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "role", nil, fmt.Sprintf("roles to include as a token claim (ex: %s)", strings.Join(rbac.Roles(), ",")))
}

func FlagRuleset(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "ruleset", "", "the rulesets to limit the action to (ex: rset1, all)")
}

func FlagSlave(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "slave", []string{}, "execute only on the selected encap nodes")
}

func FlagSlaves(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "slaves", false, "execute only on encap nodes")
}

func FlagSections(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "section", []string{}, "a configuration section")
}

func FlagMoveTo(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "move-to", "", "live-migrate capable resources destination")
}

func FlagSyncTo(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "sync-to", nil, "once the instance is stopped, send the sync resources replicating to these nodes; the instance is started back if a send fails")
}

func FlagSubset(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "subset", "", "a subset selector expression (ex: g1,g2)")
}

func FlagSwitchTo(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "to", "", "a remote node to switch the service to")
}

func FlagTo(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "to", "", "process until the specified rid or driver group is done")
}

func FlagTag(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "tag", "", "a tag selector expression (ex: t1,t2)")
}

// FlagsCreateFromStore adds the options of a create from a snapshot.
func FlagsCreateFromStore(flags *pflag.FlagSet, store, snapshot *string) {
	flags.StringVar(store, "store", "", "the store holding the snapshot to create the object from")
	flags.StringVar(snapshot, "snapshot", "", "the snapshot to create the object from, by id or a prefix of it, or the path of an object for its latest snapshot: its configuration, and its heads restored at provision")
}

// FlagsRunMarks adds the options marking the run a sync update writes.
func FlagsRunMarks(flags *pflag.FlagSet, protect *bool, note *string) {
	flags.BoolVar(protect, "protect", false, "keep the run a sync.store resource writes from the retention: only 'om store snapshot rm' deletes it")
	flags.StringVar(note, "note", "", "a note to mark the run a sync.store resource writes with, shown in the snapshot listings")
}

// FlagsRestore adds the options of a sync restore.
func FlagsRestore(flags *pflag.FlagSet, p *OptsRestore) {
	flags.StringVar(&p.Snapshot, "snapshot", "", "the snapshot to restore, by id or a prefix of it, the latest when not set")
	flags.StringVar(&p.Into, "into", "", "restore aside, into a directory per head of this directory, instead of into the heads")
	flags.BoolVar(&p.Config, "config", false, "restore the configuration of the object: in place, it alone, through the checks of a configuration replaced, the object keeping its id; aside, beside the heads")
	flags.BoolVar(&p.Stop, "stop", false, "stop the resources using the heads and start the heads, rather than refuse the restore in place, and leave the instance stopped, to start with 'om <path> start' once the data restored is checked")
	flags.BoolVar(&p.ByRID, "by-rid", false, "restore each head into the current head of the resource of its resource id, rather than at the path the head had when saved, which must be under a head of the object")
	flags.StringSliceVar(&p.Heads, "head", []string{}, "the heads to restore, by resource id, every head of the snapshot when not set")
	flags.StringVar(&p.Refs, "refs", "missing", "how to restore the keys of the sec and cfg the object references, in place: missing creates the absent ones and leaves the others, skip restores none, overwrite rewrites them all")
}

func FlagTarget(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "target", []string{}, "the peers to sync to: nodes, drpnodes, local or a node selector expression (ex: nodes or n2,n3)")
}

func FlagUpdateDelete(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "delete", []string{}, "a configuration section to delete")
}

func FlagUpdateSet(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "set", []string{}, "a keyword operation to apply to the configuration")
}

func FlagUpdateUnset(flags *pflag.FlagSet, p *[]string) {
	flags.StringSliceVar(p, "unset", []string{}, "a keyword to unset from the configuration")
}

func FlagFrom(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "from", "", "the key value source: an uri, a file, a directory, /dev/stdin, or random for a generated password")
}

func FlagKeyName(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "name", "", "the key name")
}

func FlagKeyNames(flags *pflag.FlagSet, p *[]string) {
	RawStringSliceVar(flags, p, "name", nil, "a data key name")
}

func FlagKeyValue(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "value", "", "the key value")
}

func FlagEventLimit(flags *pflag.FlagSet, p *uint64) {
	flags.Uint64Var(p, "limit", 0, "exit when <limit> events are received, the default is 0 (unlimited) or 1 if --wait is set")
}

func FlagWait(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "wait", false, "wait for the object to reach the target state")
}

func FlagWatch(flags *pflag.FlagSet, p *bool) {
	flags.BoolVarP(p, "watch", "w", false, "watch the monitor changes")
}

// FlagFollow is the follow flag of an action asked of daemons, which streams
// its logs: the logs of its session for an action asked of the daemons of
// nodes, of its orchestration for a target state.
func FlagFollow(flags *pflag.FlagSet, p *bool) {
	flags.BoolVarP(p, "follow", "f", false, "follow the logs of the action until it ends, rather than show the ids it was accepted as")
}

func FlagColor(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "color", "auto", "output colorization yes|no|auto")
}

// FlagSort declares the option that orders a listing, overriding the order the
// command comes in by default.
//
// A term names a column, by the header the table shows it under, or the field
// a tab expression would select. A term prefixed with "-" reverses that term,
// and a whole expression prefixed with "+" extends the command's default
// rather than replacing it. A leading "-" has to be written as --sort=-NAME,
// or the flag parser reads it as the next option.
func FlagSort(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "sort", "", "order the listing on these columns, lowest first, a name prefixed with - reversing it, a leading + extending the default and . naming the value itself (ex: --sort=-TYPE,RID)")
}

func FlagOutput(flags *pflag.FlagSet, p *string) {
	flags.StringVarP(p, "output", "o", "auto", "output format auto|json|jsonline|yaml|flat|tab=<header>:<jsonpath>,...|template=<go template>")
	flags.StringVar(p, "format", "auto", "output format auto|json|jsonline|yaml|flat|tab=<header>:<jsonpath>,...|template=<go template>")
	flags.MarkHidden("format")
}

// FlagSelectorNamespace adds the -n/--namespace flag of a kind command, the
// namespace of the names its selector writes alone, and of the objects of
// the kind it selects with no selector.
func FlagSelectorNamespace(flags *pflag.FlagSet) {
	flags.StringVarP(&SelectorNamespace, "namespace", "n", "", "the namespace of the objects selected: the names the selector writes alone are of it, and with no selector, the objects of the kind of the namespace are")
}

func FlagObjectSelector(flags *pflag.FlagSet, p *string) {
	flags.StringVarP(p, "service", "", "", "execute on a list of objects")
	flags.StringVarP(p, "selector", "s", "", "execute on a list of objects")
	flags.MarkHidden("service")
}

func HiddenFlagsEncap(flags *pflag.FlagSet, p *OptsEncap) {
	HiddenFlagSlave(flags, &p.Slaves)
	HiddenFlagSlaves(flags, &p.AllSlaves)
	HiddenFlagMaster(flags, &p.Master)
}

func HiddenFlagsLock(flags *pflag.FlagSet, p *OptsLock) {
	HiddenFlagNoLock(flags, &p.Disable)
	flagWaitLockOpts(flags, p)
	flags.MarkHidden("waitlock")
}

// HiddenFlagsResourceSelectorWithCompletion adds hidden resource selector flags to the given command
// and registers bash completion for the --rid flag
func HiddenFlagsResourceSelectorWithCompletion(cmd *cobra.Command, p *OptsResourceSelector) {
	HiddenFlagRIDWithCompletion(cmd, &p.RID)
	HiddenFlagSubset(cmd.Flags(), &p.Subset)
	HiddenFlagTag(cmd.Flags(), &p.Tag)
}

func HiddenFlagsTo(flags *pflag.FlagSet, p *OptTo) {
	HiddenFlagTo(flags, &p.To)
	DeprecatedFlagUpTo(flags, &p.UpTo)
	DeprecatedFlagDownTo(flags, &p.DownTo)
}

func HiddenFlagLeader(flags *pflag.FlagSet, p *bool) {
	FlagLeader(flags, p)
	flags.MarkHidden("leader")
}

func HiddenFlagDisableRollback(flags *pflag.FlagSet, p *bool) {
	FlagDisableRollback(flags, p)
	flags.MarkHidden("disable-rollback")
}

func HiddenFlagForce(flags *pflag.FlagSet, p *bool) {
	FlagForce(flags, p)
	flags.MarkHidden("force")
}

func HiddenFlagMaster(flags *pflag.FlagSet, p *bool) {
	FlagMaster(flags, p)
	flags.MarkHidden("master")
}

func HiddenFlagNodeSelector(flags *pflag.FlagSet, p *string) {
	FlagNodeSelector(flags, p)
	flags.MarkHidden("node")
}

func HiddenFlagNoLock(flags *pflag.FlagSet, p *bool) {
	FlagNoLock(flags, p)
	flags.MarkHidden("no-lock")
}

func HiddenFlagRID(flags *pflag.FlagSet, p *string) {
	FlagRID(flags, p)
	flags.MarkHidden("rid")
}

func HiddenFlagSlave(flags *pflag.FlagSet, p *[]string) {
	FlagSlave(flags, p)
	flags.MarkHidden("slave")
}

func HiddenFlagSlaves(flags *pflag.FlagSet, p *bool) {
	FlagSlaves(flags, p)
	flags.MarkHidden("slaves")
}

func HiddenFlagSubset(flags *pflag.FlagSet, p *string) {
	FlagSubset(flags, p)
	flags.MarkHidden("subset")
}

func HiddenFlagTo(flags *pflag.FlagSet, p *string) {
	FlagTo(flags, p)
	flags.MarkHidden("to")
}

func HiddenFlagTag(flags *pflag.FlagSet, p *string) {
	FlagTag(flags, p)
	flags.MarkHidden("tag")
}

func HiddenFlagObjectSelector(flags *pflag.FlagSet, p *string) {
	FlagObjectSelector(flags, p)
	flags.MarkHidden("selector")
}

func FlagSCSIHBA(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "hba", "", "Specify a hba to scan for new block devices. Example: 5001438002432430 or iqn.1993-08.org.debian:01:659b4bbd68bd.")
}

func FlagSCSITarget(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "target", "", "Specify a target to scan for new block devices. Example: 5000097358185088 or iqn.clementine.tgt1.")
}

func FlagSCSILUN(flags *pflag.FlagSet, p *string) {
	flags.StringVar(p, "lun", "", "Specify a logical unit number to scan for new block devices. Example: 1.")
}

func FlagIgnoreNoCollectorConfigured(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "ignore-no-collector-configured", false, "ignore absence of collector configuration")
}

func FlagRedactSecrets(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "redact-secrets", false, "hide secret values in the output")
}

// FlagConfigDryRun adds the --dry-run of a configuration write: the daemon
// runs every check of the write and writes nothing.
func FlagConfigDryRun(flags *pflag.FlagSet, p *bool) {
	flags.BoolVar(p, "dry-run", false, "run every check of the write, the rbac policy for your grants, the validation, the claims and the holds, and write nothing: every keyword your grants do not allow is reported at once")
}
