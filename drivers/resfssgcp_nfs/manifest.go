package resfssgcp_nfs

import (
	"embed"

	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/resfshost"
	"github.com/opensvc/om3/v3/util/converters"
)

var (
	//go:embed text
	fs embed.FS

	drvID = driver.NewID(driver.GroupFS, "sgcp_nfs")

	kws = []*keywords.Keyword{
		{
			Attr:         "UUID",
			Example:      "7c1d6f0a-52a4-4c0b-8f3e-3b1f0a9f6c21",
			Option:       "uuid",
			Group:        GroupAccess.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/uuid"),
		},
		{
			Attr:         "Host",
			Example:      "10.0.0.10",
			Option:       "host",
			Group:        GroupAccess.ID,
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/host"),
		},
		{
			Attr:       "Permission",
			Option:     "permission",
			Group:      GroupAccess.ID,
			Candidates: []string{"read-only", "read-write"},
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/permission"),
		},
		{
			Attr:      "Exclusive",
			Option:    "exclusive",
			Group:     GroupAccess.ID,
			Converter: converters.Tristate,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/exclusive"),
		},
		{
			Attr:       "Protocol",
			Option:     "protocol",
			Group:      GroupAccess.ID,
			Candidates: []string{"nfs4.1"},
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/protocol"),
		},
		{
			Attr:     "Secret",
			Option:   "secret",
			Group:    GroupAPI.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/secret"),
		},
		{
			Attr:     "Endpoint",
			Option:   "endpoint",
			Group:    GroupAPI.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/endpoint"),
		},
		{
			Attr:      "StartTimeout",
			Converter: converters.Duration,
			Example:   "1m5s",
			Option:    "start_timeout",
			Group:     GroupTimeouts.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/start_timeout"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Grants the node access to an sgcp NFS filesystem.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.AddKeywords(kws...)
	m.AddKeywords(
		&resfshost.KeywordDevice,
		&resfshost.KeywordMountPoint,
		&resfshost.KeywordMountOptions,
		&resfshost.KeywordStatTimeout,
		&resfshost.KeywordZone,
		&resfshost.KeywordCheckReadEnabled,
	)
	m.AddKeywords(datarecv.Keywords("DataRecv.")...)
	m.AddGroups(Groups...)
	m.AddGroups(datarecv.Groups...)
	return m
}
