package monitor

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/golang-collections/collections/set"

	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/duration"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

func (f Frame) sNodeScoreLine() string {
	var sb strings.Builder
	sb.WriteString(" ")
	sb.WriteString(bold("score"))
	sb.WriteString("\t\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeScore(n))
	}
	return sb.String()
}

func (f Frame) sNodeLoadLine() string {
	var sb strings.Builder
	sb.WriteString("  ")
	sb.WriteString(bold("load15m"))
	sb.WriteString("\t\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeLoad(n))
	}
	return sb.String()
}

func (f Frame) sNodeMemLine() string {
	var sb strings.Builder
	sb.WriteString("  ")
	sb.WriteString(bold("mem"))
	sb.WriteString("\t\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeMem(n))
	}
	return sb.String()
}

func (f Frame) sNodeSwapLine() string {
	var sb strings.Builder
	sb.WriteString("  ")
	sb.WriteString(bold("swap"))
	sb.WriteString("\t\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeSwap(n))
	}
	return sb.String()
}

func (f Frame) StrNodeStates(n string) string {
	var sb strings.Builder
	monState := f.sNodeMonState(n)
	sb.WriteString(monState)
	if f.isNodeIgnored(n) {
		if monState != "" {
			sb.WriteString(",")
		}
		sb.WriteString(yellow("ignored"))
	}
	sb.WriteString(f.sNodeFrozen(n))
	sb.WriteString(f.sNodeMonTarget(n))
	sb.WriteString(f.StrNodeIssues(n))
	return sb.String()
}

// isNodeIgnored says the local node ignores the data of node n, for running
// another data format level: the other values of n are the last applied,
// kept as they were.
func (f Frame) isNodeIgnored(n string) bool {
	local, ok := f.Current.Cluster.Node[f.Current.Daemon.Nodename]
	if !ok {
		return false
	}
	for _, m := range local.Daemon.Heartbeat.LastMessages {
		if m.From == n {
			return m.IsIgnored
		}
	}
	return false
}

// StrNodeIssues marks a node whose configuration has something for a
// human to correct. What it is, is in the node config issues: the tui
// opens them from this mark, and om node config get reads them.
func (f Frame) StrNodeIssues(n string) string {
	val, ok := f.Current.Cluster.Node[n]
	if !ok {
		return ""
	}
	if len(val.Config.Issues) == 0 {
		return ""
	}
	return iconWarning
}

func (f Frame) sNodeWarningsLine() string {
	var sb strings.Builder
	sb.WriteString(" ")
	sb.WriteString(bold("state"))
	sb.WriteString("\t\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeStates(n))
	}
	return sb.String()
}

func (f Frame) NodeVersions() *set.Set {
	versions := set.New()
	for _, n := range f.Current.Cluster.Config.Nodes {
		versions.Insert(f.StrNodeVersion(n))
	}
	versions.Remove(iconUndef)
	return versions
}

func (f Frame) sNodeVersionLine() string {
	versions := f.NodeVersions()
	if versions.Len() <= 1 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("  ")
	sb.WriteString(bold("version"))
	sb.WriteString("\t")
	sb.WriteString(yellow("warn"))
	sb.WriteString("\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeVersion(n))
	}
	return sb.String() + "\n"
}

func (f Frame) sNodeCompatLine() string {
	if f.Current.Cluster.Status.IsCompat {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("  ")
	sb.WriteString(bold("compat"))
	sb.WriteString("\t")
	sb.WriteString(yellow("warn"))
	sb.WriteString("\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeCompat(n))
	}
	return sb.String() + "\n"
}

func (f Frame) StrNodeScore(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		return fmt.Sprintf("%d", val.Stats.Score)
	}
	return iconUndef
}

func (f Frame) StrNodeLoad(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		return fmt.Sprintf("%.1f", val.Stats.Load15M)
	}
	return iconUndef
}

func BSizeCompactFromMB(n uint64) string {
	f := float64(n * sizeconv.MiB)
	s := sizeconv.BSizeCompact(f)
	return strings.TrimSuffix(s, "i")
}

func (f Frame) StrNodeMem(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		if val.Stats.MemTotalMB == 0 {
			return hiBlue("-")
		}
		if val.Stats.MemAvailPct == 0 {
			return hiBlue("-")
		}
		limit := 100 - val.Config.MinAvailMemPct
		usage := 100 - val.Stats.MemAvailPct
		total := BSizeCompactFromMB(val.Stats.MemTotalMB)
		var sb strings.Builder
		if val.Config.MinAvailMemPct > 0 {
			sb.WriteString(strconv.Itoa(usage))
			sb.WriteString("%")
			sb.WriteString(total)
			sb.WriteString("<")
			sb.WriteString(strconv.Itoa(limit))
			sb.WriteString("%")
		} else {
			sb.WriteString(strconv.Itoa(usage))
			sb.WriteString("%")
			sb.WriteString(total)
		}
		if usage > limit {
			return hired(sb.String())
		}
		return sb.String()
	}
	return iconUndef
}

func (f Frame) StrNodeSwap(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		if val.Stats.SwapTotalMB == 0 {
			return hiBlue("-")
		}
		if val.Stats.SwapAvailPct == 0 {
			return hiBlue("-")
		}
		limit := 100 - val.Config.MinAvailSwapPct
		usage := 100 - val.Stats.SwapAvailPct
		total := BSizeCompactFromMB(val.Stats.SwapTotalMB)
		var sb strings.Builder
		if val.Config.MinAvailSwapPct > 0 {
			sb.WriteString(strconv.Itoa(usage))
			sb.WriteString("%")
			sb.WriteString(total)
			sb.WriteString("<")
			sb.WriteString(strconv.Itoa(limit))
			sb.WriteString("%")
		} else {
			sb.WriteString(strconv.Itoa(usage))
			sb.WriteString("%")
			sb.WriteString(total)
		}
		if usage > limit {
			return hired(sb.String())
		}
		return sb.String()
	}
	return iconUndef
}

