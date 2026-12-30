package resdisksymsrdfs

import (
	"bytes"
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/plog"
)

func TestTheStateOfThePairsIsTold(t *testing.T) {
	b, err := os.ReadFile("./testdata/symdrf_query")
	require.NoError(t, err)
	var data XRDFQuery
	require.NoError(t, xml.Unmarshal(b, &data))
	assert.Equal(t, "Synchronous/Synchronized", data.DG.PairState())
}

func TestTheLabelNamesTheArrayAndTheDeviceGroup(t *testing.T) {
	drv := &T{SymID: "000000000193", SymDG: "DG1", RDFG: 5}
	assert.Equal(t, "srdf/s symid:000000000193 dg:DG1 rdfg:5", drv.Label(context.Background()))
}

// setCommand replaces a symcli command by a sh script for the test.
func setCommand(t *testing.T, name *string, body string) {
	t.Helper()
	script := filepath.Join(t.TempDir(), "symcli")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\n"+body), 0755))
	prev := *name
	*name = script
	t.Cleanup(func() { *name = prev })
}

// The paths are what the start sets read-write, the identifier of a device is
// a free text.
func TestTheDevicesOfTheGroupAreTheirPaths(t *testing.T) {
	setCommand(t, &syminq, "cat <<EOF\n"+`<SymCLI_ML>
<Inquiry><Dev_Info><pd_name>/dev/mapper/a</pd_name><dev_name>003AD</dev_name><symid>000000000193</symid><dev_ident_name>DATA</dev_ident_name></Dev_Info></Inquiry>
<Inquiry><Dev_Info><pd_name>/dev/sdq</pd_name><dev_name>003AD</dev_name><symid>000000000193</symid><dev_ident_name>DATA</dev_ident_name></Dev_Info></Inquiry>
<Inquiry><Dev_Info><pd_name>/dev/sdz</pd_name><dev_name>00001</dev_name><symid>000000000193</symid><dev_ident_name>OTHER</dev_ident_name></Dev_Info></Inquiry>
</SymCLI_ML>`+"\nEOF\n")
	wd, err := os.Getwd()
	require.NoError(t, err)
	setCommand(t, &symdg, "cat "+filepath.Join(wd, "testdata/symdg_x_list_ld")+"\n")
	l, err := (&T{SymDG: "DG1"}).listPD(context.Background(), "000000000193")
	require.NoError(t, err)
	assert.Equal(t, []string{"/dev/mapper/a", "/dev/sdq"}, l)

	// The list is read when the command says a failure with no error text.
	setCommand(t, &symdg, "cat "+filepath.Join(wd, "testdata/symdg_x_list_ld")+"\nexit 1\n")
	l, err = (&T{SymDG: "DG1"}).listPD(context.Background(), "000000000193")
	require.NoError(t, err)
	assert.Equal(t, []string{"/dev/mapper/a", "/dev/sdq"}, l)
}

// Two arrays may have a device of the same number: the start sets the one of the
// array of the group read-write, however the symid keyword is written. A disk
// with no array told is left alone too.
func TestTheDevicesOfAnotherArrayAreNotTheOnesOfTheGroup(t *testing.T) {
	setCommand(t, &syminq, "cat <<EOF\n"+`<SymCLI_ML>
<Inquiry><Dev_Info><pd_name>/dev/mapper/b</pd_name><dev_name>003AD</dev_name><symid>000000000197</symid></Dev_Info></Inquiry>
<Inquiry><Dev_Info><pd_name>/dev/mapper/c</pd_name><dev_name>003AD</dev_name></Dev_Info></Inquiry>
<Inquiry><Dev_Info><pd_name>/dev/mapper/a</pd_name><dev_name>003AD</dev_name><symid>000000000193</symid></Dev_Info></Inquiry>
</SymCLI_ML>`+"\nEOF\n")
	wd, err := os.Getwd()
	require.NoError(t, err)
	setCommand(t, &symdg, "cat "+filepath.Join(wd, "testdata/symdg_x_list_ld")+"\n")
	l, err := (&T{SymDG: "DG1", SymID: "193"}).listPD(context.Background(), "000000000193")
	require.NoError(t, err)
	assert.Equal(t, []string{"/dev/mapper/a"}, l)
}

// setGroup replaces symdg by a script holding the definition of the device
// group in the file returned, with a symdg import refusing the definitions
// saying bad, and an existing group.
func setGroup(t *testing.T, definition string) (group, calls string) {
	t.Helper()
	dir := t.TempDir()
	group = filepath.Join(dir, "group")
	calls = filepath.Join(dir, "calls")
	if definition != "" {
		require.NoError(t, os.WriteFile(group, []byte(definition), 0644))
	}
	setCommand(t, &symdg, `group=`+group+`
echo "$1" >>`+calls+`
case "$1" in
list)
	echo "<SymCLI_ML>"
	test -f $group && echo "<DG><DG_Info><name>dg1</name></DG_Info></DG>"
	echo "</SymCLI_ML>"
	;;
export) cp $group "$4" ;;
delete) rm $group ;;
import)
	test -f $group && exit 2
	grep -q bad "$4" && exit 3
	cp "$4" $group
	;;
esac
`)
	return
}

