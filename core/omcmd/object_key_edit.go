package omcmd

import (
	"context"
	"fmt"
	"os"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/util/editor"
	"github.com/opensvc/om3/v3/util/file"
)

type (
	CmdObjectKeyEdit struct {
		OptsGlobal
		Name string
	}
)

func (t *CmdObjectKeyEdit) do(selector string, c *client.T) error {
	// The daemon knows the objects with no instance on this node, edited
	// through it.
	sel := objectselector.New(selector, objectselector.WithClient(c))
	paths, err := sel.MustExpand()
	if err != nil {
		return err
	}
	for _, p := range paths {
		if !p.Exists() {
			if !p.Kind.HoldsKeys() {
				fmt.Fprintf(os.Stderr, "skip %s: not a datastore\n", p)
				continue
			}
			if err := t.doRemote(p, c); err != nil {
				return err
			}
			continue
		}
		obj, err := object.New(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "skip %s: %s\n", p, err)
			continue
		}
		var (
			ks object.DataStore
			ok bool
		)
		if ks, ok = obj.(object.DataStore); !ok {
			fmt.Fprintf(os.Stderr, "skip %s: not a datastore\n", p)
			continue
		}
		if err := t.doLocal(ks, c); err != nil {
			return err
		}
	}
	return nil
}

func (t *CmdObjectKeyEdit) doLocal(obj object.DataStore, c *client.T) error {
	return obj.EditKey(t.Name)
}

func (t *CmdObjectKeyEdit) doRemote(p naming.Path, c *client.T) error {
	var (
		err    error
		refSum []byte
		buff   []byte
		f      *os.File
	)
	if buff, err = commoncmd.ObjectDataKey(context.Background(), c, p, t.Name); err != nil {
		return err
	}
	if f, err = os.CreateTemp("", ".opensvc.edit.key.*"); err != nil {
		return err
	}
	fName := f.Name()
	defer os.Remove(fName)
	if _, err = f.Write(buff); err != nil {
		return err
	}
	if refSum, err = file.MD5(fName); err != nil {
		return err
	}
	if err = editor.Edit(fName); err != nil {
		return err
	}
	if file.HaveSameMD5(refSum, fName) {
		fmt.Println("unchanged")
		return nil
	}
	if err = commoncmd.PutObjectDataKey(context.Background(), c, p, t.Name, fName); err != nil {
		return err
	}
	return nil
}

func (t *CmdObjectKeyEdit) Run(kind string) error {
	var (
		c   *client.T
		err error
	)
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	if c, err = client.New(); err != nil {
		return err
	}
	if err = t.do(mergedSelector, c); err != nil {
		return err
	}
	return nil
}
