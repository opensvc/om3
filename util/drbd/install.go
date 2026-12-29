package drbd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrConfigRefused is a configuration of a resource drbdadm refuses the
// configuration of the node with.
var ErrConfigRefused = errors.New("the drbd configuration of the node is refused with it")

// InstallConfig makes b the configuration of the resource res, unless drbdadm
// refuses the configuration of the node with it, as when it names a minor or a
// port another resource names for the same node. drbdadm reads the files of all
// the resources at once: kept, such a file would have it fail for each of them.
func InstallConfig(res string, b []byte) error {
	return installConfig(ResConfigFile(res), b, func() error {
		_, err := Dump()
		return err
	})
}

// installConfig writes b in cf, and puts back what it replaces, or removes it,
// when check fails.
func installConfig(cf string, b []byte, check func() error) error {
	previous, err := os.ReadFile(cf)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	isNew := err != nil
	if err := WriteConfigFile(cf, b); err != nil {
		return err
	}
	checkErr := check()
	if checkErr == nil {
		return nil
	}
	err = fmt.Errorf("%s: %w: %w", cf, ErrConfigRefused, checkErr)
	if isNew {
		if removeErr := os.Remove(cf); removeErr != nil {
			return fmt.Errorf("%w: it could not be removed: %w", err, removeErr)
		}
		return err
	}
	if restoreErr := WriteConfigFile(cf, previous); restoreErr != nil {
		return fmt.Errorf("%w: the former configuration could not be put back: %w", err, restoreErr)
	}
	return err
}

// WriteConfigFile replaces the drbd configuration file cf by b, renaming a file
// written aside over it: a write failing leaves the file as it was, never a
// part of b. The file aside, a dot file not named .res, is no configuration
// drbdadm reads.
func WriteConfigFile(cf string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(cf), "."+filepath.Base(cf)+".")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(f.Name(), cf)
}
