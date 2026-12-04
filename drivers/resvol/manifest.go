package resvol

import (
	"embed"

	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/converters"
)

var (
	//go:embed text
	fs embed.FS

	drvID = driver.NewID(driver.GroupVolume, "")

	kws = []*keywords.Keyword{
		{
			Attr:         "Name",
			Default:      "{name}-vol-{rindex}",
			Option:       "name",
			Group:        GroupVolume.ID,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
		},
		{
			Attr:         "PoolType",
			Option:       "type",
			Group:        GroupPool.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/type"),
		},
		{
			Attr:         "Volatile",
			Converter:    converters.Bool,
			Default:      "false",
			Option:       "volatile",
			Group:        GroupPool.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/volatile"),
		},
		{
			Attr:         "Snap",
			Converter:    converters.Bool,
			Default:      "false",
			Option:       "snap",
			Group:        GroupPool.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/snap"),
		},
		{
			Attr:      "Exclusive",
			Converter: converters.Bool,
			Default:   "true",
			Option:    "exclusive",
			Group:     GroupVolume.ID,
			Text:      keywords.NewText(fs, "text/kw/exclusive"),
		},
		{
			Attr:         "Access",
			Candidates:   []string{"rwo", "roo", "rwx", "rox"},
			Default:      "rwo",
			Option:       "access",
			Group:        GroupPool.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/access"),
		},
		{
			Attr:      "Size",
			Converter: converters.Size,
			// InheritLeaf, because a vol names in its DEFAULT section the size it
			// was claimed with from its pool. Inheriting that here would give a
			// size to every resource that does not name one of its own.
			Inherit:              keywords.InheritLeaf,
			Option:               "size",
			Group:                GroupVolume.ID,
			Provisioning:         true,
			ProvisioningRequired: true,
			Scopable:             true,
			Text:                 keywords.NewText(fs, "text/kw/size"),
		},
		{
			Attr:         "Pool",
			Option:       "pool",
			Group:        GroupPool.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/pool"),
		},
		{
			// Unset, the nodes of DEFAULT, as a keyword of a resource
			// unset reads the one of DEFAULT, or the local node, for an
			// object of no nodes keyword, which the volume evaluates
			// its own to. The default it had, "{.nodes}", named no
			// reference, its value refused, and the refusal ignored.
			Attr:         "VolNodes",
			Converter:    xconfig.NodesConverter,
			Option:       "nodes",
			Group:        GroupVolume.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/nodes"),
		},
		{
			Attr:         "Format",
			Converter:    converters.Bool,
			Default:      "true",
			Option:       "format",
			Group:        GroupPool.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/format"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Uses a volume object, made from a pool, as storage of the object.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.AddKeywords(datarecv.Keywords("DataRecv.")...)
	m.Add(
		manifest.ContextNodes,
		manifest.ContextObjectPath,
		manifest.ContextObjectParents,
		manifest.ContextTopology,
	)
	m.AddKeywords(kws...)
	m.AddGroups(GroupVolume, GroupPool)
	m.AddGroups(datarecv.Groups...)
	return m
}
