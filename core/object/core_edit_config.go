package object

import (
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/file"
)

func (t *core) RecoverAndEditConfig() error {
	return t.editConfig(file.EditModeRecover, func(dst string) error {
		return xconfig.ValidateReferrer(dst, t.config.Referrer)
	})
}

func (t *core) DiscardAndEditConfig() error {
	return t.editConfig(file.EditModeDiscard, func(dst string) error {
		return xconfig.ValidateReferrer(dst, t.config.Referrer)
	})
}

func (t *core) EditConfig() error {
	return t.editConfig(file.EditModeNormal, func(dst string) error {
		return xconfig.ValidateReferrer(dst, t.config.Referrer)
	})
}

// editConfig has the user edit the configuration, installed once validate
// accepts it, under the lock of the file and only while the file is there.
//
// The edit of an object being deleted or purged is refused, as it starts,
// before the user works for nothing, and again as it is installed, the
// delete asked while the user edited: the changes stay in the edit copy
// until the delete removes it with the configuration.
func (t *core) editConfig(mode file.EditMode, validate func(dst string) error) error {
	if err := t.editGuard(); err != nil {
		return err
	}
	return file.EditInstall(t.ConfigFile(), mode, validate, func(dst, src string) error {
		if err := t.editGuard(); err != nil {
			return err
		}
		return xconfig.InstallEdit(dst, src)
	})
}

func (t *core) editGuard() error {
	if t.volatile {
		return nil
	}
	return BeingDeleted(t.path)
}
