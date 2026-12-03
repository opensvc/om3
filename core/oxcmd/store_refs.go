package oxcmd

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/client"
)

// storeRefs returns the stores of the cluster, each as a store keyword names
// it, the references the store snapshot api takes.
func storeRefs(ctx context.Context, c *client.T) ([]string, error) {
	resp, err := c.GetStoresWithResponse(ctx)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode() {
	case 200:
		l := make([]string, len(resp.JSON200.Items))
		for i, item := range resp.JSON200.Items {
			l[i] = item.Store
		}
		return l, nil
	case 401:
		return nil, fmt.Errorf("%s", resp.JSON401)
	case 403:
		return nil, fmt.Errorf("%s", resp.JSON403)
	case 500:
		return nil, fmt.Errorf("%s", resp.JSON500)
	default:
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode())
	}
}
