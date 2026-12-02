package restaskdocker

// TODO
// * snooze
// * status.json rewrite after lock acquire

import (
	"time"

	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/drivers/rescontainerdocker"
	"github.com/opensvc/om3/v3/drivers/rescontainerocibase"
	"github.com/opensvc/om3/v3/drivers/restaskocibase"
)

type (
	// T is the driver structure.
	T struct {
		restaskocibase.T
	}
)

func New() resource.Driver {
	t := &T{}
	t.SetContainerGetter(t)
	return t
}

// GetContainerDetached returns a ContainerTasker where the base container has
// the Detach value set to false (task are never detached)
func (t *T) GetContainerDetached() restaskocibase.ContainerTasker {
	var startTimeout *time.Duration

	// TODO: verify followoing rule
	if t.RunTimeout != nil {
		startTimeout = t.RunTimeout
	} else if t.Timeout != nil {
		startTimeout = t.Timeout
	}

	ct := &rescontainerdocker.T{
		BT: rescontainerocibase.BT{
			T:                         t.BaseTask.T,
			Detach:                    false, // don't hide the detach value
			SCSIPersistentReservation: t.SCSIPersistentReservation,
			PG:                        t.PG,
			Net:                       t.Net,
			Path:                      t.Path,
			ObjectID:                  t.ObjectID,
			SCSIReserv:                t.SCSIReserv,
			PromoteRW:                 t.PromoteRW,
			NoPreemptAbort:            t.NoPreemptAbort,
			OsvcRootPath:              t.OsvcRootPath,
			GuestOS:                   t.GuestOS,
			Name:                      t.RunContainerName(),
			Hostname:                  t.Hostname,
			Image:                     t.Image,
			ImagePullPolicy:           t.ImagePullPolicy,
			CWD:                       t.CWD,
			User:                      t.User,
			Command:                   t.Command,
			DNS:                       t.DNS,
			DNSExtra:                  t.DNSExtra,
			DNSSearch:                 t.DNSSearch,
			RunArgs:                   t.RunArgs,
			Entrypoint:                t.Entrypoint,
			Remove:                    true,
			Privileged:                t.Privileged,
			Init:                      t.Init,
			Interactive:               t.Interactive,
			TTY:                       t.TTY,
			VolumeMounts:              t.VolumeMounts,
			Env:                       t.Env,
			SecretsEnv:                t.SecretsEnv,
			ConfigsEnv:                t.ConfigsEnv,
			Devices:                   t.Devices,
			NetNS:                     t.NetNS,
			UserNS:                    t.UserNS,
			PIDNS:                     t.PIDNS,
			IPCNS:                     t.IPCNS,
			UTSNS:                     t.UTSNS,
			ReadOnly:                  t.ReadOnly,
			Sysctl:                    t.Sysctl,
			Limit:                     t.Limit,
			CapAdd:                    t.CapAdd,
			CapDrop:                   t.CapDrop,
			StopTimeout:               t.StopTimeout,
			RegistryCreds:             t.RegistryCreds,
			Registry:                  t.Registry,
			PullTimeout:               t.PullTimeout,
			StartTimeout:              startTimeout,
			LogOutputs:                t.LogOutputs,
			QuietRunOutput:            true,
		},
	}
	if err := ct.Configure(); err != nil {
		t.Log().Errorf("unable to configure docker task container")
	}
	return ct
}
