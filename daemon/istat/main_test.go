package istat

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	nopPublisher struct{}

	logEntry struct {
		Message string `json:"message"`
		RID     string `json:"rid"`
	}
)

func (nopPublisher) Pub(pubsub.Messager, ...pubsub.Label) {}

// recordPublisher keeps the messages published.
type recordPublisher struct {
	msgs []pubsub.Messager
}

func (p *recordPublisher) Pub(m pubsub.Messager, _ ...pubsub.Label) {
	p.msgs = append(p.msgs, m)
}

// newTestT returns a T logging its json records to buf.
func newTestT(buf *bytes.Buffer) *T {
	t := New(nil)
	t.log = plog.NewLogger(zerolog.New(buf))
	t.publisher = nopPublisher{}
	return t
}

func logEntries(tt *testing.T, buf *bytes.Buffer) []logEntry {
	tt.Helper()
	var entries []logEntry
	d := json.NewDecoder(buf)
	for d.More() {
		var e logEntry
		require.NoError(tt, d.Decode(&e))
		entries = append(entries, e)
	}
	return entries
}

func TestOnInstanceStatusPostLogsResourceStatusChanges(tt *testing.T) {
	p, err := naming.ParsePath("svc1")
	require.NoError(tt, err)

	var buf bytes.Buffer
	t := newTestT(&buf)
	instance.ConfigData.Set(p, t.localhost, &instance.Config{})
	defer instance.ConfigData.Unset(p, t.localhost)

	now := time.Now()
	t.iStatusM[p.String()] = instance.Status{
		Avail:     status.Up,
		Overall:   status.Up,
		UpdatedAt: now,
		Resources: instance.ResourceStatuses{
			"app#1": resource.Status{Status: status.Up},
			"fs#1":  resource.Status{Status: status.Up},
			"ip#1":  resource.Status{Status: status.Up},
			"old#1": resource.Status{Status: status.Up},
		},
	}
	t.onInstanceStatusPost(&msgbus.InstanceStatusPost{
		Path: p,
		Node: t.localhost,
		Value: instance.Status{
			Avail:     status.Down,
			Overall:   status.Down,
			UpdatedAt: now.Add(time.Second),
			Resources: instance.ResourceStatuses{
				"app#1": resource.Status{Status: status.Down},
				"fs#1":  resource.Status{Status: status.Up},
				"ip#1":  resource.Status{Status: status.Down},
				"new#1": resource.Status{Status: status.Up},
			},
		},
	})

	require.Equal(tt, []logEntry{
		{Message: "svc1: change resource app#1 status up -> down", RID: "app#1"},
		{Message: "svc1: change resource ip#1 status up -> down", RID: "ip#1"},
		{Message: "svc1: change resource new#1 status undef -> up", RID: "new#1"},
		{Message: "svc1: change resource old#1 status up -> undef", RID: "old#1"},
		{Message: "svc1: change avail up -> down"},
		{Message: "svc1: change overall up -> down"},
	}, logEntries(tt, &buf))
}

func TestOnInstanceStatusPostLogsNoUnchangedResourceStatus(tt *testing.T) {
	p, err := naming.ParsePath("svc1")
	require.NoError(tt, err)

	var buf bytes.Buffer
	t := newTestT(&buf)
	instance.ConfigData.Set(p, t.localhost, &instance.Config{})
	defer instance.ConfigData.Unset(p, t.localhost)

	now := time.Now()
	value := instance.Status{
		Avail:     status.Up,
		Overall:   status.Up,
		UpdatedAt: now,
		Resources: instance.ResourceStatuses{
			"app#1": resource.Status{Status: status.Up},
		},
	}
	t.iStatusM[p.String()] = value
	value.UpdatedAt = now.Add(time.Second)
	t.onInstanceStatusPost(&msgbus.InstanceStatusPost{Path: p, Node: t.localhost, Value: value})

	require.Empty(tt, logEntries(tt, &buf))
}

