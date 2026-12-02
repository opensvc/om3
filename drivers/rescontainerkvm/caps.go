package rescontainerkvm

import (
	"context"
	"os/exec"
	"regexp"
	"slices"

	"github.com/opensvc/om3/v3/util/capabilities"
)

func init() {
	capabilities.Register(capabilitiesScanner)
}

func capabilitiesScanner(ctx context.Context) ([]string, error) {
	l := make([]string, 0)
	drvCap := drvID.Cap()
	if _, err := exec.LookPath("machinectl"); err == nil {
		l = append(l, "node.x.machinectl")
	}
	if _, err := exec.LookPath("virsh"); err == nil {
		l = append(l, drvCap)
	}
	// The partitions capability says a guest placed in the process group
	// of its resource is held by its caps, which takes a libvirt with
	// partitions and a systemd that puts the machine where libvirt asks.
	if isPartitionsCapable(ctx) && partitionsRefusal(systemdVersion()) == "" {
		l = append(l, drvCap+".partitions")
	}
	if isHVMCapable(ctx) {
		l = append(l, drvCap+".hvm")
	}
	if isSerialLogCapable(ctx) {
		l = append(l, drvCap+serialLogCap)
	}
	for _, suffix := range virtInstCaps(ctx) {
		l = append(l, drvCap+suffix)
	}
	return l, nil
}

// The capabilities of the options of virt-install the driver uses when the
// virt-install of the node has them.
const (
	// virtInstXMLCap is --xml XPATH=VALUE, editing the domain xml it
	// makes, since virt-install 3.0.
	virtInstXMLCap = ".virtinst_xml"

	// virtInstOSInfoCap is --osinfo, the name of --os-variant since
	// virt-install 4.
	virtInstOSInfoCap = ".virtinst_osinfo"

	// virtInstCloudInitCap is --cloud-init, since virt-install 3.0.
	virtInstCloudInitCap = ".virtinst_cloud_init"

	// virtInstVsockCap is --vsock, since virt-install 3.0.
	virtInstVsockCap = ".virtinst_vsock"
)

// virtInstOptions are the options of the capabilities, by capability.
var virtInstOptions = map[string]*regexp.Regexp{
	virtInstXMLCap:       regexp.MustCompile(`(?m)(^|\s)--xml\b`),
	virtInstOSInfoCap:    regexp.MustCompile(`(?m)(^|\s)--osinfo\b`),
	virtInstCloudInitCap: regexp.MustCompile(`(?m)(^|\s)--cloud-init\b`),
	virtInstVsockCap:     regexp.MustCompile(`(?m)(^|\s)--vsock\b`),
}

// virtInstCaps returns the capabilities of the options the virt-install of
// the node has, as its help says, read once at the scan: the distributions
// patch it, which its version number does not tell.
func virtInstCaps(ctx context.Context) []string {
	l := make([]string, 0)
	p, err := exec.LookPath(virtInstall)
	if err != nil {
		return l
	}
	b, err := exec.CommandContext(ctx, p, "--help").CombinedOutput()
	if err != nil {
		return l
	}
	return virtInstCapsOf(b)
}

// virtInstCapsOf returns the capabilities of the options a help says.
func virtInstCapsOf(help []byte) []string {
	l := make([]string, 0)
	for suffix, re := range virtInstOptions {
		if re.Match(help) {
			l = append(l, suffix)
		}
	}
	slices.Sort(l)
	return l
}

// hasVirtInstOption says whether the virt-install of the node has the option
// of the capability, as the scan of the capabilities found: om node
// capabilities scan says it again once virt-install is upgraded. A variable
// for the tests.
var hasVirtInstOption = func(suffix string) bool {
	return capabilities.Has(drvID.Cap() + suffix)
}

// hasVirtInstXML says whether the virt-install of the node has --xml.
var hasVirtInstXML = func() bool {
	return hasVirtInstOption(virtInstXMLCap)
}
