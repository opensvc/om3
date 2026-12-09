package catrust

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/opensvc/om3/v3/core/rawconfig"
)

// Marker says this node bootstrapped its ca on a cluster of more than one
// node, and has not yet seen every cluster node say the same ca. It is a
// file, so a daemon restarting before keeps saying its trust new.
type Marker struct {
	// Since is when the ca was bootstrapped: a node not agreeing with
	// every cluster node an hour after raises an issue.
	Since time.Time `json:"since"`
}

// markerFile is where the marker is: not in the certificates directory, a
// tmpfs the daemon mounts at each start.
func markerFile() string {
	return filepath.Join(rawconfig.NodeVarDir(), "ca_bootstrapped")
}

// WriteMarker writes the marker of a ca bootstrapped at since.
func WriteMarker(since time.Time) error {
	b, err := json.Marshal(Marker{Since: since})
	if err != nil {
		return err
	}
	p := markerFile()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("write ca marker: %w", err)
	}
	// written aside then renamed, for a node stopping meanwhile not to
	// leave a marker it can not read
	f, err := os.CreateTemp(filepath.Dir(p), filepath.Base(p)+".*.tmp")
	if err != nil {
		return fmt.Errorf("write ca marker: %w", err)
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err == nil {
		// the rename lasting a power loss as the ca bootstrapped next
		err = syncDir(filepath.Dir(p))
	}
	if err != nil {
		return fmt.Errorf("write ca marker: %w", err)
	}
	return nil
}

// syncDir flushes the entries of the directory p to the disk.
func syncDir(p string) error {
	d, err := os.Open(p)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

// ReadMarker returns the marker, nil when there is none. A marker there
// but unreadable is an error, the caller still taking it as a marker.
func ReadMarker() (*Marker, error) {
	b, err := os.ReadFile(markerFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("read ca marker: %w", err)
	}
	var m Marker
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("read ca marker %s: %w", markerFile(), err)
	}
	return &m, nil
}

// RemoveMarker removes the marker, once every cluster node says the same
// ca.
func RemoveMarker() error {
	err := os.Remove(markerFile())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove ca marker: %w", err)
	}
	return nil
}
