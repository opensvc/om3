package resourceset

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/util/plog"
)

// fakeResource is a disk resource, optional or not.
type fakeResource struct {
	resource.Driver
	rid      string
	optional bool
}

func (t *fakeResource) ID() *resourceid.T           { id, _ := resourceid.Parse(t.rid); return id }
func (t *fakeResource) RID() string                 { return t.rid }
func (t *fakeResource) RSubset() string             { return "" }
func (t *fakeResource) IsOptional() bool            { return t.optional }
func (t *fakeResource) Log() *plog.Logger           { return plog.NewDefaultLogger() }
func (t *fakeResource) SetConfigurationError(error) {}

type fakeLister struct {
	resources resource.Drivers
}

func (t fakeLister) Resources() resource.Drivers               { return t.resources }
func (t fakeLister) ReconfigureResource(resource.Driver) error { return nil }
func (t fakeLister) IsDesc() bool                              { return false }

// An optional resource failing is ignored, in a serial set as in a parallel
// one, and the next resources run. A resource not optional failing fails the
// set, and so do the error of the resources linked to an optional one and the
// end of the action on an optional one.
func TestTheErrorOfAnOptionalResource(t *testing.T) {
	failure := errors.New("start failed")
	for _, parallel := range []bool{false, true} {
		name := map[bool]string{false: "serial", true: "parallel"}[parallel]
		run := func(ctx context.Context, failing *fakeResource, err error) (error, []string) {
			// the resources of a parallel set run in goroutines
			var mu sync.Mutex
			ran := []string{}
			l := fakeLister{resources: resource.Drivers{failing, &fakeResource{rid: "disk#2"}}}
			rset := T{DriverGroup: driver.GroupDisk, Parallel: parallel, ResourceLister: l}
			_, setErr := rset.Do(ctx, l, "", "start", func(ctx context.Context, r resource.Driver) error {
				mu.Lock()
				ran = append(ran, r.RID())
				mu.Unlock()
				if r.RID() == failing.RID() {
					return err
				}
				return nil
			})
			mu.Lock()
			defer mu.Unlock()
			return setErr, ran
		}
		ctx := actioncontext.WithProps(context.Background(), actioncontext.Start)

		err, ran := run(ctx, &fakeResource{rid: "disk#1", optional: true}, failure)
		assert.NoError(t, err, name)
		assert.ElementsMatch(t, []string{"disk#1", "disk#2"}, ran, "%s: the next resources run", name)

		err, _ = run(ctx, &fakeResource{rid: "disk#1"}, failure)
		assert.ErrorIs(t, err, failure, name)

		err, _ = run(ctx, &fakeResource{rid: "disk#1", optional: true}, Linked(failure))
		assert.ErrorIs(t, err, failure, "%s: an error of the resources linked to it", name)

		err, _ = run(ctx, &fakeResource{rid: "disk#1", optional: true}, context.DeadlineExceeded)
		assert.ErrorIs(t, err, context.DeadlineExceeded, "%s: the timeout of the action", name)
	}
}

// reconfigureFailLister is a lister that fails to configure a resource
// again.
type reconfigureFailLister struct {
	fakeLister
	err error
}

func (t reconfigureFailLister) ReconfigureResource(resource.Driver) error { return t.err }

// configErrorResource is a fake resource that records its configuration
// error.
type configErrorResource struct {
	fakeResource
	configErr error
}

func (t *configErrorResource) SetConfigurationError(err error) { t.configErr = err }

// A resource that fails to be configured again is handled the same way in a
// parallel set and in a serial set: the error is recorded on the resource,
// and fn runs, to skip the resource with a warning. Before, the parallel set
// waited for the end of its context, which never comes for an action with
// no timeout.
func TestAResourceNotConfiguredIsHandledAsInASerialSet(t *testing.T) {
	failure := errors.New("configure failed")
	for _, parallel := range []bool{false, true} {
		name := map[bool]string{false: "serial", true: "parallel"}[parallel]
		r := &configErrorResource{fakeResource: fakeResource{rid: "disk#1"}}
		l := reconfigureFailLister{fakeLister: fakeLister{resources: resource.Drivers{r}}, err: failure}
		rset := T{DriverGroup: driver.GroupDisk, Parallel: parallel, ResourceLister: l}
		ctx := actioncontext.WithProps(context.Background(), actioncontext.Start)
		done := make(chan error, 1)
		var ran atomic.Bool
		go func() {
			_, err := rset.Do(ctx, l, "", "start", func(context.Context, resource.Driver) error {
				ran.Store(true)
				return nil
			})
			done <- err
		}()
		select {
		case err := <-done:
			assert.NoError(t, err, name)
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the set waited for the end of its context", name)
		}
		assert.ErrorIs(t, r.configErr, failure, "%s: the error is recorded on the resource", name)
		assert.True(t, ran.Load(), "%s: fn runs", name)
	}
}
