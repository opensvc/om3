package ipampeers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
)

// A reconcile records what the peers report, and nothing of this node.
func TestReconcileRecordsWhatThePeersReport(t *testing.T) {
	m := newTestManager(t, 2)
	instance.StatusData.Set(testPath(1), "n1", statusWithAddrs("10.0.0.1"))
	instance.StatusData.Set(testPath(1), "n2", statusWithAddrs("10.0.0.2", "10.1.0.2"))
	instance.StatusData.Set(testPath(2), "n3", statusWithAddrs("10.1.0.3"))
	instance.StatusData.Set(testPath(3), "n3", statusWithAddrs())

	m.reconcile()
	expected := []string{
		"lan0 10.0.0.2 n2 ns1/svc/svc1!ip#0",
		"lan1 10.1.0.2 n2 ns1/svc/svc1!ip#0",
		"lan1 10.1.0.3 n3 ns1/svc/svc2!ip#0",
	}
	assert.Equal(t, expected, recorded(t, m))

	m.reconcile()
	assert.Equal(t, expected, recorded(t, m), "a reconcile with nothing to change changes nothing")
}

// A status event changes the records of its instance only, whether the
// records are known or not.
func TestStatusEventSetsTheRecords(t *testing.T) {
	for _, known := range []bool{true, false} {
		m := newTestManager(t, 2)
		instance.StatusData.Set(testPath(1), "n2", statusWithAddrs("10.0.0.2", "10.1.0.2"))
		instance.StatusData.Set(testPath(2), "n3", statusWithAddrs("10.1.0.3"))
		m.reconcile()
		if !known {
			m.records = nil
		}

		// an address released, another taken
		m.setRecords("n2", testPath(1), *statusWithAddrs("10.0.0.2", "10.0.0.9"))
		assert.Equal(t, []string{
			"lan0 10.0.0.2 n2 ns1/svc/svc1!ip#0",
			"lan0 10.0.0.9 n2 ns1/svc/svc1!ip#0",
			"lan1 10.1.0.3 n3 ns1/svc/svc2!ip#0",
		}, recorded(t, m), "known=%v", known)

		// the same status again
		m.setRecords("n2", testPath(1), *statusWithAddrs("10.0.0.2", "10.0.0.9"))
		assert.Len(t, recorded(t, m), 3, "known=%v", known)

		// the instance deleted
		m.setRecords("n2", testPath(1), instance.Status{})
		assert.Equal(t, []string{"lan1 10.1.0.3 n3 ns1/svc/svc2!ip#0"}, recorded(t, m), "known=%v", known)

		// this node is not recorded
		m.setRecords("n1", testPath(4), *statusWithAddrs("10.0.0.4"))
		assert.Len(t, recorded(t, m), 1, "known=%v", known)
	}
}

// The records kept are what the directories hold after every change the
// manager makes: the events and the reconciles.
func TestTheRecordsKeptAreTheOnesOfTheDirectories(t *testing.T) {
	m := newTestManager(t, 2)
	check := func(msg string) {
		t.Helper()
		kept := m.records
		require.NotNil(t, kept, msg)
		m.loadRecords()
		assert.Equal(t, m.records, kept, msg)
	}
	instance.StatusData.Set(testPath(1), "n2", statusWithAddrs("10.0.0.2", "10.1.0.2"))
	instance.StatusData.Set(testPath(2), "n3", statusWithAddrs("10.1.0.3"))
	m.reconcile()
	check("after a reconcile")
	m.setRecords("n2", testPath(1), *statusWithAddrs("10.0.0.2", "10.0.0.9"))
	check("after an address changed")
	m.setRecords("n3", testPath(5), *statusWithAddrs("10.0.0.5"))
	check("after an instance added")
	m.setRecords("n2", testPath(1), instance.Status{})
	check("after an instance deleted")
	assert.Len(t, m.records, 2)
}

// A record changed behind the manager is not seen by a status event, which
// compares with the records kept: the next reconcile reads the directories
// and puts it back.
func TestAReconcileRepairsARecordRemovedBehindTheManager(t *testing.T) {
	m := newTestManager(t, 1)
	st := statusWithAddrs("10.0.0.2")
	instance.StatusData.Set(testPath(1), "n2", st)
	m.reconcile()
	require.Len(t, recorded(t, m), 1)

	removeRecord(t, "lan0", "10.0.0.2")
	m.setRecords("n2", testPath(1), *st)
	assert.Empty(t, recorded(t, m), "the event trusts the records kept")

	m.reconcile()
	assert.Equal(t, []string{"lan0 10.0.0.2 n2 ns1/svc/svc1!ip#0"}, recorded(t, m))
}

// An address is one record, whoever reports it: the instance taking it
// over owns the record, and the one it was taken from records it again when
// it reports it again.
func TestAnAddressMovingBetweenInstances(t *testing.T) {
	m := newTestManager(t, 1)
	instance.StatusData.Set(testPath(1), "n2", statusWithAddrs("10.0.0.2"))
	m.reconcile()

	// n3 takes the address before n2 says it released it
	m.setRecords("n3", testPath(1), *statusWithAddrs("10.0.0.2"))
	assert.Equal(t, []string{"lan0 10.0.0.2 n3 ns1/svc/svc1!ip#0"}, recorded(t, m))

	// n2 reports it again: the record is the one of n2 again
	m.setRecords("n2", testPath(1), *statusWithAddrs("10.0.0.2"))
	assert.Equal(t, []string{"lan0 10.0.0.2 n2 ns1/svc/svc1!ip#0"}, recorded(t, m))

	// n3 reports it, then n2 says it holds nothing: the record of n3 stays
	m.setRecords("n3", testPath(1), *statusWithAddrs("10.0.0.2"))
	m.setRecords("n2", testPath(1), *statusWithAddrs())
	assert.Equal(t, []string{"lan0 10.0.0.2 n3 ns1/svc/svc1!ip#0"}, recorded(t, m))

	kept := m.records
	m.loadRecords()
	assert.Equal(t, m.records, kept)
}
