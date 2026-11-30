package resource

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/rawconfig"
)

// ImageGrant is what a node knows of who may use an image of a store: the
// credentials a pull of it was accepted with.
//
// The images of a store are the node's, shared by every object of its
// engine, whoever pulled them. An image a registry gave to some credentials
// only is used as it is by the resources pulling with those, and pulled
// again by any other, with its own: the registry decides. An image pulled
// with the credentials of the node, or loaded by hand, has no grant, and is
// used by every resource.
type ImageGrant struct {
	// Key is the image of a store, a Pull naming no credentials.
	Key Pull `json:"key"`

	// ImageID is the id of the image the grant is for. A grant naming
	// another id than the one of the image in the store is the one of a
	// former image of the reference, and grants nothing.
	ImageID string `json:"image_id"`

	// Creds is the identities of the credentials a pull of the image was
	// accepted with, as Pull.Creds says them.
	Creds []string `json:"creds"`

	// UpdatedAt is when the grant was recorded, by the clock of the node,
	// for humans.
	UpdatedAt time.Time `json:"updated_at"`
}

// imageGrantKey is the key of the grant of the image of pull: the image of
// its store, whatever the credentials.
func imageGrantKey(pull Pull) Pull {
	pull.Creds = ""
	return pull
}

// ImageGrantDir is where the node records the grants of the images of its
// stores.
func ImageGrantDir() string {
	return filepath.Join(rawconfig.NodeVarDir(), "image-grants")
}

func imageGrantFile(pull Pull) string {
	key := imageGrantKey(pull)
	engine := filepath.Base(filepath.Clean("/" + key.Engine))
	return filepath.Join(ImageGrantDir(), engine, key.Hash()+".json")
}

// ReadImageGrant returns the grant of the image of pull recorded on the node,
// and false when none is. A grant file that can not be read, or is not the
// grant of the image, is an error: what it granted is not known.
func ReadImageGrant(pull Pull) (ImageGrant, bool, error) {
	var grant ImageGrant
	b, err := os.ReadFile(imageGrantFile(pull))
	if errors.Is(err, os.ErrNotExist) {
		return grant, false, nil
	} else if err != nil {
		return grant, false, fmt.Errorf("the grant of the image %s: %w", pull.Image, err)
	}
	if err := json.Unmarshal(b, &grant); err != nil {
		return ImageGrant{}, false, fmt.Errorf("the grant of the image %s: %w", pull.Image, err)
	}
	if grant.Key != imageGrantKey(pull) {
		return ImageGrant{}, false, fmt.Errorf("the grant of the image %s is the one of %s", pull.Image, grant.Key.Image)
	}
	return grant, true, nil
}

// ImageGrantsOf returns the identities the image of pull, of the id given, is
// granted to on the node, and nil when every resource may use it, the image
// having no grant. A grant that can not be read is an error, which grants
// the image to no one.
func ImageGrantsOf(pull Pull, id string) ([]string, error) {
	grant, ok, err := ReadImageGrant(pull)
	if err != nil || !ok || grant.ImageID != id || len(grant.Creds) == 0 {
		return nil, err
	}
	return grant.Creds, nil
}

// ImageAllowed says whether a resource pulling with the credentials pull
// names may use the image of its store, of the id given, as it is: the image
// is granted to no one in particular, or to them.
//
// An image whose grant can not be read is no one's: a resource pulls it
// again, with its own credentials, and the pull records the grant anew.
func ImageAllowed(pull Pull, id string) bool {
	creds, err := ImageGrantsOf(pull, id)
	return err == nil && (creds == nil || slices.Contains(creds, pull.Creds))
}

// RecordImagePulled records that a pull of the image of pull, now of the id
// given, was accepted with the credentials pull names.
//
// A pull with the credentials of the node grants the image to every
// resource, as before any grant: the grant is removed. One with the
// credentials of a resource adds them to the grant of the image of that id,
// or starts the grant of a new image.
func RecordImagePulled(pull Pull, id string) error {
	if pull.Creds == "" {
		return removeImageGrant(pull)
	}
	creds := []string{pull.Creds}
	// A grant that can not be read is replaced by the one of this pull.
	if grant, ok, err := ReadImageGrant(pull); err == nil && ok && grant.ImageID == id && len(grant.Creds) > 0 {
		if slices.Contains(grant.Creds, pull.Creds) {
			return nil
		}
		creds = append(slices.Clone(grant.Creds), pull.Creds)
	}
	return RecordImageGrants(pull, id, creds)
}

// RecordImageGrants records the grant of the image of pull, of the id given,
// to the identities given, as a copy from a node brings the grant it holds
// there. No identity grants the image to every resource.
func RecordImageGrants(pull Pull, id string, creds []string) error {
	if len(creds) == 0 {
		return removeImageGrant(pull)
	}
	grant := ImageGrant{
		Key:       imageGrantKey(pull),
		ImageID:   id,
		Creds:     slices.Clone(creds),
		UpdatedAt: time.Now(),
	}
	b, err := json.Marshal(grant)
	if err != nil {
		return err
	}
	return writeFileAtomic(imageGrantFile(pull), b)
}

func removeImageGrant(pull Pull) error {
	err := os.Remove(imageGrantFile(pull))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// writeFileAtomic writes b in path whole, then renames it there: a reader
// never reads half of it.
func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
