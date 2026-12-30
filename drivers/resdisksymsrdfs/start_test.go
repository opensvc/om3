package resdisksymsrdfs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/hostname"
)

// setPartitionedR2 replaces symrdf by a script telling a R2 device group cut
// from its R1, on the array symID, whose failover exits with exitCode, and returns the file the
// script lists the failovers in.
func setPartitionedR2(t *testing.T, symID string, exitCode int) string {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "failovers")
	script := filepath.Join(dir, "symrdf")
	require.NoError(t, os.WriteFile(script, []byte(fmt.Sprintf(`#!/bin/sh
case " $* " in
*" query "*)
	echo '<SymCLI_ML><DG><DG_Info><name>dg1</name><type>RDF2</type><symid>%s</symid></DG_Info></DG></SymCLI_ML>'
	;;
*" verify "*"-partitioned "*)
	;;
*" verify "*)
	exit 1
	;;
*" failover "*)
	echo "$*" >>%s
	exit %d
	;;
*)
	echo '<SymCLI_ML></SymCLI_ML>'
	;;
esac
`, symID, calls, exitCode)), 0755))
	prevSymrdf, prevSyminq, prevSymdg := symrdf, syminq, symdg
	symrdf, syminq, symdg = script, script, script
	t.Cleanup(func() { symrdf, syminq, symdg = prevSymrdf, prevSyminq, prevSymdg })
	return calls
}

// A start on a node whose array is cut from the writable one fails over. The
// failover failing left the volumes write protected, and the start went on.
func TestStartOfAPartitionedR2TellsTheFailureOfItsFailover(t *testing.T) {
	for name, newDriver := range map[string]func() *T{
		"node":    func() *T { return &T{Nodes: []string{hostname.Hostname()}} },
		"drpnode": func() *T { return &T{DRPNodes: []string{hostname.Hostname()}} },
	} {
		for _, exitCode := range []int{0, 3} {
			t.Run(fmt.Sprintf("%s failover exit %d", name, exitCode), func(t *testing.T) {
				calls := setPartitionedR2(t, "000000000193", exitCode)
				drv := newDriver()
				drv.SymDG = "dg1"
				err := drv.Start(context.Background())
				assert.FileExists(t, calls)
				if exitCode == 0 {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, "exit code 3")
				}
			})
		}
	}
}

// The array is what tells the devices to set read-write after the failover, so
// the start fails before it, not after.
func TestStartWithNoArrayToldFailsBeforeTheFailover(t *testing.T) {
	calls := setPartitionedR2(t, "", 0)
	drv := &T{SymDG: "dg1", SymID: "000000000193", Nodes: []string{hostname.Hostname()}}
	assert.ErrorContains(t, drv.Start(context.Background()), "does not tell the array")
	assert.NoFileExists(t, calls)
}
