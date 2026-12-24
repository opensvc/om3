//go:build linux

package pooldrbd

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/df"
	"github.com/opensvc/om3/v3/util/lvm2"
	"github.com/opensvc/om3/v3/util/zfs"
)

type (
	T struct {
		pool.T
	}
)

var (
	drvID = driver.NewID(driver.GroupPool, "drbd")
)

func init() {
	driver.Register(drvID, NewPooler)
}

func NewPooler() pool.Pooler {
	t := New()
	var i interface{} = t
	return i.(pool.Pooler)
}

func New() *T {
	t := T{}
	return &t
}

func (t T) Capabilities() pool.Capabilities {
	return pool.Capabilities{
		pool.CapQuota,
		pool.CapBlk,
		pool.CapFile,
		pool.CapMove,
		pool.CapROO,
		pool.CapROX,
		pool.CapRWO,
		pool.CapRWX,
		pool.CapShared,
	}
}

// SharedOnly implements pool.SharedOnlyer: a volume of the pool is a drbd
// device the nodes replicate, one primary at a time, not an instance per
// node.
func (t T) SharedOnly() bool {
	return true
}

func (t T) vg() string {
	return t.GetString("vg")
}

func (t T) zpool() string {
	return t.GetString("zpool")
}

func (t T) maxPeers() int {
	return t.GetInt("max_peers")
}

func (t T) maxDelay() string {
	return t.GetString("max_delay")
}

func (t T) network() string {
	return t.GetString("network")
}

func (t *T) template() string {
	return t.GetString("template")
}

func (t T) addrs() map[string]string {
	m := make(map[string]string)
	for _, nodename := range cluster.ConfigData.Get().Nodes {
		s := t.GetStringAs("addr", nodename)
		if s != "" {
			m[nodename] = s
		}
	}
	return m
}

func (t T) path() string {
	if p := t.GetString("path"); p != "" {
		return p
	}
	return filepath.Join(rawconfig.Paths.Var, "pool", t.Name())
}

func (t T) Head() string {
	if vg := t.vg(); vg != "" {
		return vg
	} else if zpool := t.zpool(); zpool != "" {
		return zpool
	} else {
		return t.path()
	}
}

func (t T) Usage(ctx context.Context) (pool.Usage, error) {
	if t.vg() != "" {
		return t.usageVG(ctx)
	} else if t.zpool() != "" {
		return t.usageZpool(ctx)
	} else {
		return t.usageFile(ctx)
	}
}

func (t T) usageVG(ctx context.Context) (pool.Usage, error) {
	vg := lvm2.NewVG(t.vg())
	info, err := vg.Show(ctx, "vg_name,vg_free,vg_size")
	if err != nil {
		return pool.Usage{}, err
	}
	size, err := info.Size()
	if err != nil {
		return pool.Usage{}, err
	}
	free, err := info.Free()
	if err != nil {
		return pool.Usage{}, err
	}
	var used int64
	if size > 0 {
		used = size - free
	} else {
		size = 0
		free = 0
	}
	usage := pool.Usage{
		Size: size,
		Free: free,
		Used: used,
	}
	return usage, nil
}

func (t T) usageZpool(ctx context.Context) (pool.Usage, error) {
	poolName := t.zpool()
	zpool := zfs.Pool{Name: poolName}
	e, err := zpool.Usage(ctx)
	if err != nil {
		return pool.Usage{}, err
	}
	var size, free, used int64
	if e.Size > 0 {
		size = e.Usable()
		free = e.Free
		used = e.Alloc
	}
	usage := pool.Usage{
		Size: size,
		Free: free,
		Used: used,
	}
	return usage, nil
}

func (t T) usageFile(ctx context.Context) (pool.Usage, error) {
	entries, err := df.ContainingMountUsage(ctx, t.path())
	if err != nil {
		return pool.Usage{}, err
	}
	if len(entries) == 0 {
		return pool.Usage{}, fmt.Errorf("not mounted")
	}
	usage := pool.Usage{
		Size: entries[0].Total,
		Free: entries[0].Free,
		Used: entries[0].Used,
	}
	return usage, nil
}

