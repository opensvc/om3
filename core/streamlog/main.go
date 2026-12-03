package streamlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/logging"
)

type (
	Stream struct {
		mu      sync.Mutex
		cmd     *command.T
		stopped bool
		q       chan Event
		errs    chan error
	}
	StreamConfig struct {
		Follow bool

		// Lines is the number of the last entries read. With Since or
		// Until set, it is the last entries of their window, every entry
		// of it when 0 or less.
		Lines int

		Matches []string
		Grep    *string

		// Since and Until bound the entries read to a window, as
		// ParseTime returns them. The zero time is no bound. Until is
		// refused with Follow, which journalctl would ignore.
		Since time.Time
		Until time.Time
	}
	Event struct {
		B []byte
		M map[string]any
	}
	Events []Event
)

func (event *Event) Map() map[string]any {
	return event.M
}

func (event *Event) IsZero() bool {
	return event.M == nil
}

func (event *Event) RenderConsole() {
	w := zerolog.NewConsoleWriter()
	w.TimeFormat = "2006-01-02T15:04:05.000Z07:00"
	w.NoColor = color.NoColor
	w.FormatLevel = logging.FormatLevel
	w.FormatPrepare = logging.DropFields
	w.FormatMessage = func(i any) string {
		node := ""
		if nodeVal, ok := event.M["NODE"].(string); ok {
			node = rawconfig.Colorize.Bold(nodeVal + ": ")
		}
		return node + rawconfig.Colorize.Bold(i)
	}
	switch s := event.M["JSON"].(type) {
	case string:
		_, _ = w.Write([]byte(s))
	}
}

func (event *Event) RenderData() {
	fmt.Printf("%s\n", string(event.B))
}

func (event *Event) Render(format string) {
	switch format {
	case "json":
		event.RenderData()
	default:
		event.RenderConsole()
	}
}

func (events Events) RenderConsole() {
	w := zerolog.NewConsoleWriter()
	w.TimeFormat = "2006-01-02T15:04:05.000Z07:00"
	w.FormatLevel = logging.FormatLevel
	w.NoColor = color.NoColor
	for _, event := range events {
		_, _ = w.Write(event.B)
	}
}

func (events Events) RenderData() {
	for _, event := range events {
		fmt.Printf("%s\n", string(event.B))
	}
}

func (events Events) Render(format string) {
	switch format {
	case "json":
		events.RenderData()
	default:
		events.RenderConsole()
	}
}

func (events Events) Sort() {
	sort.Slice(events, func(i, j int) bool {
		var ts1, ts2 any
		var ok bool
		if ts1, ok = events[i].M["t"]; !ok {
			return false
		}
		if ts2, ok = events[j].M["t"]; !ok {
			return true
		}
		sts1, ok1 := ts1.(string)
		sts2, ok2 := ts2.(string)
		if ok1 && ok2 {
			return sts1 < sts2
		}
		fts1, ok1 := ts1.(float64)
		fts2, ok2 := ts2.(float64)
		if ok1 && ok2 {
			return fts1 < fts2
		}
		return false
	})
}

func (events Events) MatchString(key, pattern string) bool {
	for _, event := range events {
		if val, ok := event.M[key]; !ok {
			continue
		} else {
			switch s := val.(type) {
			case string:
				if v, err := regexp.MatchString(pattern, s); (err == nil) && v {
					return true
				}
			}
		}
	}
	return false
}
func NewEvent(b []byte) (Event, error) {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return Event{}, err
	} else {
		if len(b) > 0 && b[len(b)-1] == '\n' {
			return Event{B: b[:len(b)-1], M: m}, nil
		} else {
			return Event{B: b, M: m}, nil
		}
	}
}

// ErrGrepUnsupported is the error of a read filtering on a pattern where
// journalctl has no --grep: a journalctl older than systemd 237, or built
// without PCRE2, as rhel7's. The read used to answer no line, as if none
// matched.
var ErrGrepUnsupported = errors.New("--grep: unsupported by this journalctl (systemd < 237 or built without PCRE2)")

