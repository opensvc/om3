package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/xconfig"
)

func symsrdfsMigration(t *testing.T, config string, compat uint64) (sets map[string]string, m Migration) {
	t.Helper()
	cfg, err := xconfig.NewObject("", []byte(config))
	require.NoError(t, err)
	m = ObjectMigrationRules.ApplyUpTo(cfg, compat)
	sets = make(map[string]string)
	for _, op := range m.Sets {
		sets[op.Key.String()] = op.Value
	}
	return sets, m
}

const symsrdfsConfig = `[DEFAULT]
nodes = n1 n2

[sync#1]
type = symsrdfs
symdg = dg1
symid@n1 = 000000000001
symid@n2 = 000000000002
rdfg = 5
sync_max_delay = 1h

[sync#10]
type = rsync
src = /a
dst = /a

[disk#2]
type = vg
name = {sync#1.symdg}
start_requires = sync#1(up) sync#10(up)
stop_requires = sync#1

[env]
dg = {sync#1.symdg}
`

func TestASymsrdfsSyncBecomesADisk(t *testing.T) {
	sets, m := symsrdfsMigration(t, symsrdfsConfig, 0)
	assert.Equal(t, map[string]string{
		"disk#1.type":           "symsrdfs",
		"disk#1.symdg":          "dg1",
		"disk#1.symid@n1":       "000000000001",
		"disk#1.symid@n2":       "000000000002",
		"disk#1.rdfg":           "5",
		"disk#2.name":           "{disk#1.symdg}",
		"disk#2.start_requires": "disk#1(up,n/a) sync#10(up)",
		"disk#2.stop_requires":  "disk#1(up,standby,n/a)",
		"env.dg":                "{disk#1.symdg}",
	}, sets)
	assert.Equal(t, []string{"sync#1"}, m.Deletes)
	assert.Equal(t, agentinfo.ConfigCompatDiskSymsrdfs, m.Compat)
	assert.Empty(t, m.Waiting)
}

func TestASymsrdfsSyncTakesAFreeName(t *testing.T) {
	sets, m := symsrdfsMigration(t, "[sync#1]\ntype = symsrdfs\nsymdg = dg1\n[sync#0]\ntype = symsrdfs\nsymdg = dg0\n[disk#1]\ntype = vg\nname = a\n", 0)
	assert.Equal(t, map[string]string{
		"disk#0.type":  "symsrdfs",
		"disk#0.symdg": "dg0",
		"disk#2.type":  "symsrdfs",
		"disk#2.symdg": "dg1",
	}, sets)
	assert.Equal(t, []string{"sync#1", "sync#0"}, m.Deletes)
}

// A node whose agent does not know the disk driver would run the instance
// without its replication.
func TestASymsrdfsSyncIsKeptUntilEveryNodeKnowsTheDisk(t *testing.T) {
	sets, m := symsrdfsMigration(t, symsrdfsConfig+"[task#1]\ntype = host\n", agentinfo.ConfigCompatDiskSymsrdfs-1)
	assert.Equal(t, map[string]string{"task#1.log": "true"}, sets, "the other rules apply")
	assert.Empty(t, m.Deletes)
	assert.Zero(t, m.Compat)
	assert.Len(t, m.Waiting, 1)
}

// A value another rule writes names the disk too.
func TestTheRenameOfASymsrdfsSyncHoldsInWhatTheOtherRulesWrite(t *testing.T) {
	sets, _ := symsrdfsMigration(t, "[DEFAULT]\ndrpnode = n3\ndrpnodes = {sync#1.symdg} n3\n[sync#1]\ntype = symsrdfs\nsymdg = dg1\n", 0)
	assert.Equal(t, "n3 {disk#1.symdg}", sets["drpnodes"])
}

// The rule of the filesystems making their volume writes a disk too, with the
// index of the filesystem.
func TestASymsrdfsSyncLeavesTheDiskAnotherRuleMakes(t *testing.T) {
	sets, m := symsrdfsMigration(t, "[fs#1]\ntype = ext4\ndev = /dev/vg1/lv1\nvg = vg1\nsize = 1g\nmnt = /srv/a\n[sync#1]\ntype = symsrdfs\nsymdg = dg1\n", 0)
	assert.Equal(t, "lv", sets["disk#1.type"])
	assert.Equal(t, "disk#1", sets["fs#1.dev"])
	assert.Equal(t, "symsrdfs", sets["disk#0.type"])
	assert.Equal(t, "dg1", sets["disk#0.symdg"])
	assert.Equal(t, []string{"sync#1"}, m.Deletes)
}
