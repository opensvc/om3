package resource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/golang-collections/collections/set"
	"github.com/google/uuid"
	"github.com/opensvc/fcntllock"
	"github.com/opensvc/flock"
	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/resourcereqs"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/statusbus"
	"github.com/opensvc/om3/v3/core/trigger"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/deepcopy"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/file"
	ulock "github.com/opensvc/om3/v3/util/lock"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/runfiles"
	"github.com/opensvc/om3/v3/util/scsi"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	ObjectDriver interface {
		Log() *plog.Logger
		VarDir() string
		ResourceByID(string) Driver
		ResourcesByDrivergroups([]driver.Group) Drivers
	}

	Setenver interface {
		Setenv()
	}

	// TriggerCommander is an object evaluating the command of a trigger
	// of its resources at the time the trigger runs, as a post trigger
	// reads what the action made.
	TriggerCommander interface {
		TriggerCommand(rid, hook string) (string, error)
	}

	StatusLogger interface {
		Info(string, ...any)
		Warn(string, ...any)
		Error(string, ...any)
		Len() int
		Reset()
		Entries() []StatusLogEntry
		Merge(StatusLogger)
		ChangesAt(time.Time)
		ChangeAt() time.Time
		RPOBreachesAt(time.Time)
		RPOBreachAt() time.Time
	}

	// requirer is the part of a resource StatusCheckRequires needs.
	requirer interface {
		Requires(string) *resourcereqs.T
		RID() string
	}

	// varDirer is the part of a resource the stopped flag file helpers need.
	varDirer interface {
		VarDir() string
	}

	// Driver exposes what can be done with a resource
	Driver interface {
		Provisioned(context.Context) (provisioned.T, error)

		// common
		ApplyPG(context.Context) error
		ResetPG(context.Context) error
		DriverID() driver.ID
		GetObject() any
		GetPG() *pg.Config
		GetPGID() string
		ID() *resourceid.T
		IsActionDisabled() bool
		IsDisabled() bool
		IsEncap() bool
		IsMonitored() bool
		IsOptional() bool
		IsProvisionDisabled() bool
		IsUnprovisionDisabled() bool
		IsShared() bool
		IsStandby() bool
		IsStopped() bool
		IsStatusDisabled() bool

		GetConfigurationError() error
		SetConfigurationError(error)

		// Label returns a formatted short description of the Resource
		Label(context.Context) string

		Log() *plog.Logger
		Manifest() *manifest.T
		MatchRID(string) bool
		MatchSubset(string) bool
		MatchTag(string) bool
		Requires(string) *resourcereqs.T
		RID() string
		RSubset() string
		SetDisabled(v bool)
		SetObject(any)
		SetPG(*pg.Config)
		SetRID(string) error
		SetStandby(standby bool, builtOnIt string)
		StandbyFor() string
		Status(context.Context) status.T
		StatusLog() StatusLogger
		TagSet() TagSet
		Trigger(context.Context, trigger.Blocking, trigger.Hook, trigger.Action) error
		VarDir() string
	}

	Restart struct {
		// Count is how many times imon should try to restart before giving up.
		Count int

		// Delay is the duration between 2 restarts.
		Delay *time.Duration
	}

	// T is the resource type, embedded in each drivers type
	T struct {
		ResourceID              *resourceid.T
		Subset                  string
		Disable                 bool
		Monitor                 bool
		Optional                bool
		Standby                 bool
		Shared                  bool
		Encap                   bool
		Tags                    *set.Set
		BlockingPreStart        string
		BlockingPreStop         string
		BlockingPreRun          string
		BlockingPreProvision    string
		BlockingPreUnprovision  string
		PreStart                string
		PreStop                 string
		PreRun                  string
		PreProvision            string
		PreUnprovision          string
		BlockingPostStart       string
		BlockingPostStop        string
		BlockingPostRun         string
		BlockingPostProvision   string
		BlockingPostUnprovision string
		PostStart               string
		PostStop                string
		PostRun                 string
		PostProvision           string
		PostUnprovision         string
		StartRequires           string
		StopRequires            string
		ProvisionRequires       string
		UnprovisionRequires     string
		UpdateRequires          string
		RunRequires             string
		EnableProvision         bool
		EnableUnprovision       bool

		// standbyFor is the standby resource built on this one, which
		// makes it standby with no standby keyword of its own.
		standbyFor string

		configurationError error
		statusLog          StatusLog
		log                *plog.Logger
		object             any
		objectDriver       ObjectDriver
		pg                 *pg.Config
	}

	// devReservabler is an interface implemented by resource drivers that want the core resource
	// to handle SCSI persistent reservation on a list of devices.
	// PeerDependentStatuser is implemented by the drivers whose status
	// reads a state the actions of the peer instances change, like the roles
	// of a replicated device, which a peer swaps when it starts. The daemon
	// evaluates such a status again when a peer instance changes, as nothing
	// local tells it the state moved.
	PeerDependentStatuser interface {
		StatusDependsOnPeers() bool
	}

	// LatePeerser is a replicated resource able to say which peers miss
	// writes this node has. A peer cut from the node writing does not know
	// it by itself. Nil says it could not read it, and not that none does.
	LatePeerser interface {
		LatePeers(context.Context) []string
	}

	// ConfigErrorer is a resource able to say its configuration is wrong
	// while it holds nothing on the node: its start refuses that
	// configuration before it sets anything up, and nothing a former start
	// set up is found. Its status is undef, and the error is its
	// ConfigError, which tells the change of that configuration is not one
	// a resource up would leak by. A resource holding something, or not
	// able to tell, returns nil, and its status says the error.
	ConfigErrorer interface {
		ConfigError(ctx context.Context) error
	}

	// StartBlockerer is a resource able to say what would refuse a start of
	// the instance on this node now, as a replicated disk left behind while
	// its peer ran, which a promotion refuses until a resync brings it up to
	// date.
	StartBlockerer interface {
		StartBlocker(context.Context) *StartBlocker
	}

	// StartBlocker says why the instance of a node can not start now, and
	// whether a resync lifts it. A switch waits, before it stops the source,
	// for the blockers of the destination a resync lifts, and is refused a
	// destination whose blockers no resync lifts.
	StartBlocker struct {
		// Reason says what blocks the start, as "drbd r0 disk Outdated".
		Reason string `json:"reason"`

		// Resync says a resync from a peer holding the data up to date
		// lifts it, which a standby start of the object starts.
		Resync bool `json:"resync,omitempty"`

		// Path is the object whose standby start starts the resync, as the
		// volume of a volume resource, and empty for the object of the
		// resource itself.
		Path string `json:"path,omitempty"`
	}

	devReservabler interface {
		// ReservableDevices must be implement by every driver that wants SCSI PR.
		ReservableDevices(context.Context) device.L

		// IsSCSIPersistentReservationPreemptAbortDisabled is exposing the resource no_preempt_abort keyword value.
		IsSCSIPersistentReservationPreemptAbortDisabled() bool

		// IsSCSIPersistentReservationEnabled is exposing the scsireserv resource keyword value.
		IsSCSIPersistentReservationEnabled() bool

		// PersistentReservationKey is exposing the prkey resource keyword value.
		PersistentReservationKey() string
	}

	devImporter interface {
		ImportDevices(context.Context) error
	}

	SCSIPersistentReservation struct {
		Key            string
		NoPreemptAbort bool
		Enabled        bool
	}

	// ProvisionStatus define if and when the resource became provisioned.
	ProvisionStatus struct {
		Mtime time.Time     `json:"mtime,omitempty"`
		State provisioned.T `json:"state"`

		// Recorded says a provision made the resource on the node, or a
		// sysadmin declared it with a provision --state-only: what it
		// holds is its own. The instance of a node joining the object
		// reads it of its peers, to tell a shared resource the leader
		// made from something else's of the same name.
		Recorded bool `json:"recorded,omitempty"`
	}

	// TagSet is the list of unique tag names found in the resource definition.
	TagSet []string

	// Status is the structure representing the resource status,
	// which is embedded in the instance status.
	Status struct {
		ResourceID    *resourceid.T    `json:"-"`
		Label         string           `json:"label"`
		Log           []StatusLogEntry `json:"log,omitempty"`
		Status        status.T         `json:"status"`
		Type          string           `json:"type"`
		IsProvisioned ProvisionStatus  `json:"provisioned,omitempty"`
		IsMonitored   bool             `json:"monitor,omitempty"`
		IsDisabled    bool             `json:"disable,omitempty"`
		IsOptional    bool             `json:"optional,omitempty"`
		IsEncap       bool             `json:"encap,omitempty"`
		IsStandby     bool             `json:"standby,omitempty"`
		IsStopped     bool             `json:"stopped,omitempty"`

		// Subset is the name of the subset this resource is assigned to.
		Subset string `json:"subset,omitempty"`

		// OutdatedAt is when this status changes with no event to tell,
		// as a copy aging past its delay. Zero if it does not.
		OutdatedAt time.Time `json:"outdated_at,omitzero"`

		// RPOBreachedAt is when the copy this resource keeps on the node
		// breaches, or breached, its recovery point objective: past it,
		// the node taking over would lose more data than the contract of
		// the resource allows. Zero where the resource keeps no copy, as
		// on the node the data is replicated from.
		RPOBreachedAt time.Time `json:"rpo_breached_at,omitzero"`

		// DependsOnPeers says the status reads a state the actions of the
		// peer instances change, so the daemon evaluates it again when a
		// peer instance status changes.
		DependsOnPeers bool `json:"depends_on_peers,omitempty"`

		// LatePeers are the nodes whose replica of the data of this
		// resource misses writes this node has. It is empty when they
		// miss none, and nil, not said, when this node did not read it.
		LatePeers []string `json:"late_peers,omitzero"`

		// StartBlocker says what would refuse a start of the resource on
		// this node now, nil when nothing would.
		StartBlocker *StartBlocker `json:"start_blocker,omitempty"`

		// ConfigError is the error of the configuration of the resource
		// its undef status is due to, set when the resource holds
		// nothing on the node: its start refuses that configuration
		// before it sets anything up, and nothing a former start set up
		// is found. A change of that configuration is what fixes it, and
		// is not refused as the one of a resource up.
		ConfigError string `json:"config_error,omitempty"`

		// Info is a list of key-value pairs providing interesting information to
		// collect site-wide about this resource.
		Info map[string]any `json:"info,omitempty"`

		// Tags is a set of words attached to the resource.
		Tags TagSet `json:"tags,omitempty"`

		// Holds are the values the resource holds on the node while up,
		// as found running rather than as configured: the block devices
		// it exposes and the ones it is made on, as a filesystem on the
		// device another resource exposes. A configuration holding one
		// of them on this node is refused.
		Holds Holds `json:"hold,omitempty"`

		// Files exposes the list of files the driver wants the daemon to replicate
		// from the primary instance to secondary instances.
		Files Files `json:"files,omitempty"`

		// SyncScope says which instances share the Files: a node fetches
		// them from a peer only when the resource has the same scope on
		// both, as a container named differently on each node does not.
		SyncScope string `json:"sync_scope,omitempty"`

		// Datastores is the list of datastores used by the resource.
		// The daemon must watch for these datastore changes
		// (e.g. reinstall files in fs and volumes)
		Datastores naming.Paths `json:"datastores,omitempty"`

		// Volumes is the list of the vol objects the resource uses: the
		// one a volume resource is, as named or by default.
		Volumes naming.Paths `json:"volumes,omitempty"`
	}

	Files []File
	File  struct {
		Checksum string    `json:"csum"`
		Mtime    time.Time `json:"mtime"`
		Name     string    `json:"name"`
		Ingest   bool      `json:"ingest"`
	}

	// RunningInfoList is the list of the in-progress run info (for sync and task).
	RunningInfoList []RunningInfo

	// RunningInfo describes a run in progress (for sync and task).
	RunningInfo struct {
		PID       int       `json:"pid"`
		RID       string    `json:"rid"`
		SessionID uuid.UUID `json:"session_id"`
		At        time.Time `json:"at"`
	}

	Hook int

	StatusInfoSchedAction struct {
		Last time.Time `json:"last"`
	}

	// ScheduleOptions contains the information needed by the object to create a
	// schedule.Entry to append to the object's schedule.Table.
	ScheduleOptions struct {
		Action              string
		MaxParallel         int
		Option              string
		Base                string
		RequireCollector    bool
		RequireProvisioned  bool
		RequireConfirmation bool
		RunDir              string
		Require             string

		// On are the events running the action, and Pace paces
		// these runs.
		On   []string
		Pace string

		// RequireReplicationSource schedules the action on the node the
		// data of the object is replicated from only, the one
		// instance.Status.ReplicationSource says is.
		RequireReplicationSource bool

		// Log asks the scheduled runs logged, as schedule.Config.Log.
		Log bool
	}
)

