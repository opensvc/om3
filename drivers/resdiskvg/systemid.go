//go:build linux

package resdiskvg

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/device"
)

// StartBlocker implements resource.StartBlockerer: a volume group belonging
// to the lvm system id of another node is not started on a node with none,
// which can not take it. No resync lifts it, a change of lvm.conf does.
func (t *T) StartBlocker(ctx context.Context) *resource.StartBlocker {
	return startBlockerOf(ctx, t.vg())
}

func startBlockerOf(ctx context.Context, vg VGDriver) *resource.StartBlocker {
	i, ok := vg.(VGDriverSystemIDer)
	if !ok {
		return nil
	}
	if err := i.CheckTakeSystemID(ctx); err != nil {
		return &resource.StartBlocker{Reason: err.Error()}
	}
	return nil
}

// takeSystemID gives this node a volume group belonging to the lvm system id
// of another one, as a start does.
func takeSystemID(ctx context.Context, vg VGDriver) error {
	if i, ok := vg.(VGDriverSystemIDer); ok {
		return i.TakeSystemID(ctx)
	}
	return nil
}

// isForeign says the volume group belongs to the lvm system id of another
// node, vg.Exists then saying it does not exist.
func isForeign(ctx context.Context, vg VGDriver) (bool, error) {
	i, ok := vg.(VGDriverSystemIDer)
	if !ok {
		return false, nil
	}
	id, err := i.ForeignSystemID(ctx)
	return id != "", err
}

// TakeUnusedVG gives this node a volume group belonging to the lvm system id
// of another one, as the unprovision does before it destroys what the group
// holds: the leader is not always the node the instance last ran on.
//
// A start tags the group with its node, and a stop removes the tag. A group
// still tagged is refused, as in use on another node, or left so by one that
// died: a start, then a stop, settle it.
func TakeUnusedVG(ctx context.Context, vg VGDriver) error {
	if err := importHidden(ctx, vg); err != nil {
		return err
	}
	i, ok := vg.(VGDriverSystemIDer)
	if !ok {
		return nil
	}
	tags, err := i.ForeignTags(ctx)
	if err != nil {
		return err
	}
	if len(tags) > 0 {
		id, err := i.ForeignSystemID(ctx)
		if err != nil {
			return err
		}
		return fmt.Errorf("vg %s belongs to the lvm system id %s and is tagged %s: stop the instance using it, or start then stop this one, before the unprovision",
			vg.FQN(), id, strings.Join(tags, ","))
	}
	return i.TakeSystemID(ctx)
}

// importHidden imports the devices of a volume group this node does not see at
// all. With a lvm devices file, the group a node never started looks removed:
// its unprovision there would leave it on its disks, and say it is done.
//
// The import fails for a group that is gone, as removed by a former unprovision
// that failed after, which is not an error. It is one when the group is still on
// the disks, or when that can not be told.
func importHidden(ctx context.Context, vg VGDriver) error {
	i, ok := vg.(VGDriverImportDeviceser)
	if !ok {
		return nil
	}
	if exists, err := vg.Exists(ctx); err != nil || exists {
		return err
	}
	if foreign, err := isForeign(ctx, vg); err != nil || foreign {
		return err
	}
	importErr := i.ImportDevices(ctx)
	if importErr == nil {
		return nil
	}
	lister, ok := vg.(VGDriverHiddenLister)
	if !ok {
		return importErr
	}
	if exists, err := lister.ExistsHidden(ctx); err != nil {
		return errors.Join(importErr, err)
	} else if exists {
		return fmt.Errorf("vg %s is still on its disks, which are not imported on this node: %w", vg.FQN(), importErr)
	}
	return nil
}

// pvsOf returns the physical volumes of the volume group, the ones of a group
// belonging to the lvm system id of another node included: a start reserves
// them before it takes the group.
func pvsOf(ctx context.Context, vg VGDriver) (device.L, error) {
	l, err := vg.PVs(ctx)
	if err != nil || len(l) > 0 {
		return l, err
	}
	if i, ok := vg.(VGDriverSystemIDer); ok {
		return i.ForeignPVs(ctx)
	}
	return l, nil
}
