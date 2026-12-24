package resdiskzvol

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

	drvID = driver.NewID(driver.GroupDisk, "zvol")

	kws = []*keywords.Keyword{
		{
			Attr:         "Name",
			Example:      "tank/zvol1",
			Option:       "name",
			Group:        resdisk.GroupDevice.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
			RestsOn:      true,
		},
		{
			Attr:         "CreateOptions",
			Converter:    converters.Shlex,
			Example:      "-o dedup=on",
			Option:       "create_options",
			Group:        resdisk.GroupCreation.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/create_options"),
		},
		{
			Attr:      "Size",
			Converter: converters.Size,
			Example:   "10m",
			// InheritLeaf, because a vol names in its DEFAULT section the size it
			// was claimed with from its pool. Inheriting that here would give a
			// size to every resource that does not name one of its own.
			Inherit:              keywords.InheritLeaf,
			Option:               "size",
			Group:                resdisk.GroupCreation.ID,
			Provisioning:         true,
			ProvisioningRequired: true,
			Scopable:             true,
			Text:                 keywords.NewText(fs, "text/kw/size"),
		},
		{
			Attr:         "BlockSize",
			Converter:    converters.Size,
			Example:      "256k",
			Option:       "blocksize",
			Group:        resdisk.GroupCreation.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/blocksize"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Exposes a ZFS volume as a block device.")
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
