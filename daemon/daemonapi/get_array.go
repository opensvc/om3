package daemonapi

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
)

// GetArray lists the arrays of the cluster: the array#<name> sections of
// the cluster configuration, in their order, an array object of the system
// namespace replacing the section of its name, then the other array objects
// by name, then the array objects of the other namespaces by path: the api
// answers root alone, who sees them all.
func (a *DaemonAPI) GetArray(ctx echo.Context, params api.GetArrayParams) error {
	if v, err := assertRoot(ctx); !v {
		return err
	}
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Internal Server Error", "get node object: %s", err)
	}
	items := make(api.ArrayItems, 0)
	for _, arr := range n.ListAllArrays() {
		item := api.ArrayItem{
			Name: arr.Name,
			Type: arr.Type,
		}
		if arr.Path != "" {
			path := arr.Path
			item.Path = &path
		}
		items = append(items, item)
	}
	return ctx.JSON(http.StatusOK, api.ArrayList{Kind: "ArrayList", Items: items})
}
