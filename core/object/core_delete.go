package object

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/file"
)

// DeleteSection deletes a resource section from object.
//
// TODO: Fix/verify following doc
// If no resource selector is set, remove all etc, var and log
// file belonging to the object.
//
// If a resource selector is set, only delete the corresponding
// sections in the configuration file.
func (t *core) DeleteSection(ctx context.Context, rids ...string) error {
	ctx = actioncontext.WithProps(ctx, actioncontext.Delete)
	unlock, err := t.lockAction(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return t.config.DeleteSections(rids...)
}

func (t *core) Delete(ctx context.Context) error {
	ctx = actioncontext.WithProps(ctx, actioncontext.Delete)
	unlock, err := t.lockAction(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return t.deleteInstance()
}

func (t *core) deleteInstance() error {
	if err := t.deleteInstanceFiles(); err != nil {
		t.log.Errorf("%s", err)
		return err
	}
	if err := t.deleteInstanceLogs(); err != nil {
		return err
	}
	if err := t.setPurgeCollectorTag(); err != nil {
		t.log.Warnf("%s", err)
		return nil
	}
	return nil
}

func (t *core) deleteInstanceFiles() error {
	patterns := []string{
		filepath.Join(t.logDir(), t.path.Name+".log*"),
		filepath.Join(t.logDir(), t.path.Name+".debug.log*"),
		filepath.Join(t.logDir(), "."+t.path.Name+".log*"),
		filepath.Join(t.logDir(), "."+t.path.Name+".debug.log*"),
		filepath.Join(t.varDir()),
	}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.log.Attr("pattern", pattern).Warnf("expand glob for delete: %s", err)
			continue
		}
		for _, fpath := range matches {
			_ = t.tryDeleteInstanceFile(fpath)
		}
	}
	// An edit left pending would be found by an object made again under
	// the name, as an edit of its configuration.
	if editCopy := file.EditCopy(t.ConfigFile()); file.Exists(editCopy) {
		t.tryDeleteInstanceFile(editCopy)
	}
	return t.deleteConfigFile()
}

// deleteConfigFile removes the configuration file, under the lock its
// writers take: a command that loaded the configuration before the delete
// writes it only while the file is still there, and the removal lands
// before its check or after its write, not between the two, where the write
// would bring the object back.
//
// A file that is not removed fails the delete: the instance is the file,
// which the daemon finds and still serves, and an action reported done
// would have its orchestration find the file as if written back. The other
// removals of a delete are not the instance: the logs and the var directory,
// where the daemon may write while they go, and a pending edit copy are
// removed at best, a warning logged for what stays.
func (t *core) deleteConfigFile() error {
	fpath := t.ConfigFile()
	if file.IsProtected(fpath) {
		return fmt.Errorf("the configuration file %s is not removed: the file is protected", fpath)
	}
	// A link whose target is gone is a file to remove too: tested as the
	// file is, it stayed behind a delete done.
	if _, err := os.Lstat(fpath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := xconfig.RemoveFile(fpath); err != nil {
		return fmt.Errorf("the configuration file %s is not removed: %w", fpath, err)
	}
	t.log.Attr("path", fpath).Infof("removed %s", fpath)
	return nil
}

func (t *core) tryDeleteInstanceFile(fpath string) bool {
	if file.IsProtected(fpath) {
		t.log.Attr("path", fpath).Warnf("block attempt to remove the protected file %s", fpath)
		return false
	}
	// The daemon may write a file in a directory being removed, as the
	// scheduler records the last run of a peer: the removal is tried
	// again on the directory found not empty.
	err := os.RemoveAll(fpath)
	for i := 0; i < 3 && errors.Is(err, syscall.ENOTEMPTY); i++ {
		err = os.RemoveAll(fpath)
	}
	if err != nil {
		t.log.Attr("path", fpath).Warnf("removing %s: %s", fpath, err)
		return false
	}
	t.log.Attr("path", fpath).Infof("removed %s", fpath)
	return true
}

func (t *core) deleteInstanceLogs() error {
	return nil
}

func (t *core) setPurgeCollectorTag() error {
	return nil
}
