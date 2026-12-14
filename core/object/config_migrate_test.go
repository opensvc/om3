package object

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/hostname"
)

func migrationOf(t *testing.T, config string) Migration {
	t.Helper()
	p, err := naming.ParsePath("test/svc/foo")
	require.NoError(t, err)
	o, err := NewSvc(p, WithConfigData([]byte(config)), WithVolatile(true))
	require.NoError(t, err)
	return MigrateConfig(o.config)
}

func setOf(m Migration, k string) (string, bool) {
	for _, op := range m.Sets {
		if op.Key.String() == k {
			return op.Value, true
		}
	}
	return "", false
}

func unset(m Migration, k string) bool {
	for _, key := range m.Unsets {
		if key.String() == k {
			return true
		}
	}
	return false
}

// The filesystem driver of om2 made the volume it mounted. om3 describes that
// volume as a resource of its own, which is what makes it something the rest
// of om can see.
func TestAFilesystemThatMadeItsVolumeBecomesTwoResources(t *testing.T) {
	m := migrationOf(t, `
[fs#2]
type = ext4
dev = /dev/testvg/data
mnt = /srv/data
vg = testvg
size = 20g
create_options = -m 1
`)
	assert.Equal(t, "lv", must(t, m, "disk#2.type"))
	assert.Equal(t, "data", must(t, m, "disk#2.name"), "the volume is the last element of the device path")
	assert.Equal(t, "testvg", must(t, m, "disk#2.vg"))
	assert.Equal(t, "20g", must(t, m, "disk#2.size"))
	assert.Equal(t, "-m 1", must(t, m, "disk#2.create_options"),
		"om2 passed these to the volume create command, not to mkfs")
	assert.Equal(t, "disk#2", must(t, m, "fs#2.dev"))

	for _, k := range []string{"fs#2.vg", "fs#2.size", "fs#2.create_options"} {
		assert.Truef(t, unset(m, k), "%s is left behind", k)
	}
	assert.False(t, unset(m, "fs#2.mnt"), "what the filesystem still reads stays")
}

// A share of a volume group is a size om cannot count. Where the group is a
// resource of the object, it becomes arithmetic over what that resource
// reports, which om resolves itself and can grow.
func TestAShareOfAGroupOmHoldsBecomesArithmetic(t *testing.T) {
	const config = `
[disk#1]
type = vg
name = testvg
pvs = /dev/sdb

[fs#2]
type = ext4
dev = /dev/testvg/data
mnt = /srv/data
vg = testvg
size = 60%FREE

[fs#3]
type = xfs
dev = /dev/testvg/logs
mnt = /srv/logs
vg = testvg
size = 100%VG
`
	m := migrationOf(t, config)
	assert.Equal(t, "$(60% * {disk#1.free})", must(t, m, "disk#2.size"))
	assert.Equal(t, "$(100% * {disk#1.capacity})", must(t, m, "disk#3.size"),
		"a share of the whole group is a share of what it holds")
	assert.Equal(t, "testvg", must(t, m, "disk#3.vg"))
	assert.Empty(t, m.Notes[0:0])
}

// Where om holds no resource for the group, the share is carried over as it
// stands: it still makes the volume it always made, and the configuration
// says so.
func TestAShareOfAGroupOmDoesNotHoldIsKept(t *testing.T) {
	m := migrationOf(t, `
[fs#2]
type = ext4
dev = /dev/testvg/data
mnt = /srv/data
vg = testvg
size = 60%FREE
`)
	assert.Equal(t, "60%FREE", must(t, m, "disk#2.size"))
	assert.Contains(t, m.Notes[0], "om does not hold")
}

// A keyword written for one node moves with the node it was written for.
func TestAScopedSizeMovesWithItsScope(t *testing.T) {
	m := migrationOf(t, `
[fs#2]
type = ext4
dev = /dev/testvg/data
mnt = /srv/data
vg = testvg
size@node1 = 10g
size@node2 = 20g
`)
	assert.Equal(t, "10g", must(t, m, "disk#2.size@node1"))
	assert.Equal(t, "20g", must(t, m, "disk#2.size@node2"))
	assert.True(t, unset(m, "fs#2.size@node1"))
	assert.True(t, unset(m, "fs#2.size@node2"))
}

