package actioncontext

import (
	"github.com/opensvc/om3/v3/core/ordering"
)

type (
	Properties struct {
		Name      string
		Target    string
		Progress  string
		Failure   string
		Order     ordering.T
		MustLock  bool
		LockGroup string

		// MarksStopped says the action leaves the instance stopped on
		// purpose, so the daemon must not start it back on its own until
		// the object is wanted up again.
		MarksStopped bool

		// ClearsStopped says the action wants the instance up, so the
		// daemon may start it on its own again.
		ClearsStopped bool

		// StepOf names the action this one is a step of, and is empty for
		// an action asked for itself. A step flags nothing stopped on
		// purpose, neither the instance nor a resource: the user asked for
		// the action it is a step of, not for it.
		StepOf string

		// Triggers names the action whose triggers of the DEFAULT section
		// the action runs, once, around its resources: pre_<Triggers>
		// before the first, post_<Triggers> after the last, and their
		// blocking_ variants. It is empty for an action running none, as
		// the steps of another action: the stop ending a provision runs
		// no stop trigger, the user asked for a provision.
		Triggers string

		Rollback        bool
		PG              bool
		TimeoutKeywords []string

		// RemovesPG says the action, unscoped, leaves nothing running in
		// the process groups of the object, which it removes when done,
		// with the systemd properties of their slices: a capping would
		// outlive the object otherwise, and cap the next one made under
		// the same name.
		RemovesPG bool
	}
)

