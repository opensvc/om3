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
func intersectionKind(s string) naming.Kind {
	var kind naming.Kind
	for _, part := range strings.Split(s, "+") {
		k := patternKind(part)
		switch {
		case k == naming.KindInvalid:
		case kind != naming.KindInvalid && k != kind:
			return naming.KindInvalid
		default:
			kind = k
		}
	}
	return kind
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
