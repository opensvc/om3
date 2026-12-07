package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	// Monitor describes the in-daemon states of an instance
	Monitor struct {
		GlobalExpect          MonitorGlobalExpect `json:"global_expect"`
		GlobalExpectUpdatedAt time.Time           `json:"global_expect_updated_at"`
		GlobalExpectOptions   any                 `json:"global_expect_options"`

		// IsLeader flags the instance as the one where to provision as leader.
		// The provisioning leader is responsible for preparing the shared resources.
		// There can be only one leader, whatever the topology.
		IsLeader bool `json:"is_leader"`

		// IsHALeader flags the instances to start automatically if orchestrate=ha
		// or when the admin posted a start orchestration.
		// There can be one leader on a failover object, or many leaders with a flex topology.
		IsHALeader bool `json:"is_ha_leader"`

		LocalExpect          MonitorLocalExpect `json:"local_expect"`
		LocalExpectUpdatedAt time.Time          `json:"local_expect_updated_at"`

		// OrchestrationID is the accepted orchestration id that will be unset
		// when orchestration is reached on local node
		OrchestrationID uuid.UUID `json:"orchestration_id"`

		// OrchestrationIsDone is set by the orchestration when it decides the instance state has reached its target.
		// It is used to clear orchestration and orchestration id up when all instance monitors have
		// OrchestrationIsDone set.
		OrchestrationIsDone bool `json:"orchestration_is_done"`

		SessionID      xsession.ID  `json:"session_id"`
		State          MonitorState `json:"state"`
		StateUpdatedAt time.Time    `json:"state_updated_at"`

		// StateReason says why the instance is in a failure state, when
		// the state alone does not, as the object a wait for a hard
		// affinity gave up on. It is cleared when the state is no
		// failure.
		StateReason string `json:"state_reason,omitempty"`

		// Issues says what keeps the instance from being orchestrated
		// as usual, for the operator to act on, as a version of its
		// config a delete or a purge removed elsewhere.
		Issues []string `json:"issues,omitempty"`

		MonitorActionExecutedAt time.Time        `json:"monitor_action_executed_at"`
		IsPreserved             bool             `json:"preserved"`
		Resources               ResourceMonitors `json:"resources,omitempty"`
		UpdatedAt               time.Time        `json:"updated_at"`

		Parents  map[string]status.T `json:"parents,omitempty"`
		Children map[string]status.T `json:"children,omitempty"`
	}

	ResourceMonitors map[string]ResourceMonitor

	// MonitorUpdate is embedded in the SetInstanceMonitor message to
	// change some Monitor values. A nil value does not change the
	// current value.
	MonitorUpdate struct {
		GlobalExpect        *MonitorGlobalExpect `json:"global_expect"`
		GlobalExpectOptions any                  `json:"global_expect_options"`
		LocalExpect         *MonitorLocalExpect  `json:"local_expect"`
		State               *MonitorState        `json:"state"`

		// CandidateOrchestrationID is a candidate orchestration id for a new imon orchestration.
		CandidateOrchestrationID uuid.UUID `json:"orchestration_id"`

		// RevertShutdownID is the id of a daemon shutdown that failed,
		// to undo: a monitor still in the local expect shutdown this
		// shutdown asked goes back to the local expect it left for it,
		// and any other monitor is left as it is.
		RevertShutdownID uuid.UUID `json:"revert_shutdown_id"`
	}

	// ResourceMonitor describes the restart states maintained by the daemon
	// for an object instance.
	ResourceMonitor struct {
		Restart *ResourceMonitorRestart `json:"restart,omitempty"`
	}
	ResourceMonitorRestart struct {
		Remaining int       `json:"remaining,omitempty"`
		LastAt    time.Time `json:"last_at,omitempty"`
	}

	MonitorState        int
	MonitorLocalExpect  int
	MonitorGlobalExpect int

	MonitorGlobalExpectOptionsRestarted struct {
		Force bool `json:"force"`
	}

	// MonitorGlobalExpectOptionsStopped carries how a stop treats the syncs
	// running on the instance: it waits for them to end, or it interrupts
	// them when InterruptSyncs is set.
	MonitorGlobalExpectOptionsStopped struct {
		InterruptSyncs bool `json:"interrupt_syncs,omitempty"`
	}

	// MonitorGlobalExpectOptionsProvisioned carries how a provision treats
	// the system resources it finds on the nodes: with Adopt, a provision
	// takes over the ones there already, as replicated storage a restored
	// object finds, rather than checking first that nothing holds them.
	MonitorGlobalExpectOptionsProvisioned struct {
		Adopt bool `json:"adopt,omitempty"`
	}

	// MonitorGlobalExpectOptionsPurged carries whether a purge goes on
	// without the instance a node away holds up or provisioned, which it
	// can not release, maybe the only copy of the data: that instance is
	// kept stopped on the return of its node, to purge or keep there.
	MonitorGlobalExpectOptionsPurged struct {
		Force bool `json:"force,omitempty"`
	}

	// MonitorGlobalExpectOptionsDeleted is MonitorGlobalExpectOptionsPurged
	// for a delete.
	MonitorGlobalExpectOptionsDeleted struct {
		Force bool `json:"force,omitempty"`
	}

	// MonitorGlobalExpectOptionsUnprovisioned carries whether an unprovision
	// goes on without the instance a node away holds provisioned, which it
	// does not wait for: the leader may release shared resources that
	// instance still uses.
	MonitorGlobalExpectOptionsUnprovisioned struct {
		Force bool `json:"force,omitempty"`
	}

	// MonitorGlobalExpectOptionsResized carries the configuration a resize is
	// for, so a node does not grow to the size it held before the request.
	MonitorGlobalExpectOptionsResized struct {
		ConfigUpdatedAt time.Time `json:"config_updated_at"`
	}

	// MonitorGlobalExpectOptionsCapped carries the configuration a cap
	// orchestration applies, so a node does not apply the caps it held
	// before the request.
	MonitorGlobalExpectOptionsCapped struct {
		ConfigUpdatedAt time.Time `json:"config_updated_at"`
	}

	MonitorGlobalExpectOptionsPlacedAt struct {
		Destination []string `json:"destination"`
		Live        bool     `json:"live"`

		// InterruptSyncs has the instance stopped interrupt the syncs
		// running on it, instead of waiting for them to end.
		InterruptSyncs bool `json:"interrupt_syncs,omitempty"`
	}
)