// A configuration keeps what nothing can migrate for it, and hears why: a
// volume group named for one node only says nothing about the others.
func TestWhatCannotBeMigratedIsSaidAndLeftAlone(t *testing.T) {
	m := migrationOf(t, `
[fs#2]
type = ext4
dev = /dev/mapper/mpatha
mnt = /srv/data
vg@node1 = testvg
size = 20g
`)
	assert.Empty(t, m.Sets)
	assert.Empty(t, m.Unsets)
	require.Len(t, m.Refusals, 1)
	assert.Contains(t, m.Refusals[0], "neither fs#2.vg nor fs#2.dev says which volume group")
}

// A size with no volume group to carve it from made no volume in om2, which
// only made one when a volume group was named.
func TestASizeWithNoVolumeGroupMadeNoVolume(t *testing.T) {
	m := migrationOf(t, `
[fs#2]
type = ext4
dev = /dev/testvg/data
mnt = /srv/data
size = 20g
`)
	assert.Empty(t, m.Sets)
	assert.Empty(t, m.Unsets)
	assert.Empty(t, m.Refusals)
}

// A filesystem that never made a volume has nothing to migrate.
func TestAFilesystemThatMadeNoVolumeIsLeftAlone(t *testing.T) {
	m := migrationOf(t, `
[fs#2]
type = ext4
dev = /dev/testvg/data
mnt = /srv/data
`)
	assert.Empty(t, m.Sets)
	assert.Empty(t, m.Unsets)
	assert.Empty(t, m.Refusals)
}

// The resource index of the filesystem is used for the volume, so that what
// belongs together reads together, unless something else has it.
func TestTheVolumeTakesTheIndexOfTheFilesystem(t *testing.T) {
	m := migrationOf(t, `
[disk#2]
type = loop
file = /var/lib/opensvc/pool/loop1/foo.img
size = 1g

[fs#2]
type = ext4
dev = /dev/testvg/data
mnt = /srv/data
vg = testvg
size = 20g
`)
	_, ok := setOf(m, "disk#fs2.type")
	assert.True(t, ok, "the index is taken, so the volume is named after the filesystem")
	assert.Equal(t, "disk#fs2", must(t, m, "fs#2.dev"))
}

func must(t *testing.T, m Migration, k string) string {
	t.Helper()
	v, ok := setOf(m, k)
	require.Truef(t, ok, "%s is not set", k)
	return v
}

// The size of a tmpfs a shm pool made moves from its mount options to its size
// keyword, pointed at the size the volume is claimed with, as the pool makes
// it now, and the mode to its mode keyword. Nothing else is left in the mount
// options, which go.
func TestTheTmpfsOfAVolumeIsSizedByItsClaim(t *testing.T) {
	m := migrationOf(t, `
[DEFAULT]
size = 1mi

[fs#0]
type = tmpfs
dev = none
mnt = /srv/v1
mnt_opt = mode=700,size=1m
`)
	assert.Equal(t, "{DEFAULT.size}", must(t, m, "fs#0.size"))
	assert.Equal(t, "700", must(t, m, "fs#0.mode"))
	assert.True(t, unset(m, "fs#0.mnt_opt"), "nothing is left in the mount options")
	assert.Empty(t, m.Refusals)
}

// A volume whose tmpfs was mounted at another size than it is claimed with is
// mounted at the claimed size from then on, which is what a resize asked for
// and a remount did not keep. The migration says so.
func TestATmpfsMountedShortOfItsClaimSaysItWillGrow(t *testing.T) {
	m := migrationOf(t, `
[DEFAULT]
size = 2097152

[fs#0]
type = tmpfs
dev = none
mnt = /srv/v1
mnt_opt = size=1m,mode=711
`)
	assert.Equal(t, "{DEFAULT.size}", must(t, m, "fs#0.size"))
	assert.Equal(t, "711", must(t, m, "fs#0.mode"))
	assert.Contains(t, m.Notes, "fs#0 was mounted at 1mi, and the volume is configured at 2mi: it is mounted at 2mi from now on")
}

