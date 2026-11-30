package rescontainerkvm

import (
	"bytes"
	"context"
	"os/exec"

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
	if isVirtInstXMLCapable(ctx) {
		l = append(l, drvCap+virtInstXMLCap)
	}
	return l, nil
}

// virtInstXMLCap is the capability of a virt-install editing the domain xml
// it makes, with --xml XPATH=VALUE, since virt-install 3.0.
const virtInstXMLCap = ".virtinst_xml"

// isVirtInstXMLCapable says whether the virt-install of the node has the
// --xml option, as its help says: the distributions patch it, which its
// version number does not tell.
func isVirtInstXMLCapable(ctx context.Context) bool {
	p, err := exec.LookPath(virtInstall)
	if err != nil {
		return false
	}
	b, err := exec.CommandContext(ctx, p, "--help").CombinedOutput()
	return err == nil && bytes.Contains(b, []byte("--xml"))
}

// hasVirtInstXML says whether the virt-install of the node has the --xml
// option, as the scan of the capabilities found: om node capabilities scan
// says it again once virt-install is upgraded.
var hasVirtInstXML = func() bool {
	return capabilities.Has(drvID.Cap() + virtInstXMLCap)
}
