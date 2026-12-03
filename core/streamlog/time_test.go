package streamlog

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testNow = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

// A since or an until is a negative duration before now, or a RFC3339 time.
// A positive duration is refused, "1h" reading as an hour ago or in an hour,
// and so is a value of any other form, a systemd timestamp included.
func TestParseTime(t *testing.T) {
	ok := []struct {
		s    string
		want time.Time
	}{
		{"", time.Time{}},
		{"-1h", testNow.Add(-time.Hour)},
		{"-1h30m", testNow.Add(-90 * time.Minute)},
		{"-72h", testNow.Add(-72 * time.Hour)},
		{"0s", testNow},
		{"2026-12-02T10:00:00Z", time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)},
		{"2026-12-02T10:00:00+01:00", time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)},
		{"2026-12-02T10:00:00.5Z", time.Date(2026, 12, 2, 10, 0, 0, 5e8, time.UTC)},
	}
	for _, c := range ok {
		got, err := ParseTime(c.s, testNow)
		require.NoError(t, err, c.s)
		assert.True(t, c.want.Equal(got), "%s: %s, want %s", c.s, got, c.want)
	}
	for _, s := range []string{"1h", "+1h", "3d", "-3d", "yesterday", "2026-12-02 10:00:00", "@1395716396", "garbage"} {
		_, err := ParseTime(s, testNow)
		require.ErrorIs(t, err, ErrTimeSpec, s)
	}
	_, err := ParseTime("1h", testNow)
	assert.ErrorContains(t, err, "-1h", "the refusal says the form to use")
}

// A since after the until is refused, the two judged on the same now.
func TestParseWindow(t *testing.T) {
	s, u, err := ParseWindow("-2h", "-1h", testNow)
	require.NoError(t, err)
	assert.Equal(t, testNow.Add(-2*time.Hour), s)
	assert.Equal(t, testNow.Add(-time.Hour), u)

	_, _, err = ParseWindow("-1h", "-2h", testNow)
	require.ErrorIs(t, err, ErrTimeSpec)

	_, _, err = ParseWindow("garbage", "", testNow)
	require.ErrorIs(t, err, ErrTimeSpec)
	assert.ErrorContains(t, err, "since")

	_, _, err = ParseWindow("", "1h", testNow)
	assert.ErrorContains(t, err, "until")
}

// A read with no bound is the last Lines entries, as before. A bounded read
// gives journalctl the times in UTC, the since rounded down to the second
// and the until up, and no -n: the last Lines of the window are kept by the
// tail.
func TestReadOptions(t *testing.T) {
	paris := time.FixedZone("CET", 3600)
	since := time.Date(2026, 12, 2, 11, 0, 0, 7e8, paris)
	until := time.Date(2026, 12, 2, 12, 30, 0, 2e8, paris)

	assert.Equal(t, []string{"-n", "50"}, StreamConfig{Lines: 50}.readOptions())
	assert.Equal(t, []string{"--since=2026-12-02 10:00:00"}, StreamConfig{Lines: 50, Since: since}.readOptions())
	assert.Equal(t, []string{"--until=2026-12-02 11:30:01"}, StreamConfig{Until: until}.readOptions())
	assert.Equal(t, []string{"--until=2026-12-02 10:00:00"}, StreamConfig{Until: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}.readOptions(), "a whole second is kept")
	assert.Equal(t, []string{"--since=2026-12-02 10:00:00", "--until=2026-12-02 11:30:01"},
		StreamConfig{Since: since, Until: until}.readOptions())

	assert.Equal(t, 0, StreamConfig{Lines: 50}.tail(), "no bound: journalctl -n reads the last ones")
	assert.Equal(t, 0, StreamConfig{Since: since}.tail(), "the whole window")
	assert.Equal(t, 20, StreamConfig{Since: since, Lines: 20}.tail(), "the last 20 of the window")
}

// Until is refused with follow, which journalctl ignores: it would follow
// past it. A since after the until is refused, and a follow since a time to
// come, which would send what is logged before it. A follow since a past
// time is not.
func TestValidate(t *testing.T) {
	require.ErrorIs(t, StreamConfig{Follow: true, Until: testNow}.validate(), ErrFollowUntil)
	require.ErrorIs(t, StreamConfig{Since: testNow, Until: testNow.Add(-time.Hour)}.validate(), ErrTimeSpec)
	require.NoError(t, StreamConfig{Follow: true, Since: time.Now().Add(-time.Hour)}.validate())
	require.ErrorIs(t, StreamConfig{Follow: true, Since: time.Now().Add(time.Hour)}.validate(), ErrTimeSpec, "a follow since a time to come")
	require.NoError(t, StreamConfig{Since: time.Now().Add(time.Hour)}.validate(), "a read since a time to come is empty, not refused")
	require.NoError(t, StreamConfig{Lines: 50}.validate())
}

// The tail keeps the last n entries read, in order.
func TestRingKeepsTheLastEntries(t *testing.T) {
	r := &ring{n: 3}
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		r.add(Event{B: []byte(s)})
	}
	var got []string
	for _, e := range r.events {
		got = append(got, string(e.B))
	}
	assert.Equal(t, []string{"c", "d", "e"}, got)
	assert.Nil(t, StreamConfig{Since: testNow}.newTail(), "the whole window is sent as read")
	assert.NotNil(t, StreamConfig{Since: testNow, Lines: 2}.newTail())
}