// The tmpfs of a service holds its own size, which moves to its keyword as a
// number, and the options the migration does not own stay in mnt_opt.
func TestTheTmpfsOfAServiceKeepsItsOwnSize(t *testing.T) {
	m := migrationOf(t, `
[fs#1]
type = tmpfs
dev = none
mnt = /srv/scratch
mnt_opt = noexec,size=512k,nosuid
`)
	assert.Equal(t, "512ki", must(t, m, "fs#1.size"))
	assert.Equal(t, "noexec,nosuid", must(t, m, "fs#1.mnt_opt"))
	_, ok := setOf(m, "fs#1.mode")
	assert.False(t, ok, "no mode was said, so none is written")
}

// A share of the memory is a size om cannot count, so it stays where it is,
// and the migration says why. A mount option a keyword already overrides is
// dropped: the mount ignored it.
func TestATmpfsSizeOmCannotCountIsKept(t *testing.T) {
	m := migrationOf(t, `
[fs#1]
type = tmpfs
dev = none
mnt = /srv/scratch
mnt_opt = size=50%,mode=700
mode = 750
`)
	_, ok := setOf(m, "fs#1.size")
	assert.False(t, ok)
	assert.Equal(t, "size=50%", must(t, m, "fs#1.mnt_opt"))
	assert.Len(t, m.Refusals, 1)
	assert.Contains(t, m.Refusals[0], "size=50% is kept")
	_, ok = setOf(m, "fs#1.mode")
	assert.False(t, ok, "the mode keyword is there already")
}

// A mount option scoped to a node moves to the keyword scoped to that node.
func TestAScopedTmpfsSizeMovesToTheScopedKeyword(t *testing.T) {
	m := migrationOf(t, `
[fs#1]
type = tmpfs
dev = none
mnt = /srv/scratch
mnt_opt = size=1g
mnt_opt@n2 = size=2g
`)
	assert.Equal(t, "1gi", must(t, m, "fs#1.size"))
	assert.Equal(t, "2gi", must(t, m, "fs#1.size@n2"))
	assert.True(t, unset(m, "fs#1.mnt_opt"))
	assert.True(t, unset(m, "fs#1.mnt_opt@n2"))
}

// An om2 configuration often declares the volume as a disk.lv resource too,
// the filesystem still carrying the keywords that made it. The volume is that
// resource's: no other is made, which would declare it twice and fail to
// create it, and the filesystem mounts what that resource exposes.
func TestAFilesystemMakingAVolumeDeclaredAlreadyUsesIt(t *testing.T) {
	m := migrationOf(t, `
[disk#0]
type = loop
file = /opt/{name}.img
size = 512m

[disk#1]
type = vg
name = {name}
pvs = {disk#0.exposed_devs[0]}

[disk#2]
type = lv
name = root
vg = {disk#1.name}
size = 128m

[fs#0]
type = ext4
mnt = /opt/{name}
dev = /dev/{name}/root
size = 128M
vg = {disk#1.exposed_devs[0]}
`)
	for _, op := range m.Sets {
		assert.NotContains(t, op.Key.Section, "disk#fs", "no other volume is made: %s", op.Key)
	}
	assert.Equal(t, "disk#2", must(t, m, "fs#0.dev"))
	for _, k := range []string{"fs#0.vg", "fs#0.size"} {
		assert.Truef(t, unset(m, k), "%s is left behind", k)
	}
	assert.Empty(t, m.Refusals)
}

// The vg keyword of a filesystem naming a disk.vg resource by reference, any
// keyword of it, names the group of that resource: the volume made is in
// {disk#N.name}, not in what the reference evaluates to, as the volumes the
// group exposes.
func TestAVolumeGroupNamedByReferenceIsTheGroupOfTheResource(t *testing.T) {
	m := migrationOf(t, `
[disk#1]
type = vg
name = datavg
pvs = /dev/sdb

[fs#3]
type = ext4
mnt = /srv/data
dev = /dev/datavg/data
size = 1g
vg = {disk#1.exposed_devs[0]}
`)
	assert.Equal(t, "lv", must(t, m, "disk#3.type"))
	assert.Equal(t, "{disk#1.name}", must(t, m, "disk#3.vg"))
	assert.Equal(t, "disk#3", must(t, m, "fs#3.dev"))
}