var (
	Boot = Properties{
		Name:            "boot",
		Target:          "booted",
		Progress:        "booting",
		Failure:         "boot failed",
		MustLock:        true,
		Order:           ordering.Desc,
		MarksStopped:    true,
		TimeoutKeywords: []string{"timeout"},
		PG:              true,
	}
	Delete = Properties{
		Name:     "delete",
		Target:   "deleted",
		Progress: "deleting",
		Failure:  "delete failed",
		Order:    ordering.Desc,
		MustLock: true,
	}
	Freeze = Properties{
		Name:     "freeze",
		Target:   "frozen",
		Progress: "freezing",
		Failure:  "freeze failed",
		PG:       true,
	}
	PRStart = Properties{
		Name:            "prstart",
		Failure:         "start failed",
		Progress:        "starting",
		Rollback:        true,
		TimeoutKeywords: []string{"start_timeout", "timeout"},
		PG:              true,
	}
	PRStop = Properties{
		Name:            "prstop",
		Failure:         "stop failed",
		MustLock:        true,
		Order:           ordering.Desc,
		Progress:        "stopping",
		TimeoutKeywords: []string{"stop_timeout", "timeout"},
		PG:              true,
	}
	Set = Properties{
		Name:     "set",
		MustLock: true,
	}
	SetProvisioned = Properties{
		Name:     "set provisioned",
		MustLock: true,
	}
	SetUnprovisioned = Properties{
		Name:     "set unprovisioned",
		MustLock: true,
	}
	Status = Properties{
		Name:      "status",
		PG:        true,
		MustLock:  true,
		LockGroup: "status",
	}
	Enable = Properties{
		Name:     "enable",
		MustLock: true,
	}
	Disable = Properties{
		Name:     "disable",
		MustLock: true,
	}
	Unset = Properties{
		Name:     "unset",
		MustLock: true,
	}
	ValidateConfig = Properties{
		Name:     "validate_config",
		MustLock: true,
	}
	Provision = Properties{
		Name:            "provision",
		Triggers:        "provision",
		Target:          "provisioned",
		Progress:        "provisioning",
		Failure:         "provision failed",
		MustLock:        true,
		Rollback:        true,
		TimeoutKeywords: []string{"provision_timeout", "timeout"},
		PG:              true,
	}
	PushResInfo = Properties{
		Name: "push resinfo",
		PG:   true,
	}
	// Install installs again what the volumes and the filesystems of the
	// instance declare, as their start does, without starting anything.
	Install = Properties{
		Name:     "install",
		MustLock: true,
		PG:       true,
	}
	// Run has no deadline of its own, as the sync actions and as in v2:
	// each task ends its run at its run_timeout, or timeout, and stops
	// what it ran then. A deadline of the action from the object timeout,
	// 1h by default, ended the run of a task whose own timeout is longer
	// before it, and the action of a task that ended well after it as a
	// failure.
	Run = Properties{
		Name:     "run",
		Triggers: "run",
		PG:       true,
	}
	Shutdown = Properties{
		Name:            "shutdown",
		Triggers:        "stop",
		Target:          "shutdown",
		Progress:        "shutting",
		Failure:         "shutdown failed",
		Order:           ordering.Desc,
		TimeoutKeywords: []string{"stop_timeout", "timeout"},
		PG:              true,
		RemovesPG:       true,
	}
	PGUpdate = Properties{
		Name:     "pg_update",
		MustLock: true,
		PG:       true,
	}
	PGReset = Properties{
		Name:     "pg_reset",
		MustLock: true,
		PG:       true,
	}
	Start = Properties{
		Name:            "start",
		Triggers:        "start",
		Target:          "started",
		Progress:        "starting",
		Failure:         "start failed",
		MustLock:        true,
		ClearsStopped:   true,
		Rollback:        true,
		TimeoutKeywords: []string{"start_timeout", "timeout"},
		PG:              true,
	}
	StartStandby = Properties{
		Name:            "startstandby",
		Progress:        "starting",
		Failure:         "start failed",
		MustLock:        true,
		Rollback:        true,
		TimeoutKeywords: []string{"start_timeout", "timeout"},
		PG:              true,
	}
	Stop = Properties{
		Name:            "stop",
		Triggers:        "stop",
		Target:          "stopped",
		Progress:        "stopping",
		Failure:         "stop failed",
		MustLock:        true,
		Order:           ordering.Desc,
		MarksStopped:    true,
		TimeoutKeywords: []string{"stop_timeout", "timeout"},
		PG:              true,
		RemovesPG:       true,
	}
	// ProvisionStop is the stop ending a provision off the placement
	// leader, which leaves stopped what the provision started on an
	// instance it found down.
	ProvisionStop = Properties{
		Name:            "stop",
		Target:          "stopped",
		Progress:        "stopping",
		Failure:         "stop failed",
		MustLock:        true,
		Order:           ordering.Desc,
		StepOf:          "provision",
		TimeoutKeywords: []string{"stop_timeout", "timeout"},
		PG:              true,
		RemovesPG:       true,
	}
	SyncFull = Properties{
		Name:     "full",
		MustLock: true,
		PG:       true,
	}
	SyncIngest = Properties{
		Name:     "sync_ingest",
		MustLock: true,
		PG:       true,
	}
	// RestoreStop and RestoreStart are the steps of a sync restore --stop
	// bringing the instance to the state a restore in place needs: the
	// resources using the heads stopped, the heads started. The restore
	// flags the instance stopped itself, and the start leaves the flag
	// raised, so the daemon starts nothing back on its own.
	RestoreStop = Properties{
		Name:            "stop",
		Target:          "stopped",
		Progress:        "stopping",
		Failure:         "stop failed",
		MustLock:        true,
		Order:           ordering.Desc,
		StepOf:          "sync_restore",
		TimeoutKeywords: []string{"stop_timeout", "timeout"},
		PG:              true,
	}
	RestoreStart = Properties{
		Name:            "start",
		Progress:        "starting",
		Failure:         "start failed",
		MustLock:        true,
		StepOf:          "sync_restore",
		TimeoutKeywords: []string{"start_timeout", "timeout"},
		PG:              true,
	}
	SyncRestore = Properties{
		Name:     "sync_restore",
		MustLock: true,
		PG:       true,
	}
	SyncResync = Properties{
		Name:     "sync_resync",
		MustLock: true,
		PG:       true,
	}
	SyncSplit = Properties{
		Name:     "sync_split",
		MustLock: true,
		PG:       true,
	}
	SyncUpdate = Properties{
		Name:     "update",
		MustLock: true,
		PG:       true,
	}
	Unfreeze = Properties{
		Name:     "unfreeze",
		Target:   "unfrozen",
		Progress: "unfreezing",
		Failure:  "unfreeze failed",
		PG:       true,
	}
	// Unstop lowers the flags a stop raised, as a start does, and starts
	// nothing: the daemon may start the instance, or restart the
	// resources, on its own again. It takes the action lock a start and a
	// stop take, so a stop running meanwhile does not raise a flag it
	// lowered, or the other way round.
	Unstop = Properties{
		Name:          "unstop",
		MustLock:      true,
		ClearsStopped: true,
	}
	Unprovision = Properties{
		Name:            "unprovision",
		Triggers:        "unprovision",
		Target:          "unprovisioned",
		Progress:        "unprovisioning",
		Failure:         "unprovision failed",
		MustLock:        true,
		Order:           ordering.Desc,
		TimeoutKeywords: []string{"unprovision_timeout", "timeout"},
		PG:              true,
		RemovesPG:       true,
	}
)
