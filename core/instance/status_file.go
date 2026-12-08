package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// ErrStatusFileFormat is the error of a status file written in a format of
// another data format level, which a reader takes as corrupted, evaluating
// the status again.
var ErrStatusFileFormat = errors.New("status file of another data format level")

// LoadStatusFile reads the status an instance cached in the file p.
//
// A status written by an agent of data format level 1 names its resources
// "resources": read with the names of this level, it would decode without
// an error and without a resource, an instance seen holding none until its
// next evaluation. Such a file fails with ErrStatusFileFormat.
func LoadStatusFile(p string) (Status, error) {
	var data Status
	b, err := os.ReadFile(p)
	if err != nil {
		return data, err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return data, err
	}
	if _, ok := keys["resources"]; ok {
		return data, fmt.Errorf("%s: %w", p, ErrStatusFileFormat)
	}
	err = json.Unmarshal(b, &data)
	return data, err
}

// LoadLevel1StatusFile reads a status file written by an agent of data
// format level 1, the one LoadStatusFile fails with ErrStatusFileFormat,
// its resources named "resources". The other keys are read by the names
// of this level: a key renamed since, as the hold of a resource, reads
// empty.
//
// It serves a reader needing what the resources of the instance held
// before its status is evaluated again, as the addresses a network setup
// adopts, which can run before the instance monitors rewrite the files.
func LoadLevel1StatusFile(p string) (Status, error) {
	var data Status
	b, err := os.ReadFile(p)
	if err != nil {
		return data, err
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return data, err
	}
	var old struct {
		Resources ResourceStatuses `json:"resources"`
	}
	if err := json.Unmarshal(b, &old); err != nil {
		return data, err
	}
	data.Resources = old.Resources
	return data, nil
}