// A reference to a disk resource holding no volume group names no group:
// the filesystem is left as it is, and the migration says why.
func TestAVolumeGroupNamedByReferenceToAnotherResourceIsRefused(t *testing.T) {
	m := migrationOf(t, `
[disk#0]
type = loop
file = /opt/x.img
size = 512m

[fs#3]
type = ext4
mnt = /srv/data
dev = /dev/datavg/data
size = 1g
vg = {disk#0.exposed_devs[0]}
`)
	_, made := setOf(m, "disk#3.type")
	assert.False(t, made)
	require.Len(t, m.Refusals, 1)
	assert.Contains(t, m.Refusals[0], "fs#3.vg")
}

// A disk.lv naming its volume otherwise on some nodes declares a volume the
// unscoped name does not say: the filesystem is not pointed at it, which
// could mount another volume on those nodes, and no other volume is made
// either. The migration says to do it by hand.
func TestAVolumeDeclaredWithNodeScopedNamesIsLeftToTheOperator(t *testing.T) {
	m := migrationOf(t, `
[disk#1]
type = vg
name = datavg
pvs = /dev/sdb

[disk#2]
type = lv
name = data
name@node2 = other
vg = {disk#1.name}
size = 1g

[fs#0]
type = ext4
mnt = /srv/data
dev = /dev/datavg/data
size = 1g
vg = datavg
`)
	_, set := setOf(m, "fs#0.dev")
	assert.False(t, set, "the filesystem is not pointed at the volume")
	for _, op := range m.Sets {
		assert.NotContains(t, op.Key.Section, "disk#fs", "no other volume is made: %s", op.Key)
	}
	require.Len(t, m.Refusals, 1)
	assert.Contains(t, m.Refusals[0], "otherwise on some nodes")
}

// The variables read from datastores are lines of the environment keyword,
// which say the sec or the cfg each is read from, after what the keyword had,
// configs before secrets, the scope of a keyword kept.
func TestTheEnvironmentKeywordsBecomeEnvironmentLines(t *testing.T) {
	m := migrationOf(t, `[app#1]
type = simple
start = /bin/true
environment = SLIP=slob
configs_environment = OC3_FOO=oc3/bar
secrets_environment = OC3_DB_PASSWORD=oc3/db_password sec1/*
secrets_environment@n1 = TOKEN=tok/n1
environment@n2 = SLIP=n2
`)
	v, ok := setOf(m, "app#1.environment")
	require.True(t, ok)
	assert.Equal(t, "SLIP=slob\nOC3_FOO from ./cfg/oc3 key bar\nOC3_DB_PASSWORD from ./sec/oc3 key db_password\n* from ./sec/sec1 key *", v)
	// Each node keeps the variables of every keyword it had, its own
	// value or the one of every node.
	v, ok = setOf(m, "app#1.environment@n1")
	require.True(t, ok)
	assert.Equal(t, "SLIP=slob\nOC3_FOO from ./cfg/oc3 key bar\nTOKEN from ./sec/tok key n1", v)
	v, ok = setOf(m, "app#1.environment@n2")
	require.True(t, ok)
	assert.Equal(t, "SLIP=n2\nOC3_FOO from ./cfg/oc3 key bar\nOC3_DB_PASSWORD from ./sec/oc3 key db_password\n* from ./sec/sec1 key *", v)
	for _, k := range []string{"app#1.configs_environment", "app#1.secrets_environment", "app#1.secrets_environment@n1"} {
		assert.True(t, unset(m, k), k)
	}
}

