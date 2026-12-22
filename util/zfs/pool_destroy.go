package zfs

import (
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/funcopt"
)

type (
	poolDestroyOpts struct {
		Force       bool
		BusyRetries int
	}
)

// PoolDestroyWithBusyRetries is the number of retries when the destroy
// command reports the pool busy.
func PoolDestroyWithBusyRetries(count int) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*poolDestroyOpts)
		t.BusyRetries = max(count, 0)
		return nil
	})
}

// poolDestroyBusyDelay is the time between two tries of a destroy reported
// busy. A var for the tests.
var poolDestroyBusyDelay = time.Second

// PoolDestroyWithForce forces any active datasets contained within the pool to be unmounted.
func PoolDestroyWithForce() funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*poolDestroyOpts)
		t.Force = true
		return nil
	})
}

func poolDestroyOptsToArgs(t poolDestroyOpts) []string {
	l := []string{"destroy"}
	if t.Force {
		l = append(l, "-f")
	}
	return l
}

// Destroy destroys the pool.
//
// A pool just imported is reported busy by zfs for a moment when it holds a
// zvol: udev probes the device of the zvol the import made, and a pool with
// an open zvol is not destroyed, forced or not. The destroy is tried again a
// second later, as many times as PoolDestroyWithBusyRetries says. A destroy
// that fails is an error, the busy one once the retries are spent.
func (t *Pool) Destroy(fopts ...funcopt.O) error {
	opts := &poolDestroyOpts{}
	funcopt.Apply(opts, fopts...)
	args := append(poolDestroyOptsToArgs(*opts), t.Name)
	var err error
	for i := 0; i <= opts.BusyRetries; i++ {
		if i > 0 {
			time.Sleep(poolDestroyBusyDelay)
		}
		// A command runs once: a retry is another one.
		cmd := command.New(
			command.WithName("zpool"),
			command.WithArgs(args),
			command.WithBufferedStdout(),
			command.WithBufferedStderr(),
			command.WithLogger(t.Log),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.WarnLevel),
		)
		err = cmd.Run()
		if err == nil {
			return nil
		}
		if !strings.Contains(string(cmd.Stderr()), "pool is busy") {
			return err
		}
	}
	return err
}