var (
	// ErrTimeSpec is the error of a since or until that is not a time,
	// or of a since after the until: the window can not be read.
	ErrTimeSpec = errors.New("invalid time")

	// ErrFollowUntil is the error of a follow bounded by an until:
	// journalctl -f ignores --until, and would follow past it.
	ErrFollowUntil = errors.New("until can not be used with follow")
)

// journalTimeLayout is the layout of a time given to journalctl, read in
// UTC: the one systemd 219 reads too, which knows no zone suffix.
const journalTimeLayout = "2006-01-02 15:04:05"

// ParseTime returns the time of a since or an until: a negative duration
// before now, "-1h" an hour ago, or a RFC3339 time,
// "2026-12-02T10:00:00Z" or "2026-12-02T10:00:00+01:00". Empty is the zero
// time, no bound. A positive duration is refused: "1h" would read as an
// hour ago or in an hour.
func ParseTime(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d > 0 {
			return time.Time{}, fmt.Errorf("%w: %s: a duration is before now, as -%s", ErrTimeSpec, s, strings.TrimPrefix(s, "+"))
		}
		return now.Add(d), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%w: %s: neither a negative duration, as -1h, nor a RFC3339 time, as 2026-12-02T10:00:00Z", ErrTimeSpec, s)
}

// ParseWindow returns the times of a since and an until, as ParseTime does,
// and refuses a since after the until.
func ParseWindow(since, until string, now time.Time) (time.Time, time.Time, error) {
	s, err := ParseTime(since, now)
	if err != nil {
		return s, time.Time{}, fmt.Errorf("since: %w", err)
	}
	u, err := ParseTime(until, now)
	if err != nil {
		return s, u, fmt.Errorf("until: %w", err)
	}
	if !s.IsZero() && !u.IsZero() && s.After(u) {
		return s, u, fmt.Errorf("%w: since %s is after until %s", ErrTimeSpec, since, until)
	}
	return s, u, nil
}

var (
	// journalctlVersion returns what "journalctl --version" prints, a
	// variable for the tests.
	journalctlVersion = func() string {
		b, _ := exec.Command("journalctl", "--version").Output()
		return string(b)
	}

	grepSupportOnce sync.Once
	grepSupport     bool
)

// grepSupported says journalctl filters on a pattern, read once.
func grepSupported() bool {
	grepSupportOnce.Do(func() {
		grepSupport = journalctlHasGrep(journalctlVersion())
	})
	return grepSupport
}

// journalctlHasGrep says a journalctl printing version knows --grep: systemd
// 237 or later, built with PCRE2. A version it cannot read is taken as one
// knowing it, journalctl telling otherwise.
func journalctlHasGrep(version string) bool {
	fields := strings.Fields(version)
	if len(fields) < 2 || fields[0] != "systemd" {
		return true
	}
	n, err := strconv.Atoi(fields[1])
	if err != nil {
		return true
	}
	if n < 237 {
		return false
	}
	return !slices.Contains(fields, "-PCRE2")
}

func NewStream() *Stream {
	return &Stream{
		q:    make(chan Event),
		errs: make(chan error),
	}
}

func (stream *Stream) Errors() chan error {
	return stream.errs
}

func (stream *Stream) Events() chan Event {
	return stream.q
}

func (stream *Stream) Stop() error {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	stream.stopped = true
	if stream.cmd != nil {
		if c := stream.cmd.Cmd(); c != nil && c.Process != nil {
			_ = c.Process.Kill()
		}
	}
	return nil
}

// bounded says the config reads a window of time.
func (streamConfig StreamConfig) bounded() bool {
	return !streamConfig.Since.IsZero() || !streamConfig.Until.IsZero()
}

// timeArgs returns the journalctl arguments bounding the read, in UTC, the
// command run with TZ=UTC: the time zone of the node and its daylight saving
// hours do not move them. journalctl reads whole seconds: the since is
// rounded down and the until up, for the window to hold every entry asked.
func (streamConfig StreamConfig) timeArgs() []string {
	var args []string
	if t := streamConfig.Since; !t.IsZero() {
		args = append(args, "--since="+t.UTC().Truncate(time.Second).Format(journalTimeLayout))
	}
	if t := streamConfig.Until; !t.IsZero() {
		u := t.UTC()
		if r := u.Truncate(time.Second); r.Before(u) {
			u = r.Add(time.Second)
		}
		args = append(args, "--until="+u.Format(journalTimeLayout))
	}
	return args
}

