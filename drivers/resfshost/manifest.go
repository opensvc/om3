package resfshost

import (
	"embed"
	"fmt"

	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/filesystems"
)

var (
	//go:embed text
	fs embed.FS

	KeywordDevice = keywords.Keyword{
		Attr:         "Device",
		Default:      "none",
		Example:      "/dev/disk/by-id/nvme-eui.002538ba11b75ec8",
		Option:       "dev",
		Group:        GroupDevice.ID,
		Scopable:     true,
		StopToChange: true,
		Text:         keywords.NewText(fs, "text/kw/dev"),
		RestsOn:      true,
	}

	// keywordHostDevice is the device of the filesystems of the node, which
	// may name the resource exposing it. The drivers sharing KeywordDevice
	// take a dataset or an export there.
	keywordHostDevice = func() keywords.Keyword {
		kw := KeywordDevice
		kw.References = &keywords.References{Groups: []string{"disk", "volume"}, Shape: keywords.ReferencesRID}
		return kw
	}()
	KeywordMKFSOptions = keywords.Keyword{
		Attr:         "MKFSOptions",
		Converter:    converters.Shlex,
		Default:      "",
		Option:       "mkfs_opt",
		Group:        GroupCreation.ID,
		Provisioning: true,
		Scopable:     true,
		Text:         keywords.NewText(fs, "text/kw/mkfs_opt"),
	}
	KeywordStatTimeout = keywords.Keyword{
		Attr:      "StatTimeout",
		Converter: converters.Duration,
		Default:   "5s",
		Option:    "stat_timeout",
		Group:     GroupStatus.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/stat_timeout"),
	}
	KeywordMountPoint = keywords.Keyword{
		Attr:         "MountPoint",
		Example:      "/srv/{fqdn}",
		Option:       "mnt",
		Group:        GroupMount.ID,
		Required:     true,
		Scopable:     true,
		StopToChange: true,
		Text:         keywords.NewText(fs, "text/kw/mnt"),
		Validate:     validateMountPoint,
	}
	KeywordMountOptions = keywords.Keyword{
		Attr:     "MountOptions",
		Option:   "mnt_opt",
		Group:    GroupMount.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/mnt_opt"),
	}
	KeywordPromoteRW = keywords.Keyword{
		Attr:      "PromoteRW",
		Converter: converters.Bool,
		Option:    "promote_rw",
		Group:     GroupDevice.ID,
		Text:      keywords.NewText(fs, "text/kw/promote_rw"),
	}
	KeywordZone = keywords.Keyword{
		Attr:     "Zone",
		Option:   "zone",
		Group:    GroupMount.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/zone"),
	}
	KeywordCheckReadDisabled = keywords.Keyword{
		Attr:      "CheckRead",
		Converter: converters.Bool,
		Option:    "check_read",
		Group:     GroupStatus.ID,
		Default:   "false",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/check_read"),
	}

	KeywordCheckReadEnabled = keywords.Keyword{
		Attr:      "CheckRead",
		Converter: converters.Bool,
		Option:    "check_read",
		Group:     GroupStatus.ID,
		Scopable:  true,
		Default:   "true",
		Text:      keywords.NewText(fs, "text/kw/check_read"),
	}

	// KeywordTmpfsSize is the size of a tmpfs.
	//
	// It is a keyword rather than the size option of mnt_opt so that a
	// resize records what it reached in it: a remount grows a tmpfs, and the
	// next mount reads the configuration again. A pool volume points it at
	// DEFAULT.size, the size the volume is claimed with.
	KeywordTmpfsSize = keywords.Keyword{
		Attr:      "Size",
		Converter: converters.Size,
		Example:   "1g",
		// A leaf keyword: a volume declares in DEFAULT the size it was
		// claimed with, and a resource inheriting it would be sized by it
		// without saying so.
		Inherit:      keywords.InheritLeaf,
		Option:       "size",
		Group:        GroupSize.ID,
		Provisioning: true,
		Scopable:     true,
		Since:        "v3.0.0-rc42",
		Text:         keywords.NewText(fs, "text/kw/tmpfs.size"),
	}

	// KeywordTmpfsMode is the permissions of the root of a tmpfs.
	KeywordTmpfsMode = keywords.Keyword{
		Attr:      "Mode",
		Converter: converters.FileMode,
		Example:   "700",
		Inherit:   keywords.InheritLeaf,
		Option:    "mode",
		Group:     datarecv.GroupPermissions.ID,
		Scopable:  true,
		Since:     "v3.0.0-rc42",
		Text:      keywords.NewText(fs, "text/kw/tmpfs.mode"),
	}

	// KeywordBtrfsSubvol is the subvolume of a btrfs to mount.
	KeywordBtrfsSubvol = keywords.Keyword{
		Attr:     "Subvol",
		Example:  "data",
		Option:   "subvol",
		Group:    GroupMount.ID,
		Scopable: true,
		Since:    "v3.0.0-rc47",
		Text:     keywords.NewText(fs, "text/kw/btrfs.subvol"),
	}

	// KeywordBtrfsLabel is the label of a btrfs, set when it is formatted.
	KeywordBtrfsLabel = keywords.Keyword{
		Attr:         "BtrfsLabel",
		Example:      "{name}.fs1",
		Option:       "label",
		Group:        GroupCreation.ID,
		Provisioning: true,
		Scopable:     true,
		Since:        "v3.0.0-rc47",
		Text:         keywords.NewText(fs, "text/kw/btrfs.label"),
	}

	KeywordsBase = []*keywords.Keyword{
		&KeywordMountPoint,
		&keywordHostDevice,
		&KeywordMountOptions,
		&KeywordStatTimeout,
		&KeywordPromoteRW,
		&KeywordMKFSOptions,
		&KeywordZone,
		&KeywordCheckReadDisabled,
	}
)

