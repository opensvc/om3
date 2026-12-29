package object

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/encapapi"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/statusbus"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/sizeconv"
	"github.com/opensvc/om3/v3/util/xsession"
)

type exitcoder interface {
	ExitCode() int
}

func (t *actor) FreshStatus(ctx context.Context) (instance.Status, error) {
	ctx = actioncontext.WithProps(ctx, actioncontext.Status)
	ctx, stop := statusbus.WithContext(ctx, t.path)
	defer stop()
	return t.statusEval(ctx)
}

// MonitorStatus returns the service status dataset with monitored resources
// refreshed and non-monitore resources loaded from cache
func (t *actor) MonitorStatus(ctx context.Context) (instance.Status, error) {
	ctx = actioncontext.WithProps(ctx, actioncontext.Status)
	ctx, stop := statusbus.WithContext(ctx, t.path)
	defer stop()
	return t.monitorStatusEval(ctx)
}

// Status returns the service status dataset
//
// When ctx has already ended, Status evaluates nothing, and writes nothing.
// An evaluation with an ended ctx reads no resource, and writes a status
// with every resource undef. A caller can read the status of an object with
// the context of another one, as the vpath of a volume or the vol driver
// do: a plain read must not write such a cut status on that object. Status
// then returns:
//   - the last status written, when it is not outdated: Status returns it
//     with a live ctx too;
//   - the error of ctx, when the last status written is outdated, as older
//     than the configuration, or does not load: the caller, as the vpath
//     of a volume that checks the volume is up, must not act on an old
//     status.
func (t *actor) Status(ctx context.Context) (instance.Status, error) {
	var (
		data instance.Status
		err  error
	)
	if err := ctx.Err(); err != nil {
		if !t.statusDumpOutdated() {
			if data, loadErr := t.statusLoad(); loadErr == nil {
				return data, nil
			}
		}
		return instance.Status{}, err
	}
	ctx = actioncontext.WithProps(ctx, actioncontext.Status)
	ctx, stop := statusbus.WithContext(ctx, t.path)
	defer stop()
	if t.statusDumpOutdated() {
		return t.statusEval(ctx)
	}
	if data, err = t.statusLoad(); err == nil {
		return data, nil
	}
	// corrupted status.json => eval
	return t.statusEval(ctx)
}

func (t *actor) postActionStatusEval(ctx context.Context) {
	if _, err := t.statusEval(ctx); err != nil {
		t.log.Tracef("a status refresh is already in progress: %s", err)
	}
}

// monitorStatusEval refreshes the monitored resources, and takes the status
// of the others from the last status written.
//
// That status is read under the status lock, the same as the refresh. Read
// before it, it can be the one the status evaluation holding the lock is
// about to replace, as the one closing an action does: the refresh waits for
// it, then posts what the resources it did not evaluate were before the
// action, dated after the status the action closed on. A stop is undone that
// way, the instance reported up with nothing running, and every later refresh
// reads that status back, until a full one.
//
// The evaluation is limited to status_timeout: see statusEval.
func (t *actor) monitorStatusEval(ctx context.Context) (instance.Status, error) {
	unlock, err := t.lockStatus(ctx)
	if err != nil {
		return instance.Status{}, err
	}
	defer unlock()
	ctx, cancel := t.withStatusTimeout(ctx)
	defer cancel()
	data, err := t.statusLoad()
	if err != nil {
		data, _, err = t.lockedStatusEval(ctx)
		return data, err
	}
	data, _, err = t.lockedMonitorStatusEval(ctx, data)
	return data, err
}

// statusEval evaluates the instance status under the status lock.
//
// The evaluation is limited to status_timeout, counted from the moment the
// lock is taken. Without this limit, a status command that never returns
// keeps the lock forever: for example, a docker command waits on an engine
// that does not respond. At the deadline, the status is still written: see
// statusDeadline.
//
// An action sets post_action_status_timeout on the evaluation that closes
// it. Both deadlines then exist, and the earlier one applies.
func (t *actor) statusEval(ctx context.Context) (instance.Status, error) {
	data, _, err := t.statusEvalCut(ctx)
	return data, err
}