// validate refuses a config journalctl would not read as asked: an until
// with follow, a since in the future with follow, a since after the until.
//
// A follow since a time to come would read an empty window, then follow
// from the end of the journal, sending the entries logged before that time.
func (streamConfig StreamConfig) validate() error {
	if streamConfig.Follow && !streamConfig.Until.IsZero() {
		return ErrFollowUntil
	}
	if streamConfig.Follow && streamConfig.Since.After(time.Now()) {
		return fmt.Errorf("%w: since is in the future, which follow can not wait for", ErrTimeSpec)
	}
	if !streamConfig.Since.IsZero() && !streamConfig.Until.IsZero() && streamConfig.Since.After(streamConfig.Until) {
		return fmt.Errorf("%w: since is after until", ErrTimeSpec)
	}
	return nil
}

// readOptions returns the journalctl options of the read of the past
// entries: the last Lines, or the window of Since and Until. A window is not
// given -n: journalctl of an older systemd reads its first entries then, not
// its last, and the last Lines of it are kept by the tail of the read.
func (streamConfig StreamConfig) readOptions() []string {
	if !streamConfig.bounded() {
		return []string{"-n", fmt.Sprint(streamConfig.Lines)}
	}
	return streamConfig.timeArgs()
}

// tail returns the number of the last entries of the read kept, 0 for all.
func (streamConfig StreamConfig) tail() int {
	if streamConfig.bounded() && streamConfig.Lines > 0 {
		return streamConfig.Lines
	}
	return 0
}

// ring keeps the last n entries sent to it, in order.
type ring struct {
	n      int
	events []Event
}

func (r *ring) add(event Event) {
	r.events = append(r.events, event)
	if len(r.events) > r.n {
		r.events = r.events[len(r.events)-r.n:]
	}
}

// args returns the journalctl arguments selecting the entries of the
// config, the options of the read added.
func (streamConfig StreamConfig) args(options ...string) ([]string, error) {
	comm, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{"-o", "json", "_COMM=" + filepath.Base(comm)}
	args = append(args, streamConfig.Matches...)
	// An empty pattern is no pattern. Passing --grep with one asks journalctl
	// to filter on nothing, and asks it for an option the journalctl of an
	// older distribution does not have, which fails the whole read.
	if streamConfig.Grep != nil && *streamConfig.Grep != "" {
		if !grepSupported() {
			return nil, ErrGrepUnsupported
		}
		args = append(args, "--grep", *streamConfig.Grep)
	}
	return append(args, options...), nil
}

// newCmd returns a journalctl command sending the entries it reads to the
// stream, and its stderr as errors. onEvent is called with each entry sent.
func (stream *Stream) newCmd(args []string, onEvent func(Event)) *command.T {
	return stream.newCmdTail(args, onEvent, nil)
}

// newCmdTail is newCmd, the entries read given to tail rather than sent to
// the stream when tail is not nil, for the caller to send the last of them.
// onEvent is called with each entry read.
func (stream *Stream) newCmdTail(args []string, onEvent func(Event), tail *ring) *command.T {
	return command.New(
		command.WithName("journalctl"),
		command.WithArgs(args),
		// The times of the window are given in UTC.
		command.WithEnv([]string{"TZ=UTC"}),
		command.WithOnStdoutLine(func(line string) {
			if event, err := NewEvent([]byte(line)); err != nil {
				stream.errs <- err
			} else {
				if onEvent != nil {
					onEvent(event)
				}
				if tail != nil {
					tail.add(event)
				} else {
					stream.q <- event
				}
			}
		}),
		// journalctl says why it read nothing on its stderr, and a read that
		// fails is otherwise indistinguishable from an object with no log.
		command.WithOnStderrLine(func(line string) {
			stream.errs <- fmt.Errorf("journalctl: %s", line)
		}),
	)
}