func (t *T) blkTranslateFile(name string, size int64, shared bool) (string, []string, error) {
	p := fmt.Sprintf("%s/%s.img", t.path(), name)
	data := []string{
		"fs#0.type=flag",
		"disk#1.type=loop",
		"disk#1.name=" + name,
		"disk#1.size={DEFAULT.size}",
		"disk#1.file=" + p,
		"disk#1.standby=true",
		"disk#2.type=vg",
		"disk#2.name=" + name,
		"disk#2.pvs=" + p,
		"disk#2.standby=true",
		"disk#3.type=lv",
		"disk#3.name=lv",
		"disk#3.vg=" + name,
		// What is left of the volume group, which om computes so it knows the
		// number: a share lvm2 computes is one om never learns the result of,
		// and one a resize cannot grow.
		"disk#3.size=$(100% * {disk#2.free})",
		"disk#3.standby=true",
		"disk#4.type=drbd",
		"disk#4.res=" + name,
		"disk#4.disk=/dev/" + name + "/lv",
		"disk#4.standby=true",
	}
	if opts := t.MkblkOptions(); opts != "" {
		data = append(data, "disk#3.create_options="+opts)
	}
	data = append(data, t.commonDrbdKeywords("disk#4")...)
	return "disk#4", data, nil
}

func (t *T) blkTranslateVG(name string, size int64, shared bool) (string, []string, error) {
	data := []string{
		"fs#0.type=flag",
		"disk#1.type=lv",
		"disk#1.name=" + name,
		"disk#1.vg=" + t.vg(),
		"disk#1.size={DEFAULT.size}",
		"disk#1.standby=true",
		"disk#2.type=drbd",
		"disk#2.res=" + name,
		"disk#2.disk=/dev/" + t.vg() + "/" + name,
		"disk#2.standby=true",
	}
	if opts := t.MkblkOptions(); opts != "" {
		data = append(data, "disk#1.create_options="+opts)
	}
	data = append(data, t.commonDrbdKeywords("disk#2")...)
	return "disk#2", data, nil
}

func (t *T) blkTranslateZpool(name string, size int64, shared bool) (string, []string, error) {
	data := []string{
		"fs#0.type=flag",
		"disk#1.type=zvol",
		"disk#1.name=" + t.zpool() + "/" + name,
		"disk#1.size={DEFAULT.size}",
		"disk#1.standby=true",
		"disk#2.type=drbd",
		"disk#2.res=" + name,
		"disk#2.disk=/dev/zvol/" + t.zpool() + "/" + name,
		"disk#2.standby=true",
	}
	if opts := t.MkblkOptions(); opts != "" {
		data = append(data, "disk#1.create_options="+opts)
	}
	data = append(data, t.commonDrbdKeywords("disk#2")...)
	return "disk#2", data, nil
}

func (t *T) commonDrbdKeywords(rid string) (l []string) {
	if n := t.maxPeers(); n > 0 {
		s := fmt.Sprintf("%d", n)
		l = append(l, rid+".max_peers="+s)
	}
	if s := t.maxDelay(); s != "" {
		l = append(l, rid+".max_delay="+s)
	}
	if s := t.network(); s != "" {
		l = append(l, rid+".network="+s)
	}
	if s := t.template(); s != "" {
		l = append(l, rid+".template="+s)
	}
	for nodename, addr := range t.addrs() {
		l = append(l, rid+".addr@"+nodename+"="+addr)
	}
	return
}

func (t *T) commonTranslate(name string, size int64, shared bool) (string, []string, error) {
	if t.vg() != "" {
		return t.blkTranslateVG(name, size, shared)
	} else if t.zpool() != "" {
		return t.blkTranslateZpool(name, size, shared)
	} else {
		return t.blkTranslateFile(name, size, shared)
	}
}

func (t *T) BlkTranslate(name string, size int64, shared bool) ([]string, error) {
	_, kws, err := t.commonTranslate(name, size, shared)
	return kws, err
}

// Translate returns the keywords of a volume holding a filesystem on a drbd
// device of the pool.
//
// The filesystem, and the zpool of a zfs one, are shared whatever the volume
// asks: the drbd device is one filesystem the nodes replicate, formatted once
// on the primary. Not shared, each node provisioning its instance formats its
// own, and the mkfs fails on a secondary, which can not be written. What the
// volume says of shared still decides who may claim it, which is not the
// pool's to change.
func (t *T) Translate(name string, size int64, shared bool) ([]string, error) {
	rid, kws, err := t.commonTranslate(name, size, shared)
	if err != nil {
		return nil, err
	}
	fs := pool.FS{
		Pool:      t,
		Name:      name,
		Shared:    true,
		FsIndex:   1,
		DiskIndex: 0,
		OnDisk:    rid,
	}
	kws = append(kws, fs.Keywords()...)
	kws = append(kws, "devices_from="+rid)
	return kws, nil
}
