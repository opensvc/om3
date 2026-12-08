package daemonapi

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/api"
)

func (a *DaemonAPI) GetNodes(ctx echo.Context, params api.GetNodesParams) error {
	if v, err := assertRoot(ctx); !v {
		return err
	}
	meta := Meta{
		Context: ctx,
		Node:    params.Node,
	}
	name := "GetNodes"
	log := LogHandler(ctx, name)
	if err := meta.ExpandNode(); err != nil {
		log.Errorf("%s: %s", name, err)
		return JSONProblem(ctx, http.StatusInternalServerError, "Server error", "expand selection")
	}
	configs := node.ConfigData.GetAll()
	l := make(api.NodeItems, 0)
	for _, config := range configs {
		if !meta.HasNode(config.Node) {
			continue
		}
		monitor := node.MonitorData.GetByNode(config.Node)
		status := node.StatusData.GetByNode(config.Node)
		agent := node.AgentData.GetByNode(config.Node)
		d := api.NodeItem{
			Kind: "NodeItem",
			Meta: api.NodeMeta{
				Node: config.Node,
			},
			Data: api.Node{},
		}
		if config.Value != nil {
			d.Data.Config = &api.NodeConfig{
				Env:                    config.Value.Env,
				Hooks:                  make([]api.NodeConfigHook, len(config.Value.Hooks)),
				Labels:                 make(map[string]string),
				LoadPoolInterval:       config.Value.EffectiveLoadPoolInterval(),
				MaintenanceGracePeriod: config.Value.MaintenanceGracePeriod,
				MaxParallel:            config.Value.MaxParallel,
				MinAvailMemPct:         config.Value.MinAvailMemPct,
				MinAvailSwapPct:        config.Value.MinAvailSwapPct,
				Issues:                 &config.Value.Issues,
				PRKey:                  config.Value.PRKey,
				OCI:                    &config.Value.OCI,
				ImagePrefetch:          &config.Value.ImagePrefetch,
				SSHKey:                 config.Value.SSHKey,
				ReadyPeriod:            config.Value.ReadyPeriod,
				RejoinGracePeriod:      config.Value.RejoinGracePeriod,
				SplitAction:            config.Value.SplitAction,
			}
			if c := config.Value.Collector; c != nil {
				d.Data.Config.Collector = &api.NodeConfigCollector{
					FeederUrl: c.FeederUrl,
					Insecure:  c.Insecure,
					ServerUrl: c.ServerUrl,
					Timeout:   c.Timeout,
				}
			}
			for i, hook := range config.Value.Hooks {
				d.Data.Config.Hooks[i] = api.NodeConfigHook{
					Name:    hook.Name,
					Events:  hook.Events,
					Command: hook.Command,
				}
			}
			for k, v := range config.Value.Labels {
				d.Data.Config.Labels[k] = v
			}
		}
		if agent != nil {
			d.Data.Agent = &api.NodeAgent{
				Version:      agent.Version,
				API:          agent.API,
				ConfigCompat: agent.ConfigCompat,
				DataCompat:   agent.DataCompat,
			}
		}
		if status != nil {
			d.Data.Status = &api.NodeStatus{
				Arbitrators:  make(map[string]api.ArbitratorStatus),
				FrozenAt:     status.FrozenAt,
				Gen:          make(map[string]uint64),
				IsLeader:     status.IsLeader,
				IsOverloaded: status.IsOverloaded,
			}
			for k, v := range status.Arbitrators {
				d.Data.Status.Arbitrators[k] = api.ArbitratorStatus{
					Status: api.Status(v.Status.String()),
					Url:    v.URL,
					Weight: v.Weight,
				}
			}
			for k, v := range status.Gen {
				d.Data.Status.Gen[k] = v
			}
			if status.FrozenScope != "" {
				scope := string(status.FrozenScope)
				d.Data.Status.FrozenScope = &scope
			}
		}
		if monitor != nil {
			d.Data.Monitor = &api.NodeMonitor{
				GlobalExpect:          monitor.GlobalExpect.String(),
				GlobalExpectUpdatedAt: monitor.GlobalExpectUpdatedAt,
				LocalExpect:           monitor.LocalExpect.String(),
				LocalExpectUpdatedAt:  monitor.LocalExpectUpdatedAt,
				OrchestrationID:       monitor.OrchestrationID.String(),
				OrchestrationIsDone:   monitor.OrchestrationIsDone,
				SessionID:             monitor.SessionID.String(),
				State:                 monitor.State.String(),
				StateUpdatedAt:        monitor.StateUpdatedAt,
				UpdatedAt:             monitor.UpdatedAt,
			}
		}
		l = append(l, d)
	}
	return ctx.JSON(http.StatusOK, api.NodeList{Kind: "NodeList", Items: l})
}