// setCmd makes cmd the command Stop kills, and says false when the stream
// is stopped already, for the command not to be started.
func (stream *Stream) setCmd(cmd *command.T) bool {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	if stream.stopped {
		return false
	}
	stream.cmd = cmd
	return true
}

// Start starts the read of the config. A config journalctl would not read as
// asked is refused before anything is sent: ErrFollowUntil, ErrTimeSpec for a
// since after the until, ErrGrepUnsupported.
func (stream *Stream) Start(streamConfig StreamConfig) error {
	if err := streamConfig.validate(); err != nil {
		return err
	}
	if streamConfig.Follow {
		if _, err := streamConfig.args(); err != nil {
			return err
		}
		go stream.follow(streamConfig)
		return nil
	}
	args, err := streamConfig.args(streamConfig.readOptions()...)
	if err != nil {
		return err
	}
	tail := streamConfig.newTail()
	cmd := stream.newCmdTail(args, nil, tail)
	if !stream.setCmd(cmd) {
		return nil
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
		stream.sendTail(tail)
		stream.errs <- nil // signal client we are done sending
	}()
	return nil
}

// newTail returns the ring keeping the last entries of a window read, nil
// when every entry read is sent.
func (streamConfig StreamConfig) newTail() *ring {
	if n := streamConfig.tail(); n > 0 {
		return &ring{n: n}
	}
	return nil
}

// sendTail sends the entries tail kept, if any.
func (stream *Stream) sendTail(tail *ring) {
	if tail == nil {
		return
	}
	for _, event := range tail.events {
		stream.q <- event
	}
}

// follow sends the last entries of the config, then the entries logged after
// them, as they are logged.
//
// It is two reads rather than one "journalctl -n <lines> -f": with a field to
// match, as the session or the object of a log request, that one starts
// following from the tail it showed and misses entries logged in a burst
// afterwards (seen with systemd 255, where it sent 1 to 9 of 10). A follow
// starting after a cursor misses none. The cursor is the one of the last
// entry shown, or, when none was, the one of the last entry of the journal,
// taken before the entries were read: an entry logged in between is in the
// first read or after the cursor, and never in both.
//
// With Since, the first read is the entries logged since then, or the last
// Lines of them, and the follow goes on after the last entry read: it never
// takes --since, which journalctl refuses with --after-cursor.
func (stream *Stream) follow(streamConfig StreamConfig) {
	defer func() { stream.errs <- nil }() // signal client we are done sending
	after := lastCursor()
	if streamConfig.Lines > 0 || !streamConfig.Since.IsZero() {
		args, _ := streamConfig.args(streamConfig.readOptions()...)
		tail := streamConfig.newTail()
		cmd := stream.newCmdTail(args, func(event Event) {
			if c, ok := event.M["__CURSOR"].(string); ok && c != "" {
				after = c
			}
		}, tail)
		if !stream.setCmd(cmd) {
			return
		}
		if err := stream.run(cmd); err != nil {
			return
		}
		stream.sendTail(tail)
	}
	options := []string{"-f"}
	if after != "" {
		options = append(options, "--after-cursor", after)
	} else {
		// An empty journal: what is logged from now on.
		options = append(options, "--since", "now")
	}
	args, _ := streamConfig.args(options...)
	cmd := stream.newCmd(args, nil)
	if !stream.setCmd(cmd) {
		return
	}
	_ = stream.run(cmd)
}

// run runs cmd to its end, and sends the error starting it to the stream.
func (stream *Stream) run(cmd *command.T) error {
	if err := cmd.Start(); err != nil {
		stream.errs <- err
		return err
	}
	_ = cmd.Wait()
	return nil
}

// lastCursor returns the cursor of the last entry of the journal, empty when
// the journal holds none.
func lastCursor() string {
	b, err := exec.Command("journalctl", "-n", "1", "-o", "json").Output()
	if err != nil {
		return ""
	}
	var m map[string]any
	for _, line := range strings.Split(string(b), "\n") {
		if err := json.Unmarshal([]byte(line), &m); err == nil {
			if c, ok := m["__CURSOR"].(string); ok {
				return c
			}
		}
	}
	return ""
}
