package commoncmd

import (
	"context"
	"fmt"
	"slices"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
)

// SelectRowsOfKind returns the rows of the objects of the kind the selector
// selects among names, the ones the cluster has. The selector is expanded
// against names and not the rows: a listing of what each node made of an
// object, as the addresses or the setups of the networks, has no row for an
// object nothing was made of, which is an empty listing and not an object
// not found, while a name the cluster has not is one.
func SelectRowsOfKind[T any](rows []T, rowName func(T) string, names []string, kind naming.Kind, selector string) ([]T, error) {
	if selector == "" {
		return rows, nil
	}
	selected, err := SelectOfKind(names, kind, func(s string) naming.Path { return KindPath(kind, s) }, selector)
	if err != nil {
		return nil, err
	}
	l := make([]T, 0, len(rows))
	for _, row := range rows {
		if slices.Contains(selected, rowName(row)) {
			l = append(l, row)
		}
	}
	return l, nil
}

// SelectNetworkRows returns the rows of the networks the selector selects,
// as the path form "om system/network/backend1 node list" does, the
// networks the cluster has asked to the api only when there is a selector.
func SelectNetworkRows[T any](c *client.T, rows []T, rowName func(T) string, selector string) ([]T, error) {
	if selector == "" {
		return rows, nil
	}
	resp, err := c.GetNetworksWithResponse(context.Background(), &api.GetNetworksParams{})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("get networks: unexpected status %s", resp.Status())
	}
	names := make([]string, 0, len(resp.JSON200.Items))
	for _, item := range resp.JSON200.Items {
		names = append(names, item.Name)
	}
	return SelectRowsOfKind(rows, rowName, names, naming.KindNetwork, selector)
}
