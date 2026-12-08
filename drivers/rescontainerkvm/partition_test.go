package rescontainerkvm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/plog"
)

type fakeCapper struct {
	limit int64
	err   error
}

func (t fakeCapper) ResourceCap(string, string) (int64, error) { return t.limit, t.err }

// A node libvirt places the guests of out of the process groups is refused a
// guest the object caps, not only one the namespace claims for.
func TestCappedOn(t *testing.T) {
	what, err := cappedOn(nil, "container#1", claim.TypeMemory)
	assert.NoError(t, err)
	assert.Empty(t, what, "no object to ask")

	what, err = cappedOn(fakeCapper{limit: claim.Unbounded}, "container#1", claim.TypeMemory)
	assert.NoError(t, err)
	assert.Empty(t, what)

	what, err = cappedOn(fakeCapper{limit: 1024}, "container#1", claim.TypeCPU)
	assert.NoError(t, err)
	assert.Equal(t, "container#1 is capped on the "+claim.TypeCPU, what)

	failed := errors.New("failed")
	_, err = cappedOn(fakeCapper{err: failed}, "container#1", claim.TypeMemory)
	assert.ErrorIs(t, err, failed)
}

// fakeGuestObject is an object capping its guest and its namespace as told.
type fakeGuestObject struct {
	memCap       int64
	namespaceCap int64

	// pgCapKeyword is a pg_* keyword the configuration of the namespace
	// sets.
	pgCapKeyword string
}

func (t fakeGuestObject) NamespacePGCap() (string, error) { return t.pgCapKeyword, nil }

func (t fakeGuestObject) Log() *plog.Logger                                       { return plog.NewDefaultLogger() }
func (t fakeGuestObject) VarDir() string                                          { return "" }
func (t fakeGuestObject) ResourceByID(string) resource.Driver                     { return nil }
func (t fakeGuestObject) ResourcesByDrivergroups([]driver.Group) resource.Drivers { return nil }
func (t fakeGuestObject) MemCap(string) (int64, error)                            { return t.memCap, nil }
func (t fakeGuestObject) NamespaceMemCap() (int64, error)                         { return t.namespaceCap, nil }

// newCappedGuest returns a guest down of 256m, on a node placing guests in
// partitions, the object and the namespace capping it as told, with the file
// its fake virsh records its calls in.
func newCappedGuest(t *testing.T, memCap, namespaceCap int64) (*T, string) {
	t.Helper()
	_, callsFile := fakeVirsh(t, "shut off", "true", "true")
	previous := partitionCapable
	partitionCapable = func() bool { return true }
	t.Cleanup(func() { partitionCapable = previous })
	r := newStopTestT(t)
	r.Name = "om3-test-capped-guest"
	r.ResourceID = &resourceid.T{Name: "container#1"}
	memory := int64(256 << 20)
	r.Memory = &memory
	r.SetPG(&pg.Config{ID: testGuestGroup})
	r.SetObject(fakeGuestObject{memCap: memCap, namespaceCap: namespaceCap})
	return r, callsFile
}

// A guest of 256m needs 640m, its memory and what qemu takes. A cap below
// that, on its object or on its namespace, is the error its status says while
// it is down, and the start is refused on it before anything is set up: it
// went on, the guest running under a cap the first use of its memory hits.
func TestStartRefusesAGuestItsMemoryCapCanNotHold(t *testing.T) {
	need := int64(256<<20) + claim.GuestMemoryMargin
	cases := map[string]struct {
		memCap       int64
		namespaceCap int64
		want         string
	}{
		"the object caps below the need": {
			memCap:       512 << 20,
			namespaceCap: claim.Unbounded,
			want:         "memory cap 512mi: the guest needs 640mi, its memory and what qemu takes",
		},
		"the namespace caps below the need": {
			memCap:       claim.Unbounded,
			namespaceCap: 512 << 20,
			want:         "memory cap 512mi of the namespace: the guest needs 640mi, its memory and what qemu takes",
		},
		"the object cap holds the guest, the namespace one does not": {
			memCap:       need,
			namespaceCap: need - 1,
			want:         "of the namespace",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, callsFile := newCappedGuest(t, tc.memCap, tc.namespaceCap)
			assert.ErrorContains(t, r.memCapError(), tc.want, "what the status and the provision say")
			assert.ErrorContains(t, r.Start(t.Context()), tc.want)
			assert.Equal(t, "dominfo", calls(t, callsFile), "the start asks the state of the guest and nothing else")
		})
	}
}