// An item no agent read as a key reference is said, and its keyword kept.
func TestAnEnvironmentItemNotAReferenceIsLeftAlone(t *testing.T) {
	m := migrationOf(t, `[app#1]
type = simple
start = /bin/true
secrets_environment = A=nokey
`)
	_, ok := setOf(m, "app#1.environment")
	assert.False(t, ok)
	assert.False(t, unset(m, "app#1.secrets_environment"))
	require.Len(t, m.Refusals, 1)
	assert.Contains(t, m.Refusals[0], "A=nokey")
}

// An item the environment keyword could not read is said, and its keyword
// kept: a name no variable has, or a pattern for a named variable.
func TestAnEnvironmentItemTheKeywordCannotReadIsLeftAlone(t *testing.T) {
	for _, item := range []string{"A-B=oc3/x", "=oc3/x", "A=oc3/x*"} {
		m := migrationOf(t, `[app#1]
type = simple
start = /bin/true
secrets_environment = `+item+`
`)
		_, ok := setOf(m, "app#1.environment")
		assert.False(t, ok, item)
		assert.False(t, unset(m, "app#1.secrets_environment"), item)
		require.Len(t, m.Refusals, 1, item)
	}
}

// A node of a group of nodes keeps the variables the keyword written for the
// group gave it, when another of the keywords is written for the node.
func TestTheEnvironmentOfANodeFollowsItsGroupOfNodes(t *testing.T) {
	// The nodes of the object are the cluster nodes, this one here.
	n1 := hostname.Hostname()
	m := migrationOf(t, `[DEFAULT]
nodes = `+n1+`

[app#1]
type = simple
start = /bin/true
environment = A=0
environment@nodes = A=1
secrets_environment@`+n1+` = T=tok/k
secrets_environment@n3 = T=tok/drp
`)
	v, ok := setOf(m, "app#1.environment@"+n1)
	require.True(t, ok)
	assert.Equal(t, "A=1\nT from ./sec/tok key k", v)
	v, ok = setOf(m, "app#1.environment@n3")
	require.True(t, ok)
	assert.Equal(t, "A=0\nT from ./sec/tok key drp", v)
	_, ok = setOf(m, "app#1.environment@nodes")
	assert.False(t, ok, "unchanged")
	assert.Empty(t, m.Refusals)
}

// A scope whose keywords say no variable is written empty, not to take the
// ones of a wider scope.
func TestAnEmptyScopeStaysEmpty(t *testing.T) {
	m := migrationOf(t, `[app#1]
type = simple
start = /bin/true
secrets_environment = T=tok/k
secrets_environment@n1 =
`)
	v, ok := setOf(m, "app#1.environment@n1")
	require.True(t, ok)
	assert.Equal(t, "", v)
	v, ok = setOf(m, "app#1.environment")
	require.True(t, ok)
	assert.Equal(t, "T from ./sec/tok key k", v)
}

// The presnap_trigger and postsnap_trigger of v2 are dropped, in any section
// and for any scope, the migration saying om runs no hook around the
// snapshots of the sync resources: kept, they would be unknown keywords.
func TestTheSnapTriggersAreDropped(t *testing.T) {
	m := migrationOf(t, `
[DEFAULT]
nodes = `+hostname.Hostname()+`
presnap_trigger = /bin/true
postsnap_trigger@`+hostname.Hostname()+` = /bin/true
pre_start = /bin/true

[sync#1]
type = zfs
src = pool/src
dst = pool/dst
postsnap_trigger = /bin/true
`)
	for _, k := range []string{
		// A key of DEFAULT says no section.
		"presnap_trigger",
		"postsnap_trigger@" + hostname.Hostname(),
		"sync#1.postsnap_trigger",
	} {
		assert.True(t, unset(m, k), "%s is dropped", k)
	}
	assert.False(t, unset(m, "pre_start"), "the other triggers are kept")
	notes := 0
	for _, n := range m.Notes {
		if strings.Contains(n, "no hook around the snapshots") {
			notes++
		}
	}
	assert.Equal(t, 3, notes, "%v", m.Notes)
}