// statusEvalCut is statusEval, and also returns the cause of the deadline
// that the evaluation reached before it read all the statuses, or nil when
// it read them all. statusEvalCut sets its own deadline, status_timeout,
// under the one of ctx: a caller can not read that cause from ctx.
func (t *actor) statusEvalCut(ctx context.Context) (data instance.Status, cut error, err error) {
	unlock, err := t.lockStatus(ctx)
	if err != nil {
		return instance.Status{}, nil, err
	}
	defer unlock()
	ctx, cancel := t.withStatusTimeout(ctx)
	defer cancel()
	return t.lockedStatusEval(ctx)
}

func (t *actor) setLastStartedAt(data *instance.Status) error {
	stat, err := os.Stat(t.lastStartFile())
	switch {
	case errors.Is(err, os.ErrNotExist):
		data.LastStartedAt = time.Time{}
	case err != nil:
		return err
	default:
		data.LastStartedAt = stat.ModTime()
	}
	return nil
}

// lockedMonitorStatusEval evaluates the monitored resources, and keeps the
// status of data for the others. It returns the cause of the deadline that
// the evaluation reached before it read all the statuses, or nil: see
// resourceStatusEval.
func (t *actor) lockedMonitorStatusEval(ctx context.Context, data instance.Status) (instance.Status, error, error) {
	t.setLastStartedAt(&data)
	data.UpdatedAt = time.Now()
	data.ConfigCsum = t.configCsum
	data.FrozenAt = t.Frozen()
	data.FrozenScope = t.FrozenScope()
	data.StoppedAt = t.StoppedAt()

	// reset fields that t.resourceStatusEval() will re-evaluate
	data.Avail = status.Undef
	data.Overall = status.Undef
	data.Provisioned = provisioned.Undef

	cut, err := t.resourceStatusEval(ctx, &data, true)
	if err != nil {
		return data, nil, fmt.Errorf("resource status eval: %w", err)
	}
	if len(data.Resources) == 0 {
		data.Optional = status.NotApplicable
	}
	data.Usage = t.volumeUsage(ctx, data.Avail)
	data.Running, err = mergedRunningInfoList(t)
	if err != nil {
		return data, cut, fmt.Errorf("merge running resource: %w", err)
	}
	t.recordWrites(ctx, data)
	return data, cut, t.statusDump(data)
}

// lockedStatusEval evaluates all the resources. It returns the cause of the
// deadline that the evaluation reached before it read all the statuses, or
// nil: see resourceStatusEval.
func (t *actor) lockedStatusEval(ctx context.Context) (instance.Status, error, error) {
	var data instance.Status
	t.setLastStartedAt(&data)
	data.UpdatedAt = time.Now()
	data.ConfigCsum = t.configCsum
	data.FrozenAt = t.Frozen()
	data.FrozenScope = t.FrozenScope()
	data.StoppedAt = t.StoppedAt()
	cut, err := t.resourceStatusEval(ctx, &data, false)
	if err != nil {
		return data, nil, fmt.Errorf("resource status eval: %w", err)
	}
	if len(data.Resources) == 0 {
		data.Optional = status.NotApplicable
	}
	data.Usage = t.volumeUsage(ctx, data.Avail)
	data.Running, err = mergedRunningInfoList(t)
	if err != nil {
		return data, cut, fmt.Errorf("merge running resource: %w", err)
	}
	t.recordWrites(ctx, data)
	return data, cut, t.statusDump(data)
}

func mergedRunningInfoList(t interface{}) (resource.RunningInfoList, error) {
	var errs error
	l := make(resource.RunningInfoList, 0)
	for _, r := range listResources(t) {
		if i, ok := r.(resource.Runninger); ok {
			runningInfoList, err := i.Running()
			if err != nil {
				errs = errors.Join(errs, fmt.Errorf("%s: %w", r.RID(), err))
			} else {
				l = append(l, runningInfoList...)
			}
		}
	}
	return l, errs
}

func (t *actor) isEncapNodeMatchingResource(r resource.Driver) (bool, error) {
	isEncapResource := r.IsEncap()
	isEncapNode, err := t.Config().IsInEncapNodes(hostname.Hostname())
	if err != nil {
		return false, err
	}
	if isEncapNode && isEncapResource {
		return true, nil
	}
	if !isEncapNode && !isEncapResource {
		return true, nil
	}
	return false, nil
}