// The status posted is kept apart from the one published: a run file removed
// changes the running list of the status kept in place, which a status
// published, and read by its subscribers meanwhile, would see change.
func TestOnInstanceStatusPostKeepsACopy(tt *testing.T) {
	p, err := naming.ParsePath("svc1")
	require.NoError(tt, err)

	t := newTestT(&bytes.Buffer{})
	publisher := &recordPublisher{}
	t.publisher = publisher
	instance.ConfigData.Set(p, t.localhost, &instance.Config{})
	defer instance.ConfigData.Unset(p, t.localhost)
	defer instance.StatusData.Unset(p, t.localhost)

	now := time.Now()
	t.onInstanceStatusPost(&msgbus.InstanceStatusPost{
		Path: p,
		Node: t.localhost,
		Value: instance.Status{
			UpdatedAt: now,
			Running:   resource.RunningInfoList{{RID: "task#1"}, {RID: "task#2"}},
		},
	})
	require.Len(tt, publisher.msgs, 1)
	published := publisher.msgs[0].(*msgbus.InstanceStatusUpdated)

	t.onRunFileDeleted(&msgbus.RunFileRemoved{Path: p, RID: "task#1", At: now.Add(time.Second)})

	assert.Equal(tt, resource.RunningInfoList{{RID: "task#1"}, {RID: "task#2"}}, published.Value.Running,
		"the status published is left as it was")
	assert.Equal(tt, resource.RunningInfoList{{RID: "task#2"}}, t.iStatusM[p.String()].Running)
}

// A run file names the session of a running action and is named after its
// pid. One that is no regular file, a symlink planted in the run directory or
// a fifo, is not read, and what is wrong with a run file is said.
func TestLoadRunningInfoReadsARegularRunFileOnly(t *testing.T) {
	dir := t.TempDir()
	sid := uuid.New()
	good := filepath.Join(dir, "123")
	require.NoError(t, os.WriteFile(good, []byte(sid.String()), 0600))
	info, err := LoadRunningInfo("task#1", good)
	require.NoError(t, err)
	assert.Equal(t, sid, info.SessionID)
	assert.Equal(t, 123, info.PID)

	link := filepath.Join(dir, "124")
	require.NoError(t, os.Symlink(good, link))
	_, err = LoadRunningInfo("task#1", link)
	assert.Error(t, err)

	fifo := filepath.Join(dir, "125")
	require.NoError(t, syscall.Mkfifo(fifo, 0600))
	_, err = LoadRunningInfo("task#1", fifo)
	assert.Error(t, err)

	bad := filepath.Join(dir, "notapid")
	require.NoError(t, os.WriteFile(bad, []byte("not a session"), 0600))
	_, err = LoadRunningInfo("task#1", bad)
	assert.Error(t, err)
}

// postStatus posts a status of p computed at at, with the configuration
// checksum csum.
func postStatus(t *T, p naming.Path, at time.Time, csum string, stoppedAt time.Time, running resource.RunningInfoList) {
	t.onInstanceStatusPost(&msgbus.InstanceStatusPost{Path: p, Node: t.localhost, Value: instance.Status{
		UpdatedAt: at, ConfigCsum: csum, StoppedAt: stoppedAt, Running: running,
	}})
}

