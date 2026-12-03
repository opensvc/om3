package oxcmd

import (
	"context"
	"fmt"
	"slices"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
)

type (
	CmdStoreSnapshotList struct {
		OptsGlobal
		Path    string
		Cluster string
	}
)

func (t *CmdStoreSnapshotList) Run() error {
	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.GetStoreSnapshotsParams{}
	if t.ObjectSelector != "" || commoncmd.SelectorNamespace != "" {
		// The api reads the stores it is asked for: one store
		// selected is read alone, rather than every store read and
		// the others left out of the listing.
		refs, err := storeRefs(context.Background(), c)
		if err != nil {
			return err
		}
		if refs, err = commoncmd.SelectStores(refs, func(s string) string { return s }, t.ObjectSelector); err != nil {
			return err
		}
		if len(refs) == 1 {
			params.Store = &refs[0]
		}
	}
	if t.Path != "" {
		params.Path = &t.Path
	}
	if t.Cluster != "" {
		params.Cluster = &t.Cluster
	}
	resp, err := c.GetStoreSnapshotsWithResponse(context.Background(), &params)
	if err != nil {
		return err
	}
	switch resp.StatusCode() {
	case 200:
		// The api answers newest first, for a page to show the latest:
		// listed whole, oldest first, as om lists them.
		slices.Reverse(resp.JSON200.Items)
		// The snapshots of the stores the selector and the namespace of
		// the store commands select, as store objects.
		items, err := commoncmd.SelectStores(resp.JSON200.Items, func(item api.StoreSnapshot) string { return item.Store }, t.ObjectSelector)
		if err != nil {
			return err
		}
		resp.JSON200.Items = items
		commoncmd.LocalStoreSnapshots(resp.JSON200.Items)
		return output.Renderer{
			DefaultOutput: "tab=STORE:store,PATH:path,CREATED_AT:created_at,SNAPSHOT:id,CLUSTER:cluster_name,NODE:node,MEMBERS:members[*],PROTECTED:protected,NOTE:note",
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data: commoncmd.ListingData(t.Output, *resp.JSON200, func() any {
				return resp.JSON200.Items
			}),
			Colorize: rawconfig.Colorize,
		}.Print()
	case 400:
		return fmt.Errorf("%s", resp.JSON400)
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	default:
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode())
	}
}