var (
	ErrInvalidGlobalExpect = errors.New("invalid instance monitor global expect")
	ErrInvalidLocalExpect  = errors.New("invalid instance monitor local expect")
	ErrInvalidState        = errors.New("invalid instance monitor state")
	ErrSameGlobalExpect    = errors.New("instance monitor global expect is already set to the same value")
)

func (t MonitorState) IsOneOf(states ...MonitorState) bool {
	for _, s := range states {
		if s == t {
			return true
		}
	}
	return false
}

func (t MonitorState) IsDoing() bool {
	return strings.HasSuffix(t.String(), "ing")
}

func (t MonitorState) String() string {
	return MonitorStateToString[t]
}

func (t MonitorState) MarshalText() ([]byte, error) {
	if s, ok := MonitorStateToString[t]; !ok {
		return []byte{}, fmt.Errorf("unexpected MonitorState value: %d", t)
	} else {
		return []byte(s), nil
	}
}

func (t *Monitor) UnmarshalJSON(b []byte) error {
	type tempMonitor Monitor
	var mon tempMonitor
	if err := json.Unmarshal(b, &mon); err != nil {
		return err
	}
	// The options are decoded into the type of their global expect, which
	// is what the orchestrations read them as: a peer adopting the global
	// expect of another node adopts its options from here.
	var err error
	switch mon.GlobalExpect {
	case MonitorGlobalExpectPlacedAt:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsPlacedAt](mon.GlobalExpectOptions)
	case MonitorGlobalExpectResized:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsResized](mon.GlobalExpectOptions)
	case MonitorGlobalExpectCapped:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsCapped](mon.GlobalExpectOptions)
	case MonitorGlobalExpectRestarted:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsRestarted](mon.GlobalExpectOptions)
	case MonitorGlobalExpectStopped:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsStopped](mon.GlobalExpectOptions)
	case MonitorGlobalExpectProvisioned:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsProvisioned](mon.GlobalExpectOptions)
	case MonitorGlobalExpectPurged:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsPurged](mon.GlobalExpectOptions)
	case MonitorGlobalExpectDeleted:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsDeleted](mon.GlobalExpectOptions)
	case MonitorGlobalExpectUnprovisioned:
		mon.GlobalExpectOptions, err = decodeGlobalExpectOptions[MonitorGlobalExpectOptionsUnprovisioned](mon.GlobalExpectOptions)
	}
	if err != nil {
		return err
	}
	*t = Monitor(mon)
	return nil
}