const (
	Pre Hook = iota
	Post
)

var (
	ErrActionNotSupported      = errors.New("the resource action is not supported on resource")
	ErrActionPostponedToLinker = errors.New("the resource action is postponed to its linker")
	ErrDisabled                = errors.New("the resource is disabled")
	ErrActionReqNotMet         = errors.New("the resource action requirements are not met")
	ErrBarrier                 = errors.New("barrier hit")
)

func (t *Restart) GetRestart() Restart {
	return *t
}

func (t *Restart) SetRestart(n *Restart) {
	t = n
}

// IsMonitoredFlag returns a one character representation of the IsMonitored state.
func (t *Status) IsMonitoredFlag() string {
	if t.IsMonitored {
		return "M"
	}
	return "."
}

// IsDisabledFlag returns a one character representation of the IsDisabled state.
func (t *Status) IsDisabledFlag() string {
	if t.IsDisabled {
		return "D"
	}
	return "."
}

// RestartFlag returns a one character representation of the Restart state.
func (t *Status) RestartFlag(restart, retries int) string {
	switch {
	case t.IsStopped:
		return "X"
	case restart <= 0:
		return "."
	case retries <= 0:
		return "0"
	case retries < 10:
		return fmt.Sprintf("%d", retries)
	default:
		return "+"
	}
}

// IsOptionalFlag returns a one character representation of the IsOptional state.
func (t *Status) IsOptionalFlag() string {
	if t.IsOptional {
		return "O"
	}
	return "."
}

// IsEncapFlag returns a one character representation of the IsEncap state.
func (t *Status) IsEncapFlag() string {
	if t.IsEncap {
		return "E"
	}
	return "."
}

// StandsBy says the resource counts as a standby one in the status of its
// instance: it is meant to be up with the instance down.
//
// A drbd is so as a secondary only. A primary has the active role, which no
// peer can take meanwhile: with the instance down it is an anomaly, as any
// other resource left up, and with nothing else in the instance it is what
// being up is.
func (t Status) StandsBy() bool {
	return t.IsStandby && !(t.Type == "disk.drbd" && t.Status == status.Up)
}

// IsStandbyFlag returns a one character representation of the IsStandby state.
func (t *Status) IsStandbyFlag() string {
	if t.IsStandby {
		return "S"
	}
	return "."
}

// IsProvisionedFlag returns a one character representation of the IsProvisioned state.
func (t *Status) IsProvisionedFlag() string {
	return t.IsProvisioned.State.FlagString()
}

func NewResourceFunc(drvID driver.ID) func() Driver {
	drv, ok := driver.Get(drvID)
	if !ok {
		return nil
	}
	if a, ok := drv.Allocator.(func() Driver); ok {
		return a
	}
	return nil
}

