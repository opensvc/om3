package resdiskrados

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

	drvID = driver.NewID(driver.GroupDisk, "rados")

	kws = []*keywords.Keyword{
		{
			Attr:         "Name",
			Example:      "pool1/cluster1/svc1",
			Option:       "name",
			Group:        resdisk.GroupDevice.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
		},
		{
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
		},
		{
			Attr:         "Access",
			Candidates:   []string{"rwo", "roo", "rwx", "rox"},
			Default:      "rwo",
			Group:        manifest.GroupReservation.ID,
			Option:       "access",
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/access"),
		},
		{
			Attr:     "Keyring",
			Option:   "keyring",
			Group:    resdisk.GroupAccess.ID,
			Scopable: true,
			Example:  "from ./sec/ceph key eu1.keyring",
			Text:     keywords.NewText(fs, "text/kw/keyring"),
		},
		{
			Attr:    "Array",
			Option:  "array",
			Group:   resdisk.GroupAccess.ID,
			Example: "ns1/array/ceph1",
			Text:    keywords.NewText(fs, "text/kw/array"),
		},
		{
			Attr:     "Config",
			Option:   "config",
			Group:    resdisk.GroupAccess.ID,
			Scopable: true,
			Example:  "from ./cfg/ceph key ceph.conf",
			Text:     keywords.NewText(fs, "text/kw/config"),
		},
		{
			Attr:     "Group",
			Option:   "group",
			Group:    resdisk.GroupDevice.ID,
			Scopable: true,
			Example:  "mygroup",
			Text:     keywords.NewText(fs, "text/kw/group"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Maps a Ceph RBD image as a block device.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.Add(
		manifest.ContextObjectFQDN,
		manifest.ContextObjectPath,
	)
	m.AddKeywords(resdisk.BaseKeywords...)
	m.AddKeywords(kws...)
	m.AddGroups(resdisk.GroupDevice, resdisk.GroupCreation, resdisk.GroupAccess)
	return m
}
