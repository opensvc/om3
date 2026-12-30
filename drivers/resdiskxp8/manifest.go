package resdiskxp8

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/resdisk"
	"github.com/opensvc/om3/v3/util/converters"
)

//go:embed text
var fs embed.FS

var drvID = driver.NewID(driver.GroupDisk, "xp8")

// Keywords exposes the driver keyword definitions to the om3 manifest system.
var Keywords = []*keywords.Keyword{
	{
		Attr:      "Instance",
		Converter: converters.Int,
		Example:   "0",
		Option:    "instance",
		Group:     resdisk.GroupReplication.ID,
		Required:  true,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/instance"),
	},
	{
		Attr:     "Group",
		Example:  "orasvc1",
		Option:   "group",
		Group:    resdisk.GroupReplication.ID,
		Required: true,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/group"),
	},
	{
		Attr:      "SplitStart",
		Option:    "split_start",
		Group:     resdisk.GroupReplication.ID,
		Converter: converters.Bool,
		Default:   "false",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/split_start"),
	},
	{
		Attr:      "Timeout",
		Converter: converters.Duration,
		Default:   "10s",
		Option:    "timeout",
		Group:     resdisk.GroupTimeouts.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/timeout"),
	},
	{
		Attr:      "StartTimeout",
		Converter: converters.Duration,
		Default:   "5m",
		Option:    "start_timeout",
		Group:     resdisk.GroupTimeouts.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/start_timeout"),
	},
}

// Manifest exposes to the om3 core the driver identity and keyword schema.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.Add(
		manifest.ContextObjectPath,
	)
	m.AddKeywords(Keywords...)
	m.AddGroups(resdisk.GroupReplication, resdisk.GroupTimeouts)
	return m
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// StartsBeforeDisks implements resource.BeforeDisker: the disks are write
// protected until the takeover.
func (t *T) StartsBeforeDisks() {}

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Fails over the replication of Hitachi/HPE XP8 LDEV pairs.")
}