// The caps holding the guest, or none, refuse nothing.
func TestAMemoryCapHoldingTheGuestIsNoError(t *testing.T) {
	need := int64(256<<20) + claim.GuestMemoryMargin
	for name, caps := range map[string][2]int64{
		"no cap":             {claim.Unbounded, claim.Unbounded},
		"caps of the need":   {need, need},
		"caps over the need": {1 << 30, 2 << 30},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := newCappedGuest(t, caps[0], caps[1])
			assert.NoError(t, r.memCapError())
		})
	}
}

func (t fakeGuestObject) ResourceCap(string, string) (int64, error) { return t.memCap, nil }

// A virt-install with --xml starts the guest in its process group. One older
// than 3.0, which has no such option, starts it out of the caps until its
// next start: refused when a cap counts on it, said otherwise.
func TestWithPartitionOnAVirtInstallWithoutXML(t *testing.T) {
	previous := hasVirtInstXML
	t.Cleanup(func() { hasVirtInstXML = previous })
	args := []string{"virt-install", "--import"}

	r, _ := newCappedGuest(t, claim.Unbounded, claim.Unbounded)
	hasVirtInstXML = func() bool { return true }
	got, err := r.withPartition(args)
	require.NoError(t, err)
	assert.Contains(t, got, "./resource/partition="+partitionOf(testGuestGroup))

	hasVirtInstXML = func() bool { return false }
	got, err = r.withPartition(args)
	require.NoError(t, err)
	assert.Equal(t, args, got, "nothing counts on the cap")

	r, _ = newCappedGuest(t, 2<<30, claim.Unbounded)
	_, err = r.withPartition(args)
	assert.ErrorContains(t, err, "no --xml option")
	assert.ErrorContains(t, err, "container#1 is capped on the")
}

// A guest with no install phase is the one whose printed definition is the
// one virt-install would have defined: an installer boots another first.
func TestImportsADisk(t *testing.T) {
	cases := map[string]struct {
		args []string
		want bool
	}{
		"an image imported":          {[]string{"virt-install", "--name", "vm1", "--import", "--disk", "/dev/vg/lv"}, true},
		"by its path":                {[]string{"/usr/bin/virt-install", "--import"}, true},
		"a cdrom install":            {[]string{"virt-install", "--cdrom", "/x.iso"}, false},
		"a cdrom said with an equal": {[]string{"virt-install", "--import", "--cdrom=/x.iso"}, false},
		"a location install":         {[]string{"virt-install", "--import", "--location", "http://mirror/"}, false},
		"a network boot":             {[]string{"virt-install", "--import", "--pxe"}, false},
		"a command printing already": {[]string{"virt-install", "--import", "--print-xml"}, false},
		"a dry run":                  {[]string{"virt-install", "--import", "--dry-run"}, false},
		"a script of the operator":   {[]string{"/opt/make-guest", "--import"}, false},
		"no command":                 {nil, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, importsADisk(c.args))
		})
	}
}

// The provision makes the guest itself only on a virt-install with no --xml
// option, for a guest to place in a process group, with no install phase.
func TestDefinesWithoutXML(t *testing.T) {
	previous := hasVirtInstXML
	t.Cleanup(func() { hasVirtInstXML = previous })
	imported := []string{"virt-install", "--import"}
	installed := []string{"virt-install", "--cdrom", "/x.iso"}
	r, _ := newCappedGuest(t, 2<<30, claim.Unbounded)

	hasVirtInstXML = func() bool { return false }
	assert.True(t, r.definesWithoutXML(imported))
	assert.False(t, r.definesWithoutXML(installed), "an installer is left to virt-install")

	hasVirtInstXML = func() bool { return true }
	assert.False(t, r.definesWithoutXML(imported), "virt-install says the partition with --xml")

	hasVirtInstXML = func() bool { return false }
	partitionCapable = func() bool { return false }
	assert.False(t, r.definesWithoutXML(imported), "no partition to say")
}

