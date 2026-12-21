package object

import (
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/file"
)

func (t *core) RecoverAndEditConfig() error {
	return file.EditInstall(t.ConfigFile(), file.EditModeRecover, func(dst string) error {
		return xconfig.ValidateReferrer(dst, t.config.Referrer)
	}, xconfig.InstallEdit)
}

func (t *core) DiscardAndEditConfig() error {
	return file.EditInstall(t.ConfigFile(), file.EditModeDiscard, func(dst string) error {
		return xconfig.ValidateReferrer(dst, t.config.Referrer)
	}, xconfig.InstallEdit)
}

func (t *core) EditConfig() error {
	return file.EditInstall(t.ConfigFile(), file.EditModeNormal, func(dst string) error {
		return xconfig.ValidateReferrer(dst, t.config.Referrer)
	}, xconfig.InstallEdit)
}
