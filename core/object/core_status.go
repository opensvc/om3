package object

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/file"
)

func (t *core) statusFile() string {
	return filepath.Join(t.varDir(), "status.json")
}

func (t *core) MonitorStatus(ctx context.Context) (instance.Status, error) {
	return t.statusEval(ctx)
}

func (t *core) FreshStatus(ctx context.Context) (instance.Status, error) {
	return t.statusEval(ctx)
}

func (t *core) Status(ctx context.Context) (instance.Status, error) {
	var (
		data instance.Status
		err  error
	)
	if t.statusDumpOutdated() {
		return t.statusEval(ctx)
	}
	if data, err = t.statusLoad(); err == nil {
		return data, nil
	}
	// corrupted status.json => eval
	return t.statusEval(ctx)
}

func (t *core) statusEval(ctx context.Context) (instance.Status, error) {
	ctx = actioncontext.WithProps(ctx, actioncontext.Status)
	unlock, err := t.lockStatus(ctx)
	if err != nil {
		return instance.Status{}, err
	}
	defer unlock()
	return t.lockedStatusEval()
}

func (t *core) lockedStatusEval() (data instance.Status, err error) {
	data.UpdatedAt = time.Now()
	data.ConfigCsum = t.configCsum
	data.Avail = status.NotApplicable
	data.Overall = status.NotApplicable
	data.Optional = status.NotApplicable
	data.Running, err = mergedRunningInfoList(t)
	if err != nil {
		return
	}
	err = t.statusDump(data)
	return
}

func (t *core) statusDumpOutdated() bool {
	return t.statusDumpModTime().Before(t.configModTime())
}

func (t *core) configModTime() time.Time {
	p := t.ConfigFile()
	return file.ModTime(p)
}

func (t *core) statusDumpModTime() time.Time {
	p := t.statusFile()
	return file.ModTime(p)
}

func (t *core) statusDump(data instance.Status) error {
	p := t.statusFile()
	tempFile, err := os.CreateTemp(filepath.Dir(p), filepath.Base(p)+".swp.*")
	if err != nil {
		return err
	}
	tempFileName := tempFile.Name()
	enc := json.NewEncoder(tempFile)
	err = enc.Encode(data)
	if err != nil {
		os.Remove(tempFileName)
		return err
	}
	if err := os.Rename(tempFileName, p); err != nil {
		os.Remove(tempFileName)
		return err
	}
	t.log.Tracef("%s dumped", p)
	if err := t.postInstanceStatus(data); err != nil {
		// daemon can be down
		t.log.Tracef("post instance status error: %s", err)
	} else {
		t.log.Tracef("posted instance status")
	}
	return nil
}

func (t *core) postInstanceStatus(data instance.Status) error {
	var (
		instanceStatus api.InstanceStatus
		b              []byte
	)
	buff := bytes.NewBuffer(b)
	if err := json.NewEncoder(buff).Encode(data); err != nil {
		return err
	}
	if err := json.NewDecoder(buff).Decode(&instanceStatus); err != nil {
		return err
	}
	if c, err := client.New(); err != nil {
		return err
	} else {
		resp, err := c.PostInstanceStatusWithResponse(context.Background(), t.path.Namespace, t.path.Kind, t.path.Name, instanceStatus)
		if err != nil {
			return err
		}
		switch resp.StatusCode() {
		case 200:
		case 400:
			return fmt.Errorf("%s", resp.JSON400)
		case 401:
			return fmt.Errorf("%s", resp.JSON401)
		case 403:
			return fmt.Errorf("%s", resp.JSON403)
		case 500:
			return fmt.Errorf("%s", resp.JSON500)
		default:
			return fmt.Errorf("unexpected response: %s", string(resp.Body))
		}
		return nil
	}
}

func (t *core) statusLoad() (instance.Status, error) {
	p := t.statusFile()
	data, err := instance.LoadStatusFile(p)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
	case errors.Is(err, instance.ErrStatusFileFormat):
		t.log.Attr("file", p).Infof("%s: evaluate the status again", err)
	default:
		t.log.Attr("file", p).Errorf("%s", err)
	}
	return data, err
}
