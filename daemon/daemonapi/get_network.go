package daemonapi

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
)

// GetNetworks returns network status list: the root and inspector grants
// read it.
func (a *DaemonAPI) GetNetworks(ctx echo.Context, params api.GetNetworksParams) error {
	if v, err := assertInspector(ctx); !v {
		return err
	}
	items := make(api.NetworkItems, 0)
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Failed to allocate a new object.Node", "%s", err)
	}
	clusterIPs := GetClusterIPs()
	get := func() network.StatusList {
		if params.Name != nil {
			return network.ShowNetworksByName(n, *params.Name, clusterIPs)
		} else {
			return network.ShowNetworks(n, clusterIPs)
		}
	}
	for _, stat := range get() {
		item := api.Network{
			Name:    stat.Name,
			Path:    object.KindObjectPath(naming.KindNetwork, stat.Name),
			Type:    stat.Type,
			Network: stat.Network,
			Free:    *stat.Free,
			Used:    *stat.Used,
			Size:    *stat.Size,
		}
		if len(stat.Errors) > 0 {
			l := append([]string{}, stat.Errors...)
			item.Errors = &l
		}
		items = append(items, item)
	}

	return ctx.JSON(http.StatusOK, api.NetworkList{Kind: "NetworkList", Items: items})
}
