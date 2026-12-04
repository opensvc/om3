package resource

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/plog"
)

// reservableDriver is a driver reserving its devices.
type reservableDriver struct {
	Driver
	devices  device.L
	disabled bool
}

func (t *reservableDriver) Log() *plog.Logger                                     { return plog.NewDefaultLogger() }
func (t *reservableDriver) StatusLog() StatusLogger                               { return NewStatusLog() }
func (t *reservableDriver) ReservableDevices(context.Context) device.L            { return t.devices }
func (t *reservableDriver) IsSCSIPersistentReservationPreemptAbortDisabled() bool { return false }
func (t *reservableDriver) IsSCSIPersistentReservationEnabled() bool              { return !t.disabled }
func (t *reservableDriver) PersistentReservationKey() string                      { return "0x1" }

// The daemon starting a resource preempts a reservation another node holds,
// as a takeover fences the node gone. Its restart of the resource does not:
// that is the node the reservation was taken from trying to get it back.
func TestOnlyTheStartOfATakeoverPreemptsAForeignReservation(t *testing.T) {
	ctx := context.Background()
	r := &reservableDriver{}

	t.Setenv(env.ActionOriginVar, string(env.ActionOriginUser))
	hdl, _ := newSCSIPersistentRerservationHandle(ctx, r)
	require.NotNil(t, hdl)
	assert.False(t, hdl.Force, "a user start without --force")

	t.Setenv(env.ActionOriginVar, string(env.ActionOriginDaemonMonitor))
	hdl, _ = newSCSIPersistentRerservationHandle(ctx, r)
	assert.True(t, hdl.Force, "a start of the daemon")

	t.Setenv(env.ResourceRestartVar, "true")
	hdl, _ = newSCSIPersistentRerservationHandle(ctx, r)
	assert.False(t, hdl.Force, "a restart of the daemon")
}

// A start with scsireserv reserving no device fails rather than start the
// resource unprotected. A resource without scsireserv starts as before.
func TestAReservationOfNoDeviceIsRefused(t *testing.T) {
	ctx := context.Background()
	err := SCSIPersistentReservationStart(ctx, &reservableDriver{})
	assert.ErrorIs(t, err, ErrNoDeviceToReserve)
	assert.ErrorIs(t, SCSIPersistentReservationStart(ctx, &reservableDriver{devices: device.L{}}), ErrNoDeviceToReserve)
	assert.NoError(t, SCSIPersistentReservationStart(ctx, &reservableDriver{disabled: true}))
}

// A resource reserves the SCSI and multipath disks among the devices its
// driver lists, and starts reserving nothing when none is one, as a
// filesystem of no device, a share, a logical volume, a loop device or a
// partition: the disks under these are the resources' making them to
// reserve, and the reservation of the disk of a partition would also hold
// the rest of the disk, not in the control of the object. The refusal is
// for a driver listing no device at all.
func TestOnlyTheSCSIDisksListedAreReserved(t *testing.T) {
	prev := isReservable
	t.Cleanup(func() { isReservable = prev })
	disks := map[string]bool{"/dev/sdb": true, "/dev/mapper/36001405aa": true}
	isReservable = func(dev device.T) (bool, error) {
		if dev.Path() == "none" {
			return false, errors.New("lstat none: no such file or directory")
		}
		return disks[dev.Path()], nil
	}
	ctx := context.Background()
	r := &reservableDriver{devices: device.L{
		device.New("/dev/sdb"), device.New("/dev/sdb1"), device.New("/dev/mapper/36001405aa"),
		device.New("/dev/mapper/36001405aa-part1"), device.New("/dev/vgdata/lvdata"),
	}}
	hdl, listed := newSCSIPersistentRerservationHandle(ctx, r)
	require.NotNil(t, hdl)
	assert.Len(t, listed, 5)
	assert.Equal(t, device.L{device.New("/dev/sdb"), device.New("/dev/mapper/36001405aa")}, hdl.Devices)

	for _, devices := range []device.L{
		{device.New("none")},
		{device.New("nas:/export")},
		{device.New("/dev/vgdata/lvdata")},
		{device.New("/dev/loop0")},
		{device.New("/dev/sdb1")},
	} {
		r := &reservableDriver{devices: devices}
		assert.NoError(t, SCSIPersistentReservationStart(ctx, r), "%s", devices)
		assert.NoError(t, SCSIPersistentReservationStop(ctx, r), "%s", devices)
		hdl, _ := newSCSIPersistentRerservationHandle(ctx, r)
		assert.Empty(t, hdl.Devices, "%s", devices)
	}
}
