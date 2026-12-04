package resiphost

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/resip"
	"github.com/opensvc/om3/v3/util/converters"
)

var (
	//go:embed text
	fs embed.FS

	drvID = driver.NewID(driver.GroupIP, "host")

	kws = []*keywords.Keyword{
		&resip.KeywordWaitDNS,
		{
			Aliases:      []string{"ipname"},
			Attr:         "Name",
			Example:      "1.2.3.4",
			Option:       "name",
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
			Group:        resip.GroupAddressing.ID,
		},
		{
			Aliases:      []string{"ipdev"},
			Attr:         "Dev",
			Example:      "eth0",
			Option:       "dev",
			Group:        GroupInterface.ID,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/dev"),
		},
		{
			Attr:     "Netmask",
			Example:  "24",
			Option:   "netmask",
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/netmask"),
			Group:    resip.GroupAddressing.ID,
			Validate: validateNetmask,
		},
		{
			Attr:         "Gateway",
			Deprecated:   "v3.0.0-rc62",
			Option:       "gateway",
			Group:        GroupRouting.ID,
			Provisioning: true,
			Scopable:     true,
			Text:         keywords.NewText(fs, "text/kw/gateway"),
		},
		{
			Attr:         "Addr",
			Example:      "fd01:2345:6789:2902::5:e8",
			Option:       "addr",
			Recorded:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/addr"),
			Group:        resip.GroupAddressing.ID,
		},
		{
			Attr:         "Network",
			Example:      "san",
			Option:       "network",
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/network"),
			Group:        resip.GroupAddressing.ID,
		},
		{
			Attr:      "CheckCarrier",
			Converter: converters.Bool,
			Default:   "true",
			Option:    "check_carrier",
			Group:     GroupInterface.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/check_carrier"),
		},
		{
			Attr:      "Alias",
			Converter: converters.Bool,
			Default:   "true",
			Option:    "alias",
			Group:     GroupInterface.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/alias"),
		},
		{
			Attr:      "Expose",
			Converter: converters.List,
			Example:   "8443:443/tcp 53/udp",
			Option:    "expose",
			Group:     resip.GroupDNS.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/expose"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Plumbs an address on a network interface of the node.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc)
	m.Add(
		manifest.ContextObjectPath,
		manifest.ContextTopology,
		manifest.ContextObjectDNSFQDN,
		manifest.ContextDNS,
	)
	m.AddKeywords(kws...)
	m.AddGroups(resip.GroupAddressing, GroupInterface, GroupRouting, resip.GroupDNS)
	return m
}