// The delay_snap tag v2 read on a sync resource becomes its delay_snap
// keyword, for the scope the tags were written for, and leaves the tags,
// unset when it was the only one.
func TestTheDelaySnapTagBecomesAKeyword(t *testing.T) {
	node := hostname.Hostname()
	m := migrationOf(t, `
[DEFAULT]
nodes = `+node+`

[sync#1]
type = rsync
src = /srv/a/
snap = true
tags = delay_snap

[sync#2]
type = rsync
src = /srv/b/
snap = true
tags = nightly delay_snap other
tags@`+node+` = delay_snap

[sync#3]
type = zfs
src = pool/a
dst = pool/a
tags = delay_snap

[sync#4]
type = btrfs
src = fs1:data
target = nodes
tags = delay_snap

[sync#5]
type = zfssnap
dataset = pool/a
tags = delay_snap

[app#1]
tags = delay_snap
`)
	v, ok := setOf(m, "sync#1.delay_snap")
	require.True(t, ok)
	assert.Equal(t, "true", v)
	assert.True(t, unset(m, "sync#1.tags"), "the only tag: unset")

	v, ok = setOf(m, "sync#2.tags")
	require.True(t, ok)
	assert.Equal(t, "nightly other", v)
	v, ok = setOf(m, "sync#2.delay_snap")
	require.True(t, ok)
	assert.Equal(t, "true", v)
	v, ok = setOf(m, "sync#2.delay_snap@"+node)
	require.True(t, ok, "for the scope of the tags")
	assert.Equal(t, "true", v)
	assert.True(t, unset(m, "sync#2.tags@"+node))

	for _, section := range []string{"sync#3", "sync#4"} {
		v, ok = setOf(m, section+".delay_snap")
		require.True(t, ok, "%s: sync.zfs and sync.btrfs read the keyword too", section)
		assert.Equal(t, "true", v)
		assert.True(t, unset(m, section+".tags"))
	}

	_, ok = setOf(m, "sync#5.delay_snap")
	assert.False(t, ok, "a sync type with no delay_snap keyword keeps its tags")
	assert.False(t, unset(m, "sync#5.tags"))

	_, ok = setOf(m, "app#1.delay_snap")
	assert.False(t, ok, "a resource other than a sync keeps its tags")
}

// A registry_creds is reported and kept: the registry object replacing it
// holds credentials no rule writes.
func TestObjectMigrationReportsRegistryCreds(t *testing.T) {
	m := migrationOf(t, "[container#1]\ntype = docker\nimage = alpine\nregistry_creds = creds\n")
	require.Len(t, m.Refusals, 1)
	assert.Contains(t, m.Refusals[0], "container#1.registry_creds = creds is kept: a registry object replaces it")
	assert.Empty(t, m.Unsets)
}

// A task relying on the log default of v2, true, is given it: om defaults
// log to false, and would no longer log the outputs of its runs. A task
// saying what it wants is left alone, and one saying it for a node only is
// given the default for the other nodes.
func TestATaskSettingNoLogKeepsTheDefaultOfV2(t *testing.T) {
	node := hostname.Hostname()
	m := migrationOf(t, `
[DEFAULT]
nodes = `+node+`

[task#default]
type = host
command = /bin/true

[task#quiet]
type = host
command = /bin/true
log = false

[task#logged]
type = docker
image = alpine
command = /bin/true
log = true

[task#scoped]
type = host
command = /bin/true
log@`+node+` = false

[app#1]
start = /bin/true
`)
	for _, section := range []string{"task#default", "task#scoped"} {
		v, ok := setOf(m, section+".log")
		require.True(t, ok, "%s sets no log", section)
		assert.Equal(t, "true", v)
	}
	for _, k := range []string{"task#quiet.log", "task#logged.log", "task#scoped.log@" + node, "app#1.log"} {
		_, ok := setOf(m, k)
		assert.False(t, ok, "%s is left alone", k)
	}
	notes := 0
	for _, n := range m.Notes {
		if strings.Contains(n, "the default of v2") {
			notes++
		}
	}
	assert.Equal(t, 2, notes, "%v", m.Notes)
}

