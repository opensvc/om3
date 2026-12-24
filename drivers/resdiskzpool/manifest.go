package resdiskzpool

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

	drvID = driver.NewID(driver.GroupDisk, "zpool")

	kws = []*keywords.Keyword{
		{
			Aliases:      []string{"poolname"},
			Attr:         "Name",
			Example:      "tank",
			Option:       "name",
			Group:        resdisk.GroupDevice.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
		},
		{
			Attr:      "Multihost",
			Converter: converters.Tristate,
			Example:   "yes",
			Option:    "multihost",
			Group:     manifest.GroupReservation.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/multihost"),
		},
		{
			Attr:                 "VDev",
			Converter:            converters.List,
			Example:              "/dev/mapper/23 /dev/mapper/24",
			Option:               "vdev",
			Group:                resdisk.GroupCreation.ID,
			Provisioning:         true,
			ProvisioningRequired: true,
			Scopable:             true,
			Text:                 keywords.NewText(fs, "text/kw/vdev"),
			RestsOn:              true,
			References:           &keywords.References{Groups: []string{"disk", "volume"}, Shape: keywords.ReferencesRIDs},
		},
		{
			Attr:         "CreateOptions",
			Converter:    converters.Shlex,
			Example:      "-O dedup=on",
			Option:       "create_options",
			Group:        resdisk.GroupCreation.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/create_options"),
		},
		{
			Attr:     "Zone",
			Option:   "zone",
			Group:    resdisk.GroupAccess.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/zone"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Imports a ZFS pool.")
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
	m.Add(manifest.ContextObjectPath)
	m.AddGroups(resdisk.GroupDevice, resdisk.GroupCreation, resdisk.GroupAccess)
	return m
}
