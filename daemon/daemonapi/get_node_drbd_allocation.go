package daemonapi

import (
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
)

type (
	pendingDRBDAllocationsMap struct {
		sync.Mutex
		m map[uuid.UUID]api.DRBDAllocation
	}
)

var (
	pendingDRBDAllocations *pendingDRBDAllocationsMap
)

// drbdAllocationLife is how long a node keeps the minor and the port it
// allocated from being allocated again, and accepts the configuration of the
// resource they are for: the time the provision takes to ask all the nodes,
// then to send it to each.
const drbdAllocationLife = time.Minute

func newPendingDRBDAllocationsMap() *pendingDRBDAllocationsMap {
	t := pendingDRBDAllocationsMap{
		m: make(map[uuid.UUID]api.DRBDAllocation),
	}
	return &t
}

// get returns the allocation of this id, false when there is none or it has
// expired. It takes the lock, unlike the other methods, whose caller holds it.
func (t *pendingDRBDAllocationsMap) get(id uuid.UUID) (api.DRBDAllocation, bool) {
	t.Lock()
	defer t.Unlock()
	a, ok := t.m[id]
	return a, ok && !time.Now().After(a.ExpiredAt)
}

func (t *pendingDRBDAllocationsMap) minors() []int {
	l := make([]int, len(t.m))
	i := 0
	for _, a := range t.m {
		l[i] = a.Minor
		i++
	}
	return l
}

func (t *pendingDRBDAllocationsMap) ports() []int {
	l := make([]int, len(t.m))
	i := 0
	for _, a := range t.m {
		l[i] = a.Port
		i++
	}
	return l
}

func (t *pendingDRBDAllocationsMap) expire() {
	now := time.Now()
	for id, a := range t.m {
		if now.After(a.ExpiredAt) {
			delete(t.m, id)
		}
	}
}

func (t *pendingDRBDAllocationsMap) add(a api.DRBDAllocation) {
	t.m[a.ID] = a
}

func init() {
	pendingDRBDAllocations = newPendingDRBDAllocationsMap()
}

func (a *DaemonAPI) GetNodeDRBDAllocation(ctx echo.Context, nodename string, params api.GetNodeDRBDAllocationParams) error {
	if v, err := assertRoot(ctx); !v {
		return err
	}
	nodename = a.parseNodename(nodename)
	if a.localhost == nodename {
		return a.getLocalNodeDRBDAllocation(ctx, params)
	}
	return a.proxy(ctx, nodename, func(c *client.T) (*http.Response, error) {
		return c.GetNodeDRBDAllocation(ctx.Request().Context(), nodename, &params)
	})
}

func (a *DaemonAPI) getLocalNodeDRBDAllocation(ctx echo.Context, params api.GetNodeDRBDAllocationParams) error {
	log := LogHandler(ctx, "GetNodeDRBDAllocation")
	log.Tracef("starting")

	pendingDRBDAllocations.Lock()
	defer pendingDRBDAllocations.Unlock()
	pendingDRBDAllocations.expire()

	resp := api.DRBDAllocation{
		ID:        uuid.New(),
		ExpiredAt: time.Now().Add(drbdAllocationLife),
	}

	digest, err := drbd.GetDigest()
	if err != nil {
		detail := "get drbd dump digest: %s"
		log.Errorf(detail, err)
		return JSONProblemf(ctx, http.StatusInternalServerError, "Get Node DRBD allocation", detail, err)
	}

	minors, ports := pendingDRBDAllocations.minors(), pendingDRBDAllocations.ports()
	if params.ExcludeMinor != nil {
		minors = append(minors, *params.ExcludeMinor...)
	}
	if params.ExcludePort != nil {
		ports = append(ports, *params.ExcludePort...)
	}

	if minor, err := digest.FreeMinor(minors); err != nil {
		detail := "get free minor from drbd dump digest: %s"
		log.Errorf(detail, err)
		return JSONProblemf(ctx, http.StatusInternalServerError, "Get Node DRBD allocation", detail, err)
	} else {
		resp.Minor = minor
	}

	if port, err := digest.FreePort(ports); err != nil {
		detail := "get free port from drbd dump digest: %s"
		log.Errorf(detail, err)
		return JSONProblemf(ctx, http.StatusInternalServerError, "Get Node DRBD allocation", detail, err)
	} else {
		resp.Port = port
	}

	pendingDRBDAllocations.add(resp)
	peers := drbdPeerUses(digest, a.localhost)
	resp.Peers = &peers
	return ctx.JSON(http.StatusOK, resp)
}

// drbdPeerUses returns what the drbd configuration of this node says the other
// nodes use, in the order of their names.
func drbdPeerUses(digest drbd.Digest, localhost string) []api.DRBDNodeUse {
	l := make([]api.DRBDNodeUse, 0, len(digest.Hosts))
	for _, nodename := range slices.Sorted(maps.Keys(digest.Hosts)) {
		if nodename == localhost {
			continue
		}
		use := digest.Hosts[nodename]
		l = append(l, api.DRBDNodeUse{
			Node:   nodename,
			Minors: append([]int{}, use.Minors...),
			Ports:  append([]int{}, use.Ports...),
		})
	}
	return l
}
