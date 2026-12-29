//go:build linux

package resdiskvg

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

	drvID    = driver.NewID(driver.GroupDisk, "vg")
	altDrvID = driver.NewID(driver.GroupDisk, "lvm") // deprecated, backward compat

	kws = []*keywords.Keyword{
		{
			Aliases:      []string{"vgname"},
			Attr:         "VGName",
			Example:      "vg1",
			Option:       "name",
			Group:        resdisk.GroupDevice.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
		},
		{
			Attr:                 "PVs",
			Converter:            converters.List,
			Example:              "/dev/mapper/23 /dev/mapper/24",
			Option:               "pvs",
			Group:                resdisk.GroupCreation.ID,
			Provisioning:         true,
			ProvisioningRequired: true,
			Scopable:             true,
			Text:                 keywords.NewText(fs, "text/kw/pvs"),
			RestsOn:              true,
			References:           &keywords.References{Groups: []string{"disk", "volume"}, Shape: keywords.ReferencesRIDs},
		},
		{
			Attr:         "Options",
			Converter:    converters.Shlex,
			Example:      "--zero=y",
			Option:       "options",
			Group:        resdisk.GroupCreation.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/options"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Activates an LVM volume group.")
	driver.RegisterAlias(altDrvID, drvID)
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.Add(manifest.ContextObjectPath)
	m.AddKeywords(resdisk.BaseKeywords...)
	m.AddKeywords(kws...)
	m.AddGroups(resdisk.GroupDevice, resdisk.GroupCreation, resdisk.GroupAccess)
	return m
}
