package resource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/trigger"
	"github.com/opensvc/om3/v3/util/file"
)

type provisionCreatesKey struct{}

type peerRecordedKey struct{}

// WithProvisionCreates says, to the preflight of a resource, whether its
// configuration sets a keyword used only to provision it, as a template or a
// virt-install command: its provision creates what it names, and what exists
// of that name is not its own. A resource setting none takes over what exists,
// as a virtual machine defined by a sysadmin it is configured on.
func WithProvisionCreates(ctx context.Context, v bool) context.Context {
	return context.WithValue(ctx, provisionCreatesKey{}, v)
}

// ProvisionCreates says whether the provision of the resource creates what it
// names, as WithProvisionCreates set it.
func ProvisionCreates(ctx context.Context) bool {
	v, _ := ctx.Value(provisionCreatesKey{}).(bool)
	return v
}

// WithPeerRecorded says, to the preflight of a shared resource, that the
// instance of a peer records it: the leader made it, for every node, and
// what the shared storage holds of its name is the resource itself. The
// preflight then leaves out what is about that shared thing, a volume group
// or a logical volume existing, a signature on its device, and keeps what
// is about the node, a mount point busy, a device mounted or held.
//
// It is a peer of the same object recording a resource of the same id: a
// foreign volume group of the same name on the storage of this node is not
// told apart by its identity, its uuid or the wwid of its physical volumes,
// which a later check may compare.
func WithPeerRecorded(ctx context.Context, v bool) context.Context {
	return context.WithValue(ctx, peerRecordedKey{}, v)
}

// PeerRecorded says the instance of a peer records the shared resource, as
// WithPeerRecorded set it.
func PeerRecorded(ctx context.Context) bool {
	v, _ := ctx.Value(peerRecordedKey{}).(bool)
	return v
}

// ProvisionPreflighter is implemented by the drivers that can tell, before
// their resource is provisioned, that something on the node holds what the
// provision would take: a filesystem mounted on the mount point, a volume
// group of the name, a device in use. The provision would otherwise adopt
// it, or format it.
type ProvisionPreflighter interface {
	// ProvisionConflicts returns what holds what the resource would
	// take, empty when nothing does.
	ProvisionConflicts(ctx context.Context) []string
}

type (
	LeaderUnprovisioner interface {
		UnprovisionAsLeader(context.Context) error
	}
	LeaderProvisioner interface {
		ProvisionAsLeader(context.Context) error
	}
	FollowerUnprovisioner interface {
		UnprovisionAsFollower(context.Context) error
	}
	FollowerProvisioner interface {
		ProvisionAsFollower(context.Context) error
	}
	ProvisionStarter interface {
		ProvisionStart(context.Context) error
	}
	UnprovisionStoper interface {
		UnprovisionStop(ctx context.Context, leader bool) error
	}

	// ProvisionedStater is implemented by the drivers with nothing to
	// provision whose resource has a provisioned state all the same, when
	// HasProvisionedState says so: something its unprovision releases, as
	// an address kept on a lan network. The state is the one of a resource
	// with a provisioner: cached, read from the driver at the first status,
	// set by a provision and cleared by an unprovision.
	ProvisionedStater interface {
		HasProvisionedState() bool
	}
)

// VarDir is the full path of the directory where the resource can write its private variable data.
func (t *T) VarDir() string {
	return filepath.Join(t.object.(ObjectDriver).VarDir(), t.RID())
}

// provisionedFile is the full path to the provisioned state cache file.
func provisionedFile(t Driver) string {
	return filepath.Join(t.VarDir(), "provisioned")
}

// provisionedFileModTime returns the provisioned state cache file modification time.
func provisionedFileModTime(t Driver) time.Time {
	return file.ModTime(provisionedFile(t))
}

// cachedProvisionStatus returns the provisioned state of the resource read
// from its flag file only: it runs no command of the driver. The state is
// undef when the resource has no flag file yet, or when the flag file can
// not be read. The state is n/a when the resource is disabled or has no
// provisioned state.
func cachedProvisionStatus(t Driver) ProvisionStatus {
	var data ProvisionStatus
	switch {
	case t.IsDisabled(), !hasProvisionedState(t):
		data.State = provisioned.NotApplicable
	default:
		if v, err := getProvisionedValue(t); err == nil {
			data.State = provisioned.FromBool(v)
		}
	}
	data.Mtime = provisionedFileModTime(t)
	data.Recorded = ProvisionRecorded(t)
	return data
}