// overallContribution is what the status of a resource of group adds to the
// overall status of the instance.
//
// A sync resource says whether the data is replicated, not whether the
// instance runs: a sync up is nothing to report, and a sync down is a
// warning. Added as they are, a sync up on an instance down, as the one
// receiving the replicas is, would aggregate as warn. v2 did the same.
func overallContribution(group driver.Group, s status.T) status.T {
	if group != driver.GroupSync {
		return s
	}
	switch s {
	case status.Up:
		return status.NotApplicable
	case status.Down:
		return status.Warn
	default:
		return s
	}
}

// statusGroups aggregates the status of the resources of an instance by
// group.
type statusGroups map[driver.Group]*status.Aggregate

// add adds the status of a resource of group to the status of its group. The
// optional resources count too, as the group says what its resources are. A
// disabled resource, or one tagged nostatus, is n/a and adds nothing, as to
// the avail status, but the group is said, n/a, as the instance has
// resources of it. So does a resource whose configuration is in error, which
// is undef.
func (t statusGroups) add(group driver.Group, s status.T, isStandby bool) {
	agg, ok := t[group]
	if !ok {
		agg = &status.Aggregate{}
		agg.Add(status.NotApplicable, false)
		t[group] = agg
	}
	agg.Add(overallContribution(group, s), isStandby)
}

// statuses returns the status of each group, by group name, in an instance of
// status avail.
//
// A group holding only standby resources, as the disks a standby node keeps
// active, is up with the rest of an instance up, and standby on one whose
// other resources are down. v2 said the same.
func (t statusGroups) statuses(avail status.T) map[string]status.T {
	m := make(map[string]status.T, len(t))
	for group, agg := range t {
		s := agg.Status()
		if s == status.Standby && avail == status.Up {
			s = status.Up
		}
		m[group.String()] = s
	}
	return m
}

