package commoncmd

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/xsession"
)

func ObjectInstanceDeleteRemoteFunc(ctx context.Context, p naming.Path, nodename string) (interface{}, error) {
	c, err := client.New()
	if err != nil {
		return nil, err
	}
	params := api.PostInstanceActionDeleteParams{}
	{
		sessionID := xsession.SessionID().UUID()
		params.SessionID = &sessionID
	}
	response, err := c.PostInstanceActionDeleteWithResponse(ctx, nodename, p.Namespace, p.Kind, p.Name, &params)
	if err != nil {
		return nil, err
	}
	switch {
	case response.JSON200 != nil:
		return *response.JSON200, nil
	case response.JSON401 != nil:
		return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON401)
	case response.JSON403 != nil:
		return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON403)
	case response.JSON500 != nil:
		return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON500)
	case response.JSON404 != nil:
		return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON404)
	case response.JSON503 != nil:
		return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON503)
	default:
		return nil, fmt.Errorf("%s: node %s: unexpected response: %s", p, nodename, response.Status())
	}
}
