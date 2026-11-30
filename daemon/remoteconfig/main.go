// Package remoteconfig defines functions to fetch object config file from api
//
// TODO move daemon/remoteconfig to core/remoteconfig since it is not anymore dedicated to daemon ?
package remoteconfig

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
)

func FetchObjectConfigFile(cli *client.T, p naming.Path) (filename string, updated time.Time, err error) {
	var (
		b       []byte
		tmpFile *os.File
	)
	b, updated, err = fetchFromAPI(cli, p)
	if err != nil {
		return
	}
	dstFile := p.ConfigFile()
	dstDir := filepath.Dir(dstFile)

	tmpFile, err = os.CreateTemp(dstDir, p.Name+".conf.*.tmp")
	if errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(dstDir, os.ModePerm); err != nil {
			return
		}
		if tmpFile, err = os.CreateTemp(dstDir, p.Name+".conf.*.tmp"); err != nil {
			return
		}
	} else if err != nil {
		return
	}
	defer func() {
		_ = tmpFile.Close()
	}()
	filename = tmpFile.Name()
	if _, err = tmpFile.Write(b); err != nil {
		return
	}
	if err = os.Chtimes(filename, updated, updated); err != nil {
		return
	}
	// Synced here, in the fetch, rather than as it is installed: the
	// install renames it in the discovery loop, which a sync waiting on a
	// busy disk held up, and the config managers of every object with it.
	err = tmpFile.Sync()
	return
}

// StatusError is the answer of a peer serving no configuration file, other
// than a failure to reach it: a 404 says it has no such object, a 401 or a
// 5xx that it does not serve the node now.
type StatusError struct {
	Path   naming.Path
	Code   int
	Status string
}

func (e StatusError) Error() string {
	return fmt.Sprintf("unexpected get object file %s status %s", e.Path, e.Status)
}

func fetchFromAPI(cli *client.T, p naming.Path) (b []byte, updated time.Time, err error) {
	var (
		mtime time.Time
		resp  *api.GetInstanceConfigFileResponse
	)
	resp, err = cli.GetInstanceConfigFileWithResponse(context.Background(), api.AliasShortLocalhost, p.Namespace, p.Kind, p.Name)
	if err != nil {
		return
	} else if resp.StatusCode() != http.StatusOK {
		err = StatusError{Path: p, Code: resp.StatusCode(), Status: resp.Status()}
		return
	}
	if mtime, err = time.Parse(time.RFC3339Nano, resp.HTTPResponse.Header.Get(api.HeaderLastModified)); err != nil {
		return
	}
	return resp.Body, mtime, nil
}