// IsOptional returns true if the resource definition contains optional=true.
// An optional resource does not break an object action on error.
//
// Resource having actions disabled are always considered optional, because
// there is nothing we can do to change the state, which would cause
// orchestration loops.
func (t *T) IsOptional() bool {
	if t.IsActionDisabled() {
		return true
	}
	return t.Optional
}

// IsEncap returns true if the resource definition contains encap=true.
func (t *T) IsEncap() bool {
	return t.Encap || t.MatchTag("encap")
}

// IsDisabled returns true if the resource definition contains disable=true.
func (t *T) IsDisabled() bool {
	return t.Disable
}

// IsProvisionDisabled returns true if the resource definition contains provision=false.
func (t *T) IsProvisionDisabled() bool {
	return !t.EnableProvision
}

// IsUnprovisionDisabled returns true if the resource definition contains unprovision=false.
func (t *T) IsUnprovisionDisabled() bool {
	return !t.EnableUnprovision
}

// IsStandby returns true if the resource definition contains standby=true, or
// when a standby resource of the object is built on this one.
func (t *T) IsStandby() bool {
	return t.Standby || t.standbyFor != ""
}

// SetStandby says whether the resource is standby, and the standby resource
// built on it when it is standby for that one rather than by its own standby
// keyword.
func (t *T) SetStandby(standby bool, builtOnIt string) {
	t.Standby = standby && builtOnIt == ""
	t.standbyFor = ""
	if standby {
		t.standbyFor = builtOnIt
	}
}

// StandbyFor returns the standby resource built on this one which makes it
// standby, and an empty string when its own standby keyword does.
func (t *T) StandbyFor() string {
	return t.standbyFor
}

// IsStopped returns true if the stopped flag file exists.
func (t *T) IsStopped() bool {
	v, _ := IsStopped(t)
	return v
}

// IsShared returns true if the resource definition contains shared=true.
func (t *T) IsShared() bool {
	return t.Shared
}

// IsMonitored returns true if the resource definition contains monitor=true.
func (t *T) IsMonitored() bool {
	return t.Monitor
}

// IsStatusDisabled returns true if the resource definition contains tag=nostatus ...
// In this case, the resource status is always n/a
func (t *T) IsStatusDisabled() bool {
	return t.MatchTag("nostatus")
}

// IsActionDisabled returns true if the resource definition contains tag=noaction ...
// In this case, the resource actions like stop and start are skipped.
func (t *T) IsActionDisabled() bool {
	return t.MatchTag("noaction")
}

func (t *T) GetConfigurationError() error {
	return t.configurationError
}

func (t *T) SetConfigurationError(err error) {
	t.configurationError = err
}

// RSubset returns the resource subset name
func (t *T) RSubset() string {
	return t.Subset
}

// StatusLog returns a reference to the resource log
func (t *T) StatusLog() StatusLogger {
	return &t.statusLog
}

// RID returns the string representation of the resource id
func (t *T) RID() string {
	return t.ResourceID.String()
}

// ID returns the resource id struct
func (t *T) ID() *resourceid.T {
	return t.ResourceID
}

// SetRID sets the resource identifier
func (t *T) SetRID(v string) error {
	rid, err := resourceid.Parse(v)
	if err != nil {
		return err
	}
	t.ResourceID = rid
	return nil
}

// SetDisable is used by the resource configurer to disable the resource if
// the instance is disabled.
func (t *T) SetDisabled(v bool) {
	t.Disable = v
}

// SetPG sets the process group config parsed from the config
func (t *T) SetPG(v *pg.Config) {
	t.pg = v.WithLogger(t.log)
}

// GetPG returns the private pg resource field
func (t *T) GetPG() *pg.Config {
	return t.pg
}

// GetPGID returns the pg id configured via SetPG, or "" if unset
func (t *T) GetPGID() string {
	if t.pg == nil {
		return ""
	}
	return t.pg.ID
}

// ApplyPG applies the pg configuration for the parents pg and for this resource pg.
func (t *T) ApplyPG(ctx context.Context) error {
	pgConfig := t.GetPG()
	if pgConfig == nil {
		return nil
	}
	mgr := pg.FromContext(ctx)
	if mgr != nil {
		mgr.Register(pgConfig)

		// Apply all deferred pg updates (namespace, object, resourceset) before applying this resource
		if err := mgr.ApplyConfigs(); err != nil {
			return err
		}
	}
	return nil
}

// ResetPG lifts the capping of the process group of this resource, and of the
// groups above it the object owns.
//
// It registers the group the way applying does, and lifts what is not lifted
// yet: the walk reaches every resource, and each call finds only its own group
// left to do.
func (t *T) ResetPG(ctx context.Context) error {
	pgConfig := t.GetPG()
	if pgConfig == nil {
		return nil
	}
	mgr := pg.FromContext(ctx)
	if mgr == nil {
		return nil
	}
	mgr.Register(pgConfig)
	return mgr.ResetConfigs()
}

// SetObject holds the useful interface of the parent object of the resource.
func (t *T) SetObject(o any) {
	if od, ok := o.(ObjectDriver); !ok {
		panic("SetObject accepts only ObjectDriver")
	} else {
		t.object = o
		t.log = t.getLoggerFromObjectDriver(od)
	}
}

// GetObject returns the object interface set by SetObjectriver upon configure.
func (t *T) GetObject() any {
	return t.object
}

// GetObjectDriver returns the object driver interface of the object set by SetObject upon configure.
func (t *T) GetObjectDriver() ObjectDriver {
	return t.object.(ObjectDriver)
}

func (t *T) getLoggerFromObjectDriver(o ObjectDriver) *plog.Logger {
	l := o.Log().AddPrefix(t.ResourceID.String()+": ").Attr("rid", t.ResourceID)
	if t.Subset != "" {
		l = l.Attr("subset", t.Subset)
	}
	return l
}

// Log returns the resource logger
func (t *T) Log() *plog.Logger {
	return t.log
}

// MatchRID returns true if:
//
//   - the pattern is a just a drivergroup name and this name matches this resource's drivergroup
//     ex: fs#1 matches fs
//   - the pattern is a fully qualified resourceid, and its string representation equals the
//     pattern.
//     ex: fs#1 matches fs#1
func (t *T) MatchRID(s string) bool {
	return t.ResourceID.Match(s)

}

// MatchSubset returns true if the resource subset equals the pattern.
func (t *T) MatchSubset(s string) bool {
	return t.Subset == s
}

// MatchTag returns true if one of the resource tags equals the pattern.
func (t *T) MatchTag(s string) bool {
	if t.Tags == nil {
		return false
	}
	return t.Tags.Has(s)
}

func (t *T) TagSet() TagSet {
	s := make(TagSet, 0)
	t.Tags.Do(func(e any) { s = append(s, e.(string)) })
	return s
}

func formatResourceLabel(ctx context.Context, r Driver) string {
	name := r.DriverID().Name
	if name == "" {
		return r.Label(ctx)
	} else {
		return strings.Join([]string{name, r.Label(ctx)}, " ")
	}
}

func (t *T) trigger(ctx context.Context, s string) error {
	cmdArgs, err := command.CmdArgsFromString(s)
	if err != nil {
		return err
	}
	if len(cmdArgs) == 0 {
		return nil
	}
	// The trigger runs within the timeout of the action it is a trigger of,
	// and the commands it starts die with it: a trigger that hangs ends the
	// action at its timeout, rather than holding it, and the orchestration
	// waiting on it, for ever.
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithName(cmdArgs[0]),
		command.WithVarArgs(cmdArgs[1:]...),
		command.WithLogger(t.log),
		command.WithEnv(append(os.Environ(), "OPENSVC_RID="+t.RID())),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel))
	return cmd.Run()
}

