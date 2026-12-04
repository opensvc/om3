package instance

const (
	// General States
	MonitorStateInit MonitorState = iota
	MonitorStateIdle

	MonitorStateBootSuccess
	MonitorStateBootFailed
	MonitorStateBootProgress

	MonitorStateShutdownProgress
	MonitorStateShutdownFailure
	MonitorStateShutdownSuccess

	MonitorStateStartProgress
	MonitorStateStartFailure
	MonitorStateStartSuccess

	MonitorStateStopProgress
	MonitorStateStopFailure
	MonitorStateStopSuccess

	MonitorStateFreezeProgress
	MonitorStateFreezeFailure
	MonitorStateFreezeSuccess

	MonitorStateUnfreezeProgress
	MonitorStateUnfreezeFailure
	MonitorStateUnfreezeSuccess

	MonitorStateProvisionProgress
	MonitorStateProvisionFailure
	MonitorStateProvisionSuccess

	MonitorStateUnprovisionProgress
	MonitorStateUnprovisionFailure
	MonitorStateUnprovisionSuccess

	MonitorStateDeleteProgress
	MonitorStateDeleteFailure
	MonitorStateDeleteSuccess

	MonitorStateResizeProgress
	MonitorStateResizeFailure
	MonitorStateResizeSuccess

	// MonitorStateResizeStage0 and its siblings are the states an instance
	// takes between the stages of a resize. A chain is grown in at most
	// MaxResizeStages stages, so they are named rather than counted.
	MonitorStateResizeStage0
	MonitorStateResizeStage1
	MonitorStateResizeStage2

	MonitorStateCapProgress
	MonitorStateCapFailure
	MonitorStateCapSuccess

	// the destination of a switch preparing to start, as reconnecting a
	// replicated disk left behind for it to resync before the source stops
	MonitorStatePrepareProgress
	MonitorStatePrepareFailure

	// wait states
	MonitorStateWaitChildren
	MonitorStateWaitParents
	MonitorStateWaitPriors
	MonitorStateWaitLeader
	MonitorStateWaitNonLeader
	MonitorStateWaitSyncs
	MonitorStateWaitDestination
	MonitorStateWaitDestinationFailure

	// MonitorStateWaitFiles is the destination of a placement waiting, before
	// it starts, for the resource files the source it took over from lists.
	MonitorStateWaitFiles

	// MonitorStateWaitAffinity is the instance an orchestration starting
	// the object waits on, no node satisfying its hard affinities yet, for
	// an object they name to come up, as one the same request provisions
	// or starts. MonitorStateWaitAffinityFailure ends the wait when such
	// an object failed or showed no intention to come up, with the reason
	// in the StateReason of the monitor.
	MonitorStateWaitAffinity
	MonitorStateWaitAffinityFailure

	// Miscellaneous
	MonitorStateRunning
	MonitorStateSyncing
	MonitorStatePurgeFailed
	MonitorStateReady
	MonitorStateRestarted

	// MonitorStatePreflightProgress and MonitorStatePreflightSuccess are
	// the states of an instance checking, before any node provisions an
	// object provisioned nowhere, that nothing on its node holds what the
	// object would take. A conflict ends on MonitorStateProvisionFailure,
	// as a provision nothing was done of.
	MonitorStatePreflightProgress
	MonitorStatePreflightSuccess

	// MonitorStateEvicted is the state of an instance the monitor action
	// switch stopped, for a monitored resource it found down, so the
	// object starts on another node: the placement leaves the node out, as
	// one whose start failed, until the instance is cleared. The
	// StateReason says which resource.
	MonitorStateEvicted

	// MonitorStateUnknown is what a value this agent does not know decodes to:
	// a peer running a later version publishes values this one has no
	// name for, and failing to decode them failed the whole heartbeat
	// message the peer sent, which is how a peer is found dead.
	MonitorStateUnknown
)

var (
	MonitorStateToString map[MonitorState]string
	StringToMonitorState map[string]MonitorState

	MonitorStatesFailure = []MonitorState{
		MonitorStateCapFailure,
		MonitorStateDeleteFailure,
		MonitorStateEvicted,
		MonitorStatePrepareFailure,
		MonitorStateWaitDestinationFailure,
		MonitorStateWaitAffinityFailure,
		MonitorStateFreezeFailure,
		MonitorStateProvisionFailure,
		MonitorStatePurgeFailed,
		MonitorStateResizeFailure,
		MonitorStateShutdownFailure,
		MonitorStateStartFailure,
		MonitorStateStopFailure,
		MonitorStateUnfreezeFailure,
		MonitorStateUnprovisionFailure,
	}

	// MonitorStatesNotStarted are the states of an instance that did not
	// start on its node, its start failed or the monitor action switch
	// evicting it: an orchestration treats them alike, and the placement
	// leaves the node out until the instance is cleared.
	MonitorStatesNotStarted = []MonitorState{
		MonitorStateStartFailure,
		MonitorStateEvicted,
	}
)

