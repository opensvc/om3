//go:build linux

package resipnetns

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/resip"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/dnsname"
	"github.com/opensvc/om3/v3/util/key"
)

var (
	//go:embed text
	fs embed.FS

	drvID    = driver.NewID(driver.GroupIP, "netns")
	altDrvID = driver.NewID(driver.GroupIP, "docker")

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
			Aliases:      []string{"container_rid"},
			Attr:         "NetNS",
			Example:      "container#0",
			Option:       "netns",
			Group:        GroupInterface.ID,
			References:   &keywords.References{Groups: []string{"container"}, Shape: keywords.ReferencesRID},
			Required:     true,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/netns"),
		},
		{
			Attr: "VLANTag",
			Depends: []keyop.T{
				{
					Key:   key.T{Option: "mode"},
					Op:    keyop.Equal,
					Value: "ovs",
				},
			},
			Example:  "44",
			Option:   "vlan_tag",
			Group:    GroupInterface.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/vlan_tag"),
		},
		{
			Attr:        "VLANMode",
			Candidates:  []string{"access", "native-tagged", "native-untagged"},
			DefaultText: keywords.NewText(fs, "text/kw/vlan_mode.default"),
			Depends: []keyop.T{
				{
					Key:   key.T{Option: "mode"},
					Op:    keyop.Equal,
					Value: "ovs",
				},
			},
			Example:  "access",
			Option:   "vlan_mode",
			Group:    GroupInterface.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/vlan_mode"),
		},
		{
			Attr:         "Mode",
			Candidates:   []string{"bridge", "dedicated", "macvlan", "ipvlan-l2", "ipvlan-l3", "ipvlan-l3s", "ovs"},
			DefaultText:  keywords.NewText(fs, "text/kw/mode.default"),
			Example:      "bridge",
			Minimal:      true,
			Option:       "mode",
			Group:        GroupInterface.ID,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/mode"),
		},
		{
			Attr:     "NSDev",
			Example:  "front",
			Option:   "nsdev",
			Group:    GroupInterface.ID,
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/nsdev"),
		},
		{
			Attr:         "MacAddr",
			Example:      "ce:32:cc:ca:41:33",
			Option:       "macaddr",
			Group:        GroupInterface.ID,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/macaddr"),
		},
		{
			Attr:      "DelNetRoute",
			Converter: converters.Bool,
			Default:   "false",
			Option:    "del_net_route",
			Group:     GroupRouting.ID,
			Scopable:  true,
			Text:      keywords.NewText(fs, "text/kw/del_net_route"),
		},
		{
			Aliases:      []string{"ipname"},
			Attr:         "Name",
			Example:      "1.2.3.4",
			Minimal:      true,
			Option:       "name",
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/name"),
			Group:        resip.GroupAddressing.ID,
		},
		{
			Aliases:      []string{"ipdev"},
			Attr:         "Dev",
			Example:      "br-prd",
			Option:       "dev",
			Group:        GroupInterface.ID,
			Scopable:     true,
			StopToChange: true,
			Text:         keywords.NewText(fs, "text/kw/dev"),
		},
		{
			Attr:     "Netmask",
			Example:  "24",
			Minimal:  true,
			Option:   "netmask",
			Scopable: true,
			Text:     keywords.NewText(fs, "text/kw/netmask"),
			Group:    resip.GroupAddressing.ID,
		},
		{
			Attr:         "Gateway",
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
			Example:      "default",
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
			Attr:       "Alias",
			Converter:  converters.Bool,
			Default:    "true",
			Deprecated: "v3.0.0-rc62",
			Option:     "alias",
			Group:      GroupInterface.ID,
			Scopable:   true,
			Text:       keywords.NewText(fs, "text/kw/alias"),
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
	driver.SetDoc(drvID, "Plumbs an address in the network namespace of a container.")
	driver.RegisterAlias(altDrvID, drvID)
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
		manifest.ContextObjectID,
		manifest.ContextTopology,
		manifest.ContextObjectDNSFQDN,
		manifest.ContextDNS,
	)
	m.AddKeywords(kws...)
	m.AddGroups(GroupAddressing, GroupInterface, GroupRouting, resip.GroupDNS, resip.GroupPublish)
	return m
}
