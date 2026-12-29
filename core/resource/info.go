package resource

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/naming"
)

type (
	Infos struct {
		ObjectPath naming.Path
		Resources  []Info
	}

	Info struct {
		RID  string
		Keys InfoKeys
	}

	InfoKeys []InfoKey

	InfoKey struct {
		Key   string
		Value string
	}

	infoer interface {
		Info(context.Context) (InfoKeys, error)
	}

	restarter interface {
		GetRestart() Restart
	}
)

func GetInfo(ctx context.Context, r Driver) (Info, error) {
	info := Info{
		RID: r.RID(),
		Keys: InfoKeys{
			{
				Key:   "driver",
				Value: fmt.Sprint(r.DriverID()),
			},
			{
				Key:   "standby",
				Value: fmt.Sprint(r.IsStandby()),
			},
			{
				Key:   "standby_for",
				Value: r.StandbyFor(),
			},
			{
				Key:   "optional",
				Value: fmt.Sprint(r.IsOptional()),
			},
			{
				Key:   "disable",
				Value: fmt.Sprint(r.IsDisabled()),
			},
			{
				Key:   "monitor",
				Value: fmt.Sprint(r.IsMonitored()),
			},
			{
				Key:   "shared",
				Value: fmt.Sprint(r.IsShared()),
			},
			{
				Key:   "encap",
				Value: fmt.Sprint(r.IsEncap()),
			},
		},
	}
	if i, ok := r.(restarter); ok {
		restart := i.GetRestart()
		info.Keys = append(info.Keys,
			InfoKey{"restart_count", fmt.Sprint(restart.Count)},
			InfoKey{"restart_delay", fmt.Sprint(restart.Delay)},
		)
	}
	if i, ok := r.(Sizer); ok {
		// A size that cannot be read right now is not an error worth failing
		// the whole listing for: a filesystem that is not mounted has no size
		// to report, and the rest of the resource info is still worth having.
		// The key is then absent, which is the honest answer.
		key := "size"
		if i, ok := r.(SizeInfoKeyer); ok {
			key = i.SizeInfoKey()
		}
		if size, err := i.CurrentSize(ctx); err != nil {
			r.Log().Debugf("%s: %s", key, err)
		} else {
			info.Keys = append(info.Keys, InfoKey{key, fmt.Sprint(size)})
		}
	}
	i, ok := r.(infoer)
	if !ok {
		return info, nil
	}
	if keys, err := i.Info(ctx); err != nil {
		return info, err
	} else {
		info.Keys = append(info.Keys, keys...)
	}
	return info, nil
}

func (t InfoKey) String() string {
	return fmt.Sprintf("%#v", t)
}

func (t Infos) String() string {
	buff := t.ObjectPath.String() + "\n"
	for _, info := range t.Resources {
		buff += " " + info.RID + "\n"
		for _, key := range info.Keys {
			buff += "  " + key.String() + "\n"
		}
	}
	return buff
}

func NewInfos(p naming.Path) Infos {
	return Infos{
		ObjectPath: p,
		Resources:  make([]Info, 0),
	}
}