func (t *T) Trigger(ctx context.Context, blocking trigger.Blocking, hook trigger.Hook, action trigger.Action) error {
	var cmd string
	hookID := trigger.Format(blocking, hook, action)
	switch hookID {
	case "blocking_pre_start":
		cmd = t.BlockingPreStart
	case "pre_start":
		cmd = t.PreStart
	case "blocking_post_start":
		cmd = t.BlockingPostStart
	case "post_start":
		cmd = t.PostStart
	//
	case "blocking_pre_stop":
		cmd = t.BlockingPreStop
	case "pre_stop":
		cmd = t.PreStop
	case "blocking_post_stop":
		cmd = t.BlockingPostStop
	case "post_stop":
		cmd = t.PostStop
	//
	case "blocking_pre_run":
		cmd = t.BlockingPreRun
	case "pre_run":
		cmd = t.PreRun
	case "blocking_post_run":
		cmd = t.BlockingPostRun
	case "post_run":
		cmd = t.PostRun
	//
	case "blocking_pre_provision":
		cmd = t.BlockingPreProvision
	case "pre_provision":
		cmd = t.PreProvision
	case "blocking_post_provision":
		cmd = t.BlockingPostProvision
	case "post_provision":
		cmd = t.PostProvision
	//
	case "blocking_pre_unprovision":
		cmd = t.BlockingPreUnprovision
	case "pre_unprovision":
		cmd = t.PreUnprovision
	case "blocking_post_unprovision":
		cmd = t.BlockingPostUnprovision
	case "post_unprovision":
		cmd = t.PostUnprovision
	default:
		return nil
	}
	// The command was evaluated as the action reached the resource, before
	// it acted. Evaluated again now, it reads what the action made, and a
	// reference not available fails it rather than run it with a hole: a
	// blocking trigger fails the action, a non-blocking one is skipped with
	// a warning. The command evaluated before is no proof the trigger is
	// not set: a command made of a reference not available then evaluates
	// empty, or fails an evaluation that leaves it unset.
	if o, ok := t.object.(TriggerCommander); ok {
		s, err := o.TriggerCommand(t.RID(), hookID)
		if err != nil {
			return fmt.Errorf("trigger %s %s %s not run: %w", blocking, hook, action, err)
		}
		cmd = s
	}
	if cmd == "" {
		return nil
	}
	t.Log().Infof("trigger %s %s %s: %s", blocking, hook, action, cmd)
	return t.trigger(ctx, cmd)
}

func (t *T) Requires(action string) *resourcereqs.T {
	reqs := ""
	switch action {
	case "start":
		reqs = t.StartRequires
	case "stop":
		reqs = t.StopRequires
	case "provision":
		reqs = t.ProvisionRequires
	case "unprovision":
		reqs = t.UnprovisionRequires
	case "run":
		reqs = t.RunRequires
	case "update", "full":
		reqs = t.UpdateRequires
	}
	return resourcereqs.New(reqs)
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if exitError, ok := err.(*exec.ExitError); ok {
		return exitError.ExitCode()
	}
	return 0
}

func Setenv(r Driver) {
	if s, ok := r.(Setenver); ok {
		s.Setenv()
	}
}

// IsSelected tells whether the resource r is among the resources the
// running action recorded with actioncontext.WithSelectedRIDs, i.e. the ones
// it works on or reads the state of. The known return value is false when no
// selection is recorded for the object of r, so the caller can apply its
// default policy.
func IsSelected(ctx context.Context, r Driver) (selected, known bool) {
	o, ok := r.GetObject().(interface{ Path() naming.Path })
	if !ok {
		return false, false
	}
	return actioncontext.IsResourceSelected(ctx, o.Path(), r.RID())
}

func StatusCheckRequires(ctx context.Context, action string, r requirer) error {
	reqs := r.Requires(action)
	sb := statusbus.FromContext(ctx)
	for rid, reqStates := range reqs.Requirements() {
		state := sb.Get(rid)
		if state == status.Undef {
			return fmt.Errorf("invalid requirement: resource '%s' does not exist (syntax: <rid>(<state>[,<state])", rid)
		}
		if reqStates.Has(state) {
			continue // requirement met
		}
		return fmt.Errorf("%w: action %s on resource %s requires %s in states (%s), but is %s", ErrActionReqNotMet, action, r.RID(), rid, reqStates, state)
	}
	// all requirements met
	return nil
}

func checkRequires(ctx context.Context, r Driver) error {
	props := actioncontext.Props(ctx)
	reqs := r.Requires(props.Name)
	sb := statusbus.FromContext(ctx)
	for rid, reqStates := range reqs.Requirements() {
		state := sb.Get(rid)
		if state == status.Undef {
			return fmt.Errorf("invalid requirement: resource '%s' does not exist (syntax: <rid>(<state>[,<state])", rid)
		}
		r.Log().Infof("action %s on resource %s requires %s in states (%s), currently is %s", props.Name, r.RID(), rid, reqStates, state)
		if reqStates.Has(state) {
			continue // requirement met
		}
		deadline, ok := ctx.Deadline()
		var timeout time.Duration
		if ok {
			timeout = deadline.Sub(time.Now())
		} else {
			timeout = time.Minute
		}
		switch props.Name {
		case "start", "stop", "provision", "unprovision", "deploy", "purge":
			r.Log().Infof("requirement not met yet. wait %s", timeout.Round(time.Second))
			state = sb.Wait(rid, timeout)
			if reqStates.Has(state) {
				continue // requirement met
			}
		}
		return fmt.Errorf("%w: action %s on resource %s requires %s in states (%s), but is %s", ErrActionReqNotMet, props.Name, r.RID(), rid, reqStates, state)
	}
	// all requirements met. flag a status transition as pending in the bus.
	sb.Pending(r.RID())
	return nil
}

// Boot deactivates a resource when the node is rebooted
func Boot(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	return boot(ctx, r)
}