// A status computed before the stopped flag was removed, and posted after, is
// kept: its UpdatedAt is before the one the removal gave the status kept, but
// it was computed after the status kept. A purge waited 9 minutes for the
// status of the configuration changed meanwhile (qatests 525.08).
func TestOnInstanceStatusPostKeepsAStatusComputedBeforeAFlagEvent(tt *testing.T) {
	p, err := naming.ParsePath("ns1/svc/db")
	require.NoError(tt, err)
	t := newTestT(&bytes.Buffer{})
	publisher := &recordPublisher{}
	t.publisher = publisher
	instance.ConfigData.Set(p, t.localhost, &instance.Config{})
	defer instance.ConfigData.Unset(p, t.localhost)
	defer instance.StatusData.Unset(p, t.localhost)

	t0 := time.Now()
	stoppedAt := t0.Add(-time.Minute)
	postStatus(t, p, t0, "old", stoppedAt, nil)
	removedAt := t0.Add(1700 * time.Millisecond)
	t.onInstanceStoppedFileRemoved(&msgbus.InstanceStoppedFileRemoved{Path: p, At: removedAt})
	postStatus(t, p, t0.Add(1500*time.Millisecond), "new", stoppedAt, nil)

	kept := t.iStatusM[p.String()]
	assert.Equal(tt, "new", kept.ConfigCsum, "the status computed from the current configuration is kept")
	assert.True(tt, kept.StoppedAt.IsZero(), "the stopped flag removed after its computation stays removed")
	assert.True(tt, kept.UpdatedAt.After(removedAt), "newer than the status published before, for the monitors to take it")
	require.Len(tt, publisher.msgs, 3)
	published := publisher.msgs[2].(*msgbus.InstanceStatusUpdated)
	assert.Equal(tt, "new", published.Value.ConfigCsum)
	assert.Equal(tt, kept.UpdatedAt, published.Value.UpdatedAt)
	assert.Equal(tt, "new", instance.StatusData.GetByPathAndNode(p, t.localhost).ConfigCsum)
}

// A status computed before the one kept is still ignored, whatever the flag
// events did meanwhile.
func TestOnInstanceStatusPostIgnoresAStatusComputedBeforeTheOneKept(tt *testing.T) {
	p, err := naming.ParsePath("ns1/svc/db")
	require.NoError(tt, err)
	t := newTestT(&bytes.Buffer{})
	instance.ConfigData.Set(p, t.localhost, &instance.Config{})
	defer instance.ConfigData.Unset(p, t.localhost)
	defer instance.StatusData.Unset(p, t.localhost)

	t0 := time.Now()
	postStatus(t, p, t0, "new", time.Time{}, nil)
	t.onInstanceStoppedFileUpdated(&msgbus.InstanceStoppedFileUpdated{Path: p, At: t0.Add(time.Second)})
	postStatus(t, p, t0.Add(-time.Second), "old", time.Time{}, nil)

	kept := t.iStatusM[p.String()]
	assert.Equal(tt, "new", kept.ConfigCsum)
	assert.Equal(tt, t0.Add(time.Second), kept.StoppedAt)
}

// The flags and run files a status was computed from are the ones read
// before its computation: the events after it are kept over what it says,
// and the events before it give way to what it says.
func TestOnInstanceStatusPostKeepsTheLaterFlagAndRunFileEvents(tt *testing.T) {
	p, err := naming.ParsePath("ns1/svc/db")
	require.NoError(tt, err)
	t := newTestT(&bytes.Buffer{})
	instance.ConfigData.Set(p, t.localhost, &instance.Config{})
	defer instance.ConfigData.Unset(p, t.localhost)
	defer instance.StatusData.Unset(p, t.localhost)

	t0 := time.Now()
	postStatus(t, p, t0, "c", time.Time{}, resource.RunningInfoList{{RID: "task#1"}})
	// before the computation of the next status: what it says wins
	t.onRunFileDeleted(&msgbus.RunFileRemoved{Path: p, RID: "task#1", At: t0.Add(time.Second)})
	// after it: the events win
	stoppedAt := t0.Add(3 * time.Second)
	t.onInstanceStoppedFileUpdated(&msgbus.InstanceStoppedFileUpdated{Path: p, At: stoppedAt})
	t.onInstanceFrozenFileUpdated(&msgbus.InstanceFrozenFileUpdated{Path: p, At: stoppedAt, Scope: "node"})
	postStatus(t, p, t0.Add(2*time.Second), "c", time.Time{}, resource.RunningInfoList{{RID: "task#1"}, {RID: "task#2"}})

	kept := t.iStatusM[p.String()]
	assert.Equal(tt, stoppedAt, kept.StoppedAt)
	assert.Equal(tt, stoppedAt, kept.FrozenAt)
	assert.Equal(tt, resource.RunningInfoList{{RID: "task#1"}, {RID: "task#2"}}, kept.Running,
		"task#1 runs again, as the status computed after its run file removal says")
}
