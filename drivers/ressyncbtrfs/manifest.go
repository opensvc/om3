package ressyncbtrfs

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/ressync"
	"github.com/opensvc/om3/v3/util/converters"
)

var (
	drvID = driver.NewID(driver.GroupSync, "btrfs")

	//go:embed text
	fs embed.FS

	kws = []*keywords.Keyword{
		{
			Attr:      "Timeout",
			Converter: converters.Duration,
			Example:   "5m",
			Option:    "timeout",
			Group:     ressync.GroupTimeouts.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/timeout"),
		},
		{
			Attr:     "Src",
			Example:  "{fs#1.label}:{fs#1.subvol}",
			Option:   "src",
			Group:    ressync.GroupEndpoints.ID,
			Required: true,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/src"),
		},
		{
			Attr:     "Dst",
			Example:  "svc1fs:data",
			Option:   "dst",
			Group:    ressync.GroupEndpoints.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/dst"),
		},
		{
			Attr:       "Target",
			Candidates: []string{"nodes", "drpnodes", "local"},
			Converter:  converters.List,
			Example:    "nodes",
			Option:     "target",
			Group:      ressync.GroupEndpoints.ID,
			Required:   true,
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/target"),
		},
		{
			Attr:      "Recursive",
			Converter: converters.Bool,
			Default:   "false",
			Option:    "recursive",
			Group:     ressync.GroupTransfer.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/recursive"),
		},
		{
			Attr:      "DelaySnap",
			Converter: converters.Bool,
			Option:    "delay_snap",
			Group:     ressync.GroupTransfer.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/delay_snap"),
		},
		{
			Attr:      "MaxLagAge",
			Converter: converters.Duration,
			Default:   "24h",
			Example:   "3d",
			Option:    "max_lag_age",
			Group:     ressync.GroupRetention.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/max_lag_age"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Replicates btrfs subvolumes to the peer nodes with send and receive.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest ...
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.Add(
		manifest.ContextObjectPath,
		manifest.ContextNodes,
		manifest.ContextDRPNodes,
		manifest.ContextTopology,
		manifest.ContextObjectID,
		manifest.ContextObjectEnv,
		manifest.ContextNodeEnv,
	)
	m.AddKeywords(ressync.BaseKeywords...)
	m.AddKeywords(kws...)
	m.AddGroups(ressync.GroupEndpoints, ressync.GroupTransfer, ressync.GroupScheduling, ressync.GroupStatus, ressync.GroupRetention, ressync.GroupTimeouts)
	return m
}
