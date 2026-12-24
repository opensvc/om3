package monitor

import (
	"slices"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
)

func (f Frame) StrObjectInstance(path string, node string, scope []string) string {
	s := ""
	objectStatus := f.Current.Cluster.Object[path]
	var avail status.T
	if objectStatus.ActorStatus == nil {
		avail = status.NotApplicable
	} else {
		avail = f.Current.Cluster.Object[path].Avail
	}
	inst := f.Current.Cluster.Node[node].Instance[path]
	if inst.Status != nil {
		var instanceMonitor instance.Monitor
		if inst.Monitor != nil {
			instanceMonitor = *inst.Monitor
		} else {
			instanceMonitor = instance.Monitor{}
		}
		var instanceConfig instance.Config
		if inst.Config != nil {
			instanceConfig = *inst.Config
		} else {
			instanceConfig = instance.Config{}
		}
		instanceStatus := *inst.Status
		s += sObjectInstanceAvail(avail, instanceStatus, instanceMonitor)
		s += sObjectInstanceOverall(instanceStatus)
		s += sObjectInstanceRunning(instanceStatus)
		s += sObjectInstanceRPOBreached(instanceStatus)
		s += sObjectInstanceDRP(instanceConfig)
		s += sObjectInstanceHALeader(instanceMonitor)
		s += sObjectInstanceFrozen(instanceStatus)
		s += sObjectInstanceStopped(instanceStatus)
		s += sObjectInstanceUnprovisioned(instanceStatus)
		s += sObjectInstanceMonitorState(instanceMonitor)
		s += sObjectInstanceMonitorGlobalExpect(instanceMonitor)
	} else if inst.Config != nil || slices.Contains(scope, node) {
		s += iconUndef
	}
	return s
}

func sObjectInstanceAvail(objectAvail status.T, instance instance.Status, mon instance.Monitor) string {
	if mon.IsPreserved {
		return iconPreserved
	}
	switch instance.Avail {
	case status.Undef:
		return iconUndef
	case status.Up:
		return iconUp
	case status.Down:
		if instance.HasStandbyDown() {
			return iconStandbyDown
		}
		if objectAvail == status.Up {
			return iconDown
		}
		return iconDownIssue
	case status.Warn:
		return iconWarning
	case status.NotApplicable:
		return iconNotApplicable
	case status.Standby:
		if objectAvail == status.Up {
			return iconStandby
		}
		return iconStandbyIssue
	default:
		return instance.Avail.String()
	}
}

func sObjectInstanceOverall(instance instance.Status) string {
	if instance.Overall == status.Warn {
		return iconWarning
	}
	return ""
}

// sObjectInstanceRunning marks the instances having at least one resource run
// in progress: a task or a sync. The daemon feeds instance.Status.Running from
// the resource run files, one entry per running resource.
func sObjectInstanceRunning(instance instance.Status) string {
	if len(instance.Running) > 0 {
		return iconRunning
	}
	for _, encap := range instance.Encap {
		if len(encap.Running) > 0 {
			return iconRunning
		}
	}
	return ""
}

// sObjectInstanceRPOBreached marks the instances whose copy of the data is
// older than a resource allows: this node taking over now would lose more
// data than the contract of that resource, its max delay. The time comes from
// the node, and is compared to now here, so the mark is right whenever the
// status was last evaluated.
func sObjectInstanceRPOBreached(instance instance.Status) string {
	if tm := instance.RPOBreachedAt; !tm.IsZero() && now().After(tm) {
		return iconRPOBreached
	}
	return ""
}

func sObjectInstanceDRP(instance instance.Config) string {
	if instance.ActorConfig != nil && instance.ActorConfig.DRP {
		return iconDRP
	}
	return ""
}

func sObjectInstanceHALeader(instanceMonitor instance.Monitor) string {
	if instanceMonitor.IsHALeader {
		return iconLeader
	}
	return ""
}

func sObjectInstanceFrozen(instance instance.Status) string {
	if !instance.FrozenAt.IsZero() {
		return iconFrozen
	}
	return ""
}

// sObjectInstanceStopped marks an instance stopped on purpose, which the
// daemon will not start back on its own until the object is wanted up again.
func sObjectInstanceStopped(instance instance.Status) string {
	if !instance.StoppedAt.IsZero() {
		return iconStopped
	}
	return ""
}

func sObjectInstanceUnprovisioned(instance instance.Status) string {
	switch instance.Provisioned {
	case provisioned.False:
		return iconProvisionAlert
	case provisioned.Mixed:
		return iconProvisionAlert
	default:
		return ""
	}
}

func sObjectInstanceMonitorState(instanceMonitor instance.Monitor) string {
	switch instanceMonitor.State {
	case instance.MonitorStateInit:
		return ""
	case instance.MonitorStateIdle:
		return ""
	default:
		return " " + instanceMonitor.State.String()
	}
}

func sObjectInstanceMonitorGlobalExpect(instanceMonitor instance.Monitor) string {
	switch instanceMonitor.GlobalExpect {
	case instance.MonitorGlobalExpectInit:
		return ""
	case instance.MonitorGlobalExpectNone:
		return ""
	default:
		return hiBlue(" >" + instanceMonitor.GlobalExpect.String())
	}
}
