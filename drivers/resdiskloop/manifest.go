package resdiskloop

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

	drvID = driver.NewID(driver.GroupDisk, "loop")

	kwFile = keywords.Keyword{
		Attr:         "File",
		Example:      "/srv/{fqdn}-loop-{rindex}",
		Option:       "file",
		Group:        resdisk.GroupDevice.ID,
		Required:     true,
		Scopable:     true,
		StopToChange: true,
		Text:         keywords.NewText(fs, "text/kw/file"),
	}
	kwSize = keywords.Keyword{
		Attr:      "Size",
		Converter: converters.Size,
		Example:   "100m",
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
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Exposes a file as a block device with a loop device.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.AddKeywords(resdisk.BaseKeywords...)
	m.AddKeywords(
		&kwFile,
		&kwSize,
	)
	m.Add(manifest.ContextObjectID)
	m.AddGroups(resdisk.GroupDevice, resdisk.GroupCreation, resdisk.GroupAccess)
	return m
}
