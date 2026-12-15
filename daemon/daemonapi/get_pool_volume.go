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

	l := make(api.PoolVolumeItems, 0)
	index := make(map[naming.Path]int)
	instance.ConfigData.Range(func(p naming.Path, _ string, instConfig *instance.Config) bool {
		if p.Kind != naming.KindVol || instConfig == nil {
			return true
		}
		if _, ok := index[p]; ok {
			return true
		}
		var (
			poolOk   bool
			poolName string
			size     int64
		)
		if instConfig.VolConfig != nil {
			poolName = instConfig.VolConfig.Pool
			_, poolOk = poolNames[poolName]
			size = instConfig.VolConfig.Size
		}
		if name != nil && *name != poolName {
			return true
		}
		item := api.PoolVolume{
			Path:     p.String(),
			Children: instConfig.Children.Strings(),
			Nodes:    make([]string, 0),
			IsOrphan: !poolOk,
			Pool:     poolName,
			Size:     size,
		}
		if instConfig.VolConfig != nil && len(instConfig.VolConfig.Charges) > 0 {
			charges := make(map[string]int64, len(instConfig.VolConfig.Charges))
			for chargedPool, chargedSize := range instConfig.VolConfig.Charges {
				charges[chargedPool] = chargedSize
			}
			item.Charges = &charges
		}
		index[p] = len(l)
		l = append(l, item)
		return true
	})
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
