package commoncmd

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

// NamespaceStatusLong is the help of the status command of the namespace
// configurations.
const NamespaceStatusLong = `Show what the objects of the namespace hold of the resources of the cluster,
and what the namespace may hold.

A line is a pool, a network, the cpu or the memory. The use is the one the
claims of the namespace count: the size its volumes are configured with, the
addresses its objects hold, and the caps its objects run with. The limit is the
one the namespace claims, and - when it claims none.

The issues make the overall status of the namespace warn, in "om nscfg ls" and
in "om nscfg mon": a use over its limit, and uncapped objects where a limit is claimed.

The uncapped objects run a process no cap limits, which USED does not count.
A cap missing is in red when the namespace claims a limit on it: the daemon
then refuses the writes growing what its objects claim, until they are capped.

  om test/ status
  om nscfg status`

// IsNamespaceStatus says whether the objects are all namespace configurations,
// which have no resource nor instance state to show: their status is what
// their namespace holds.
func IsNamespaceStatus(paths naming.Paths) bool {
	for _, p := range paths {
		if p.Kind != naming.KindNscfg {
			return false
		}
	}
	return len(paths) > 0
}

// PrintNamespaceStatus prints what each namespace holds of the cluster and
// its limits, from the configurations given.
func PrintNamespaceStatus(c *client.T, paths naming.Paths, format, color string) error {
	fqns := make([]string, len(paths))
	for i, p := range paths {
		fqns[i] = p.FQN()
	}
	selector := strings.Join(fqns, ",")
	resp, err := c.GetObjectsWithResponse(context.Background(), &api.GetObjectsParams{Path: &selector})
	if err != nil {
		return fmt.Errorf("api: %w", err)
	}
	if resp.JSON200 == nil {
		return fmt.Errorf("unexpected status code: %s", resp.Status())
	}
	return output.Renderer{
		Output: format,
		Color:  color,
		Data:   resp.JSON200,
		HumanRenderer: func() string {
			return renderNamespaces(resp.JSON200.Items)
		},
		Colorize: rawconfig.Colorize,
	}.Print()
}

func renderNamespaces(items api.ObjectItems) string {
	l := make([]string, 0, len(items))
	for _, item := range items {
		data, err := item.Data.AsObjectNamespace()
		if err != nil || data.Namespace == nil {
			// A daemon of a former release says nothing of it.
			l = append(l, fmt.Sprintf("%s\n  no usage reported by the daemon\n", rawconfig.Colorize.Bold(item.Meta.Object)))
			continue
		}
		l = append(l, renderNamespace(item.Meta.Object, *data.Namespace))
	}
	return strings.Join(l, "\n")
}

func renderNamespace(name string, u api.NamespaceUsage) string {
	size := func(v int64) string { return sizeconv.BSizeCompact(float64(v)) }
	count := func(v int64) string { return strconv.FormatInt(v, 10) }
	cpus := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

	var b strings.Builder
	fmt.Fprintf(&b, "%s\n  Objects: %d\n", rawconfig.Colorize.Bold(name), u.Objects)
	kinds := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, kind := range slices.Sorted(maps.Keys(u.ObjectsByKind)) {
		fmt.Fprintf(kinds, "    %s:\t%d\n", kind, u.ObjectsByKind[kind])
	}
	_ = kinds.Flush()
	if len(u.Issues) > 0 {
		b.WriteString("\n  Issues:\n")
		for _, s := range u.Issues {
			fmt.Fprintf(&b, "    %s\n", rawconfig.Colorize.Warning(s))
		}
	}
	b.WriteString("\n  Usage:\n")
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "    TYPE\tNAME\tUSED\tLIMIT\tFREE\n")
	claims := func(kind string, l []api.NamespaceClaimUsage, format func(int64) string) {
		for _, e := range l {
			limit, free := "-", "-"
			if e.Limit != nil {
				limit, free = format(*e.Limit), format(max(0, *e.Limit-e.Used))
			}
			fmt.Fprintf(w, "    %s\t%s\t%s\t%s\t%s\n", kind, e.Name, format(e.Used), limit, free)
		}
	}
	claims("pool", u.Pool.Items, size)
	claims("network", u.Network.Items, count)
	limit, free := "-", "-"
	if u.Cpu.Limit != nil {
		limit, free = cpus(*u.Cpu.Limit), cpus(roundCPU(max(0, *u.Cpu.Limit-u.Cpu.Used)))
	}
	fmt.Fprintf(w, "    cpu\t-\t%s\t%s\t%s\n", cpus(u.Cpu.Used), limit, free)
	limit, free = "-", "-"
	if u.Memory.Limit != nil {
		limit, free = size(*u.Memory.Limit), size(max(0, *u.Memory.Limit-u.Memory.Used))
	}
	fmt.Fprintf(w, "    memory\t-\t%s\t%s\t%s\n", size(u.Memory.Used), limit, free)
	_ = w.Flush()
	b.WriteString(renderUncapped(u))
	return b.String()
}

// renderUncapped lists the objects running a process with no cap on the cpu or
// the memory, and which they miss: they take what they find, which the use of
// the namespace does not count. A cap missing is in red when the namespace
// claims a limit on it, as no write growing what it claims is accepted then.
func renderUncapped(u api.NamespaceUsage) string {
	missing := make(map[string][]string)
	add := func(claimType string, paths []string, limited bool) {
		if limited {
			claimType = rawconfig.Colorize.Error(claimType)
		}
		for _, p := range paths {
			missing[p] = append(missing[p], claimType)
		}
	}
	add("cpu", u.Cpu.Uncapped, u.Cpu.Limit != nil)
	add("memory", u.Memory.Uncapped, u.Memory.Limit != nil)
	if len(missing) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n  Uncapped:\n")
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "    OBJECT\tCAPS MISSING\n")
	for _, p := range slices.Sorted(maps.Keys(missing)) {
		fmt.Fprintf(w, "    %s\t%s\n", p, strings.Join(missing[p], ","))
	}
	_ = w.Flush()
	return b.String()
}

// roundCPU rounds to the thousandth of a cpu the claims count in, which a
// subtraction of floats leaves.
func roundCPU(v float64) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', 3, 64), 64)
	return r
}