// decodeGlobalExpectOptions reads options decoded as a generic value into
// the type T, and leaves an absent value absent.
func decodeGlobalExpectOptions[T any](v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	if typed, ok := v.(T); ok {
		return typed, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var options T
	if err := json.Unmarshal(b, &options); err != nil {
		return nil, err
	}
	return options, nil
}

func (t *MonitorState) UnmarshalText(b []byte) error {
	s := string(b)
	if v, ok := StringToMonitorState[s]; !ok {
		*t = MonitorStateUnknown
		return nil
	} else {
		*t = v
		return nil
	}
}

func (t MonitorLocalExpect) String() string {
	return monitorLocalExpectToString[t]
}

func (t MonitorLocalExpect) MarshalText() ([]byte, error) {
	if s, ok := monitorLocalExpectToString[t]; !ok {
		return []byte{}, fmt.Errorf("unexpected MonitorLocalExpect value: %d", t)
	} else {
		return []byte(s), nil
	}
}

func (t *MonitorLocalExpect) UnmarshalText(b []byte) error {
	s := string(b)
	if v, ok := stringToMonitorLocalExpect[s]; !ok {
		*t = MonitorLocalExpectUnknown
		return nil
	} else {
		*t = v
		return nil
	}
}

func (t MonitorGlobalExpect) String() string {
	return MonitorGlobalExpectStrings[t]
}

func (t MonitorGlobalExpect) MarshalText() ([]byte, error) {
	if s, ok := MonitorGlobalExpectStrings[t]; !ok {
		return []byte{}, fmt.Errorf("unexpected MonitorGlobalExpect value: %d", t)
	} else {
		return []byte(s), nil
	}
}

func (t *MonitorGlobalExpect) UnmarshalText(b []byte) error {
	s := string(b)
	if v, ok := MonitorGlobalExpectValues[s]; !ok {
		*t = MonitorGlobalExpectUnknown
		return nil
	} else {
		*t = v
		return nil
	}
}

func (m *ResourceMonitor) DecRestartRemaining() {
	if m.Restart.Remaining > 0 {
		m.Restart.Remaining -= 1
	}
}

func (t *ResourceMonitor) Unstructured() map[string]any {
	m := map[string]any{}
	if t.Restart != nil {
		m["restart"] = t.Restart.Unstructured()
	}
	return m
}

func (m ResourceMonitors) Set(rid string, rmon ResourceMonitor) {
	m[rid] = rmon
}

func (m ResourceMonitors) Get(rid string) *ResourceMonitor {
	if rmon, ok := m[rid]; ok {
		return &rmon
	} else {
		return nil
	}
}

func (m ResourceMonitors) DeepCopy() ResourceMonitors {
	c := make(ResourceMonitors)
	for k, v := range m {
		c[k] = ResourceMonitor{
			Restart: v.Restart.DeepCopy(),
		}
	}
	return c
}

func (t ResourceMonitors) Unstructured() map[string]map[string]any {
	m := make(map[string]map[string]any)
	for k, v := range t {
		m[k] = v.Unstructured()
	}
	return m
}

func (mon Monitor) DeepCopy() *Monitor {
	v := mon
	v.Resources = v.Resources.DeepCopy()
	if mon.Issues != nil {
		v.Issues = append([]string{}, mon.Issues...)
	}
	if mon.Parents != nil {
		v.Parents = make(map[string]status.T, len(mon.Parents))
		for k, s := range mon.Parents {
			v.Parents[k] = s
		}
	} else {
		v.Parents = nil
	}
	if mon.Children != nil {
		v.Children = make(map[string]status.T, len(mon.Children))
		for k, s := range mon.Children {
			v.Children[k] = s
		}
	} else {
		v.Children = nil
	}
	if mon.GlobalExpectOptions != nil {
		switch mon.GlobalExpect {
		case MonitorGlobalExpectPlacedAt:
			b, _ := json.Marshal(mon.GlobalExpectOptions)
			var placedAt MonitorGlobalExpectOptionsPlacedAt
			// TODO Don't ignore following error
			_ = json.Unmarshal(b, &placedAt)
			v.GlobalExpectOptions = placedAt
		case MonitorGlobalExpectResized, MonitorGlobalExpectCapped, MonitorGlobalExpectRestarted, MonitorGlobalExpectStopped, MonitorGlobalExpectProvisioned,
			MonitorGlobalExpectPurged, MonitorGlobalExpectDeleted, MonitorGlobalExpectUnprovisioned:
			// Values holding no reference: a copy of the value is a deep
			// copy, and keeps the type the orchestrations read them as.
			v.GlobalExpectOptions = mon.GlobalExpectOptions
		// TODO add other cases for globalExpect values that requires GlobalExpectOptions
		default:
			b, _ := json.Marshal(mon.GlobalExpectOptions)
			// TODO Don't ignore following error
			_ = json.Unmarshal(b, &v.GlobalExpectOptions)
		}
	}
	return &v
}

func (t *ResourceMonitorRestart) DeepCopy() *ResourceMonitorRestart {
	if t == nil {
		return nil
	}
	return &ResourceMonitorRestart{
		Remaining: t.Remaining,
		LastAt:    t.LastAt,
	}
}

func (t *ResourceMonitorRestart) Unstructured() map[string]any {
	return map[string]any{
		"remaining": t.Remaining,
		"last_at":   t.LastAt,
	}
}

func (t Monitor) Unstructured() map[string]any {
	m := map[string]any{
		"global_expect":              t.GlobalExpect,
		"global_expect_updated_at":   t.GlobalExpectUpdatedAt,
		"global_expect_options":      t.GlobalExpectOptions,
		"is_leader":                  t.IsLeader,
		"is_ha_leader":               t.IsHALeader,
		"local_expect":               t.LocalExpect,
		"local_expect_updated_at":    t.LocalExpectUpdatedAt,
		"orchestration_id":           t.OrchestrationID,
		"orchestration_is_done":      t.OrchestrationIsDone,
		"session_id":                 t.SessionID,
		"state":                      t.State,
		"state_updated_at":           t.StateUpdatedAt,
		"monitor_action_executed_at": t.MonitorActionExecutedAt,
		"preserved":                  t.IsPreserved,
		"updated_at":                 t.UpdatedAt,
	}
	if t.StateReason != "" {
		m["state_reason"] = t.StateReason
	}
	if len(t.Issues) > 0 {
		m["issues"] = append([]string{}, t.Issues...)
	}
	if len(t.Resources) > 0 {
		m["resources"] = t.Resources.Unstructured()
	}
	if len(t.Parents) > 0 {
		m["parents"] = t.Parents
	}
	if len(t.Children) > 0 {
		m["children"] = t.Children
	}
	return m
}

func (t MonitorUpdate) String() string {
	s := fmt.Sprintf("CandidateOrchestrationID=%s", t.CandidateOrchestrationID)
	if t.State != nil {
		s += fmt.Sprintf(" State=%s", t.State)
	}
	if t.LocalExpect != nil {
		s += fmt.Sprintf(" LocalExpect=%s", t.LocalExpect)
	}
	if t.GlobalExpect != nil {
		s += fmt.Sprintf(" GlobalExpect=%s", t.GlobalExpect)
	}
	if t.GlobalExpectOptions != nil {
		s += fmt.Sprintf(" GlobalExpectOptions=%#v", t.GlobalExpectOptions)
	}
	if t.RevertShutdownID != uuid.Nil {
		s += fmt.Sprintf(" RevertShutdownID=%s", t.RevertShutdownID)
	}
	return fmt.Sprintf("instance.MonitorUpdate{%s}", s)
}