// getProvisionStatus returns the resource provisioned state from the on-disk cache and its
// state change time.
func getProvisionStatus(ctx context.Context, t Driver) ProvisionStatus {
	var (
		data ProvisionStatus
	)
	if state, err := Provisioned(ctx, t); err != nil {
		t.StatusLog().Error("provisioned: %s", err)
	} else {
		data.State = state
	}
	data.Mtime = provisionedFileModTime(t)
	data.Recorded = ProvisionRecorded(t)
	return data
}

// Provision handles triggers around provision() and resource dependencies
func Provision(ctx context.Context, r Driver, leader bool) error {
	if err := removeStopped(r); err != nil {
		return err
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() {
		return nil
	}
	Setenv(r)
	if r.IsActionDisabled() {
		r.Log().Infof("skip provision (noaction tag), just set the provisioned state")
		if err := setProvisionedValue(true, r); err != nil {
			return err
		}
		return setProvisionRecorded(true, r)
	}
	if r.IsProvisionDisabled() {
		if prov, err := Provisioned(ctx, r); err != nil {
			return fmt.Errorf("provision is disabled, can't detect the provisioned state: %w", err)
		} else if !prov.IsOneOf(provisioned.True, provisioned.NotApplicable) {
			return fmt.Errorf("provision is disabled, the current resource provisioning state is %s: make sure the resource has been provisioned by a sysadmin and execute 'instance provision --state-only --rid %s'", prov, r.RID())
		} else {
			r.Log().Infof("provision is disabled, the current resource provisioning state is %s", prov)
		}
		return startLeader(ctx, r, leader)
	}
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("provision requires: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Pre, trigger.Provision); err != nil {
		return fmt.Errorf("pre provision trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Pre, trigger.Provision); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	if err := provision(ctx, r, leader); err != nil {
		return fmt.Errorf("provision: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Post, trigger.Provision); err != nil {
		return fmt.Errorf("post provision trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Post, trigger.Provision); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	return nil
}

// Unprovision handles triggers around unprovision() and resource dependencies
func Unprovision(ctx context.Context, r Driver, leader bool) error {
	defer EvalStatus(ctx, r)
	if r.IsDisabled() {
		return nil
	}
	Setenv(r)
	if r.IsActionDisabled() {
		r.Log().Infof("skip unprovision (noaction tag), just set the unprovisioned state")
		if err := setProvisionedValue(false, r); err != nil {
			return err
		}
		return setProvisionRecorded(false, r)
	}
	if r.IsUnprovisionDisabled() {
		if prov, err := Provisioned(ctx, r); err != nil {
			return fmt.Errorf("unprovision is disabled, can't detect the provisioned state: %w", err)
		} else if !prov.IsOneOf(provisioned.False, provisioned.NotApplicable) {
			return fmt.Errorf("unprovision is disabled, the current resource provisioning state is %s: sysadmins may unprovision manually and execute 'instance unprovision --state-only --rid %s'", prov, r.RID())
		} else {
			r.Log().Infof("unprovision is disabled, the current resource provisioning state is %s", prov)
		}
		if err := unprovisionStop(ctx, r, leader); err != nil {
			return err
		}
		r.Log().Infof("unprovision is disabled or n/a")
		return nil
	}
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("unprovision requires: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Pre, trigger.Unprovision); err != nil {
		return fmt.Errorf("pre unprovision trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Pre, trigger.Unprovision); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	if err := unprovision(ctx, r, leader); err != nil {
		return fmt.Errorf("unprovision: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Post, trigger.Unprovision); err != nil {
		return fmt.Errorf("post unprovision trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Post, trigger.Unprovision); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	return nil
}

func provision(ctx context.Context, t Driver, leader bool) error {
	if err := provisionLeaderOrFollower(ctx, t, leader); err != nil {
		return err
	}
	if err := setProvisionedValue(true, t); err != nil {
		return err
	}
	if err := setProvisionRecorded(true, t); err != nil {
		return err
	}
	if err := startLeader(ctx, t, leader); err != nil {
		return err
	}
	return nil
}

func startLeader(ctx context.Context, t Driver, leader bool) error {
	if !t.IsStandby() && !leader && t.IsShared() {
		t.Log().Tracef("skip provision-start because resource is shared and neither standby nor leader")
		return nil
	}
	switch o := t.(type) {
	case ProvisionStarter:
		return o.ProvisionStart(ctx)
	case starter:
		return o.Start(ctx)
	default:
		return nil
	}
}

func provisionLeaderOrFollower(ctx context.Context, t Driver, leader bool) error {
	if leader {
		return provisionAsLeader(ctx, t)
	} else {
		return provisionAsFollower(ctx, t)
	}
}

func provisionAsLeader(ctx context.Context, t Driver) error {
	if i, ok := t.(LeaderProvisioner); ok {
		if err := i.ProvisionAsLeader(ctx); err != nil {
			return err
		}
	}
	if err := SCSIPersistentReservationStart(ctx, t); err != nil {
		return err
	}
	return nil
}

func provisionAsFollower(ctx context.Context, t Driver) error {
	if i, ok := t.(FollowerProvisioner); ok {
		// The driver cared to implement a ProvisionAsFollower function,
		// let it decide what to do with standby resources.
		return i.ProvisionAsFollower(ctx)
	} else if !t.IsShared() {
		// The driver did not declare a special behaviour on follower.
		// Non-shared resources must be provisioned too, use the leader method.
		return provisionAsLeader(ctx, t)
	}
	return nil
}

func unprovision(ctx context.Context, t Driver, leader bool) error {
	if err := unprovisionStop(ctx, t, leader); err != nil {
		return err
	}
	if err := SCSIPersistentReservationStop(ctx, t); err != nil {
		return err
	}
	if recordedNotProvisioned(t) {
		// As v2: the resource is stopped, and what its provision
		// would have made is not looked for, the record saying it was
		// not made, or was unprovisioned already.
		t.Log().Infof("not provisioned: skip the unprovision of the resource, stopped")
	} else if err := unprovisionLeaderOrFollower(ctx, t, leader); err != nil {
		return err
	}
	if err := setProvisionedValue(false, t); err != nil {
		return err
	}
	if err := setProvisionRecorded(false, t); err != nil {
		return err
	}
	return nil
}

// unprovisionStop stops a resource before its unprovision. An unprovision of
// selected resources flags them stopped, as a stop of them does: the daemon
// restarted a resource unprovisioned with restart set, as a share it
// exported again, the unprovision undone. A provision or a start of the
// resource clears the flag.
func unprovisionStop(ctx context.Context, t Driver, leader bool) error {
	if err := createStoppedIfHasResourceSelector(ctx, t); err != nil {
		return err
	}
	switch o := t.(type) {
	case UnprovisionStoper:
		return o.UnprovisionStop(ctx, leader)
	case stopper:
		return o.Stop(ctx)
	default:
		return nil
	}
}

func unprovisionLeaderOrFollower(ctx context.Context, t Driver, leader bool) error {
	if leader {
		return unprovisionAsLeader(ctx, t)
	} else {
		return unprovisionAsFollower(ctx, t)
	}
}

func unprovisionAsLeader(ctx context.Context, t Driver) error {
	if i, ok := t.(LeaderUnprovisioner); ok {
		return i.UnprovisionAsLeader(ctx)
	}
	return nil
}

// unprovisionAsFollower unprovisions a resource on a node that is not the
// leader of the unprovision, as provisionAsFollower provisions it: a resource
// not shared exists on every node, each having provisioned its own, and is
// unprovisioned on every node with the leader method. A shared resource exists
// once, and the leader alone unprovisions it.
//
// A resource not shared used to be unprovisioned on the followers only when
// standby, and the others were left in place, the dataset of a volume of a
// zpool pool on every node but the leader, with their provisioned flag set to
// false all the same.
func unprovisionAsFollower(ctx context.Context, t Driver) error {
	if i, ok := t.(FollowerUnprovisioner); ok {
		return i.UnprovisionAsFollower(ctx)
	} else if !t.IsShared() {
		return unprovisionAsLeader(ctx, t)
	}
	return nil
}

func Provisioned(ctx context.Context, t Driver) (provisioned.T, error) {
	if t.IsDisabled() {
		return provisioned.NotApplicable, nil
	}
	if !hasProvisionedState(t) {
		return provisioned.NotApplicable, nil
	}
	if v, err := getProvisionedValue(t); err == nil {
		return provisioned.FromBool(v), nil
	}
	v, err := t.Provisioned(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		// The context ended before or while the driver answered. The
		// driver may have had its command killed, and answered false
		// with no error. Writing this answer would record the resource
		// not provisioned for good, and the daemon would no longer
		// start the instance. So the flag is not written, and the
		// error says the state is not known.
		return provisioned.Undef, ctxErr
	}
	if err == nil {
		// The driver took a while to answer, and an action may have
		// written the flag meanwhile, as the provision of the resource
		// while a status asked: the flag written is the truth, and the
		// answer of the driver, from before, is dropped.
		provBool := v.IsOneOf(provisioned.True)
		if err := initProvisionedValue(provBool, t); errors.Is(err, os.ErrExist) {
			if v, err := getProvisionedValue(t); err == nil {
				return provisioned.FromBool(v), nil
			}
		} else if err != nil {
			return provisioned.FromBool(provBool), err
		}
		return provisioned.FromBool(provBool), nil
	} else {
		return v, nil
	}
}

// hasProvisionedState says whether the resource has a provisioned state: it
// has a provisioner, or says it has one.
func hasProvisionedState(r Driver) bool {
	if i, ok := r.(ProvisionedStater); ok {
		return i.HasProvisionedState()
	}
	return hasAnyProvInterface(r)
}

func hasAnyProvInterface(r Driver) bool {
	if _, ok := r.(LeaderProvisioner); ok {
		return true
	}
	if _, ok := r.(FollowerProvisioner); ok {
		return true
	}
	if _, ok := r.(LeaderUnprovisioner); ok {
		return true
	}
	if _, ok := r.(FollowerUnprovisioner); ok {
		return true
	}
	return false
}

// RecordedProvisioned says the provisioned state of the resource is recorded,
// and true: the resource holds something on the node.
func RecordedProvisioned(r Driver) bool {
	if !hasProvisionedState(r) {
		return false
	}
	v, err := getProvisionedValue(r)
	return err == nil && v
}

// UnprovisionerSkipped says an unprovision of the resource stops it and does
// not run its unprovisioner: its unprovision is disabled, or its provisioned
// state is recorded, and false. The stop is then all the unprovision does
// to the resource, which an UnprovisionStoper sparing the unprovisioner a
// step must still do.
func UnprovisionerSkipped(r Driver) bool {
	return r.IsUnprovisionDisabled() || recordedNotProvisioned(r)
}

// recordedNotProvisioned says the provisioned state of the resource is
// recorded, and false. A resource with no record, as one having no
// provisioned state, is not.
func recordedNotProvisioned(r Driver) bool {
	if !hasProvisionedState(r) {
		return false
	}
	v, err := getProvisionedValue(r)
	return err == nil && !v
}

func getProvisionedValue(r Driver) (bool, error) {
	var v bool
	p := provisionedFile(r)
	f, err := os.Open(p)
	if err != nil {
		return false, err
	}
	defer f.Close()
	enc := json.NewDecoder(f)
	if err := enc.Decode(&v); err != nil {
		return false, err
	}
	return v, nil
}

// provisionRecordedFile is the file telling a provision made, or declared,
// the resource on this node.
//
// The provisioned state cache does not: the first status of a resource reads
// whether what it names exists, and a volume group of its name, made by
// something else, is found provisioned. Only what a provision made is the
// resource's own.
func provisionRecordedFile(t Driver) string {
	return filepath.Join(t.VarDir(), "provision_recorded")
}

// ProvisionRecorded says whether a provision made the resource on this node,
// or a sysadmin declared it with a provision --state-only: what it holds is
// its own, and not something else's a provision would adopt.
func ProvisionRecorded(r Driver) bool {
	_, err := os.Stat(provisionRecordedFile(r))
	return err == nil
}

func setProvisionRecorded(v bool, r Driver) error {
	p := provisionRecordedFile(r)
	if !v {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), os.ModePerm); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(time.Now().Format(time.RFC3339Nano)+"\n"), 0644)
}

// setProvisionedValue writes the provisioned flag of the resource. The flag
// is written aside and renamed in place: a reader never finds the file
// truncated, which it took for no flag, asking the driver and writing its
// answer over the one being written.
func setProvisionedValue(v bool, r Driver) error {
	return writeProvisionedValue(v, r, os.Rename)
}

// initProvisionedValue writes the provisioned flag of a resource with none.
// Its error is an os.ErrExist when the resource has one, left as it is: a
// link is refused over a file, where a rename replaces it. On a filesystem
// with no hard link, the flag is renamed in place all the same.
func initProvisionedValue(v bool, r Driver) error {
	return writeProvisionedValue(v, r, func(tmp, p string) error {
		if err := os.Link(tmp, p); err == nil || errors.Is(err, os.ErrExist) {
			return err
		}
		return os.Rename(tmp, p)
	})
}

func writeProvisionedValue(v bool, r Driver, install func(tmp, p string) error) error {
	p := provisionedFile(r)
	d := filepath.Dir(p)
	if err := os.MkdirAll(d, os.ModePerm); err != nil {
		return err
	}
	f, err := os.CreateTemp(d, ".provisioned.*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err := json.NewEncoder(f).Encode(v); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0644); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return install(tmp, p)
}

// RegisterProvisionUndo registers fn, the undo of what the provision of r
// made, as actionrollback.Register does, and the forgetting of the record of
// the provision once fn succeeded.
//
// The provision records r provisioned, and made by it, once its driver
// returns: a later resource failing, the rollback unmakes it, as a logical
// volume removed, and a record left saying provisioned would be false, the
// state file being the truth. An instance read provisioned has its standby
// resources started again, on what is not there anymore, and a provision
// again finds it provisioned and makes nothing. The record is removed rather
// than set false: the next status asks the driver.
//
// It is for an undo unmaking what the provision made, not for one stopping
// what a start of the provision started: the resource stays provisioned then.
//
// A record that can not be forgotten is warned about, and does not stop the
// rollback of the resources provisioned before: what the undo unmade is
// gone, and theirs would be left made. The record left says provisioned, so
// an unprovision undoes the resource again.
func RegisterProvisionUndo(ctx context.Context, r Driver, fn func(context.Context) error) {
	actionrollback.Register(ctx, func(ctx context.Context) error {
		if err := fn(ctx); err != nil {
			return err
		}
		if err := forgetProvisioned(r); err != nil {
			r.Log().Warnf("forget the provisioned state, its provision undone: %s", err)
		}
		return nil
	})
}

// forgetProvisioned removes the provisioned flag and the provision record of
// the resource, the one failing leaving the other removed.
func forgetProvisioned(r Driver) error {
	var errs []error
	if err := os.Remove(provisionedFile(r)); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	if err := setProvisionRecorded(false, r); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	r.Log().Infof("forget the provisioned state, its provision undone")
	return nil
}

// SetProvisioned creates a flag file in the resource var dir to remember that the provision is done.
func SetProvisioned(ctx context.Context, r Driver) error {
	if err := setProvisionedValue(true, r); err != nil {
		return err
	}
	if err := setProvisionRecorded(true, r); err != nil {
		return err
	}
	r.Log().Infof("set provisioned")
	return nil
}

// ProvisionedFlag is the provisioned flag of a resource as its file holds it,
// read before a status evaluation of the resource: a found up the evaluation
// records holds only for a flag that did not change meanwhile.
type ProvisionedFlag struct {
	value bool
	read  bool
	info  os.FileInfo
}

// ReadProvisionedFlag returns the provisioned flag of the resource as its file
// holds it now.
func ReadProvisionedFlag(r Driver) ProvisionedFlag {
	v, err := getProvisionedValue(r)
	info, _ := os.Stat(provisionedFile(r))
	return ProvisionedFlag{value: v, read: err == nil, info: info}
}

// sameAs says the flag file is the one read in before, not written since: a
// write renames a new file in place, a file of its own, whatever the
// granularity of the modification times.
func (t ProvisionedFlag) sameAs(before ProvisionedFlag) bool {
	if t.info == nil || before.info == nil {
		return t.info == nil && before.info == nil
	}
	return os.SameFile(t.info, before.info) && t.info.ModTime().Equal(before.info.ModTime())
}

// SetProvisionedFoundSince records the resource provisioned, found up by a
// status evaluation, when its flag was false before the evaluation began and
// is still the same, and says whether it did.
//
// The evaluation reads the status of the resource first, and its flag last,
// with no lock an action takes: an unprovision removing the resource and
// writing false between the two left a status read up, and a flag read
// false, which the evaluation turned back to true. The resource, removed,
// stayed provisioned, and the unprovision orchestration waited for ever. A
// flag true before the evaluation, or rewritten during it, is no flag the
// evaluation may answer for.
//
// An evaluation whose context ended writes nothing: the status it read may
// come from a command killed at the deadline.
func SetProvisionedFoundSince(ctx context.Context, r Driver, before ProvisionedFlag) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	now := ReadProvisionedFlag(r)
	if !before.read || before.value || !now.read || now.value || !now.sameAs(before) {
		if before.read && (before.value || !now.sameAs(before)) {
			r.Log().Infof("not set provisioned: found up, the provisioned flag changed during the status evaluation")
		}
		return false, nil
	}
	return true, SetProvisionedFound(ctx, r)
}

// SetProvisionedFound records the resource provisioned because its status
// found it up, which does not tell a provision made it: a filesystem mounted
// on its mount point by something else is found up. The provision of the
// resource is not recorded, so a provision checks what it holds.
func SetProvisionedFound(ctx context.Context, r Driver) error {
	if err := setProvisionedValue(true, r); err != nil {
		return err
	}
	r.Log().Infof("set provisioned: found up")
	return nil
}

// SetUnprovisioned removes the flag file in the resource var dir to forget that the provision is done.
func SetUnprovisioned(ctx context.Context, r Driver) error {
	if err := setProvisionedValue(false, r); err != nil {
		return err
	}
	if err := setProvisionRecorded(false, r); err != nil {
		return err
	}
	r.Log().Infof("set unprovisioned")
	return nil
}