// resourceStatusEval evaluates the status of the resources into data. Its
// first error is the cause of the deadline that the evaluation reached
// before it read all the statuses, and nil when it read them all: the
// status is still written in that case. Its second error fails the
// evaluation, and no status is written.
func (t *actor) resourceStatusEval(ctx context.Context, data *instance.Status, monitoredOnly bool) (error, error) {
	// The resources are configured once here, and not again before each of
	// them is evaluated.
	//
	// An action configures a resource again right before it acts, because a
	// keyword of one resource can reference what another resource exposes
	// once started, and that value only exists after the referenced resource
	// has run. Evaluating the status changes no state, so nothing a keyword
	// reads can move between here and the end of the pass, and configuring
	// each resource a second time on its turn would evaluate every keyword of
	// the object twice for one status.
	//
	// This also rebuilds the resources, which is what keeps the status
	// refresh that closes an action from reading what the action saw: the
	// drivers it evaluates are not the ones the action just used, so whatever
	// they had cached while changing the state is gone. That separation is a
	// policy, not an optimisation, and it is this call that holds it.
	t.ConfigureResources()

	// The loop over the resources runs to the end even when ctx ends, so
	// that every resource has a status and the status is written: see
	// statusDeadline. The loop context is never canceled, so that the
	// serial and parallel subsets pass every resource to the callback.
	// The callback reads each status with ctx, the context of the
	// evaluation, so that the status commands are killed at the deadline.
	deadline := newStatusDeadline(t, ctx)
	loopCtx := context.WithoutCancel(ctx)

	if !monitoredOnly {
		data.Resources = make(instance.ResourceStatuses)
	}
	var avail, overall status.Aggregate
	groups := make(statusGroups)
	doResourceStatus := func(group driver.Group, resourceStatus resource.Status) {
		groups.add(group, resourceStatus.Status, resourceStatus.StandsBy())
		if tm := resourceStatus.OutdatedAt; !tm.IsZero() && (data.OutdatedAt.IsZero() || tm.Before(data.OutdatedAt)) {
			data.OutdatedAt = tm
		}
		if tm := resourceStatus.RPOBreachedAt; !tm.IsZero() && (data.RPOBreachedAt.IsZero() || tm.Before(data.RPOBreachedAt)) {
			data.RPOBreachedAt = tm
		}
		overall.Add(overallContribution(group, resourceStatus.Status), resourceStatus.StandsBy())
		if !resourceStatus.IsOptional && instance.CountsInAvail(group) {
			avail.Add(resourceStatus.Status, resourceStatus.StandsBy())
		}
		data.Provisioned.Add(resourceStatus.IsProvisioned.State)
		for _, entry := range resourceStatus.Log {
			switch entry.Level {
			case resource.WarnLevel, resource.ErrorLevel:
				overall.Add(status.Warn, false)
				break
			}
		}
	}
	var mu sync.Mutex
	sb := statusbus.FromContext(ctx)
	err := t.ResourceSets().Do(loopCtx, t, "", "status", func(_ context.Context, r resource.Driver) error {
		var (
			resourceStatus      resource.Status
			encapInstanceStatus *instance.EncapStatus

			// unknown is set when the status of the resource is not
			// read before the deadline.
			unknown bool

			// encapNotRead is set when the status of the encapsulated
			// instance of the container is not read before the deadline.
			encapNotRead bool
		)

		if v, err := t.isEncapNodeMatchingResource(r); err != nil {
			return err
		} else if !v {
			return nil
		}

		if err := r.GetConfigurationError(); err != nil {
			log := resource.NewStatusLog()
			log.Error("%s", err)
			resourceStatus.Log = log.Entries()
			// The driver of a resource it could not configure may
			// still tell it holds nothing on the node, as a network
			// it can not plug into, removed, while its namespace is
			// not running: the error is its ConfigError then.
			if i, ok := r.(resource.ConfigErrorer); ok && !r.IsDisabled() && i.ConfigError(ctx) != nil {
				resourceStatus.ConfigError = err.Error()
			}
			mu.Lock()
			data.Resources[r.RID()] = resourceStatus
			// The resource is undef and adds nothing, as to the avail
			// status, but its group is said, as the instance has
			// resources of it.
			groups.add(r.ID().DriverGroup(), resourceStatus.Status, false)
			mu.Unlock()
			return nil
		}

		// The flag a found up may answer for is the one before the
		// status is read.
		flagBefore := resource.ReadProvisionedFlag(r)

		// The evaluation of the monitored resources keeps the status of
		// the last evaluation for a resource not monitored, and does not
		// read it again. It keeps a status undef too, as the one of a
		// resource that an earlier evaluation did not read before its
		// deadline: its status command can still block, and a new read
		// would make each evaluation of the monitored resources wait
		// until its own deadline. The instance then stays warn: see
		// keptNotRead. A resource with no status yet, as one added to
		// the configuration since, is read.
		var (
			cached     resource.Status
			cachedKept bool
		)
		if monitoredOnly && !r.IsMonitored() {
			mu.Lock()
			cached, cachedKept = data.Resources[r.RID()]
			mu.Unlock()
		}

		switch {
		case cachedKept && isNotRead(cached):
			// The status of the resource is still not read: no
			// command of its driver runs, as for a resource not read
			// before the deadline of this evaluation.
			resourceStatus = cached
			sb.Post(r.RID(), resourceStatus.Status, false)
			deadline.keptNotRead()
			unknown = true
		case cachedKept:
			resourceStatus = cached
			sb.Post(r.RID(), resourceStatus.Status, false)
		case deadline.done():
			// The deadline passed before the turn of the resource: its
			// status is not read, and no command of its driver runs.
			resourceStatus = deadline.unknown(r)
			sb.Post(r.RID(), resourceStatus.Status, false)
			unknown = true
		default:
			resourceStatus = resource.GetStatus(ctx, r)
			if deadline.done() {
				// The deadline passed while the status was read. A
				// status command killed at the deadline can make the
				// driver report down, so the status read is not
				// trusted.
				resourceStatus = deadline.unknown(r)
				sb.Post(r.RID(), resourceStatus.Status, false)
				unknown = true
			}
		}

		// The next steps run commands, and a command fails at once when
		// ctx has ended. They are skipped for a resource whose status is
		// not read.
		if !unknown {
			if msg := t.resizeShortfall(ctx, r); msg != "" {
				log := resource.NewStatusLog(resourceStatus.Log...)
				log.Warn("%s", msg)
				resourceStatus.Log = log.Entries()
			}
		}

		// If the resource is up but the provisioned flag is unset, set
		// the provisioned flag, unless an action changed the flag while
		// the status was read: see SetProvisionedFoundSince.
		if !unknown && resourceStatus.IsProvisioned.State == provisioned.False {
			switch resourceStatus.Status {
			case status.Up, status.Standby:
				if ok, _ := resource.SetProvisionedFoundSince(ctx, r, flagBefore); ok {
					resourceStatus.IsProvisioned.State = provisioned.True
				}
			}
		}

		// If the resource is a encap capable container, evaluate the encap instance
		if encapNodes, err := t.EncapNodes(); err != nil {
			return err
		} else if len(encapNodes) > 0 {
			if encapContainer, ok := r.(resource.Encaper); ok {
				if cachedKept {
					resourceStatus.Log = withoutEncapNotRead(resourceStatus.Log)
				}
				// Only a container whose hostname is in encapnodes runs an
				// encapsulated instance of the object. The status of the
				// encapsulated instance of another container is never read,
				// so it is never marked not read.
				hasEncap, err := t.Config().IsInEncapNodes(encapContainer.GetHostname())
				if err != nil {
					return err
				}
				switch {
				case unknown:
					// The status of the container is not read, so the
					// status of its encapsulated instance is not read
					// either.
					encapNotRead = hasEncap
				case !resourceStatus.Status.Is(status.Up, status.Standby):
					encapInstanceStatus = &instance.EncapStatus{
						Status: instance.Status{
							Avail:   status.Down,
							Overall: status.Down,
						},
						Hostname: encapContainer.GetHostname(),
					}
				case !hasEncap:
					// The container runs no encapsulated instance of the
					// object: there is no status to read.
				case deadline.done():
					// The deadline passed after the container status
					// was read, before the read of its encapsulated
					// instance. The container keeps its status.
					encapNotRead = true
					deadline.encapUnknown(&resourceStatus)
				default:
					encapInstanceStatus, err = t.resourceStatusEvalEncap(ctx, encapContainer, false)
					switch {
					case deadline.done():
						// The deadline passed while the status of the
						// encapsulated instance was read: what was read
						// of it is not trusted. The container keeps its
						// status.
						encapInstanceStatus = nil
						encapNotRead = true
						deadline.encapUnknown(&resourceStatus)
					case err != nil:
						log := resource.NewStatusLog(resourceStatus.Log...)
						log.Error("%s", err)
						resourceStatus.Log = log.Entries()
					}
				}
			}
		}

		mu.Lock()
		data.Resources[r.RID()] = resourceStatus

		switch {
		case encapNotRead:
			// Remove the status of the encapsulated instance that the
			// evaluation of the monitored resources keeps from the last
			// evaluation: the daemon would plan the restarts of the
			// encapsulated resources on an old status.
			delete(data.Encap, r.RID())
		case encapInstanceStatus != nil:
			if data.Encap == nil {
				data.Encap = make(instance.EncapMap)
			}
			data.Encap[r.RID()] = *encapInstanceStatus
			for rid, encapResourceStatus := range encapInstanceStatus.Resources {
				resourceID, _ := resourceid.Parse(rid)
				doResourceStatus(resourceID.DriverGroup(), encapResourceStatus)
			}
		}
		doResourceStatus(r.ID().DriverGroup(), resourceStatus)

		mu.Unlock()
		return nil
	})
	if err := deadline.canceled(); err != nil {
		return nil, err
	}
	mu.Lock()
	for rid, drv := range t.unsupportedResources() {
		resourceStatus := unsupportedResourceStatus(drv)
		data.Resources[rid] = resourceStatus
		resourceID, _ := resourceid.Parse(rid)
		doResourceStatus(resourceID.DriverGroup(), resourceStatus)
	}
	data.Avail, data.Overall = avail.Status(), overall.Status()
	// No resource contributed to the aggregated status when the object has no
	// resources at all, or when all its resources are excluded from the
	// aggregation, like the task and sync ones for avail. Report not
	// applicable instead of leaving the zero value undef.
	if data.Avail == status.Undef {
		data.Avail = status.NotApplicable
	}
	if data.Overall == status.Undef {
		data.Overall = status.NotApplicable
	}
	cut := deadline.apply(data)
	data.StatusGroup = groups.statuses(data.Avail)
	sb.Post("avail", data.Avail, false)
	sb.Post("overall", data.Overall, false)
	mu.Unlock()
	return cut, err
}

