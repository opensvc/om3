package status

import (
	"strings"
)

type (
	// T representing a Resource, Object Instance or Object status
	T int

	// L is a list of T
	L []T
)

const (
	// Undef means Undefined
	Undef T = 0
)

const (
	// NotApplicable means Not Applicable
	NotApplicable T = 1 << iota
	// Up means Configured or Active
	Up
	// Down means Unconfigured or Inactive
	Down
	// Warn means Partially configured or active
	Warn
	// Standby means Active in a passive role: a resource ready to take over
	// without being the one in use, as a secondary drbd, or an instance with
	// its standby resources up and its other resources down.
	Standby
)

// The names the agents before 3.0.4 say of a standby resource, and of an
// instance with its standby resources up, or down. They are read, not written:
// from a requirement of a configuration, and from the agent of a container.
const (
	oldStandbyUp   = "stdby up"
	oldStandbyDown = "stdby down"
)

var toString = map[T]string{
	Up:            "up",
	Down:          "down",
	Warn:          "warn",
	NotApplicable: "n/a",
	Undef:         "undef",
	Standby:       "standby",
}

var toID = map[string]T{
	"up":           Up,
	"down":         Down,
	"warn":         Warn,
	"n/a":          NotApplicable,
	"undef":        Undef,
	"standby":      Standby,
	oldStandbyUp:   Standby,
	oldStandbyDown: Down,
}

func Parse(s string) T {
	if st, ok := toID[strings.TrimSpace(s)]; ok {
		return st
	}
	return Undef
}

// ParseList returns the states a name stands for in a requirement: the state
// it names, or for "stdby up", the ones it said before 3.0.4, of a standby
// resource up as of a secondary drbd.
func ParseList(s string) L {
	if strings.TrimSpace(s) == oldStandbyUp {
		return L{Up, Standby}
	}
	return L{Parse(s)}
}

func (t T) String() string {
	return toString[t]
}

func (t T) Is(l ...T) bool {
	for _, s := range l {
		if t == s {
			return true
		}
	}
	return false
}

// MarshalText marshals the enum as a quoted json string
func (t T) MarshalText() ([]byte, error) {
	s := t.String()
	return []byte(s), nil
}

// UnmarshalText unmashals a quoted json string to the enum value
func (t *T) UnmarshalText(b []byte) error {
	s := string(b)
	if v, ok := toID[s]; !ok {
		// A peer running a later version may publish a value this agent
		// has no name for: it is read as undef rather than failing the
		// whole message it came in.
		*t = Undef
		return nil
	} else {
		*t = v
		return nil
	}
}

// Add merges two states and returns the aggregate state, of parts none of
// which is a standby resource: see Aggregate for the resources of an instance.
func (t *T) Add(o T) {
	var a Aggregate
	a.Add(*t, false)
	a.Add(o, false)
	*t = a.Status()
}

// Aggregate is the status of the resources of an instance, or of some of them,
// taken together.
//
// A resource says what it is, up or down, and whether it is standby, meant to
// be up on the nodes not running the instance too: the status of the instance
// takes both. The order the resources are added in does not matter.
type Aggregate struct {
	hasNotApplicable bool
	hasWarn          bool

	// hasUp and hasDown say of the resources that are not standby.
	hasUp   bool
	hasDown bool

	hasStandbyUp   bool
	hasStandbyDown bool

	// hasPassive says a resource is in a passive role, standby or not.
	hasPassive bool
}

// Add adds a resource of status s, isStandby saying it is a standby resource.
func (t *Aggregate) Add(s T, isStandby bool) {
	switch s {
	case NotApplicable:
		t.hasNotApplicable = true
	case Warn:
		t.hasWarn = true
	case Standby:
		t.hasPassive = true
	case Up:
		if isStandby {
			t.hasStandbyUp = true
		} else {
			t.hasUp = true
		}
	case Down:
		if isStandby {
			t.hasStandbyDown = true
		} else {
			t.hasDown = true
		}
	}
}

// Status returns the aggregated status, by the first rule that matches:
//
//   - a resource is warn: warn
//   - none is up nor in a passive role: down, or n/a with none down
//   - all are up, one at least not being a standby one: up
//   - the standby ones are all up or in a passive role, the others all down or
//     in a passive role: standby
//   - else warn
//
// The resources n/a and undef do not count, a status of none being undef.
func (t Aggregate) Status() T {
	switch {
	case t.hasWarn:
		return Warn
	case !t.hasUp && !t.hasStandbyUp && !t.hasPassive:
		switch {
		case t.hasDown || t.hasStandbyDown:
			return Down
		case t.hasNotApplicable:
			return NotApplicable
		default:
			return Undef
		}
	case t.hasUp && !t.hasPassive && !t.hasDown && !t.hasStandbyDown:
		return Up
	case !t.hasUp && !t.hasStandbyDown:
		return Standby
	default:
		return Warn
	}
}

func (t L) Has(s T) bool {
	for _, e := range t {
		if e == s {
			return true
		}
	}
	return false
}

func List(l ...T) L {
	return l
}

func (t L) Add(s ...T) L {
	return append(t, s...)
}

func (t L) String() string {
	l := make([]string, 0)
	for _, s := range t {
		l = append(l, s.String())
	}
	return strings.Join(l, ",")
}
