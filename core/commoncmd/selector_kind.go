package commoncmd

import (
	"strings"

	"github.com/opensvc/om3/v3/core/naming"
)

// GuessSubsystem returns the command of the kind of the objects a selector
// given as the first argument selects, as "network" for
// "system/network/backend1 node list", for the arguments to be read as the
// ones of that command with the selector as -s. It is "any" when the kind
// is not one: a selector naming objects of different kinds, or matching
// the kind with a glob.
//
// A path pattern names its kind as a path does, "system/network/*" as
// "system/network/backend1": the kind is read from the middle of the
// pattern when the whole of it does not parse as a path. A union selects
// objects of one kind when each of its terms does, an intersection when
// one of its terms does and none names another.
func GuessSubsystem(s string) string {
	if p, err := naming.ParsePath(s); err == nil {
		return p.Kind.String()
	}
	var kind naming.Kind
	for _, term := range strings.Split(s, ",") {
		k := intersectionKind(term)
		if k == naming.KindInvalid || (kind != naming.KindInvalid && k != kind) {
			return "any"
		}
		kind = k
	}
	return kind.String()
}

// intersectionKind returns the kind the path patterns of an intersection
// name, or KindInvalid when they name none, or more than one.
//
// A negated term names the objects it excludes, of whatever kind the others
// are: it names no kind, and alone selects objects of every kind. A filter on
// the configuration is a term the listings selecting with SelectOfKind can
// not evaluate, the things they list having no configuration to read: the
// any command evaluates it, as it did of the objects of the kind.
func intersectionKind(s string) naming.Kind {
	var (
		kind   naming.Kind
		filter bool
	)
	for _, part := range strings.Split(s, "+") {
		if strings.ContainsAny(part, selectorFilterChars) {
			filter = true
			continue
		}
		if strings.HasPrefix(part, "!") {
			continue
		}
		k := patternKind(part)
		switch {
		case k == naming.KindInvalid:
		case kind != naming.KindInvalid && k != kind:
			return naming.KindInvalid
		default:
			kind = k
		}
	}
	if filter && selectsWithoutConfig(kind) {
		return naming.KindInvalid
	}
	return kind
}

// selectsWithoutConfig says the listings of the kind select with
// SelectOfKind, which refuses a filter on the configuration.
func selectsWithoutConfig(kind naming.Kind) bool {
	switch kind {
	case naming.KindArray, naming.KindNetwork, naming.KindPool, naming.KindStore, naming.KindSwitch:
		return true
	}
	return false
}

// patternKind returns the kind a path pattern <namespace>/<kind>/<name>
// names literally, or KindInvalid.
func patternKind(s string) naming.Kind {
	l := strings.Split(s, "/")
	if len(l) != 3 {
		return naming.KindInvalid
	}
	return naming.ParseKind(l[1])
}