func (t *actor) installEncapConfig(ctx context.Context, encapContainer resource.Encaper, configFile string) error {
	if e := t.encapAPI(ctx, encapContainer); e != nil {
		b, err := os.ReadFile(configFile)
		if err != nil {
			return err
		}
		return e.InstallConfig(ctx, b)
	}

	// Prepare a io.Reader to serve the config
	r, err := os.Open(configFile)
	if err != nil {
		return err
	}
	defer func() { r.Close() }()

	pipeReader, pipeWriter := io.Pipe()

	// Execute `om <path> create --config=- --restore --force --wait` in the
	// encap container with the config piped in. The object exists there
	// when the config changed on the host: --force replaces it, which a
	// guest agent of any version does, where --restore replaces only on the
	// path of a guest daemon not running.
	args := []string{encapContainer.GetOsvcRootPath(), t.path.String(), "create", "--config=-", "--restore", "--force", "--wait"}
	envs := []string{
		xsession.SessionID().Var(),
		env.Origin().Var(),
	}
	if v := xsession.OrchestrationID().Var(); v != "" {
		envs = append(envs, v)
	}
	cmd, err := encapContainer.EncapCmd(ctx, args, envs, pipeReader)
	if err != nil {
		pipeReader.Close()
		pipeWriter.Close()
		return err
	}
	go func() {
		defer pipeWriter.Close() // signal EOF to the command.
		io.Copy(pipeWriter, r)
	}()
	// What the command says is the reason it failed, which its exit status
	// alone does not tell.
	if out, err := cmd.CombinedOutput(); err != nil {
		if text := lastLines(string(out), encapErrorLines); text != "" {
			return fmt.Errorf("%w: %s", err, text)
		}
		return err
	}
	return nil
}

