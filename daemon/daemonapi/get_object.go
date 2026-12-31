package daemonapi

import (
	"encoding/json"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/nsusage"
	"github.com/opensvc/om3/v3/daemon/rbac"
)

func (a *DaemonAPI) GetObjects(ctx echo.Context, params api.GetObjectsParams) error {
	logName := "GetObjects"
	log := LogHandler(ctx, logName)
	if l, err := a.getObjects(ctx, params.Path); err != nil {
		log.Warnf("%s: %s", logName, err)
		return JSONProblemExpand(ctx, err)
	} else {
		return ctx.JSON(http.StatusOK, api.ObjectList{Kind: "ObjectList", Items: l})
	}
}

func (a *DaemonAPI) GetObject(ctx echo.Context, namespace string, kind naming.Kind, name string) error {
	logName := "GetObject"
	log := LogHandler(ctx, logName)
	p, err := naming.NewPath(namespace, kind, name)
	if err != nil {
		return err
	}
	s := p.FQN()
	if l, err := a.getObjects(ctx, &s); err != nil {
		log.Warnf("%s: %s", logName, err)
		return JSONProblemExpand(ctx, err)
	} else if len(l) == 0 {
		return JSONProblem(ctx, http.StatusNotFound, "", "")
	} else {
		return ctx.JSON(http.StatusOK, l[0])
	}
}

func (a *DaemonAPI) getObjects(ctx echo.Context, pathSelector *string) (api.ObjectItems, error) {
	meta := Meta{
		Context: ctx,
		Path:    pathSelector,
	}
	if err := meta.Expand(); err != nil {
		return nil, err
	}

	hasRoot := grantsFromContext(ctx).HasRole(rbac.RoleRoot)
	userGrants := grantsFromContext(ctx)
	isGuestOn := guestOn(userGrants)

	getCore := func(p naming.Path, ostat *object.Status) api.ObjectCore {
		core := api.ObjectCore{
			Scope:     append([]string{}, ostat.Scope...),
			Instances: make(map[string]api.Instance),
			Priority:  int(ostat.Priority),
			UpdatedAt: ostat.UpdatedAt,
		}
		for nodename, config := range instance.ConfigData.GetByPath(p) {
			monitor := instance.MonitorData.GetByPathAndNode(p, nodename)
			status := instance.StatusData.GetByPathAndNode(p, nodename)
			core.Instances[nodename] = api.Instance{
				Config:  config,
				Monitor: monitor,
				Status:  status,
			}
		}
		return core
	}
	getActor := func(ostat *object.Status) api.ObjectActor {
		actor := api.ObjectActor{
			Avail:            api.Status(ostat.Avail.String()),
			Frozen:           api.ObjectFrozen(ostat.Frozen),
			Orchestrate:      api.Orchestrate(ostat.Orchestrate),
			Overall:          api.Status(ostat.Overall.String()),
			PlacementPolicy:  api.PlacementPolicy(ostat.PlacementPolicy.String()),
			PlacementState:   api.PlacementState(ostat.PlacementState.String()),
			Provisioned:      api.Provisioned(ostat.Provisioned.String()),
			Topology:         api.Topology(ostat.Topology.String()),
			UpInstancesCount: ostat.UpInstancesCount,
		}
		if ostat.Flex != nil {
			actor.Flex = &api.FlexConfig{
				Max:    ostat.Flex.Max,
				Min:    ostat.Flex.Min,
				Target: ostat.Flex.Target,
			}
		}
		return actor
	}

	getObjectVolConfig := func(ostat *object.Status) api.ObjectVolConfig {
		return api.ObjectVolConfig{
			Pool: ostat.Pool,
			Size: ostat.Size,
			Used: ostat.Used,
		}
	}

	// What the namespaces hold is read in one pass over the instances of the
	// cluster, for a selection with a namespace configuration only.
	var usages nsusage.T

	l := make(api.ObjectItems, 0)
	for _, p := range meta.Paths() {
		if !hasRoot && !isGuestOn(p.Namespace) {
			continue
		}
		ostat := object.StatusData.GetByPath(p)
		if ostat == nil {
			continue
		}
		d := api.ObjectItem{
			Kind: "ObjectItem",
			Meta: api.ObjectMeta{
				Object: p.String(),
			},
			Data: api.ObjectData{},
		}
		if ostat.DataStore != nil {
			var v api.ObjectDataStore
			if err := asAPIBlock("datastore", ostat.DataStore, &v); err == nil {
				_ = d.Data.MergeObjectDataStore(v)
			}
		}
		if ostat.Registry != nil {
			var v api.ObjectRegistry
			if err := asAPIBlock("registry", ostat.Registry, &v); err == nil {
				_ = d.Data.MergeObjectRegistry(v)
			}
		}
		if ostat.Store != nil {
			var v api.ObjectStore
			if err := asAPIBlock("store", ostat.Store, &v); err == nil {
				_ = d.Data.MergeObjectStore(v)
			}
		}
		switch p.Kind {
		case naming.KindNscfg:
			if usages == nil {
				usages = nsusage.Load("")
			}
			usage := usages.Get(p.Namespace)
			_ = d.Data.MergeObjectNamespace(api.ObjectNamespace{Namespace: &usage})
			d.Data.MergeObjectCore(getCore(p, ostat))
		case naming.KindCcfg:
			d.Data.MergeObjectCore(getCore(p, ostat))
		case naming.KindCfg:
			d.Data.MergeObjectCore(getCore(p, ostat))
		case naming.KindSec:
			d.Data.MergeObjectCore(getCore(p, ostat))
		case naming.KindSvc:
			d.Data.MergeObjectActor(getActor(ostat))
			d.Data.MergeObjectCore(getCore(p, ostat))
		case naming.KindVol:
			d.Data.MergeObjectVolConfig(getObjectVolConfig(ostat))
			d.Data.MergeObjectActor(getActor(ostat))
			d.Data.MergeObjectCore(getCore(p, ostat))
		case naming.KindUsr, naming.KindRegistry, naming.KindStore, naming.KindNetwork, naming.KindArray, naming.KindPool, naming.KindSwitch:
			d.Data.MergeObjectCore(getCore(p, ostat))
		}

		l = append(l, d)
	}
	return l, nil
}

// asAPIBlock sets v, an api type holding one block of the data of an object
// under name, from the block of the object status: the api declares the
// fields of each block as the instance configuration does.
func asAPIBlock(name string, block, v any) error {
	b, err := json.Marshal(map[string]any{name: block})
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
