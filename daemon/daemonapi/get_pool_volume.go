package daemonapi

import (
	"net/http"
	"slices"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/daemon/api"
)

func (a *DaemonAPI) GetPoolVolumes(ctx echo.Context, params api.GetPoolVolumesParams) error {
	if v, err := assertRoot(ctx); !v {
		return err
	}
	l := getPoolVolumes(params.Name)
	return ctx.JSON(http.StatusOK, api.PoolVolumeList{Kind: "PoolVolumeList", Items: l})
}

// getPoolVolumes lists the volumes of the cluster, of the pool named if any.
//
// The instance configurations and statuses are read under the read lock of
// their data, in one pass each, keeping the few fields a volume item shows:
// a copy of every instance configuration and status, as GetAll and GetByPath
// make, was most of what a pool listing allocated.
func getPoolVolumes(name *string) api.PoolVolumeItems {
	poolNames := make(map[string]any)
	for _, e := range pool.StatusData.GetAll() {
		poolNames[e.Name] = nil
	}

	// A volume the nodes say differently is the most they say of each pool.
	type volume struct {
		config   *instance.VolConfig
		children []string
	}
	volumes := make(map[naming.Path]volume)
	instance.ConfigData.Range(func(p naming.Path, _ string, instConfig *instance.Config) bool {
		if p.Kind != naming.KindVol || instConfig == nil {
			return true
		}
		v, ok := volumes[p]
		most := instConfig.VolConfig.Most(v.config)
		if ok && most == v.config {
			return true
		}
		if !ok || v.config == nil || most.Pool != v.config.Pool || most.Size != v.config.Size {
			// The children come with the pool and the size.
			v.children = instConfig.Children.Strings()
		}
		v.config = most
		volumes[p] = v
		return true
	})
	l := make(api.PoolVolumeItems, 0, len(volumes))
	index := make(map[naming.Path]int)
	for p, v := range volumes {
		if v.config == nil {
			v.config = &instance.VolConfig{}
		}
		if name != nil && *name != v.config.Pool {
			continue
		}
		_, poolOk := poolNames[v.config.Pool]
		item := api.PoolVolume{
			Path:     p.String(),
			Children: v.children,
			Nodes:    make([]string, 0),
			IsOrphan: !poolOk,
			Pool:     v.config.Pool,
			Size:     v.config.Size,
		}
		if len(v.config.Charges) > 0 {
			item.Charges = &v.config.Charges
		}
		index[p] = len(l)
		l = append(l, item)
	}
	// The nodes holding a volume: those where its instance is provisioned,
	// or partly so, which a provision that failed halfway leaves.
	instance.StatusData.Range(func(p naming.Path, nodename string, st *instance.Status) bool {
		if i, ok := index[p]; ok && st != nil && st.Provisioned != provisioned.False {
			l[i].Nodes = append(l[i].Nodes, nodename)
		}
		return true
	})
	for i := range l {
		slices.Sort(l[i].Nodes)
	}
	return l
}