// encapErrorLines is how many lines of the output of a command run in a
// container an error says.
const encapErrorLines = 3

// lastLines returns the last n non-empty lines of s, joined.
func lastLines(s string, n int) string {
	l := make([]string, 0, n)
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0 && len(l) < n; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			l = append([]string{line}, l...)
		}
	}
	return strings.Join(l, "; ")
}

func (t *actor) resourceStatusEvalEncap(ctx context.Context, encapContainer resource.Encaper, pushed bool) (*instance.EncapStatus, error) {
	var checksum string

	hostname := encapContainer.GetHostname()
	configFile := t.path.ConfigFile()

	if v, err := t.Config().IsInEncapNodes(hostname); err != nil {
		return nil, err
	} else if !v {
		return nil, nil
	}

	encapInstanceStates, err := t.encapInstanceStates(ctx, encapContainer, hostname)
	if errors.Is(err, errEncapNoConfig) {
		if pushed {
			return nil, fmt.Errorf("%w: already pushed", err)
		}
		t.log.Tracef("%s: %s: push the config", t.path, err)
		if err := t.installEncapConfig(ctx, encapContainer, configFile); err != nil {
			return nil, err
		}
		return t.resourceStatusEvalEncap(ctx, encapContainer, true)
	} else if err != nil {
		return nil, err
	}
	if checksum == "" {
		if b, err := file.MD5(configFile); err != nil {
			return nil, fmt.Errorf("config file %s not found for md5sum", configFile)
		} else {
			checksum = fmt.Sprintf("%x", b)
		}
	}
	if encapInstanceStates.Config.Checksum != checksum {
		if pushed {
			return nil, fmt.Errorf("encap instance config checksum (%s) is different than host's (%s): already pushed", encapInstanceStates.Config.Checksum, checksum)
		}
		t.log.Tracef("%s: encap instance config checksum (%s) is different than host's (%s): push the config", t.path, encapInstanceStates.Config.Checksum, checksum)
		if err := t.installEncapConfig(ctx, encapContainer, configFile); err != nil {
			return nil, err
		}
		return t.resourceStatusEvalEncap(ctx, encapContainer, true)
	}

	encapInstanceStatus := instance.EncapStatus{
		Hostname: hostname,
		Status:   encapInstanceStates.Status,
	}.FromOldAgent()
	return &encapInstanceStatus, nil
}

