package object

import (
	"bytes"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/oc3path"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/sysreport"
)

var (
	// sysreportPostTimeout bounds the post of a sysreport, whose first
	// archive holds every tracked file.
	sysreportPostTimeout = 5 * time.Minute
)

// Sysreport sends an archive of modified files the agent is configured
// to track, and the list of files deleted since the last call.
//
// The collector is in charge of versioning this information and of
// reporting on changes.
func (t Node) Sysreport() error {
	return t.newSysreport().Do()
}

// ForceSysreport sends every file the agent tracks, as a full report the
// collector replaces what it holds of the node with.
func (t Node) ForceSysreport() error {
	sr := t.newSysreport()
	sr.SetForce(true)
	return sr.Do()
}

func (t Node) newSysreport() *sysreport.T {
	sr := sysreport.New(rawconfig.Paths.Etc, rawconfig.Paths.Var)
	sr.SetSender(t)
	sr.SetRedact(redactSysreportFile)
	return sr
}

// redactSysreportFile hides the secrets of a configuration file of the agent
// before the sysreport sends it to the collector, as config show
// --redact-secrets does: the values of the keywords declared secret, as
// node.uuid and cluster.secret, and the keys of the data section of a sec, a
// usr or another datastore.
//
// The configuration files of the agent are the .conf files of its etc
// directory, cluster.conf, node.conf and the services of the root
// namespace, the ones of a directory of etc named after a kind, the other
// objects of the root namespace, as etc/sec/s1.conf, and the ones of its
// namespaces directory. The other files are sent as they are, as the .conf
// files of sysreport.conf.d.
func redactSysreportFile(path string, b []byte) ([]byte, error) {
	sep := string(filepath.Separator)
	rel, err := filepath.Rel(rawconfig.Paths.Etc, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+sep) || filepath.Ext(path) != ".conf" {
		return b, nil
	}
	if dir, _, nested := strings.Cut(rel, sep); nested && dir != "namespaces" {
		if strings.Contains(rel[len(dir)+1:], sep) || naming.ParseKind(dir) == naming.KindInvalid {
			return b, nil
		}
	}
	var kind string
	switch rel {
	case "cluster.conf", "node.conf":
		// The node keywords, as the api reads them.
	default:
		p, err := naming.ConfigFilePath(path)
		if err != nil {
			return nil, err
		}
		kind = p.Kind.String()
	}
	return RedactSecrets(b, kind)
}

// SendSysreport posts a sysreport to the oc3 feeder, as a multipart form: the
// archive in the "file" part, when there is one, each deleted file in a
// "deleted" part, and the "full" flag.
func (t Node) SendSysreport(archive string, deleted []string, full bool) error {
	oc3, err := t.CollectorFeeder()
	if err != nil {
		return err
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if archive != "" {
		if err := addSysreportArchivePart(w, archive); err != nil {
			return err
		}
	}
	for _, path := range deleted {
		if err := w.WriteField("deleted", path); err != nil {
			return err
		}
	}
	if err := w.WriteField("full", strconv.FormatBool(full)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}

	return t.postFeed(oc3, feedRequest{
		path:        oc3path.FeedNodeSysreport,
		body:        body.Bytes(),
		contentType: w.FormDataContentType(),
		timeout:     sysreportPostTimeout,
	})
}

func addSysreportArchivePart(w *multipart.Writer, archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	part, err := w.CreateFormFile("file", filepath.Base(archive))
	if err != nil {
		return err
	}
	_, err = io.Copy(part, f)
	return err
}
