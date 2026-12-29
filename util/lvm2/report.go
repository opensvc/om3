//go:build linux

package lvm2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/versioncmp"
)

const (
	// JSONCapability says the lvm of the node makes json reports.
	JSONCapability = "node.x.lvm2.json"

	// jsonReportVersion is the first lvm version making json reports.
	jsonReportVersion = "2.02.158"

	// AutoActivationCapability says the lvm of the node knows the volume
	// groups and the logical volumes it must not activate by itself.
	AutoActivationCapability = "node.x.lvm2.autoactivation"

	// autoActivationVersion is the first lvm version with
	// --setautoactivation.
	autoActivationVersion = "2.03.12"

	// exitInvalidCommandLine is the exit code of a lvm command given an
	// option it does not know.
	exitInvalidCommandLine = 3
)

var (
	versionRegexp = regexp.MustCompile(`LVM version:\s*([0-9]+(?:\.[0-9]+)*)`)

	// prefixedFieldRegexp matches a field of a report made with
	// --nameprefixes, as LVM2_VG_NAME='data'. lvm lets no quote in a name nor
	// in a tag.
	prefixedFieldRegexp = regexp.MustCompile(`LVM2_([A-Z0-9_]+)='([^']*)'`)
)

func init() {
	capabilities.Register(capabilitiesScanner)
}

func capabilitiesScanner(ctx context.Context) ([]string, error) {
	if !IsCapable() {
		return nil, nil
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvm"),
		command.WithVarArgs("version"),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	// The exit code tells the device-mapper driver of the kernel, asked its
	// version too, does not answer.
	_ = cmd.Run()
	return versionCapabilities(string(cmd.Stdout())), nil
}

// versionCapabilities returns the capabilities of the lvm printing the version
// output s, none when it says no version.
func versionCapabilities(s string) []string {
	m := versionRegexp.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	var l []string
	for _, c := range []struct{ name, since string }{
		{JSONCapability, jsonReportVersion},
		{AutoActivationCapability, autoActivationVersion},
	} {
		if ok, err := versioncmp.AtLeast(m[1], c.since); err == nil && ok {
			l = append(l, c.name)
		}
	}
	return l
}

// textReportConfig overrides the settings of lvm.conf changing the text of a
// report: the fields unquoted, or the table transposed. lvm 2.02.133 reads the
// latter as colums_as_rows, the versions before and after as columns_as_rows:
// both are given, and the check that warns of the one not known is disabled.
const textReportConfig = "config{checks=0} report{quoted=1 columns_as_rows=0 colums_as_rows=0}"

// reportArgs returns the arguments args of a reporting command, as vgs and
// lvs, following the ones of the format parseReport reads: json, or the
// fields prefixed by their name on the nodes not known to make json reports.
func reportArgs(args ...string) []string {
	if capabilities.Has(JSONCapability) {
		return append([]string{"--reportformat", "json"}, args...)
	}
	return TextReportArgs(args...)
}

// TextReportArgs returns the arguments args of a reporting command run on a
// node whose lvm is not known, as a peer, following the ones of the format
// ParseTextReport reads, which every version makes.
func TextReportArgs(args ...string) []string {
	return append([]string{"--noheadings", "--nameprefixes", "--config", textReportConfig}, args...)
}

// ParseTextReport returns the rows of a report made with TextReportArgs, by the
// name of their fields in lowercase, as in the json report.
func ParseTextReport(b []byte) ([]map[string]string, error) {
	rows := make([]map[string]string, 0)
	for _, line := range strings.Split(string(b), "\n") {
		row := make(map[string]string)
		for _, m := range prefixedFieldRegexp.FindAllStringSubmatch(line, -1) {
			row[strings.ToLower(m[1])] = m[2]
		}
		if len(row) > 0 {
			rows = append(rows, row)
		} else if strings.TrimSpace(line) != "" {
			return nil, fmt.Errorf("unexpected line in the lvm report: %q", line)
		}
	}
	return rows, nil
}

// parseReport returns the data of a report of vgs, or of lvs, made with
// reportArgs. The format is told by the report, which another process of the
// session may have made.
func parseReport(b []byte) (ShowData, error) {
	data := ShowData{}
	b = bytes.TrimSpace(b)
	if bytes.HasPrefix(b, []byte("{")) {
		err := json.Unmarshal(b, &data)
		return data, err
	}
	// The names of the fields are the ones of the json report, uppercase:
	// the rows are decoded as its rows are. A row is both, its reader
	// knowing which command it ran.
	rows, err := ParseTextReport(b)
	if err != nil {
		return data, err
	}
	b, err = json.Marshal(rows)
	if err != nil {
		return data, err
	}
	report := LVReport{}
	if err := json.Unmarshal(b, &report.LV); err != nil {
		return data, err
	}
	if err := json.Unmarshal(b, &report.VG); err != nil {
		return data, err
	}
	data.Report = []LVReport{report}
	return data, nil
}
