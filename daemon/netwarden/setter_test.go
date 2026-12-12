package netwarden

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// startSetter starts the setter of the manager of the world, as Start does:
// its filters are set off the loop then, and the test plays the loop with
// setDone.
func (w *world) startSetter() (stop func(), stopped chan struct{}) {
	w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w.m.ctx, w.m.cancel = ctx, cancel
	w.m.jobs = newSetQueue()
	w.m.done = make(chan *setJob)
	stopped = make(chan struct{})
	go func() {
		defer close(stopped)
		w.m.setter()
	}()
	w.t.Cleanup(func() {
		cancel()
		<-stopped
	})
	return cancel, stopped
}

// within runs f, which must return within a second: what the loop does
// never waits for a set.
func (w *world) within(f func()) {
	w.t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		require.FailNow(w.t, "the loop waited for the set of a filter")
	}
}

// setDone takes the next set done by the setter, and follows it, as the loop.
func (w *world) setDone() {
	w.t.Helper()
	select {
	case job := <-w.m.done:
		w.m.setDone(job)
	case <-time.After(5 * time.Second):
		require.FailNow(w.t, "no set done")
	}
}

// A filter systemd is slow to take holds not the loop: the events go on
// being read, and the resource resolved meanwhile is resolved again once its
// filter is set, to the addresses of the last event.
func TestAFilterBeingSetHoldsNotTheLoop(t *testing.T) {
	w := newWorld(t)
	w.status("test/svc/db", "n2", "10.0.1.5")
	web := w.start("test/svc/web", "object ./svc/db", "")
	require.Contains(t, web.allowed(), "10.0.1.5")
	file := w.files[path(t, "test/svc/web")][0]
	w.startSetter()
	web.block = make(chan struct{})
	sets := web.sets

	w.within(func() { w.status("test/svc/db", "n2", "10.0.1.6") })
	assert.True(t, w.m.isSetting(file), "being set")
	assert.Contains(t, w.m.entries[file].rec.Filter.Describe(), "10.0.1.5", "recorded once set")

	w.within(func() { w.status("test/svc/db", "n2", "10.0.1.7") })
	assert.True(t, w.m.again[file], "resolved again once set")

	close(web.block)
	w.setDone()
	// The fake slice is read once its last set is done: the setter
	// is setting the next one now.
	assert.Contains(t, w.m.entries[file].rec.Filter.Describe(), "10.0.1.6")
	assert.True(t, w.m.isSetting(file), "the last addresses being set")
	w.setDone()
	assert.Equal(t, sets+2, web.sets)
	assert.Contains(t, web.allowed(), "10.0.1.7")
	assert.NotContains(t, web.allowed(), "10.0.1.6")
	assert.Contains(t, w.m.entries[file].rec.Filter.Describe(), "10.0.1.7")
	assert.False(t, w.m.isSetting(file))
	assert.Empty(t, w.m.again)
}

// Rules removed while a filter of the resource is being set are read again
// once it is: the filter is lifted then, and the record removed.
func TestRulesRemovedWhileAFilterIsBeingSetLiftItOnceSet(t *testing.T) {
	w := newWorld(t)
	w.status("test/svc/db", "n2", "10.0.1.5")
	web := w.start("test/svc/web", "object ./svc/db", "")
	file := w.files[path(t, "test/svc/web")][0]
	w.startSetter()
	web.block = make(chan struct{})

	w.within(func() { w.status("test/svc/db", "n2", "10.0.1.6") })
	w.within(func() { w.configure("test/svc/web", "", "") })
	assert.True(t, w.m.reread[path(t, "test/svc/web")], "read again once set")
	assert.FileExists(t, file)

	close(web.block)
	w.setDone()
	w.setDone()
	assert.Empty(t, web.allowed())
	assert.NoFileExists(t, file)
	assert.Empty(t, w.m.entries)
	assert.Empty(t, w.m.reread)
}

// A failed set of the filter of rules changed puts the former rules back,
// their filter set again by the next resolution: the slice may hold the
// filter asked.
func TestAFailedSetOfRulesChangedSetsTheFormerAgain(t *testing.T) {
	w := newWorld(t)
	web := w.start("test/svc/web", "node n2", "")
	file := w.files[path(t, "test/svc/web")][0]
	former := w.m.entries[file]
	w.startSetter()
	web.setErr = assert.AnError

	w.within(func() { w.configure("test/svc/web", "node n1", "") })
	w.setDone()
	require.Same(t, former, w.m.entries[file], "the former rules are kept")
	assert.True(t, former.retry, "set again by the next resolution")
}