// A task setting no log reads the one of the DEFAULT section, as it did in
// v2: the object said what its tasks log, and a log = true written in the
// task would win over it. A DEFAULT saying log for a node only is not
// overridden either, and the task is reported, as the default of v2 is lost
// on the other nodes.
func TestATaskInheritingLogFromDefaultIsLeftAlone(t *testing.T) {
	node := hostname.Hostname()
	config := func(log string) string {
		return `
[DEFAULT]
nodes = ` + node + `
` + log + `

[task#inherits]
type = host
command = /bin/true

[task#says]
type = host
command = /bin/true
log = true

[task#scoped]
type = host
command = /bin/true
log@` + node + ` = true
`
	}
	for _, log := range []string{"log = false", "log = true", "log = {env.quiet}", "log = false\nlog@" + node + " = true"} {
		m := migrationOf(t, config(log))
		assert.Empty(t, m.Sets, "DEFAULT.%s", log)
		assert.Empty(t, m.Notes, "DEFAULT.%s", log)
		assert.Empty(t, m.Refusals, "DEFAULT.%s", log)
	}
	for _, scope := range []string{node, "nodes"} {
		m := migrationOf(t, config("log@"+scope+" = false"))
		assert.Empty(t, m.Sets, "DEFAULT.log@%s", scope)
		require.Len(t, m.Refusals, 2, "%v", m.Refusals)
		assert.Contains(t, m.Refusals[0], "task#inherits.log is not set to true, the default of v2: it would override DEFAULT.log@"+scope)
		assert.Contains(t, m.Refusals[1], "task#scoped.log is not set to true")
	}
}

// The drpnode of v2 is written first in drpnodes, moved there when drpnodes
// lists it already, and dropped. A scoped one is reported and kept.
func TestMigrateDRPNode(t *testing.T) {
	for _, c := range []struct {
		name, config, drpnodes, note string
	}{
		{
			name:     "drpnode alone",
			config:   "[DEFAULT]\nnodes = n1 n2\ndrpnode = n3\n",
			drpnodes: "n3",
			note:     "drpnode becomes drpnodes = n3",
		},
		{
			name:     "drpnode beside drpnodes",
			config:   "[DEFAULT]\nnodes = n1 n2\ndrpnode = n3\ndrpnodes = n4 n5\n",
			drpnodes: "n3 n4 n5",
			note:     "drpnode becomes drpnodes = n3 n4 n5",
		},
		{
			name:     "drpnode listed in drpnodes",
			config:   "[DEFAULT]\nnodes = n1 n2\ndrpnode = n4\ndrpnodes = n3 n4 n5\n",
			drpnodes: "n4 n3 n5",
			note:     "drpnode becomes drpnodes = n4 n3 n5",
		},
		{
			name:   "drpnode listed first in drpnodes",
			config: "[DEFAULT]\nnodes = n1 n2\ndrpnode = n3\ndrpnodes = n3 n4\n",
			note:   "drpnode is dropped: drpnodes lists n3 first already",
		},
		{
			name:   "empty drpnode",
			config: "[DEFAULT]\nnodes = n1 n2\ndrpnode =\n",
			note:   "drpnode is dropped: it names no node",
		},
	} {
		m := migrationOf(t, c.config)
		assert.True(t, unset(m, "drpnode"), "%s: %v", c.name, m.Unsets)
		v, ok := setOf(m, "drpnodes")
		assert.Equal(t, c.drpnodes != "", ok, c.name)
		assert.Equal(t, c.drpnodes, v, c.name)
		assert.Contains(t, m.Notes, c.note, c.name)
	}

	m := migrationOf(t, "[DEFAULT]\nnodes = n1 n2\ndrpnode@n1 = n3\n")
	assert.Empty(t, m.Unsets)
	assert.True(t, refusedAbout(m, "drpnode@n1 is kept"), "%v", m.Refusals)

	m = migrationOf(t, "[DEFAULT]\nnodes = n1 n2\ndrpnodes = n3\n")
	_, ok := setOf(m, "drpnodes")
	assert.False(t, ok, "no drpnode, nothing to write")
}
