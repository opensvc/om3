package scheduler

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// The last_run_on file of a resource is written when a peer says a run
// after the one it holds, and not again for each status update saying the
// same run, nor for an older one.
func TestTheLastRunOnFileIsWrittenForANewRunOnly(t *testing.T) {
	s := newTestScheduler(t)
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "lastrun"}
	require.NoError(t, os.MkdirAll(p.VarDir(), 0755))
	file := s.lastRunOnFile(p, "task#1")
	changedAt := func() int64 {
		fi, err := os.Stat(file)
		require.NoError(t, err)
		st := fi.Sys().(*syscall.Stat_t)
		return st.Ctim.Nano()
	}
	run1 := time.Date(2026, 12, 15, 10, 0, 0, 123456789, time.UTC)

	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node2", run1))
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "node2\n", string(b))
	ctime := changedAt()

	time.Sleep(20 * time.Millisecond)
	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node2", run1))
	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node3", run1.Add(-time.Minute)))
	assert.Equal(t, ctime, changedAt(), "the same run, or an older one, does not write the file")

	run2 := run1.Add(time.Hour)
	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node3", run2))
	tm, nodename, err := s.readLastRunOnFile(p, "task#1")
	require.NoError(t, err)
	assert.Equal(t, "node3", nodename)
	assert.True(t, tm.Equal(run2), "the file says the new run: %s", tm)
	assert.NotEqual(t, ctime, changedAt())
}

// A file holding a run is not written again for that run by a scheduler
// started after it was written, which reads the time it holds once.
func TestTheLastRunOnFileIsReadOnceByANewScheduler(t *testing.T) {
	s := newTestScheduler(t)
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "lastrun"}
	require.NoError(t, os.MkdirAll(filepath.Join(p.VarDir(), "task#1"), 0755))
	run1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	require.NoError(t, s.writeLastRunOnFile(p, "task#1", "node2", run1))
	_, ok := s.lastRunOnFileAt.Get(p, "task#1")
	require.False(t, ok)

	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node3", run1))
	_, nodename, err := s.readLastRunOnFile(p, "task#1")
	require.NoError(t, err)
	assert.Equal(t, "node2", nodename, "the file is not written for the run it holds")
	known, ok := s.lastRunOnFileAt.Get(p, "task#1")
	require.True(t, ok)
	assert.True(t, known.Equal(run1))
}

// The delete of the local instance of an object that lives on its peers
// removes its var dir, and its last_run_on files: the instance made again
// has the file written again for the run the peer still says.
func TestTheLastRunOnFileIsWrittenAgainAfterTheInstanceIsDeleted(t *testing.T) {
	s := newTestScheduler(t)
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "lastrun"}
	require.NoError(t, os.MkdirAll(p.VarDir(), 0755))
	file := s.lastRunOnFile(p, "task#1")
	run1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node2", run1))
	require.FileExists(t, file)

	// The instance is deleted: its var dir goes, and its status.
	require.NoError(t, os.RemoveAll(p.VarDir()))
	s.onInstanceStatusDeleted(&msgbus.InstanceStatusDeleted{Path: p, Node: s.localhost})

	// The peer says its last run again before the instance is made again:
	// the var dir is not created for it.
	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node2", run1))
	require.NoDirExists(t, p.VarDir())

	// The instance is made again, and the peer says the same last run.
	require.NoError(t, os.MkdirAll(p.VarDir(), 0755))
	require.NoError(t, s.updateLastRunOnFile(p, "task#1", "node2", run1))
	tm, nodename, err := s.readLastRunOnFile(p, "task#1")
	require.NoError(t, err, "the file is written again")
	assert.Equal(t, "node2", nodename)
	assert.True(t, tm.Equal(run1), "the file says the run of the peer: %s", tm)
}
