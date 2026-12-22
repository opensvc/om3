package omcmd

import (
	"context"
	"time"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectaction"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/datastore"
)

type (
	CmdObjectKeyAdd struct {
		OptsGlobal
		commoncmd.OptsLock
		Name  string
		From  *string
		Value *string

		// Wait, a write through the daemon, held until the configuration
		// reaches every live node of the object, for no longer than Time.
		Wait bool
		Time time.Duration
	}
)

func (t *CmdObjectKeyAdd) Run(kind string) error {
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	patch := func() (api.PatchDataKeys, error) {
		value := t.Value
		if value == nil && t.From == nil {
			s := ""
			value = &s
		}
		return commoncmd.MakeDataPatch(t.Name, value, t.From, api.Add)
	}
	if t.Wait {
		// Waiting for the configuration to reach the peers needs the
		// daemon, which is what propagates it: the write goes through it.
		data, err := patch()
		if err != nil {
			return err
		}
		return commoncmd.RunObjectDataPatch(mergedSelector, data, t.Wait, t.Time)
	}
	return objectaction.New(
		objectaction.WithColor(t.Color),
		objectaction.WithIgnoreNotFound(t.IgnoreNotFound),
		objectaction.WithOutput(t.Output),
		objectaction.WithSort(t.Sort),
		objectaction.WithObjectSelector(mergedSelector),
		objectaction.WithPeerFunc(commoncmd.ObjectDataPatchPeer(patch)),
		objectaction.WithLocalFunc(func(ctx context.Context, p naming.Path) (interface{}, error) {
			store, err := object.NewDataStore(p)
			if err != nil {
				return nil, err
			}
			if t.Value != nil {
				return nil, commoncmd.PrintLocalKeysWarnings(p, store.AddKey(t.Name, []byte(*t.Value)))
			}
			if t.From == nil {
				return nil, commoncmd.PrintLocalKeysWarnings(p, store.AddKey(t.Name, []byte{}))
			}
			m, err := commoncmd.ReadKeysFrom(*t.From)
			if err != nil {
				return nil, err
			}
			for path, b := range m {
				k, err := datastore.FileToKey(path, t.Name, *t.From)
				if err != nil {
					return nil, err
				}
				if err := store.TransactionAddKey(k, b); err != nil {
					return nil, err
				}
			}
			return nil, commoncmd.PrintLocalKeysWarnings(p, store.Config().CommitInvalid())
		}),
	).Do()
}