// Stopping the component ends a set systemd does not answer.
func TestStoppingEndsAFilterBeingSet(t *testing.T) {
	w := newWorld(t)
	w.status("test/svc/db", "n2", "10.0.1.5")
	web := w.start("test/svc/web", "object ./svc/db", "")
	stop, stopped := w.startSetter()
	web.block = make(chan struct{})
	w.within(func() { w.status("test/svc/db", "n2", "10.0.1.6") })
	stop()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the setter waits for systemd past the stop")
	}
}

// A resource given rules since it started keeps its entry while its filter
// is being set, and is recorded once set.
func TestAnAdoptedResourceIsRecordedOnceItsFilterIsSet(t *testing.T) {
	w := newWorld(t)
	w.startSetter()
	web := w.slice(sliceID("test/svc/web"))
	web.members = true
	web.block = make(chan struct{})
	w.within(func() { w.configure("test/svc/web", "node n2", "") })
	file := w.files[path(t, "test/svc/web")][0]
	require.True(t, w.m.isSetting(file), "being set")
	require.Contains(t, w.m.entries, file, "kept while being set")
	close(web.block)
	w.setDone()
	assert.FileExists(t, file)
	assert.Contains(t, web.allowed(), "10.29.0.12")
}

// A resource started again while its filter was being lifted keeps the
// record and the filter of its start: the lift, set after the start, is
// undone.
func TestAStartWhileItsFilterIsBeingLiftedKeepsItsFilter(t *testing.T) {
	w := newWorld(t)
	web := w.start("test/svc/web", "node n2", "")
	file := w.files[path(t, "test/svc/web")][0]
	w.startSetter()
	web.block = make(chan struct{})

	w.within(func() { w.configure("test/svc/web", "", "") })
	require.True(t, w.m.isSetting(file), "being lifted")

	// The rules are given back, and the resource is started again: its
	// start sets its filter, and writes its record.
	w.within(func() { w.configure("test/svc/web", "node n1", "") })
	w.within(func() { w.start("test/svc/web", "node n1", "") })
	started := w.m.entries[file]
	require.NotNil(t, started)

	close(web.block)
	w.setDone()
	assert.FileExists(t, file, "the record of the start is kept")
	require.Same(t, started, w.m.entries[file], "the start is followed")
	require.True(t, w.m.isSetting(file), "the filter of the start being set again")
	w.setDone()
	assert.Contains(t, web.allowed(), "10.29.0.11")
	assert.FileExists(t, file)
	assert.False(t, w.m.isSetting(file))
}

// The rules given back as they were while the filter was being lifted are
// read again once it is: the resource is given its filter again.
func TestRulesGivenBackWhileTheFilterIsBeingLiftedAreSetAgain(t *testing.T) {
	w := newWorld(t)
	web := w.start("test/svc/web", "node n2", "")
	file := w.files[path(t, "test/svc/web")][0]
	w.startSetter()
	web.block = make(chan struct{})

	w.within(func() { w.configure("test/svc/web", "", "") })
	require.True(t, w.m.isSetting(file), "being lifted")
	w.within(func() { w.configure("test/svc/web", "node n2", "") })

	close(web.block)
	w.setDone()
	require.True(t, w.m.isSetting(file), "the filter being set again")
	w.setDone()
	assert.Contains(t, web.allowed(), "10.29.0.12")
	assert.FileExists(t, file)
	assert.Contains(t, w.m.entries, file)
}

