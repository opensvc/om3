//go:build linux

package resdisklv

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/resdisk"
	"github.com/opensvc/om3/v3/util/converters"
)

var (
	//go:embed text
	fs embed.FS

	drvID = driver.NewID(driver.GroupDisk, "lv")

	kws = []*keywords.Keyword{
		{
			Attr:         "LVName",
			Example:      "lv1",
			Option:       "name",
			Group:        resdisk.GroupDevice.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
		},
		{
			Attr:         "VGName",
			Example:      "vg1",
			Option:       "vg",
			Group:        resdisk.GroupDevice.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/vg"),
			RestsOn:      true,
		},
		{
			Attr:       "Size",
			Arithmetic: true,
			// lvm2 resolves its share once, when the volume is created, and
			// om never learns what it came out as: the volume cannot be
			// grown, and what it took of the pool cannot be rationed or
			// reported. The same share om computes can be.
			DeprecatedValue:     `(?i)[0-9]+%(free|pvs|vg)\b`,
			DeprecatedValueText: "a share lvm2 computes, which a resize cannot grow: write the size as a size, or as an expression over the free space of the volume group resource, like $(100% * {disk#vg.free})",
			Example:             "10m",
			// InheritLeaf, because a vol names in its DEFAULT section the size it
			// was claimed with from its pool. Inheriting that here would give a
			// size to every resource that does not name one of its own.
			Inherit:              keywords.InheritLeaf,
			Option:               "size",
			Group:                resdisk.GroupCreation.ID,
			Provisioning:         true,
			ProvisioningRequired: true,
			// A size computed from the free space of the volume group
			// is read at provision only: computed at every load, it ran
			// a vgs each time, for a size the provision alone reads,
			// and that says 0 once the volume took the group. A size
			// computed from its capacity is computed at the load, and
			// charged to the pool of the group.
			EvalAtProvision: true,
			Scopable:        true,
			Text:            keywords.NewText(fs, "text/kw/size"),
		},
		{
			Attr:         "CreateOptions",
			Converter:    converters.Shlex,
			Example:      "--contiguous y",
			Option:       "create_options",
			Group:        resdisk.GroupCreation.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/create_options"),
		},
		{
			Attr:         "ThinPool",
			Example:      "pool1",
			Option:       "thin_pool",
			Group:        resdisk.GroupCreation.ID,
			Provisioning: true,
			Scopable:     true,
			Since:        "v3.0.0-rc54",
			Text:         keywords.NewText(fs, "text/kw/thin_pool"),
			RestsOn:      true,
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Activates an LVM logical volume, thick or thin.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.AddKeywords(resdisk.BaseKeywords...)
	m.AddKeywords(kws...)
	m.AddGroups(resdisk.GroupDevice, resdisk.GroupCreation, resdisk.GroupAccess)
	return m
}