// Run calls Run() if the resource is a Runner
func Run(ctx context.Context, r Driver) error {
	runner, ok := r.(Runner)
	if !ok {
		return ErrActionNotSupported
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("run requires: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Pre, trigger.Run); err != nil {
		return fmt.Errorf("pre run trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Pre, trigger.Run); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	if err := runner.Run(ctx); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Post, trigger.Run); err != nil {
		return fmt.Errorf("post run trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Post, trigger.Run); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	return nil
}

// PRStop deactivates a resource interfacer S3GPR
func PRStop(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("start requires: %w", err)
	}
	if err := SCSIPersistentReservationStop(ctx, r); err != nil {
		return err
	}
	return nil
}

// PRStart activates a resource interfacer S3GPR
func PRStart(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("start requires: %w", err)
	}
	if err := SCSIPersistentReservationStart(ctx, r); err != nil {
		return err
	}
	return nil
}

// StartStandby activates a resource interfacer
func StartStandby(ctx context.Context, r Driver) error {
	var (
		i  any = r
		fn func(context.Context) error
	)
	if s, ok := i.(startstandbyer); ok {
		fn = s.StartStandby
	} else if s, ok := i.(starter); ok {
		fn = s.Start
	} else {
		return ErrActionNotSupported
	}
	if err := removeStopped(r); err != nil {
		return err
	}
	if !r.IsStandby() {
		return nil
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("start requires: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Pre, trigger.Start); err != nil {
		return fmt.Errorf("pre start trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Pre, trigger.Start); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	if err := SCSIPersistentReservationStart(ctx, r); err != nil {
		return err
	}
	if err := fn(ctx); err != nil {
		return fmt.Errorf("start standby: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Post, trigger.Start); err != nil {
		return fmt.Errorf("post start trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Post, trigger.Start); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	return nil
}

func PGUpdate(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	if err := r.ApplyPG(ctx); err != nil {
		return err
	}
	return nil
}

// applyPGBeforeStart caps the process groups of a resource about to start.
//
// A capping that cannot be applied is said, and does not keep the resource
// from starting, as with the v2 agent: failing the start on it took the
// object down, at its next stop, reboot or failover, for a keyword the node
// could not honor. PGUpdate, which is asked for the capping alone, still
// fails on it.
func applyPGBeforeStart(ctx context.Context, r interface {
	ApplyPG(context.Context) error
	Log() *plog.Logger
}) {
	if err := r.ApplyPG(ctx); err != nil {
		r.Log().Warnf("%s", err)
	}
}

// PGReset lifts the capping of the process group of a resource.
func PGReset(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	if err := r.ResetPG(ctx); err != nil {
		return err
	}
	return nil
}

// Unstop lowers the flag a stop of the resource alone raised, which keeps the
// daemon from restarting it, and starts nothing.
func Unstop(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	return removeStopped(r)
}

// Start activates a resource interfacer
func Start(ctx context.Context, r Driver) error {
	var i any = r
	s, ok := i.(starter)
	if !ok {
		return ErrActionNotSupported
	}
	if err := removeStopped(r); err != nil {
		return err
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("start requires: %w", err)
	}
	applyPGBeforeStart(ctx, r)
	if err := r.Trigger(ctx, trigger.Block, trigger.Pre, trigger.Start); err != nil {
		return fmt.Errorf("pre start trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Pre, trigger.Start); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	if err := SCSIPersistentReservationStart(ctx, r); err != nil {
		return err
	}
	if err := s.Start(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Post, trigger.Start); err != nil {
		return fmt.Errorf("post start trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Post, trigger.Start); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	return nil
}

// Resync execute the resource Resync function, if implemented by the driver.
func Resync(ctx context.Context, r Driver) error {
	var i any = r
	s, ok := i.(resyncer)
	if !ok {
		return ErrActionNotSupported
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := s.Resync(ctx); err != nil {
		return err
	}
	return nil
}

// Split execute the resource Split function, if implemented by the driver.
func Split(ctx context.Context, r Driver) error {
	var i any = r
	s, ok := i.(splitter)
	if !ok {
		return ErrActionNotSupported
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := s.Split(ctx); err != nil {
		return err
	}
	return nil
}

// Full execute the resource Update function, if implemented by the driver.
func Full(ctx context.Context, r Driver) error {
	var i any = r
	s, ok := i.(fuller)
	if !ok {
		return ErrActionNotSupported
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("sync requires: %w", err)
	}
	if err := s.Full(ctx); err != nil {
		return err
	}
	return nil
}

// Update execute the resource Update function, if implemented by the driver.
func Update(ctx context.Context, r Driver) error {
	var i any = r
	s, ok := i.(updater)
	if !ok {
		return ErrActionNotSupported
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("sync requires: %w", err)
	}
	if err := s.Update(ctx); err != nil {
		return err
	}
	return nil
}

// WillPrepareSync says the sync update or full action would have r take
// something before the transfers, as its snapshot: a resource disabled, or
// whose requirements are not met, takes nothing, its update failing or
// skipped anyway.
func WillPrepareSync(ctx context.Context, r Driver) bool {
	var i any = r
	s, ok := i.(SyncPreparer)
	if !ok {
		return false
	}
	if r.IsDisabled() || r.IsActionDisabled() {
		return false
	}
	if !requiresMet(ctx, r) {
		return false
	}
	return s.WillPrepareSync(ctx)
}

// CopiesSyncSnapshot says the configuration has r take a snapshot its
// transfer copies to the peers, with the ones of the other sync resources of
// an action: the state of the node is not looked at.
func CopiesSyncSnapshot(r Driver) bool {
	var i any = r
	s, ok := i.(SyncSnapshotCopier)
	return ok && s.CopiesSyncSnapshot()
}

// requiresMet says the resources r requires for the action are in the states
// it requires, as the status bus knows them now: the check of checkRequires,
// with no wait and no transition flagged.
func requiresMet(ctx context.Context, r Driver) bool {
	props := actioncontext.Props(ctx)
	sb := statusbus.FromContext(ctx)
	for rid, reqStates := range r.Requires(props.Name).Requirements() {
		if sb == nil || !reqStates.Has(sb.Get(rid)) {
			return false
		}
	}
	return true
}

// PrepareSync has r take what its transfer copies from, before the first
// transfer of the action, and returns how to release it. A resource
// WillPrepareSync says takes nothing returns a nil release.
func PrepareSync(ctx context.Context, r Driver) (func() error, error) {
	if !WillPrepareSync(ctx, r) {
		return nil, nil
	}
	Setenv(r)
	return r.(SyncPreparer).PrepareSync(ctx)
}

// Restore executes the resource Restore function, if implemented by the
// driver: the data of a sync resource written back from a snapshot.
func Restore(ctx context.Context, r Driver) error {
	var i any = r
	s, ok := i.(restorer)
	if !ok {
		return ErrActionNotSupported
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	return s.Restore(ctx)
}

// Ingest execute the resource Ingest function, if implemented by the driver.
func Ingest(ctx context.Context, r Driver) error {
	var i any = r
	s, ok := i.(ingester)
	if !ok {
		return ErrActionNotSupported
	}
	defer EvalStatus(ctx, r)
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := s.Ingest(ctx); err != nil {
		return err
	}
	return nil
}

// Shutdown deactivates a resource even if standby is true
func Shutdown(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	return shutdown(ctx, r)
}

// Stop deactivates a resource
func Stop(ctx context.Context, r Driver) error {
	defer EvalStatus(ctx, r)
	return stop(ctx, r)
}

// boot turns the resource to a state ready for a start after node reboot.
func boot(ctx context.Context, r Driver) error {
	var (
		i  any = r
		fn func(context.Context) error
	)
	if err := removeStopped(r); err != nil {
		return err
	}
	if s, ok := i.(booter); ok {
		fn = s.Boot
	} else {
		return ErrActionNotSupported
	}
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := fn(ctx); err != nil {
		return err
	}
	return nil
}

// shutdown turns the resource to a state ready for a server halt
//
//	call Shutdown if implemented
//	else call Stop
func shutdown(ctx context.Context, r Driver) error {
	var (
		i  any = r
		fn func(context.Context) error
	)
	if s, ok := i.(shutdowner); ok {
		fn = s.Shutdown
	} else if s, ok := i.(stopper); ok {
		fn = s.Stop
	} else {
		return ErrActionNotSupported
	}
	if err := removeStoppedIfNoResourceSelector(ctx, r); err != nil {
		return err
	}
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("requires: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Pre, trigger.Stop); err != nil {
		return fmt.Errorf("trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Pre, trigger.Stop); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	if err := createStoppedIfHasResourceSelector(ctx, r); err != nil {
		return err
	}
	if err := fn(ctx); err != nil {
		return err
	}
	if err := SCSIPersistentReservationStop(ctx, r); err != nil {
		return err
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Post, trigger.Stop); err != nil {
		return fmt.Errorf("trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Post, trigger.Stop); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	return nil
}

// stop turns the resource to a state ready for a start.
//
//	standby=false => call Stop
//	standby=true  => call StopStandby if implemented, or do nothing
func stop(ctx context.Context, r Driver) error {
	var (
		i  any = r
		fn func(context.Context) error
	)
	if r.IsStandby() && !actioncontext.IsForce(ctx) {
		if s, ok := i.(stopstandbyer); ok {
			fn = s.StopStandby
		} else {
			if err := removeStoppedIfNoResourceSelector(ctx, r); err != nil {
				return err
			}
			r.Log().Infof("skip 'stop' on standby resource (--force to override)")
			return ErrActionNotSupported
		}
	} else {
		if s, ok := i.(stopper); ok {
			fn = s.Stop
		} else {
			return ErrActionNotSupported
		}
	}
	if err := removeStoppedIfNoResourceSelector(ctx, r); err != nil {
		return err
	}
	if r.IsDisabled() || r.IsActionDisabled() {
		return ErrDisabled
	}
	Setenv(r)
	if err := checkRequires(ctx, r); err != nil {
		return fmt.Errorf("requires: %w", err)
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Pre, trigger.Stop); err != nil {
		return fmt.Errorf("trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Pre, trigger.Stop); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	if err := createStoppedIfHasResourceSelector(ctx, r); err != nil {
		return err
	}
	if err := fn(ctx); err != nil {
		return err
	}
	if err := SCSIPersistentReservationStop(ctx, r); err != nil {
		return err
	}
	if err := r.Trigger(ctx, trigger.Block, trigger.Post, trigger.Stop); err != nil {
		return fmt.Errorf("trigger: %w", err)
	}
	if err := r.Trigger(ctx, trigger.NoBlock, trigger.Post, trigger.Stop); err != nil {
		r.Log().Warnf("trigger: %s (exitcode %d)", err, exitCode(err))
	}
	return nil
}

// EvalStatus evaluates the status of a resource interfacer
func EvalStatus(ctx context.Context, r Driver) status.T {
	s, _ := evalStatus(ctx, r)
	return s
}

// evalStatus evaluates the status of the resource, and returns the error of
// its configuration it is undef for, holding nothing: see ConfigErrorer.
func evalStatus(ctx context.Context, r Driver) (status.T, error) {
	var configErr error
	r.StatusLog().Reset()
	s := status.NotApplicable
	if err := r.GetConfigurationError(); err != nil {
		r.StatusLog().Error("%s", err)
		return s, nil
	}
	var tags []string
	if r.IsActionDisabled() {
		tags = append(tags, "actions disabled")
	}
	if r.IsStatusDisabled() {
		tags = append(tags, "status disabled")
	} else if !r.IsDisabled() {
		Setenv(r)
		if i, ok := r.(ConfigErrorer); ok {
			configErr = i.ConfigError(ctx)
		}
		if configErr != nil {
			r.StatusLog().Error("%s", configErr)
			s = status.Undef
		} else {
			s = r.Status(ctx)
			prStatus, foreign := scsiPersistentReservationStatus(ctx, r, s)
			switch {
			case s == status.NotApplicable:
				s.Add(prStatus)
			case s == status.Up && len(foreign) > 0:
				// Up by its own witness, the resource can not write:
				// another node holds the reservation of its devices,
				// having fenced this one.
				r.StatusLog().Warn("the reservation of %s is held by another node: this node can not write to it", strings.Join(foreign, ", "))
				s.Add(status.Warn)
			}
			if s == status.Up {
				if isStopped, err := IsStopped(r); err != nil {
					r.StatusLog().Error("%s", err)
				} else if isStopped {
					r.StatusLog().Warn("unmanaged start")
				}
			}
		}
	}
	if rid := r.StandbyFor(); rid != "" {
		tags = append(tags, "standby for "+rid)
	}
	if tags != nil {
		r.StatusLog().Info("%s", strings.Join(tags, ", "))
	}
	sb := statusbus.FromContext(ctx)
	sb.Post(r.RID(), s, false)
	return s, configErr
}

// newSCSIPersistentRerservationHandle returns the handle of the reservation
// of the disks of r, when its scsireserv says so, and the devices its driver
// lists, the disks of the handle being the SCSI and multipath disks among
// them, as scsiDisks keeps them.
func newSCSIPersistentRerservationHandle(ctx context.Context, r Driver) (*scsi.PersistentReservationHandle, device.L) {
	var i any = r
	o, ok := i.(devReservabler)
	if !ok {
		r.Log().Tracef("resource does not implement reservable disks listing")
		return nil, nil
	}
	if !o.IsSCSIPersistentReservationEnabled() {
		r.Log().Tracef("scsi pr is not enabled")
		return nil, nil
	}
	listed := o.ReservableDevices(ctx)
	hdl := scsi.PersistentReservationHandle{
		Key:            o.PersistentReservationKey(),
		Devices:        scsiDisks(r, listed),
		NoPreemptAbort: o.IsSCSIPersistentReservationPreemptAbortDisabled(),
		// The daemon starting a resource preempts a reservation another
		// node holds, as a takeover fences the node gone. A restart of
		// the resource does not: it is the node the reservation was taken
		// from trying to get it back, from a node that may run the object.
		Force:        actioncontext.IsForce(ctx) || (env.HasDaemonMonitorOrigin() && !env.IsResourceRestart()),
		Log:          r.Log(),
		StatusLogger: r.StatusLog(),
	}
	return &hdl, listed
}

// isReservable says the device is a SCSI or a multipath disk. It is
// replaced by the tests.
var isReservable = func(dev device.T) (bool, error) {
	return dev.IsReservable()
}

// scsiDisks returns the SCSI and multipath disks among the devices l the
// driver of r lists: a scsireserv reserves the disks of a resource, not the
// devices made on disks, as a logical volume, a md or a loop device, nor a
// filesystem of no device or a network one: the disks under these are the
// resources' making them to reserve, as the disk.vg of a logical volume. Nor
// is a partition reserved as its disk: the reservation of the disk would
// also hold the rest of it, which is not in the control of the object.
func scsiDisks(r Driver, l device.L) device.L {
	disks := make(device.L, 0, len(l))
	for _, dev := range l {
		if v, err := isReservable(dev); err != nil {
			r.Log().Debugf("scsireserv: %s is no disk to reserve: %s", dev, err)
		} else if v {
			disks = append(disks, dev)
		}
	}
	return disks
}

func SCSIPersistentReservationStop(ctx context.Context, r Driver) error {
	if hdl, _ := newSCSIPersistentRerservationHandle(ctx, r); hdl == nil || len(hdl.Devices) == 0 {
		// No disk to release, whether the node has the tools or not.
		return nil
	} else {
		return hdl.Stop()
	}
}

// ImportDevices execute the Driver ImportDevices() function if defined.
// Some drivers need to import devices before they can list the
// reservable devices to register. So use this in the start codepath.
func ImportDevices(ctx context.Context, r Driver) error {
	var i any = r
	o, ok := i.(devImporter)
	if !ok {
		r.Log().Tracef("resource does not implement ImportDevices()")
		return nil
	}
	return o.ImportDevices(ctx)
}

// SCSIPersistentReservationStart reserves the disks of r, before its
// start, when its scsireserv says so: the SCSI and multipath disks among
// the devices its driver lists.
//
// A driver listing no device is refused rather than reserving nothing: the
// resource would start unprotected while saying it is reserved, and the
// devices are what a node not seeing them yet, as one whose lvm hints never
// listed a volume group, misses. Every reservable driver lists, before its
// start, the devices it holds: the physical volumes of a volume group, the
// members of an md array, the vdevs of a zpool, imported or importable, the
// device of a filesystem, a crypt or a disk, the backing disks of a drbd
// resource.
//
// Devices none of which is a disk, as the logical volume of a filesystem,
// a loop device, a tmpfs or a share, leave nothing to reserve: said, and the
// start goes on.
func SCSIPersistentReservationStart(ctx context.Context, r Driver) error {
	if err := ImportDevices(ctx, r); err != nil {
		return err
	}

	if hdl, listed := newSCSIPersistentRerservationHandle(ctx, r); hdl == nil {
		return nil
	} else {
		if len(listed) == 0 {
			return ErrNoDeviceToReserve
		}
		if len(hdl.Devices) == 0 {
			r.Log().Infof("scsireserv: no scsi disk to reserve among %s", listed)
			return nil
		}
		if err := hdl.Start(); err != nil {
			return err
		}
		actionrollback.Register(ctx, func(ctx context.Context) error {
			return hdl.Stop()
		})
		return nil
	}
}

// ErrNoDeviceToReserve is the error of the start of a resource with
// scsireserv whose devices are none on this node.
var ErrNoDeviceToReserve = errors.New("scsireserv: no device to reserve found on this node, not starting unprotected: check the devices of the resource are visible here")

func SCSIPersistentReservationStatus(ctx context.Context, r Driver, coresourceStatus status.T) status.T {
	s, _ := scsiPersistentReservationStatus(ctx, r, coresourceStatus)
	return s
}

// scsiPersistentReservationStatus returns the status of the reservations of
// the devices of r, and the devices another key holds the reservation of.
func scsiPersistentReservationStatus(ctx context.Context, r Driver, coresourceStatus status.T) (status.T, []string) {
	if hdl, listed := newSCSIPersistentRerservationHandle(ctx, r); hdl == nil {
		return status.NotApplicable, nil
	} else {
		if len(listed) > 0 && len(hdl.Devices) == 0 {
			r.StatusLog().Info("scsireserv: no scsi disk to reserve among %s", listed)
			return status.NotApplicable, nil
		}
		hdl.CoresourceStatus = coresourceStatus
		hdl.CoresourceDisabled = r.IsDisabled()
		s := hdl.Status()
		return s, hdl.ForeignReserved
	}
}

// StatusDependsOnPeers tells whether the status of r reads a state the
// actions of the peer instances change, for the daemon to evaluate it again
// when a peer instance changes.
//
// A resource with a SCSI persistent reservation does, whatever its driver:
// a peer starting or stopping takes or drops the reservation its status
// reports the holder of.
func StatusDependsOnPeers(r Driver) bool {
	var i any = r
	if o, ok := i.(devReservabler); ok && o.IsSCSIPersistentReservationEnabled() {
		return true
	}
	if o, ok := i.(PeerDependentStatuser); ok {
		return o.StatusDependsOnPeers()
	}
	return false
}

// getStartBlocker returns what would refuse a start of the resource on this
// node now, or nil.
func getStartBlocker(ctx context.Context, r Driver) *StartBlocker {
	if r.IsDisabled() {
		return nil
	}
	if i, ok := r.(StartBlockerer); ok {
		return i.StartBlocker(ctx)
	}
	return nil
}

// getLatePeers returns the peers whose replica misses writes this node has.
func getLatePeers(ctx context.Context, r Driver) []string {
	if i, ok := r.(LatePeerser); ok && !r.IsDisabled() {
		return i.LatePeers(ctx)
	}
	return nil
}

// GetStatus returns the resource Status for embedding into the instance.Status.
func GetStatus(ctx context.Context, r Driver) Status {
	// EvalStatus must be called before formatResourceLabel (it uses context,
	// on containers it will set the initial inspect.
	resStatus, configErr := evalStatus(ctx, r)
	var configError string
	if configErr != nil {
		configError = configErr.Error()
	}
	return Status{
		Label:      formatResourceLabel(ctx, r),
		Type:       r.DriverID().String(),
		Status:     resStatus,
		Subset:     r.RSubset(),
		Tags:       r.TagSet(),
		Log:        r.StatusLog().Entries(),
		OutdatedAt: r.StatusLog().ChangeAt(),
		Info:       getStatusInfo(ctx, r),
		Files:      getFiles(ctx, r),
		SyncScope:  getSyncScope(r),
		Datastores: getDatastores(ctx, r),
		Volumes:    getVolumes(ctx, r),
		Holds:      getRuntimeHolds(ctx, r, resStatus),

		RPOBreachedAt: r.StatusLog().RPOBreachAt(),

		DependsOnPeers: StatusDependsOnPeers(r),
		LatePeers:      getLatePeers(ctx, r),

		StartBlocker: getStartBlocker(ctx, r),
		ConfigError:  configError,

		IsStopped:   r.IsStopped(),
		IsMonitored: r.IsMonitored(),
		IsOptional:  r.IsOptional(),
		IsStandby:   r.IsStandby(),
		IsDisabled:  r.IsDisabled(),
		IsEncap:     r.IsEncap(),

		// keep last because all previous func calls can add entries
		IsProvisioned: getProvisionStatus(ctx, r),
	}
}

// UndefStatus returns the status of a resource whose status is not read,
// for example because the status evaluation reached its deadline. The
// status is undef. Its log holds the entries that the driver already noted,
// then msg as an error. It holds the fields that the configuration gives,
// and the provisioned state of the flag file: the daemon then still sees a
// node where the resource is provisioned, during an unprovision for
// example. UndefStatus runs no status command of the driver. It passes ctx
// only to the label of the resource, and the caller passes an ended ctx,
// so that a label command fails at once.
func UndefStatus(ctx context.Context, r Driver, msg string) Status {
	log := NewStatusLog(slices.Clone(r.StatusLog().Entries())...)
	log.Error("%s", msg)
	return Status{
		Label:  formatResourceLabel(ctx, r),
		Type:   r.DriverID().String(),
		Status: status.Undef,
		Subset: r.RSubset(),
		Tags:   r.TagSet(),
		Log:    log.Entries(),

		DependsOnPeers: StatusDependsOnPeers(r),

		IsStopped:   r.IsStopped(),
		IsMonitored: r.IsMonitored(),
		IsOptional:  r.IsOptional(),
		IsStandby:   r.IsStandby(),
		IsDisabled:  r.IsDisabled(),
		IsEncap:     r.IsEncap(),

		IsProvisioned: cachedProvisionStatus(r),
	}
}

func printStatus(ctx context.Context, r Driver) error {
	data := GetStatus(ctx, r)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "    ")
	return enc.Encode(data)
}

func printManifest(r Driver) error {
	m := r.Manifest()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "    ")
	return enc.Encode(m)
}

func printHelp(r Driver) error {
	fmt.Println(`Environment variables:
  RES_ACTION=start|stop|status|manifest

Stdin:
  json formatted context data
	`)
	return nil
}

// Action calls the resource method set as the RES_ACTION environment variable
func Action(ctx context.Context, r Driver) error {
	action := os.Getenv("RES_ACTION")
	switch action {
	case "status":
		return printStatus(ctx, r)
	case "stop":
		return Stop(ctx, r)
	case "start":
		return Start(ctx, r)
	case "manifest":
		return printManifest(r)
	default:
		return printHelp(r)
	}
}

// SetLoggerForTest can be used to set resource log for testing purpose
func (t *T) SetLoggerForTest(l *plog.Logger) {
	t.log = l
}

func (t *T) RunningFromLock(intent string) (RunningInfoList, error) {
	var l RunningInfoList
	p := filepath.Join(t.VarDir(), intent)
	lock := flock.New(p, xsession.SessionID().String(), fcntllock.New)
	meta, err := lock.Probe()
	if err != nil {
		return l, nil
	}
	if meta.SessionID == "" {
		return l, nil
	}
	sessionID, _ := uuid.Parse(meta.SessionID)
	l = append(l, RunningInfo{
		At:        meta.At,
		PID:       meta.PID,
		RID:       t.RID(),
		SessionID: sessionID,
	})
	return l, nil
}

func (t *T) Lock(disable bool, timeout time.Duration, intent string) (func(), error) {
	if disable {
		// --nolock
		return func() {}, nil
	}
	p := filepath.Join(t.VarDir(), intent)
	lock := flock.New(p, xsession.SessionID().String(), fcntllock.New)
	err := lock.Lock(timeout, intent)
	if err != nil {
		return nil, ulock.Explain(lock, timeout, err)
	}
	return func() { _ = lock.UnLock() }, nil
}

func getStatusInfo(ctx context.Context, t Driver) (data map[string]any) {
	if i, ok := t.(StatusInfoer); ok {
		data = i.StatusInfo(ctx)
	} else {
		data = make(map[string]any)
	}
	if i, ok := t.(Scheduler); ok {
		data["sched"] = getStatusInfoSched(i)
	}
	return data
}

func getStatusInfoSched(t Scheduler) map[string]StatusInfoSchedAction {
	data := make(map[string]StatusInfoSchedAction)
	for _, e := range t.Schedules() {
		ad := StatusInfoSchedAction{
			Last: e.LastRunAt,
		}
		data[e.Action] = ad
	}
	return data
}

func (t SCSIPersistentReservation) IsSCSIPersistentReservationPreemptAbortDisabled() bool {
	return t.NoPreemptAbort
}

func (t SCSIPersistentReservation) IsSCSIPersistentReservationEnabled() bool {
	return t.Enabled
}

func (t SCSIPersistentReservation) PersistentReservationKey() string {
	return scsi.FormatPRKey(t.Key)
}

func (t *Status) DeepCopy() *Status {
	if t == nil {
		return nil
	}
	n := *t
	if t.ResourceID != nil {
		resourceID := *t.ResourceID
		n.ResourceID = &resourceID
	}
	n.Log = deepcopy.Slice(t.Log)
	n.Tags = deepcopy.Slice(t.Tags)
	n.Files = deepcopy.Slice(t.Files)
	n.Datastores = deepcopy.Slice(t.Datastores)
	n.Volumes = deepcopy.Slice(t.Volumes)
	n.Holds = deepcopy.Slice(t.Holds)
	n.LatePeers = deepcopy.Slice(t.LatePeers)
	n.Info = deepcopy.Any(t.Info)
	if t.StartBlocker != nil {
		startBlocker := *t.StartBlocker
		n.StartBlocker = &startBlocker
	}
	return &n
}

func (t *Status) Unstructured() map[string]any {
	m := map[string]any{
		"label":       t.Label,
		"status":      t.Status,
		"type":        t.Type,
		"provisioned": t.IsProvisioned,
		"monitor":     t.IsMonitored,
		"disable":     t.IsDisabled,
		"optional":    t.IsOptional,
		"encap":       t.IsEncap,
		"standby":     t.IsStandby,
		"stopped":     t.IsStopped,
	}
	if len(t.Log) > 0 {
		m["log"] = t.Log
	}
	if t.Subset != "" {
		m["subset"] = t.Subset
	}
	if len(t.Tags) > 0 {
		m["tags"] = t.Tags
	}
	if len(t.Info) > 0 {
		m["info"] = t.Info
	}
	if t.StartBlocker != nil {
		m["start_blocker"] = t.StartBlocker
	}
	if len(t.Volumes) > 0 {
		m["volumes"] = t.Volumes
	}
	return m
}

// Has is true if the rid is found running in the Instance Monitor data sent by the daemon.
func (t *RunningInfoList) Has(rid string) bool {
	for _, r := range *t {
		if r.RID == rid {
			return true
		}
	}
	return false
}

func (t *RunningInfoList) LoadRunDir(rid string, runDir runfiles.Dir) error {
	runDirList, err := runDir.List()
	if err != nil {
		return err
	}
	var errs error
	for _, runfileInfo := range runDirList {
		sessionID, err := uuid.ParseBytes(runfileInfo.Content)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("runfile content parsing to uuid failed: %s", err))
		}
		*t = append(*t, RunningInfo{
			At:        runfileInfo.At,
			PID:       runfileInfo.PID,
			RID:       rid,
			SessionID: sessionID,
		})
	}
	return errs
}

func stoppedFlag(r varDirer) string {
	return filepath.Join(r.VarDir(), "stopped")
}

func IsStopped(r varDirer) (bool, error) {
	path := stoppedFlag(r)
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	} else if os.IsNotExist(err) {
		return false, nil
	} else {
		return false, err
	}
}

// removeStoppedIfNoResourceSelector removes the flag file preventing resource restarts by the daemon
func removeStoppedIfNoResourceSelector(ctx context.Context, r Driver) error {
	if actioncontext.HasResourceSelector(ctx) {
		return nil
	}
	return removeStopped(r)
}

func removeStopped(r Driver) error {
	path := stoppedFlag(r)
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// createStoppedIfHasResourceSelector creates the flag file preventing resource restarts by the daemon
//
// A stop that is a step of another action, like the one ending a provision,
// stops the resource without the user asking for it, and flags nothing.
func createStoppedIfHasResourceSelector(ctx context.Context, r Driver) error {
	if !actioncontext.HasResourceSelector(ctx) || actioncontext.IsStep(ctx) {
		return nil
	}
	if _, ok := r.(starter); !ok {
		// The flag says a resource stopped is to be started again by the
		// user, and its start removes it. A resource with no start, as a
		// task, would keep it for good, and its node out of the daemon
		// decisions.
		return nil
	}
	perm := os.FileMode(0o644)
	path := stoppedFlag(r)
	mkfile := func() (*os.File, error) {
		return os.OpenFile(path, os.O_CREATE|os.O_WRONLY, perm)
	}
	file, err := mkfile()
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(path), perm); err != nil {
			return err
		}
		file, err = mkfile()
	}
	if err != nil {
		return err
	}
	return file.Close()
}

func getDatastores(ctx context.Context, t Driver) naming.Paths {
	i, ok := t.(datastoreLister)
	if !ok {
		return nil
	}
	return i.DatastoreList(ctx)
}

func getVolumes(ctx context.Context, t Driver) naming.Paths {
	i, ok := t.(volumeLister)
	if !ok {
		return nil
	}
	return i.VolumeList(ctx)
}

func getSyncScope(t Driver) string {
	i, ok := t.(syncScoper)
	if !ok {
		return ""
	}
	return i.SyncScope()
}

func getFiles(ctx context.Context, t Driver) Files {
	i, ok := t.(toSyncer)
	if !ok {
		return nil
	}
	_, isIngester := t.(ingester)

	files := make(Files, 0)
	for _, name := range i.ToSync(ctx) {
		mtime := file.ModTime(name)
		checksum, _ := file.MD5(name)
		file := File{
			Name:     name,
			Mtime:    mtime,
			Checksum: fmt.Sprintf("%x", checksum),
			Ingest:   isIngester,
		}
		files = append(files, file)
	}
	return files
}

func (t Files) Lookup(name string) (File, bool) {
	for _, file := range t {
		if file.Name == name {
			return file, true
		}
	}
	return File{}, false
}

// getRuntimeHolds returns the block devices the resource exposes and the ones
// it is made on, while it is up, by the paths they are named by and the
// devices these resolve to: a configuration names a device by any of them.
func getRuntimeHolds(ctx context.Context, r Driver, st status.T) Holds {
	if !st.Is(status.Up, status.Standby) {
		return nil
	}
	devs := make(device.L, 0)
	if o, ok := r.(interface {
		ExposedDevices(context.Context) device.L
	}); ok {
		devs = append(devs, o.ExposedDevices(ctx)...)
	}
	if o, ok := r.(SubDeviceser); ok {
		devs = append(devs, o.SubDevices(ctx)...)
	}
	l := make([]Hold, 0)
	add := func(p string) {
		h := Hold{Class: HoldBlockDevice, Value: p}
		if strings.HasPrefix(p, "/dev/") && !slices.Contains(l, h) {
			l = append(l, h)
		}
	}
	for _, dev := range devs {
		p := dev.Path()
		add(filepath.Clean(p))
		if real, err := filepath.EvalSymlinks(p); err == nil {
			add(real)
		}
	}
	if len(l) == 0 {
		return nil
	}
	return l
}
