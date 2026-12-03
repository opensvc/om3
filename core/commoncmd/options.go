package commoncmd

import (
	"fmt"
	"time"

	"github.com/opensvc/om3/v3/core/streamlog"
)

type (
	// OptsAsync contains options accepted by all actions having an orchestration
	OptsAsync struct {
		Watch  bool
		Wait   bool
		Time   time.Duration
		Follow bool
	}

	// OptsLogs contains options used by all log commands:
	// node logs, cluster logs, object logs
	OptsLogs struct {
		Follow bool
		Lines  int
		Filter []string
		Grep   *string

		// LinesSet says --lines was given: with --since or --until, the
		// last lines of their window are read then, every entry of it
		// otherwise.
		LinesSet bool

		// Since and Until bound the entries read to a window: a negative
		// duration before now, as "-1h", or a RFC3339 time, sent as
		// typed, a duration judged on the clock of each node.
		Since string
		Until string
	}

	// OptsResourceSelector contains options needed to initialize a
	// resourceselector.Options struct
	OptsResourceSelector struct {
		RID    string
		Subset string
		Tag    string
	}

	// OptsEncap contains options to select where a instance action runs
	// with a encap enabled service
	OptsEncap struct {
		// A list of encap instance, identified by hostname of the container
		Slaves []string

		// The host instance
		Master bool

		// All encap instances
		AllSlaves bool
	}

	// OptsLock contains options accepted by all actions using an action lock
	OptsLock struct {
		Disable bool
		Timeout time.Duration

		// TimeoutSet says --waitlock was given, and Timeout is not its
		// default: an action that would wait longer by default keeps to
		// it.
		TimeoutSet bool
	}

	// OptsRestore contains the options of a sync restore.
	OptsRestore struct {
		// Snapshot is the snapshot to restore, by id or a prefix of
		// it, the latest when empty.
		Snapshot string

		// Into is a directory to restore aside into.
		Into string

		// Config asks the configuration of the object restored: in
		// place, it alone, aside, beside the heads.
		Config bool

		// ByRID asks each head restored into the current head of the
		// resource of its rid, rather than at the path it was saved
		// from.
		ByRID bool

		// Stop asks the instance brought to the state a restore in place
		// needs, and left stopped.
		Stop bool

		// Heads are the heads to restore, every head of the snapshot
		// when empty.
		Heads []string

		// Refs is how the referenced keys are restored: missing, skip
		// or overwrite.
		Refs string
	}

	// OptTo sets a barrier when iterating over a resource lister
	OptTo struct {
		To     string
		UpTo   string // Deprecated
		DownTo string // Deprecated
	}
)

// bounded says the logs read are a window of time.
func (t OptsLogs) bounded() bool {
	return t.Since != "" || t.Until != ""
}

// Validate refuses --until with --follow, journalctl -f ignoring it, a
// --since in the future with --follow, and a --since or an --until that is
// not a negative duration or a RFC3339 time, or a --since after the
// --until, before any request.
func (t OptsLogs) Validate() error {
	if t.Follow && t.Until != "" {
		return fmt.Errorf("--until can not be used with --follow")
	}
	now := time.Now()
	since, _, err := t.window(now)
	if err != nil {
		return err
	}
	if t.Follow && since.After(now) {
		return fmt.Errorf("--since in the future can not be used with --follow")
	}
	return nil
}

// window returns the times of --since and --until read at now, refusing a
// value streamlog.ParseTime refuses and a --since after the --until.
func (t OptsLogs) window(now time.Time) (time.Time, time.Time, error) {
	since, err := streamlog.ParseTime(t.Since, now)
	if err != nil {
		return since, time.Time{}, fmt.Errorf("--since: %w", err)
	}
	until, err := streamlog.ParseTime(t.Until, now)
	if err != nil {
		return since, until, fmt.Errorf("--until: %w", err)
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return since, until, fmt.Errorf("--since %s is after --until %s", t.Since, t.Until)
	}
	return since, until, nil
}

// LinesParam returns the lines of the log request: nil with --since or
// --until and no --lines, for the whole window to be read.
func (t OptsLogs) LinesParam() *int {
	if t.bounded() && !t.LinesSet {
		return nil
	}
	n := t.Lines
	return &n
}

// SinceParam returns the since of the log request, nil when unset.
func (t OptsLogs) SinceParam() *string {
	if t.Since == "" {
		return nil
	}
	s := t.Since
	return &s
}

// UntilParam returns the until of the log request, nil when unset.
func (t OptsLogs) UntilParam() *string {
	if t.Until == "" {
		return nil
	}
	s := t.Until
	return &s
}

// StreamConfig returns the journal read of the options with matches, for the
// commands reading the journal of the local node, --since and --until read at
// now.
func (t OptsLogs) StreamConfig(matches []string, now time.Time) (streamlog.StreamConfig, error) {
	c := streamlog.StreamConfig{
		Follow:  t.Follow,
		Lines:   t.Lines,
		Matches: matches,
		Grep:    t.Grep,
	}
	var err error
	if c.Since, c.Until, err = t.window(now); err != nil {
		return c, err
	}
	if t.bounded() && !t.LinesSet {
		c.Lines = 0
	}
	return c, nil
}