// encapInstanceStates returns the refreshed states of the encap instance on
// hostname, errEncapNoConfig when it has no config yet.
func (t *actor) encapInstanceStates(ctx context.Context, encapContainer resource.Encaper, hostname string) (*instance.States, error) {
	if e := t.encapAPI(ctx, encapContainer); e != nil {
		states, err := e.Status(ctx)
		if errors.Is(err, encapapi.ErrNotFound) {
			return nil, errEncapNoConfig
		}
		return states, err
	}
	args := []string{encapContainer.GetOsvcRootPath(), t.path.String(), "instance", "status", "-r", "-o", "json"}
	envs := []string{
		xsession.SessionID().Var(),
		env.Origin().Var(),
	}
	if v := xsession.OrchestrationID().Var(); v != "" {
		envs = append(envs, v)
	}
	cmd, err := encapContainer.EncapCmd(ctx, args, envs, nil)
	if err != nil {
		return nil, err
	}
	b, err := cmd.CombinedOutput()
	if err != nil {
		if exitErr, ok := err.(exitcoder); ok && exitErr.ExitCode() == xerrors.ExitCodeObjectNotFound {
			return nil, errEncapNoConfig
		}
		return nil, fmt.Errorf("encap instance status: %w: %s", err, strings.TrimSpace(string(b)))
	}
	var encapInstanceStatesList instance.StatesList
	if err := json.Unmarshal(b, &encapInstanceStatesList); err != nil {
		return nil, err
	}
	if len(encapInstanceStatesList) == 0 {
		return nil, fmt.Errorf("%w: no encap instance status", errEncapNoConfig)
	}
	for _, e := range encapInstanceStatesList {
		if hostname == e.Node.Name {
			return &e, nil
		}
	}
	return nil, fmt.Errorf("no instance states found for node %s", hostname)
}

// resizeShortfall says a resource holds less than the size it is configured
// to hold, and nothing when it holds it or when the question does not apply.
//
// The configured size is the target every node converges to, so a resource
// short of it is a resize that stopped part way, which no other reading says:
// a link whose own stage succeeded recorded the size it reached, so its
// keyword and its size agree, and only the target it was growing towards
// disagrees.
//
// A size that cannot be read says nothing. A stopped resource has no size to
// compare, and failing to read one is not a reason to warn about it.
func (t *actor) resizeShortfall(ctx context.Context, r resource.Driver) string {
	sizer, ok := r.(resource.Sizer)
	if !ok {
		return ""
	}
	current, err := sizer.CurrentSize(ctx)
	if err != nil || current <= 0 {
		return ""
	}

	// The keyword is declared by the driver whether or not the configuration
	// sets it, so what is set is read rather than what it converts to: an
	// unset size converts to zero, not to nothing.
	k := key.T{Section: r.RID(), Option: "size"}
	if t.config.Get(k) == "" {
		// The size of the object is not this resource's target. It is what
		// the volume was claimed for from its pool, which the pool hands to
		// the bottom of the chain, and every link above keeps a cut of it
		// for its own metadata. Comparing a link to it warns for ever about
		// a shortfall the layout has by construction.
		return t.resizeSpanShortfall(ctx, r, current)
	}
	if _, err := t.config.EvalDeferring(k, isFreeReference); errors.Is(err, xconfig.ErrRefDeferred) {
		// A size computed from the free space of another resource, as of
		// a volume group, is taken at provision, and is no target after:
		// it says take what is left, as "100%FREE" does, and is 0 once the
		// resource took it. Measuring it here ran a command at every
		// status for nothing. A size computed from a capacity is a target,
		// and is compared.
		return ""
	}
	configured := t.config.GetSize(k)
	if configured == nil || *configured <= 0 {
		return ""
	}
	if current >= *configured {
		return ""
	}
	held, target := resizeSizePair(current, *configured)

	// Whether a resize would make up the difference is the resource's to say,
	// and it says it by refusing to plan one: a raid0 array holds what its
	// members give it and grows by taking another member, so an array
	// configured for more than its members hold is not a resize that stopped
	// part way. It is a size it will never hold, which is worth saying once
	// rather than reporting for ever as unfinished work.
	resizer, ok := r.(resource.Resizer)
	if !ok {
		return fmt.Sprintf("holds %s of the %s it is configured to hold, and cannot be resized", held, target)
	}
	if _, err := resizer.ResizePlan(ctx, *configured); err != nil {
		return fmt.Sprintf("holds %s of the %s it is configured to hold, and cannot grow to it: %s", held, target, err)
	}
	return fmt.Sprintf("holds %s of the %s it is configured to hold, so a resize has not finished", held, target)
}

