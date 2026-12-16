package object_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
)

// The timeout of a task is the one of its run: a run that outlasts the
// timeout of the object, 1h by default, and ends before the timeout of its
// task is a run that succeeded, as in v2.
func TestTheRunOfATaskIsNotEndedByTheObjectTimeout(t *testing.T) {
	testhelper.Setup(t)
	p, err := naming.ParsePath("timeout/svc/long")
	require.NoError(t, err)
	o, err := object.NewSvc(p, object.WithConfigData([]byte(`
[DEFAULT]
timeout = 1s

[task#1]
type = host
command = /bin/sleep 3
timeout = 1m
`)))
	require.NoError(t, err)
	began := time.Now()
	require.NoError(t, o.Run(context.Background()), "a run that ended well before the timeout of its task")
	assert.GreaterOrEqual(t, time.Since(began), 3*time.Second, "the command ran to its end")
}

// A host task whose run times out leaves none of the processes its command
// started running.
func TestAHostTaskThatTimesOutLeavesNoProcess(t *testing.T) {
	testhelper.Setup(t)
	marker := filepath.Join(t.TempDir(), "outlived")
	p, err := naming.ParsePath("timeout/svc/short")
	require.NoError(t, err)
	o, err := object.NewSvc(p, object.WithConfigData([]byte(`
[task#1]
type = host
command = /bin/sh -c "/bin/sleep 3; /usr/bin/touch `+marker+`; /bin/true"
timeout = 1s
`)))
	require.NoError(t, err)
	began := time.Now()
	require.Error(t, o.Run(context.Background()), "the run timed out")
	assert.Less(t, time.Since(began), 3*time.Second, "the run ended at its timeout")
	time.Sleep(4 * time.Second)
	_, err = os.Stat(marker)
	assert.ErrorIs(t, err, os.ErrNotExist, "the processes of the command were killed with it")
}

// The start and stop commands of an app end with their action: an app
// command that outlasts the timeout of the action is killed with the
// processes it started, rather than run on, untracked, after an action
// that failed.
func TestAnAppCommandEndsWithItsAction(t *testing.T) {
	for _, action := range []string{"start", "stop"} {
		t.Run(action, func(t *testing.T) {
			testhelper.Setup(t)
			marker := filepath.Join(t.TempDir(), "outlived")
			cmd := `/bin/sh -c "/bin/sleep 3; /usr/bin/touch ` + marker + `"`
			p, err := naming.ParsePath("timeout/svc/app" + action)
			require.NoError(t, err)
			o, err := object.NewSvc(p, object.WithConfigData([]byte(`
[DEFAULT]
`+action+`_timeout = 1s

[app#1]
type = forking
start = `+cmd+`
stop = `+cmd+`
check = /bin/`+map[string]string{"start": "false", "stop": "true"}[action]+`
`)))
			require.NoError(t, err)
			began := time.Now()
			if action == "start" {
				err = o.Start(context.Background())
			} else {
				err = o.Stop(context.Background())
			}
			require.Error(t, err, "the action timed out")
			assert.Less(t, time.Since(began), 3*time.Second, "the action ended at its timeout")
			time.Sleep(4 * time.Second)
			_, err = os.Stat(marker)
			assert.ErrorIs(t, err, os.ErrNotExist, "the processes of the command were killed with it")
		})
	}
}
