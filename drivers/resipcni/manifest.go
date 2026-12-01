//go:build linux

package resipcni

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/resip"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/dnsname"
)

var (
	//go:embed text
	fs embed.FS

	drvID = driver.NewID(driver.GroupIP, "cni")

	kws = []*keywords.Keyword{
		&resip.KeywordWaitDNS,
		&resip.KeywordPublish,
		{
			Attr:     "DNSNameSuffix",
			Example:  "-backup",
			Option:   "dns_name_suffix",
			Group:    resip.GroupDNS.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/dns_name_suffix"),
			Validate: dnsname.CheckSuffix,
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
		{
			Attr:         "Network",
			Default:      "default",
			Example:      "mynet",
			Option:       "network",
			Group:        GroupAddressing.ID,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/network"),
		},
		{
			Aliases:  []string{"ipdev"},
			Attr:     "NSDev",
			Example:  "front",
			Option:   "nsdev",
			Group:    GroupInterface.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/nsdev"),
		},
		{
			Aliases:      []string{"container_rid"},
			Attr:         "NetNS",
			Example:      "container#0",
			Option:       "netns",
			Group:        GroupInterface.ID,
			References:   &keywords.References{Groups: []string{"container"}, Shape: keywords.ReferencesRID},
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/netns"),
		},
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Plugs an address into a container network namespace with a CNI network.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc)
	m.Add(
		manifest.ContextCNIPlugins,
		manifest.ContextCNIConfig,
		manifest.ContextObjectID,
		manifest.ContextObjectPath,
		manifest.ContextObjectDNSFQDN,
		manifest.ContextDNS,
	)
	m.AddKeywords(kws...)
	m.AddGroups(GroupAddressing, GroupInterface, resip.GroupDNS, resip.GroupPublish)
	return m
}
