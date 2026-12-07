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