// fakeOldVirtInstall puts in front of the PATH a virt-install refusing --xml
// as the ones older than 3.0 do, printing a definition on --print-xml, and
// starting a guest otherwise, with a virsh keeping what it is asked and the
// file it is given to define.
func fakeOldVirtInstall(t *testing.T) (callsFile, definedFile string) {
	t.Helper()
	dir := t.TempDir()
	callsFile = filepath.Join(dir, "calls")
	definedFile = filepath.Join(dir, "defined.xml")
	virtInst := `#!/bin/sh
echo "virt-install $*" >> ` + callsFile + `
printxml=false
for arg in "$@"; do
	case "$arg" in
	--xml) echo "virt-install: error: unrecognized arguments: --xml" >&2; exit 2;;
	--print-xml) printxml=true;;
	esac
done
if $printxml; then
	cat <<XML
<domain type="kvm">
  <name>om3-test-capped-guest</name>
  <memory>262144</memory>
</domain>
XML
	exit 0
fi
echo "virt-install started the guest" >> ` + callsFile + `
`
	virsh := `#!/bin/sh
echo "virsh $1" >> ` + callsFile + `
case "$1" in
define) cp "$2" ` + definedFile + `;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "virt-install"), []byte(virtInst), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "virsh"), []byte(virsh), 0755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return callsFile, definedFile
}

// On a virt-install with no --xml option, the provision of a guest imported
// has virt-install print its definition, writes the partition of the process
// group in it, and defines and starts it: virt-install starts no guest out of
// its caps, and is not given the option it refuses.
func TestProvisionDefinedOnAVirtInstallWithoutXML(t *testing.T) {
	r, _ := newCappedGuest(t, 2<<30, claim.Unbounded)
	callsFile, definedFile := fakeOldVirtInstall(t)
	startTimeout := time.Minute
	r.StartTimeout = &startTimeout
	previousXML, previousConfigDir := hasVirtInstXML, configDir
	hasVirtInstXML, configDir = func() bool { return false }, t.TempDir()
	t.Cleanup(func() { hasVirtInstXML, configDir = previousXML, previousConfigDir })
	// What a hypervisor with no vsock device reads at the start.
	require.NoError(t, os.WriteFile(r.configFile(), []byte("<domain/>"), 0600))

	args := []string{"virt-install", "--name", r.Name, "--import", "--disk", "/dev/vg/lv", "--noautoconsole"}
	require.True(t, r.definesWithoutXML(args))
	require.NoError(t, r.provisionDefined(context.Background(), args))

	b, err := os.ReadFile(callsFile)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"virt-install --name " + r.Name + " --import --disk /dev/vg/lv --noautoconsole --print-xml",
		"virsh define",
		"virsh start",
	}, strings.Split(strings.TrimSpace(string(b)), "\n"))

	defined, err := os.ReadFile(definedFile)
	require.NoError(t, err)
	assert.Contains(t, string(defined), "<partition>"+partitionOf(testGuestGroup)+"</partition>")
	assert.Contains(t, string(defined), "<name>"+r.Name+"</name>")
}

// A virt-install printing no definition, or the two of an install, defines
// nothing.
func TestProvisionDefinedRefusesWhatIsNotOneDomain(t *testing.T) {
	r, _ := newCappedGuest(t, 2<<30, claim.Unbounded)
	dir := t.TempDir()
	callsFile := filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "virt-install"), []byte("#!/bin/sh\necho '<domain/><domain/>'\n"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "virsh"), []byte("#!/bin/sh\necho \"$1\" >> "+callsFile+"\n"), 0755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	err := r.provisionDefined(context.Background(), []string{"virt-install", "--import"})
	assert.ErrorContains(t, err, "printed 2 domains")
	assert.NoFileExists(t, callsFile)
}

// A guest defined that does not start is undefined, as virt-install leaves
// no domain of a guest it could not start: left defined, the next provision
// reads the guest as provisioned and makes nothing. The error is the one of
// the start.
func TestProvisionDefinedUndefinesAGuestThatDoesNotStart(t *testing.T) {
	r, _ := newCappedGuest(t, 2<<30, claim.Unbounded)
	callsFile, _ := fakeOldVirtInstall(t)
	virsh := `#!/bin/sh
echo "virsh $*" >> ` + callsFile + `
case "$1" in
start|create) echo "error: Failed to start domain" >&2; exit 1;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(callsFile), "virsh"), []byte(virsh), 0755))
	startTimeout := time.Minute
	r.StartTimeout = &startTimeout
	previousXML, previousConfigDir := hasVirtInstXML, configDir
	hasVirtInstXML, configDir = func() bool { return false }, t.TempDir()
	t.Cleanup(func() { hasVirtInstXML, configDir = previousXML, previousConfigDir })
	require.NoError(t, os.WriteFile(r.configFile(), []byte("<domain/>"), 0600))

	args := []string{"virt-install", "--name", r.Name, "--import", "--disk", "/dev/vg/lv", "--noautoconsole"}
	err := r.provisionDefined(context.Background(), args)
	require.Error(t, err)

	b, rerr := os.ReadFile(callsFile)
	require.NoError(t, rerr)
	calls := strings.Split(strings.TrimSpace(string(b)), "\n")
	require.Len(t, calls, 4)
	assert.True(t, strings.HasPrefix(calls[1], "virsh define "), calls[1])
	assert.True(t, strings.HasPrefix(calls[2], "virsh start ") || strings.HasPrefix(calls[2], "virsh create "), calls[2])
	assert.Equal(t, "virsh undefine "+r.Name, calls[3], "no storage option: the disks are kept")
}
