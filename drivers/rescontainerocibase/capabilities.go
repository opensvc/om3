package rescontainerocibase

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/util/args"
	"github.com/opensvc/om3/v3/util/capability"
	"github.com/opensvc/om3/v3/util/converters"
)

// CapabilityKeywords are the cap_add and cap_drop keywords of the containers
// and the tasks of the oci drivers, which the engines take as --cap-add and
// --cap-drop.
var CapabilityKeywords = []*keywords.Keyword{
	{
		Attr:      "CapAdd",
		Converter: converters.List,
		Example:   "NET_BIND_SERVICE",
		Group:     GroupIsolation.ID,
		Option:    "cap_add",
		Scopable:  true,
		Since:     "v3.0.0-rc73",
		Text:      keywords.NewText(fs, "text/kw/cap_add"),
		Validate:  capability.ValidateList,
	},
	{
		Attr:      "CapDrop",
		Converter: converters.List,
		Example:   "ALL",
		Group:     GroupIsolation.ID,
		Option:    "cap_drop",
		Scopable:  true,
		Since:     "v3.0.0-rc73",
		Text:      keywords.NewText(fs, "text/kw/cap_drop"),
		Validate:  capability.ValidateList,
	},
}

// takeCapabilityOption takes the values of the option, --cap-add or
// --cap-drop, out of the run_args, in both forms, "--cap-add X" and
// "--cap-add=X", and returns them.
func takeCapabilityOption(runArgs *args.T, option string) []string {
	l := runArgs.Get()
	kept := make([]string, 0, len(l))
	values := make([]string, 0)
	for i := 0; i < len(l); i++ {
		s := l[i]
		switch {
		case s == option && i+1 < len(l):
			values = append(values, l[i+1])
			i++
		case strings.HasPrefix(s, option+"="):
			values = append(values, strings.TrimPrefix(s, option+"="))
		default:
			kept = append(kept, s)
		}
	}
	runArgs.Set(kept)
	return values
}

// mergeCapabilities returns the capabilities of the keyword and of the
// run_args, each once, in the order they are named, the keyword's first. A
// name the run_args give that names no capability is passed as it is, for
// the engine to refuse.
func mergeCapabilities(keyword, fromRunArgs []string) []string {
	l := make([]string, 0, len(keyword)+len(fromRunArgs))
	add := func(s string) {
		if name, err := capability.Canonical(s); err == nil {
			s = name
		}
		if !slices.Contains(l, s) {
			l = append(l, s)
		}
	}
	for _, s := range keyword {
		add(s)
	}
	for _, s := range fromRunArgs {
		add(s)
	}
	return l
}

// privilegedRunArgs says if the run_args make the container privileged:
// --privileged, or --privileged=<true>.
func privilegedRunArgs(runArgs *args.T) bool {
	for _, s := range runArgs.Get() {
		if s == "--privileged" {
			return true
		}
		if v, ok := strings.CutPrefix(s, "--privileged="); ok {
			if b, err := strconv.ParseBool(v); err == nil && b {
				return true
			}
		}
	}
	return false
}

// runArgsCapabilities returns the --cap-drop and the --cap-add options of
// the cap_drop and cap_add keywords, with those of the run_args, which they
// add to rather than replace: a drop root wrote in the run_args is not
// lifted by a keyword. The run_args are left as they are when neither
// keyword is set.
//
// A capability both added and dropped is refused, as podman does and docker
// does not, the add winning there: the container would not get what one of
// the two says. So is either keyword on a privileged container, which the
// engines give every capability whatever the options.
func (ea *ExecutorArg) runArgsCapabilities(runArgs *args.T) ([]string, error) {
	bt := ea.BT
	if len(bt.CapAdd) == 0 && len(bt.CapDrop) == 0 {
		return nil, nil
	}
	if bt.Privileged || privilegedRunArgs(runArgs) {
		return nil, fmt.Errorf("cap_add and cap_drop do not apply to a privileged container, which the engine gives every capability")
	}
	adds := mergeCapabilities(bt.CapAdd, takeCapabilityOption(runArgs, "--cap-add"))
	drops := mergeCapabilities(bt.CapDrop, takeCapabilityOption(runArgs, "--cap-drop"))
	for _, s := range adds {
		if slices.Contains(drops, s) {
			return nil, fmt.Errorf("capability %s both added and dropped, by cap_add, cap_drop or the run_args", s)
		}
	}
	a := make([]string, 0, 2*(len(adds)+len(drops)))
	for _, s := range drops {
		a = append(a, "--cap-drop", s)
	}
	for _, s := range adds {
		a = append(a, "--cap-add", s)
	}
	return a, nil
}
