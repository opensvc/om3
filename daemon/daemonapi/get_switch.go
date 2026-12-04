package daemonapi

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
)

// GetSwitch lists the SAN switches of the node: the switch#<name> sections
// of the node and cluster configuration, in their order, a switch object of
// the system namespace replacing the section of its name, then the other
// switch objects by name.
func (a *DaemonAPI) GetSwitch(ctx echo.Context) error {
	if v, err := assertRoot(ctx); !v {
		return err
	}
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Internal Server Error", "get node object: %s", err)
	}
	items := make(api.SwitchItems, 0)
	for _, sw := range n.ListSwitches() {
		items = append(items, api.SwitchItem{
			Name: sw.Name,
			Type: sw.Type,
			Path: sw.Path,
		})
	}
	return ctx.JSON(http.StatusOK, api.SwitchList{Kind: api.SwitchListKindSwitchList, Items: items})
}
