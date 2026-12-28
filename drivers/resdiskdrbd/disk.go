//go:build linux

package resdiskdrbd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/util/drbd"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
)

// The configuration file of the resource names the disk of every node, and is
// written by the node provisioning it, which names its own device for a disk
// keyword naming a resource of the service. A device the kernel numbers, as
// /dev/loop1, or made of an identifier the peers do not share, is another one
// there: the metadata of the resource would be created on it, adopted from it
// or wiped from it. So a node makes sure of its own disk before it does any of
// these, and before it brings the resource up.

// errNoDiskKeyword is the disk of this node unknown for want of a disk
// keyword, which only a provision needs.
var errNoDiskKeyword = errors.New("the disk keyword is not set")

// configuredDisks returns the disks the configuration of the resource names
// for this node, as drbd reads it. It is replaced by the tests.
var configuredDisks = func(res string) ([]string, error) {
	dump, err := drbd.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("read the drbd configuration: %w", err)
	}
	r, ok := dump.GetResource(res)
	if !ok {
		return nil, fmt.Errorf("the drbd configuration has no resource %s", res)
	}
	host, ok := r.GetHost(hostname.Hostname())
	if !ok {
		return nil, fmt.Errorf("the configuration of the drbd resource %s has no section of this node", res)
	}
	l := make([]string, 0, len(host.Volumes))
	for _, volume := range host.Volumes {
		l = append(l, strings.TrimSpace(volume.Disk))
	}
	return l, nil
}

// blockDeviceNumber returns the number of the block device p leads to, the
// same whatever the path naming it. It is replaced by the tests.
var blockDeviceNumber = func(p string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Stat(p, &st); err != nil {
		return 0, &os.PathError{Op: "stat", Path: p, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFBLK {
		return 0, fmt.Errorf("%s is not a block device", p)
	}
	return uint64(st.Rdev), nil
}

// ownDisk returns the device the disk keyword names on this node.
func (t *T) ownDisk(ctx context.Context) (string, error) {
	if t.Disk == "" {
		return "", errNoDiskKeyword
	}
	obj, ok := t.GetObject().(object.Configurer)
	if !ok {
		return t.diskDevpath(ctx, t.Disk)
	}
	// Evaluated again: the resource the keyword names may have started since
	// this one was configured.
	s, err := obj.Config().EvalAs(key.T{Section: t.RID(), Option: "disk"}, hostname.Hostname())
	if err != nil {
		return "", err
	}
	return t.diskDevpath(ctx, s.(string))
}

// otherDisk compares the disk the configuration of the resource names for this
// node with own, the device the disk keyword names. It returns the disks named
// when none is that device, whatever the paths, and nil when one is: a
// configuration of several volumes, from a template, names one disk each. The
// error is the comparison not made.
func (t *T) otherDisk(own string) ([]string, error) {
	number, err := blockDeviceNumber(own)
	if err != nil {
		return nil, err
	}
	disks, err := configuredDisks(t.Res)
	if err != nil {
		return nil, err
	}
	if len(disks) == 0 {
		return nil, fmt.Errorf("the configuration of the drbd resource %s names no disk for this node", t.Res)
	}
	for _, disk := range disks {
		if n, err := blockDeviceNumber(disk); err == nil && n == number {
			return nil, nil
		}
	}
	return disks, nil
}

// checkDisk returns an error when the configuration of the resource names
// another device than the disk of this node, which drbd would attach if it
// holds metadata. What the disk keyword names may be gone while the resource
// works, the keyword being read by the provision alone, so a comparison that
// can not be made is warned of.
func (t *T) checkDisk(ctx context.Context) error {
	own, err := t.ownDisk(ctx)
	if errors.Is(err, errNoDiskKeyword) {
		return nil
	}
	var disks []string
	if err == nil {
		disks, err = t.otherDisk(own)
	}
	if err != nil {
		t.Log().Warnf("drbd %s: can not check the disk the configuration names is the one of this node: %s", t.Res, err)
		return nil
	}
	if len(disks) > 0 {
		return fmt.Errorf("drbd %s: %s names the disk %s for node %s, which is not %s, the device of the disk keyword: name this one in the section of the node, on every node", t.Res, drbd.ResConfigFile(t.Res), strings.Join(disks, " "), hostname.Hostname(), own)
	}
	return nil
}

// correctDisk names the disk of this node in the configuration of the
// resource, when it names another device, and sends it to the other members: a
// node joining later copies the file of any of them to all. The caller holds
// the cluster lock of the resource. A configuration made from a template of
// the cluster, which om does not know the shape of, is not changed, and
// refused.
func (t *T) correctDisk(ctx context.Context) error {
	own, err := t.ownDisk(ctx)
	if err != nil {
		return fmt.Errorf("drbd %s: disk of node %s: %w", t.Res, hostname.Hostname(), err)
	}
	disks, err := t.otherDisk(own)
	if err != nil {
		return fmt.Errorf("drbd %s: disk of node %s: %w", t.Res, hostname.Hostname(), err)
	}
	if len(disks) == 0 {
		return nil
	}
	me := hostname.Hostname()
	cf := drbd.ResConfigFile(t.Res)
	if t.Template != "" {
		return fmt.Errorf("drbd %s: %s, made from the template %s, names the disk %s for node %s, which is not %s, the device of the disk keyword", t.Res, cf, t.Template, strings.Join(disks, " "), me, own)
	}
	b, err := os.ReadFile(cf)
	if err != nil {
		return err
	}
	nb, err := drbd.ResSetDisk(b, me, own)
	if err != nil {
		return fmt.Errorf("drbd %s: name the disk %s of node %s in %s: %w", t.Res, own, me, cf, err)
	}
	members := make([]string, 0)
	for _, nodename := range drbd.ResHosts(nb) {
		if nodename != me {
			members = append(members, nodename)
		}
	}
	t.Log().Infof("drbd %s: the disk of node %s is %s, not %s", t.Res, me, own, strings.Join(disks, " "))
	allocations, err := t.getDRBDAllocations(ctx, members)
	if err != nil {
		return err
	}
	if err := drbd.InstallConfig(t.Res, nb); err != nil {
		return err
	}
	for _, nodename := range members {
		if err := t.sendConfigToNode(ctx, nodename, allocations[nodename].ID, nb); err != nil {
			return fmt.Errorf("drbd %s: send the configuration naming the disk of node %s to %s: %w", t.Res, me, nodename, err)
		}
	}
	return nil
}

// isDiskToWipe says whether the metadata on the disk the configuration names
// may be wiped: the disk is the one of this node, or no disk keyword says
// which is.
func (t *T) isDiskToWipe(ctx context.Context) bool {
	own, err := t.ownDisk(ctx)
	if errors.Is(err, errNoDiskKeyword) {
		return true
	}
	var disks []string
	if err == nil {
		disks, err = t.otherDisk(own)
	}
	switch {
	case err != nil:
		t.Log().Warnf("drbd %s: the metadata is not wiped, as the disk the configuration names can not be told the one of this node: %s", t.Res, err)
		return false
	case len(disks) > 0:
		t.Log().Warnf("drbd %s: the metadata is not wiped: the configuration names the disk %s, which is not %s, the one of this node", t.Res, strings.Join(disks, " "), own)
		return false
	}
	return true
}