func init() {
	for _, t := range filesystems.Types() {
		id := driver.NewID(driver.GroupFS, t)
		driver.Register(id, NewF(t))
		driver.SetDoc(id, fsDoc(t))
	}
}

// fsDoc is the line saying what the driver of the filesystem type t does.
func fsDoc(t string) string {
	fs := filesystems.FromType(t)
	switch {
	case t == "bind" || t == "none" || t == "lofs":
		return "Mounts a directory at another place."
	case t == "tmpfs":
		return "Mounts a tmpfs filesystem, held in memory."
	case fs.IsNetworked():
		return fmt.Sprintf("Mounts a network filesystem of type %s.", t)
	case fs.IsVirtual():
		return fmt.Sprintf("Mounts a virtual filesystem of type %s.", t)
	case makesFS(t):
		return fmt.Sprintf("Mounts a filesystem of type %s, which the provision makes on its device.", t)
	default:
		return fmt.Sprintf("Mounts a filesystem of type %s.", t)
	}
}

// makesFS says om knows how to make a filesystem of the type t: to tell
// whether a device holds one, and to make one on it.
func makesFS(t string) bool {
	fs := filesystems.FromType(t)
	_, canTell := fs.(IsFormateder)
	_, canMake := fs.(filesystems.MKFSer)
	return canTell && canMake
}

// Provisions says the provision of the resource makes something: the
// filesystem, for a type om knows how to make. The provision of the others
// checks the mount point only.
func (t *T) Provisions() bool {
	return makesFS(t.Type)
}

// Resizes says a resize changes the size of the filesystem: one om knows how
// to grow, or one holding its own size, as a tmpfs.
func (t *T) Resizes() bool {
	fs := filesystems.FromType(t.Type)
	_, grows := fs.(filesystems.Grower)
	_, sizesItself := fs.(filesystems.SelfSizer)
	return grows || sizesItself
}

// TakesSnapshots says the storage of the filesystem may take snapshots: a
// btrfs takes them of its subvolumes, and a filesystem om makes on a device
// has them taken by the device, when it is a thin logical volume.
func (t *T) TakesSnapshots() bool {
	return t.Type == "btrfs" || makesFS(t.Type)
}

func (t *T) DriverID() driver.ID {
	return driver.NewID(driver.GroupFS, t.Type)
}

// Manifest exposes to the core the input expected by the driver.
func (t *T) Manifest() *manifest.T {
	m := manifest.New(t.DriverID(), t)
	m.Kinds.Or(naming.KindSvc, naming.KindVol)
	m.Add(manifest.ContextObjectPath)
	m.AddKeywords(KeywordsBase...)
	m.AddGroups(Groups...)
	if t.isTmpfs() {
		m.AddKeywords(&KeywordTmpfsSize, &KeywordTmpfsMode)
		m.AddGroups(GroupSize)
	}
	if t.isBtrfs() {
		m.AddKeywords(&KeywordBtrfsSubvol, &KeywordBtrfsLabel)
	}
	m.AddKeywords(manifest.SCSIPersistentReservationKeywords...)
	m.AddKeywords(datarecv.Keywords("DataRecv.")...)
	m.AddGroups(datarecv.Groups...)
	return m
}