// A symid shorter than the one symcli says matches no export.
func TestADeviceGroupNotImportedIsTold(t *testing.T) {
	const former = "1 000000000193\nDEV 003AD\n"
	group, calls := setGroup(t, former)
	drv := &T{SymDG: "dg1", SymID: "193"}
	setVarDir(t, drv)
	require.NoError(t, os.WriteFile(drv.dgRDFFilename(), []byte("1 000000000193\nDEV 003AE\n"), 0644))
	var log bytes.Buffer
	drv.SetLoggerForTest(plog.NewLogger(zerolog.New(&log)))
	require.NoError(t, drv.Ingest(context.Background()))
	b, err := os.ReadFile(group)
	require.NoError(t, err)
	assert.Equal(t, former, string(b))
	assert.NoFileExists(t, calls)
	assert.Contains(t, log.String(), "not imported")
}

func TestTheDeviceGroupReceivedReplacesTheFormer(t *testing.T) {
	const received = "1 000000000193\nDEV 003AD\nDEV 003AE\n"
	for name, c := range map[string]struct {
		former, received, expected, err string
		calls                           string
	}{
		"no group":  {"", received, received, "", "list import"},
		"same":      {received, received, received, "", "list export"},
		"different": {"1 000000000193\nDEV 003AD\n", received, received, "", "list export delete import"},
		"refused":   {received, "bad 000000000193\n", received, "the former device group is kept", "list export delete import import"},
	} {
		t.Run(name, func(t *testing.T) {
			group, calls := setGroup(t, c.former)
			drv := &T{SymDG: "dg1", SymID: "000000000193"}
			setVarDir(t, drv)
			require.NoError(t, os.WriteFile(drv.dgRDFFilename(), []byte(c.received), 0644))
			err := drv.Ingest(context.Background())
			if c.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.err)
			}
			b, err := os.ReadFile(group)
			require.NoError(t, err)
			assert.Equal(t, c.expected, string(b))
			b, err = os.ReadFile(calls)
			require.NoError(t, err)
			assert.Equal(t, c.calls, strings.Join(strings.Fields(string(b)), " "))
		})
	}
}

// The wwn map was opened read-only, so an update failed on it, and the peers
// were never asked to import the device group.
func TestTheWWNMapIsWritten(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)
	setCommand(t, &symdev, "cat "+filepath.Join(wd, "../arraysymmetrix/testdata/06-symdev_show_wwn")+"\n")
	drv := &T{SymDG: "dg1", SymID: "000000000193"}
	setVarDir(t, drv)
	require.NoError(t, os.WriteFile(drv.dgLocalFilename(), []byte("1 000000000193\nDEV 003AD\n"), 0644))
	for range 2 {
		require.NoError(t, drv.updateWWNMap())
		b, err := os.ReadFile(drv.dgWWNMapFilename())
		require.NoError(t, err)
		assert.Contains(t, string(b), "60000000000000000000000000000005")
		assert.Equal(t, 1, strings.Count(string(b), "\n"))
	}
}

// objectWithVarDir is the object of a resource whose test only needs its var
// directory.
type objectWithVarDir struct {
	resource.ObjectDriver
	varDir string
}

func (t objectWithVarDir) VarDir() string    { return t.varDir }
func (t objectWithVarDir) Log() *plog.Logger { return plog.NewDefaultLogger() }

func setVarDir(t *testing.T, drv *T) {
	t.Helper()
	require.NoError(t, drv.SetRID("disk#1"))
	drv.SetObject(objectWithVarDir{varDir: t.TempDir()})
	require.NoError(t, os.MkdirAll(drv.VarDir(), 0755))
}

// A path syminq lists was skipped, so the start left its disk read-only, and the
// filesystem on it was mounted read-only with no error.
func TestTheDevicesSetReadWriteAreTheOnesOverThePaths(t *testing.T) {
	prev := multipathParent
	t.Cleanup(func() { multipathParent = prev })
	multipathParent = func(path string) (string, error) {
		switch path {
		case "/dev/sda", "/dev/sdb":
			return "/dev/dm-9", nil
		case "/dev/sdz":
			return "", os.ErrNotExist
		}
		return "", nil
	}
	l, err := promotedDevs([]string{"/dev/sda", "/dev/sdb", "/dev/sdc", "/dev/mapper/a", "/dev/dm-9", "/dev/emcpowera"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/dev/dm-9", "/dev/sdc", "/dev/mapper/a"}, l)

	_, err = promotedDevs([]string{"/dev/sdz"})
	assert.ErrorIs(t, err, os.ErrNotExist)
}