// A resource started again while a filter was being set keeps the filter of
// its start: the one set after it is replaced.
func TestAStartWhileItsFilterIsBeingSetKeepsItsFilter(t *testing.T) {
	w := newWorld(t)
	w.status("test/svc/db", "n2", "10.0.1.5")
	web := w.start("test/svc/web", "object ./svc/db", "")
	file := w.files[path(t, "test/svc/web")][0]
	w.startSetter()
	web.block = make(chan struct{})

	w.within(func() { w.status("test/svc/db", "n2", "10.0.1.6") })
	require.True(t, w.m.isSetting(file), "being set")
	w.within(func() { w.configure("test/svc/web", "node n2", "") })
	w.within(func() { w.start("test/svc/web", "node n2", "") })
	started := w.m.entries[file]

	close(web.block)
	w.setDone()
	require.Same(t, started, w.m.entries[file])
	require.True(t, w.m.isSetting(file), "the filter of the start being set again")
	w.setDone()
	assert.Contains(t, web.allowed(), "10.29.0.12")
	assert.NotContains(t, web.allowed(), "10.0.1.6")
	assert.False(t, w.m.isSetting(file))
}

// A resource adopted keeps its entry while its filter is being set, whatever
// its instance says meanwhile: it has no record yet.
func TestAnAdoptedResourceBeingSetIsNotDroppedByAStatus(t *testing.T) {
	w := newWorld(t)
	w.startSetter()
	web := w.slice(sliceID("test/svc/web"))
	web.members = true
	web.block = make(chan struct{})
	w.within(func() { w.configure("test/svc/web", "node n2", "") })
	file := w.files[path(t, "test/svc/web")][0]
	require.True(t, w.m.isSetting(file), "being set")
	w.within(func() { w.m.onEvent(&msgbus.InstanceStatusUpdated{Path: path(t, "test/svc/web"), Node: "n1"}) })
	close(web.block)
	w.setDone()
	assert.Contains(t, web.allowed(), "10.29.0.12")
	assert.FileExists(t, file)
	assert.Contains(t, w.m.entries, file)
}

// A resource adopted and stopped while its filter was being set is not
// recorded once it is: its stop had no record to remove, and its next start
// writes its own.
func TestAnAdoptedResourceStoppedWhileBeingSetIsNotRecorded(t *testing.T) {
	w := newWorld(t)
	w.startSetter()
	web := w.slice(sliceID("test/svc/web"))
	web.members = true
	web.block = make(chan struct{})
	w.within(func() { w.configure("test/svc/web", "node n2", "") })
	file := w.files[path(t, "test/svc/web")][0]
	require.True(t, w.m.isSetting(file), "being set")

	// The stop ends the unit, and finds no record to remove.
	web.members = false
	w.within(func() { w.m.onEvent(&msgbus.InstanceStatusUpdated{Path: path(t, "test/svc/web"), Node: "n1"}) })
	require.Contains(t, w.m.entries, file, "kept while being set")

	close(web.block)
	w.setDone()
	assert.NoFileExists(t, file)
	assert.NotContains(t, w.m.entries, file)
	assert.False(t, w.m.isSetting(file))

	// Its next start is followed as any other.
	started := w.start("test/svc/web", "node n2", "")
	assert.FileExists(t, file)
	require.Contains(t, w.m.entries, file)
	assert.False(t, w.m.entries[file].unrecorded)
	assert.Zero(t, started.sets, "the start set its filter")
}

// The rules changed are kept while their filter is being set, whatever the
// instance says meanwhile: the record is the one of the former rules until
// it is set, and no start wrote it.
func TestRulesChangedBeingSetAreNotTakenForAStart(t *testing.T) {
	w := newWorld(t)
	web := w.start("test/svc/web", "node n2", "")
	file := w.files[path(t, "test/svc/web")][0]
	w.startSetter()
	web.block = make(chan struct{})

	w.within(func() { w.configure("test/svc/web", "node n1", "") })
	require.True(t, w.m.isSetting(file), "being set")
	changed := w.m.entries[file]

	w.within(func() { w.m.onEvent(&msgbus.InstanceStatusUpdated{Path: path(t, "test/svc/web"), Node: "n1"}) })
	require.Same(t, changed, w.m.entries[file], "the rules changed are kept")

	close(web.block)
	w.setDone()
	if w.m.isSetting(file) {
		w.setDone()
	}
	assert.Contains(t, web.allowed(), "10.29.0.11")
	assert.NotContains(t, web.allowed(), "10.29.0.12")
	assert.Equal(t, 1, web.sets, "set once")
	assert.True(t, w.loaded("test/svc/web").HasRules(listOf("node n1", "")), "the rules changed are recorded")
	assert.Empty(t, w.m.again)
	assert.Empty(t, w.m.reread)
}
