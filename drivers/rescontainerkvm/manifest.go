package rescontainerkvm

import (
	"embed"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/rescontainer"
	"github.com/opensvc/om3/v3/util/converters"
)

var (
	//go:embed text
	fs embed.FS

	drvID = driver.NewID(driver.GroupContainer, "kvm")

	kws = []*keywords.Keyword{
		{
			Option:    "qga",
			Attr:      "QGA",
			Group:     rescontainer.GroupGuest.ID,
			Converter: converters.Bool,
			Text:      keywords.NewText(fs, "text/kw/qga"),
			Scopable:  true,
		},
		{
			Option:    "qga_operational_delay",
			Attr:      "QGAOperationalDelay",
			Group:     rescontainer.GroupGuest.ID,
			Converter: converters.Duration,
			Default:   "10s",
			Text:      "Wait after we successfully tested a pwd in the container, so the os is sufficiently started to accept a encap start.",
			Scopable:  true,
		},
		{
			Option:    "vsock_port",
			Attr:      "VsockPort",
			Group:     rescontainer.GroupGuest.ID,
			Converter: converters.Int,
			Default:   "1215",
			Text:      keywords.NewText(fs, "text/kw/vsock_port"),
			Scopable:  true,
		},
		{
			Option:       "vcpus",
			Attr:         "VCPUs",
			Group:        rescontainer.GroupMachine.ID,
			Provisioning: true,
			Converter:    converters.Int,
			Text:         keywords.NewText(fs, "text/kw/vcpus"),
			Example:      "2",
		},
		{
			Option:       "memory",
			Attr:         "Memory",
			Group:        rescontainer.GroupMachine.ID,
			Provisioning: true,
			Converter:    converters.Size,
			Text:         keywords.NewText(fs, "text/kw/memory"),
			Example:      "2g",
		},
		{
			Option:       "disk",
			Attr:         "Disk",
			Group:        rescontainer.GroupStorage.ID,
			Provisioning: true,
			Converter:    converters.List,
			Text:         keywords.NewText(fs, "text/kw/disk"),
			RestsOn:      true,
			References:   &keywords.References{Groups: []string{"disk", "volume"}, Shape: keywords.ReferencesRIDs},
			Example:      "disk#1 disk#2",
		},
		{
			Option:       "bridge",
			Attr:         "Bridge",
			Group:        rescontainer.GroupNetwork.ID,
			Provisioning: true,
			Converter:    converters.List,
			Text:         keywords.NewText(fs, "text/kw/bridge"),
			Example:      "br-prd",
		},
		{
			Option:    "network",
			Attr:      "Network",
			Group:     rescontainer.GroupNetwork.ID,
			Converter: converters.List,
			Text:      keywords.NewText(fs, "text/kw/network"),
			Example:   "backend3 backend5",
		},
		{
			Option:    "network_filter",
			Attr:      "NetworkFilter",
			Group:     rescontainer.GroupNetwork.ID,
			Converter: converters.Bool,
			Default:   "true",
			Text:      keywords.NewText(fs, "text/kw/network_filter"),
			Example:   "false",
		},
		{
			Option:       "osinfo",
			Attr:         "OSInfo",
			Group:        rescontainer.GroupMachine.ID,
			Provisioning: true,
			Text:         keywords.NewText(fs, "text/kw/osinfo"),
			Example:      "ubuntu24.04",
		},
		{
			Option:       "image",
			Attr:         "Image",
			Group:        GroupInstall.ID,
			Provisioning: true,
			Text:         keywords.NewText(fs, "text/kw/image"),
			Example:      "/srv/images/noble.qcow2",
		},
		{
			Option:       "cdrom",
			Attr:         "CDROM",
			Group:        GroupInstall.ID,
			Provisioning: true,
			Text:         keywords.NewText(fs, "text/kw/cdrom"),
			Example:      "https://images.example.com/debian-13-netinst.iso",
		},
		{
			Option:       "cloud_init",
			Attr:         "CloudInit",
			Group:        GroupInstall.ID,
			Provisioning: true,
			Text:         keywords.NewText(fs, "text/kw/cloud_init"),
			Example:      "from ./cfg/vm1 key user-data",
		},
		{
			Option:       "virtinst_args",
			Attr:         "VirtInstArgs",
			Group:        GroupInstall.ID,
			Provisioning: true,
			Converter:    converters.Shlex,
			Text:         keywords.NewText(fs, "text/kw/virtinst_args"),
			Example:      "--tpm none --boot uefi",
		},
		{
			Option:       "virtinst",
			Attr:         "VirtInst",
			Group:        GroupInstall.ID,
			Provisioning: true,
			Converter:    converters.Shlex,
			Text:         keywords.NewText(fs, "text/kw/virtinst"),
			Example:      "virt-install --name {fqdn} --memory 2048 --vcpus 2 --disk size=8 --cdrom /path/to/rhel9.iso --os-variant rhel9",
		},
		{
			Option:    "migrate_timeout",
			Attr:      "MigrateTimeout",
			Group:     rescontainer.GroupTimeouts.ID,
			Converter: converters.Duration,
			Example:   "30m",
			Text:      keywords.NewText(fs, "text/kw/migrate_timeout"),
			Scopable:  true,
		},
		&rescontainer.KWRCmd,
		&kwName,
		&rescontainer.KWHostname,
		&rescontainer.KWStartTimeout,
		&rescontainer.KWStopTimeout,
		&rescontainer.KWPromoteRW,
		&rescontainer.KWOsvcRootPath,
		&rescontainer.KWGuestOS,
	}
)

func init() {
	driver.Register(drvID, New)
	driver.SetDoc(drvID, "Runs a KVM virtual machine with libvirt, and moves it live to another node.")
}

func (t *T) DriverID() driver.ID {
	return drvID
}

// Manifest exposes to the core the input expected by the driver.
// kwName is the name of a container, which a guest may leave out: its default
// is the object's, as a container's, so no user has to choose one, which
// libvirt would know whichever object it belongs to.
var kwName = func() keywords.Keyword {
	kw := rescontainer.KWName
	kw.Required = false
	return kw
}()

func (t *T) Manifest() *manifest.T {
	m := manifest.New(drvID, t)
	m.Kinds.Or(naming.KindSvc)
	m.Add(
		manifest.ContextObjectPath,
		manifest.ContextObjectID,
		manifest.ContextEncapNodes,
		manifest.ContextPeers,
		manifest.ContextDNS,
		manifest.ContextTopology,
	)
	m.AddKeywords(manifest.SCSIPersistentReservationKeywords...)
	m.AddKeywords(kws...)
	m.AddKeywords(netKeywords...)
	m.AddGroups(
		rescontainer.GroupIdentity,
		rescontainer.GroupMachine,
		GroupInstall,
		rescontainer.GroupStorage,
		rescontainer.GroupNetwork,
		rescontainer.GroupGuest,
		rescontainer.GroupTimeouts,
	)
	return m
}