func (f Frame) sNodeMonState(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		if val.Monitor.State != node.MonitorStateIdle {
			return val.Monitor.State.String()
		}
	}
	return ""
}

func (f Frame) sNodeFrozen(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		if !val.Status.FrozenAt.IsZero() {
			return iconFrozen
		}
	}
	return ""
}

func (f Frame) sNodeMonTarget(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		var sb strings.Builder
		switch val.Monitor.GlobalExpect {
		case node.MonitorGlobalExpectNone:
		case node.MonitorGlobalExpectInit:
		default:
			sb.WriteString(rawconfig.Colorize.Frozen(" >" + val.Monitor.GlobalExpect.String()))
		}
		switch val.Monitor.LocalExpect {
		case node.MonitorLocalExpectNone:
		case node.MonitorLocalExpectInit:
		default:
			sb.WriteString(rawconfig.Colorize.Frozen(" >" + val.Monitor.LocalExpect.String()))
		}
		return sb.String()
	}
	return ""
}

// StrNodeCompat returns the data format level of node n, as its agent says
// it in its hb messages: the data of a peer of another level is not applied,
// but its messages still say the agent. A level other than the local one is
// highlighted.
func (f Frame) StrNodeCompat(n string) string {
	level := f.nodeDataCompat(n)
	if level == 0 {
		return iconUndef
	}
	s := fmt.Sprintf("%d", level)
	if local := f.nodeDataCompat(f.Current.Daemon.Nodename); local != 0 && level != local {
		return yellow(s)
	}
	return s
}

// nodeDataCompat returns the data format level of the agent of node n, 0
// when not known. A daemon saying no agent, of a version before it, says the
// level in the last hb message the local node got from n.
func (f Frame) nodeDataCompat(n string) uint64 {
	if level := f.Current.Cluster.Node[n].Agent.DataCompat; level != 0 {
		return level
	}
	local, ok := f.Current.Cluster.Node[f.Current.Daemon.Nodename]
	if !ok {
		return 0
	}
	for _, m := range local.Daemon.Heartbeat.LastMessages {
		if m.From == n {
			return m.DataCompat
		}
	}
	return 0
}

func (f Frame) StrNodeVersion(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		if len(val.Agent.Version) == 40 {
			// commit id => abbrev
			return fmt.Sprintf("%s", val.Agent.Version[:8])
		}
		return fmt.Sprintf("%s", val.Agent.Version)
	}
	return iconUndef
}

func (f Frame) sNodeHbMode() string {
	var sb strings.Builder
	sb.WriteString(" ")
	sb.WriteString(bold("hb-q"))
	sb.WriteString("\t\t\t")
	sb.WriteString(f.info.separator)

	for _, peer := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeHbMode(peer))
	}
	return sb.String()
}

func (f Frame) StrNodeHbMode(peer string) string {
	var mode string
	nodeCount := len(f.Current.Cluster.Config.Nodes)
	lastMessage := f.Current.Cluster.Node[peer].Daemon.Heartbeat.LastMessage
	switch lastMessage.Type {
	case "patch":
		mode = fmt.Sprintf("%d", lastMessage.PatchLength)
	default:
		mode = lastMessage.Type
	}
	switch mode {
	case "full":
		mode = yellow(mode)
	case "ping":
		if nodeCount > 1 {
			mode = yellow(mode)
		}
	case "":
		if nodeCount > 1 {
			mode = hired("?")
		} else {
			mode = "?"
		}
	}
	return mode
}

func (f Frame) sNodeUptimeLine() string {
	var sb strings.Builder
	sb.WriteString(" ")
	sb.WriteString(bold("uptime"))
	sb.WriteString("\t\t\t")
	sb.WriteString(f.info.separator)

	for _, n := range f.Current.Cluster.Config.Nodes {
		sb.WriteString("\t")
		sb.WriteString(f.StrNodeUptime(n))
	}
	return sb.String()
}

func (f Frame) StrNodeUptime(n string) string {
	if val, ok := f.Current.Cluster.Node[n]; ok {
		bt := val.Status.BootedAt
		if bt.IsZero() {
			return yellow("-")
		}
		diffTime := now().Sub(val.Status.BootedAt)
		return duration.FmtShortDuration(diffTime)
	}
	return iconUndef
}

func (f Frame) wNodes() {
	_, _ = fmt.Fprintln(f.w, f.title("Nodes"))
	_, _ = fmt.Fprintln(f.w, f.sNodeUptimeLine())
	_, _ = fmt.Fprintln(f.w, f.sNodeScoreLine())
	_, _ = fmt.Fprintln(f.w, f.sNodeLoadLine())
	_, _ = fmt.Fprintln(f.w, f.sNodeMemLine())
	_, _ = fmt.Fprintln(f.w, f.sNodeSwapLine())
	_, _ = fmt.Fprint(f.w, f.sNodeVersionLine())
	_, _ = fmt.Fprint(f.w, f.sNodeCompatLine())
	_, _ = fmt.Fprintln(f.w, f.sNodeWarningsLine())
	_, _ = fmt.Fprintln(f.w, f.info.empty)
}