// resizeSpanShortfall says a resource has not taken all of what is under it.
//
// A resource with no size keyword of its own has no target written anywhere,
// so what says it is behind is the device under it holding more than it asks
// of it. A chain grows from the bottom up, and one that stopped part way is
// exactly that: space made below that nothing above has taken.
//
// Only a resource grown onto what is under it can be read this way. A logical
// volume takes a part of its volume group and leaves the rest, so holding
// less than what is under it says nothing about it.
//
// What the resource asks of the device below is its own plan for the size it
// already holds. That is what makes the reading exact where a subtraction
// would not be: the cut a link keeps for itself is the link's to compute, and
// a link that over-asks, as the drbd metadata does by design, reads as having
// taken everything rather than as being short of it.
func (t *actor) resizeSpanShortfall(ctx context.Context, r resource.Driver, current int64) string {
	spanner, ok := r.(resource.ResizeSpansBelow)
	if !ok || !spanner.ResizeSpansBelow() {
		return ""
	}
	resizer, ok := r.(resource.Resizer)
	if !ok {
		return ""
	}
	subDeviceser, ok := r.(resource.SubDeviceser)
	if !ok {
		return ""
	}
	devs := subDeviceser.SubDevices(ctx)
	if len(devs) != 1 {
		// Which of several devices a resource has not taken is not something
		// this can decide, and a resize refuses such a chain anyway.
		return ""
	}
	below, err := devs[0].Size()
	if err != nil || below <= 0 {
		return ""
	}
	// A link saying what it hands out of a size below is behind when that
	// is more than it holds: a remainder too small for a unit of it, as the
	// end of a device less than an extent of a volume group, is no growth
	// left to take.
	if outer, ok := r.(resource.ResizeHandsOuter); ok {
		if handsOut, err := outer.ResizeHandsOut(ctx); err == nil {
			if handsOut(below) <= current {
				return ""
			}
			held, has := resizeSizePair(current, below)
			return fmt.Sprintf("holds %s while the %s under it holds %s, so a resize has not finished", held, devs[0].Path(), has)
		}
	}
	need, err := resizer.ResizePlan(ctx, current)
	if err != nil || need >= below {
		return ""
	}
	held, has := resizeSizePair(current, below)
	return fmt.Sprintf("holds %s while the %s under it holds %s, so a resize has not finished", held, devs[0].Path(), has)
}

// resizeSizePair renders two sizes so that the difference between them shows.
//
// The compact rendering is the readable one and is kept while the two differ
// under it. A resource short by less than the rendering resolves prints as
// holding what it is configured to hold, which reads as a warning about
// nothing: the drbd of a volume keeps its metadata out of what it hands up,
// and is short by that much for ever.
func resizeSizePair(current, configured int64) (string, string) {
	held := sizeconv.BSizeCompact(float64(current))
	target := sizeconv.BSizeCompact(float64(configured))
	if held != target {
		return held, target
	}
	return fmt.Sprintf("%d bytes", current), fmt.Sprintf("%d bytes", configured)
}

// unsupportedResources returns the resource sections of a driver this agent
// does not have, with the driver they name.
func (t *actor) unsupportedResources() map[string]string {
	t.Lock()
	defer t.Unlock()
	return maps.Clone(t.unsupported)
}

// unsupportedResourceStatus is the status of a resource section of a driver
// this agent does not have.
//
// The section is not configured, so no action touches it, and the object runs
// without it. That is said in the status rather than in a trace log: a
// configuration written for an agent that had the driver, a v2 one among
// them, describes a resource the object no longer has. The resource is
// optional, so the warning raises the overall status and leaves the
// availability alone: an instance going warn over it could trigger its
// monitor action, a node crash among them, for a resource that never ran.
func unsupportedResourceStatus(drv string) resource.Status {
	log := resource.NewStatusLog()
	log.Warn("the %s driver is not supported by this agent: the resource is ignored", drv)
	return resource.Status{
		Label:         drv,
		Type:          drv,
		Status:        status.NotApplicable,
		Log:           log.Entries(),
		IsOptional:    true,
		IsProvisioned: resource.ProvisionStatus{State: provisioned.NotApplicable},
	}
}