func init() {
	MonitorStateToString = make(map[MonitorState]string)
	StringToMonitorState = make(map[string]MonitorState)

	stateStrings := []struct {
		state MonitorState
		str   string
	}{
		// General States
		{MonitorStateInit, "init"},
		{MonitorStateIdle, "idle"},

		{MonitorStateBootProgress, "booting"},
		{MonitorStateBootSuccess, "booted"},
		{MonitorStateBootFailed, "boot failed"},

		{MonitorStateShutdownProgress, "shutting"},
		{MonitorStateShutdownFailure, "shutdown failed"},
		{MonitorStateShutdownSuccess, "shutdown"},

		{MonitorStateStartProgress, "starting"},
		{MonitorStateStartFailure, "start failed"},
		{MonitorStateStartSuccess, "started"},

		{MonitorStateStopProgress, "stopping"},
		{MonitorStateStopFailure, "stop failed"},
		{MonitorStateStopSuccess, "stopped"},

		{MonitorStateFreezeProgress, "freezing"},
		{MonitorStateFreezeFailure, "freeze failed"},
		{MonitorStateFreezeSuccess, "frozen"},

		{MonitorStateUnfreezeProgress, "unfreezing"},
		{MonitorStateUnfreezeFailure, "unfreeze failed"},
		{MonitorStateUnfreezeSuccess, "unfrozen"},

		{MonitorStateProvisionProgress, "provisioning"},
		{MonitorStateProvisionFailure, "provision failed"},
		{MonitorStateProvisionSuccess, "provisioned"},

		{MonitorStateUnprovisionProgress, "unprovisioning"},
		{MonitorStateUnprovisionFailure, "unprovision failed"},
		{MonitorStateUnprovisionSuccess, "unprovisioned"},

		{MonitorStateDeleteProgress, "deleting"},
		{MonitorStateDeleteFailure, "delete failed"},
		{MonitorStateDeleteSuccess, "deleted"},

		{MonitorStateResizeProgress, "resizing"},
		{MonitorStateResizeFailure, "resize failed"},
		{MonitorStateResizeSuccess, "resized"},
		{MonitorStateResizeStage0, "resized:0"},
		{MonitorStateResizeStage1, "resized:1"},
		{MonitorStateResizeStage2, "resized:2"},
		{MonitorStateCapProgress, "capping"},
		{MonitorStateCapFailure, "cap failed"},
		{MonitorStateCapSuccess, "capped"},

		{MonitorStatePrepareProgress, "preparing"},
		{MonitorStatePrepareFailure, "prepare failed"},

		// wait states
		{MonitorStateWaitChildren, "wait children"},
		{MonitorStateWaitParents, "wait parents"},
		{MonitorStateWaitLeader, "wait leader"},
		{MonitorStateWaitNonLeader, "wait non-leader"},
		{MonitorStateWaitPriors, "wait priors"},
		{MonitorStateWaitSyncs, "wait syncs"},
		{MonitorStateWaitDestination, "wait destination"},
		{MonitorStateWaitDestinationFailure, "wait destination failed"},
		{MonitorStateWaitFiles, "wait files"},
		{MonitorStateWaitAffinity, "wait affinity"},
		{MonitorStateWaitAffinityFailure, "wait affinity failed"},

		// Miscellaneous
		{MonitorStateRunning, "running"},
		{MonitorStateSyncing, "syncing"},
		{MonitorStatePurgeFailed, "purge failed"},
		{MonitorStateReady, "ready"},
		{MonitorStateRestarted, "restarted"},
		{MonitorStatePreflightProgress, "preflighting"},
		{MonitorStatePreflightSuccess, "preflighted"},
		{MonitorStateEvicted, "evicted"},
		{MonitorStateUnknown, "unknown"},
	}

	// Populate the maps
	for _, stateString := range stateStrings {
		MonitorStateToString[stateString.state] = stateString.str
		StringToMonitorState[stateString.str] = stateString.state
	}
}

// MaxResizeStages is how many stages a resize orchestration grows a chain in.
// A chain crossing more replicated resources than that is grown by hand, one
// stage at a time.
const MaxResizeStages = 3

// ResizeStage is the stage an instance finished, and whether it is between
// stages at all.
func (t MonitorState) ResizeStage() (int, bool) {
	switch t {
	case MonitorStateResizeStage0:
		return 0, true
	case MonitorStateResizeStage1:
		return 1, true
	case MonitorStateResizeStage2:
		return 2, true
	default:
		return 0, false
	}
}

// NewMonitorStateResizeStage is the state of an instance that finished a
// stage of a resize, and whether there is one to name.
func NewMonitorStateResizeStage(stage int) (MonitorState, bool) {
	switch stage {
	case 0:
		return MonitorStateResizeStage0, true
	case 1:
		return MonitorStateResizeStage1, true
	case 2:
		return MonitorStateResizeStage2, true
	default:
		return MonitorStateInit, false
	}
}
