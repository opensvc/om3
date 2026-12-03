package commoncmd

import (
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parseLogsFlags(t *testing.T, args ...string) OptsLogs {
	t.Helper()
	var o OptsLogs
	flags := pflag.NewFlagSet("logs", pflag.ContinueOnError)
	FlagsLogs(flags, &o)
	require.NoError(t, flags.Parse(args))
	return o
}

// --since and --until take a negative duration, one starting with "-"
// taken as a value, or a RFC3339 time. --lines is 50 by default, and the
// request carries no lines with a bound and no --lines, for the whole window
// to be read.
func TestLogsFlags(t *testing.T) {
	o := parseLogsFlags(t)
	assert.Equal(t, 50, o.Lines)
	assert.False(t, o.LinesSet)
	assert.Equal(t, 50, *o.LinesParam())
	assert.Nil(t, o.SinceParam())
	assert.Nil(t, o.UntilParam())

	// Validate reads the durations on the clock of the test: relative
	// values only, a fixed time being before or after them by the day.
	require.NoError(t, parseLogsFlags(t, "--since", "-10m", "--until", "-1m").Validate())

	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	o = parseLogsFlags(t, "--since", "-10m", "--until", "2026-12-03T09:55:00Z")
	assert.Equal(t, "-10m", *o.SinceParam(), "sent as typed, each node judging a duration on its clock")
	assert.Equal(t, "2026-12-03T09:55:00Z", *o.UntilParam())
	assert.Nil(t, o.LinesParam(), "the whole window")
	c, err := o.StreamConfig(nil, now)
	require.NoError(t, err)
	assert.Equal(t, 0, c.Lines, "the whole window, read locally")
	assert.Equal(t, now.Add(-10*time.Minute), c.Since)
	assert.Equal(t, time.Date(2026, 12, 3, 9, 55, 0, 0, time.UTC), c.Until)

	o = parseLogsFlags(t, "--since=-24h", "--lines", "20")
	assert.True(t, o.LinesSet)
	assert.Equal(t, 20, *o.LinesParam(), "the last 20 of the window")
	c, err = o.StreamConfig([]string{"OBJ_PATH=svc1"}, now)
	require.NoError(t, err)
	assert.Equal(t, 20, c.Lines)
	assert.Equal(t, []string{"OBJ_PATH=svc1"}, c.Matches)

	o = parseLogsFlags(t, "--lines", "5")
	assert.Equal(t, 5, *o.LinesParam())
}

// A --since or an --until that is not a negative duration or a RFC3339 time
// is refused before any request, as a --since after the --until.
func TestLogsBadTimeIsRefused(t *testing.T) {
	for _, args := range [][]string{
		{"--since", "1h"},
		{"--since", "yesterday"},
		{"--until", "garbage"},
		{"--since", "-1h", "--until", "-2h"},
	} {
		o := parseLogsFlags(t, args...)
		assert.Error(t, o.Validate(), args)
		_, err := o.StreamConfig(nil, time.Now())
		assert.Error(t, err, args)
	}
	err := parseLogsFlags(t, "--since", "1h").Validate()
	assert.ErrorContains(t, err, "--since")
}

// --until is refused with --follow, which journalctl ignores it with.
func TestLogsFollowUntilIsRefused(t *testing.T) {
	assert.Error(t, parseLogsFlags(t, "--follow", "--until", "-1m").Validate())
	assert.NoError(t, parseLogsFlags(t, "--follow", "--since", "-1h").Validate())
	assert.NoError(t, parseLogsFlags(t, "--until", "-1m").Validate())
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	assert.Error(t, parseLogsFlags(t, "--follow", "--since", future).Validate(), "a follow since a time to come")
	assert.NoError(t, parseLogsFlags(t, "--since", future).Validate())
}

// The cluster logs command passes its log options whole: one copied field by
// field lost an option added later.
func TestClusterLogsPassesTheLogOptions(t *testing.T) {
	grep := "x"
	o := OptsLogs{Follow: true, Lines: 3, Filter: []string{"A=b"}, Grep: &grep, LinesSet: true, Since: "-1h", Until: "-1m"}
	cmd := (&CmdClusterLogs{OptsLogs: o}).asCommonCmd()
	assert.Equal(t, o, cmd.OptsLogs)
}
