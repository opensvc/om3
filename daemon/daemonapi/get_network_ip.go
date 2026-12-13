package daemonapi

import (
	"net"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/clusterip"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
)

func GetClusterIPs() clusterip.L {
	clusterIPs := make(clusterip.L, 0)
	// The addresses are read from the statuses held, rather than from a
	// copy of every status of the cluster.
	instance.StatusData.Range(func(p naming.Path, nodename string, st *instance.Status) bool {
		if st == nil {
			return true
		}
		for rid, resStatus := range st.Resources {
			for _, ipaddr := range resStatus.IPAddrs() {
				clusterIPs = append(clusterIPs, clusterip.T{
					Path: p,
					Node: nodename,
					RID:  rid,
					IP:   net.ParseIP(ipaddr),
				})
			}
		}
		return true
	})
	return clusterIPs
}

// GetNetworkIP returns network status list: the root and inspector grants
// read it.
func (a *DaemonAPI) GetNetworkIP(ctx echo.Context, params api.GetNetworkIPParams) error {
	if v, err := assertInspector(ctx); !v {
		return err
	}
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Failed to allocate a new object.Node", "%s", err)
	}
	clusterIPs := GetClusterIPs()
	var networkStatusList network.StatusList
	if params.Name != nil {
		networkStatusList = network.ShowNetworksByName(n, *params.Name, clusterIPs)
	} else {
		networkStatusList = network.ShowNetworks(n, clusterIPs)
	}
	l := make(api.NetworkIPItems, 0)
	for _, networkStatus := range networkStatusList {
		for _, ip := range networkStatus.IPs {
			l = append(l, api.NetworkIP{
				Path: ip.Path.String(),
				Node: ip.Node,
				RID:  ip.RID,
				IP:   ip.IP.String(),
				Network: api.NetworkIPNetwork{
					Name:    networkStatus.Name,
					Type:    networkStatus.Type,
					Network: networkStatus.Network,
				},
			})
		}
	}
	return ctx.JSON(http.StatusOK, api.NetworkIPList{Kind: "NetworkIPList", Items: l})
}
