package commoncmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/datastore"
	"github.com/opensvc/om3/v3/util/uri"
)

// MakeDataPatch returns the key operation of action on the key name, valued
// value, or one operation per file read from the from location, named after
// the file.
func MakeDataPatch(name string, value, from *string, action api.PatchDataKeyAction) (api.PatchDataKeys, error) {
	data := make(api.PatchDataKeys, 0)
	if value != nil {
		data = append(data, api.PatchDataKey{
			Name:   name,
			String: value,
			Action: action,
		})
		return data, nil
	}
	m, err := ReadKeysFrom(*from)
	if err != nil {
		return data, err
	}
	for path, b := range m {
		k, err := datastore.FileToKey(path, name, *from)
		if err != nil {
			return nil, err
		}
		data = append(data, api.PatchDataKey{
			Name:   k,
			Bytes:  &b,
			Action: action,
		})
	}
	return data, nil
}

// ReadKeysFrom returns the values the from location of a key command holds,
// by the path of each file read, the one value of a location that is no
// directory under the empty path. A deprecated from is warned of, with the
// one to write instead.
func ReadKeysFrom(from string) (map[string][]byte, error) {
	if replacement, ok := uri.DeprecatedFrom(from); ok {
		fmt.Fprintf(os.Stderr, "warning: --from %s is deprecated: use --from %s\n", from, replacement)
	}
	return uri.ReadAllFrom(from)
}

// RunObjectDataPatch applies the key operations of data to the datastores
// the selector names, through the api.
//
// With wait, each answer is held until the configuration the operations
// committed has reached every live node of the object, for no longer than
// duration.
func RunObjectDataPatch(selector string, data api.PatchDataKeys, wait bool, duration time.Duration) error {
	c, ctx, cancel, err := ConfigWaitClient(wait, duration)
	if err != nil {
		return err
	}
	defer cancel()
	paths, err := objectselector.New(selector, objectselector.WithClient(c)).Expand()
	if err != nil {
		return err
	}
	for _, path := range paths {
		if !path.Kind.HoldsKeys() {
			continue
		}
		if err := PatchObjectData(ctx, c, path, data, wait, duration); err != nil {
			return err
		}
	}
	return nil
}

// ObjectDataPatchPeer returns the function a key write of om runs for a
// datastore with no instance on its node: the key operations patch returns
// are applied through the api, by a node holding the object. The operations
// are made once, whatever the number of datastores: their values may be read
// from the standard input.
func ObjectDataPatchPeer(patch func() (api.PatchDataKeys, error)) func(context.Context, *client.T, naming.Path) (any, error) {
	var (
		once sync.Once
		data api.PatchDataKeys
		err  error
	)
	return func(ctx context.Context, c *client.T, p naming.Path) (any, error) {
		once.Do(func() {
			data, err = patch()
		})
		if err != nil {
			return nil, err
		}
		return nil, PatchObjectData(ctx, c, p, data, false, 0)
	}
}

// PatchObjectData applies the key operations of data to the datastore p,
// through the api, waiting for the configuration to reach every live node of
// the object when wait is set.
func PatchObjectData(ctx context.Context, c *client.T, p naming.Path, data api.PatchDataKeys, wait bool, duration time.Duration) error {
	params := api.PatchObjectDataParams{}
	if wait {
		s := duration.String()
		params.Wait = &s
	}
	resp, err := c.PatchObjectDataWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params, data)
	if err != nil {
		return err
	}
	if resp.JSON200 == nil {
		return ObjectProblemError(p, "", resp, resp.Body)
	}
	PrintKeysWarnings(p, resp.JSON200.Warnings)
	return nil
}

// PrintKeysWarnings prints what a key write warns of, the keys written: the
// services whose install of the keys failed.
func PrintKeysWarnings(p naming.Path, warnings *[]string) {
	if warnings == nil {
		return
	}
	for _, w := range *warnings {
		fmt.Fprintf(os.Stderr, "%s: warning: install failed in %s\n", p, w)
	}
}

// KeysWarningsOf prints the warnings of the answer body of a key write, a
// Committed, and says whether it is one.
func KeysWarningsOf(p naming.Path, body io.Reader) error {
	var answer api.Committed
	if err := json.NewDecoder(body).Decode(&answer); err != nil {
		return fmt.Errorf("%s: decode the answer: %w", p, err)
	}
	PrintKeysWarnings(p, answer.Warnings)
	return nil
}

// PrintLocalKeysWarnings prints the warnings of a key write made without the
// daemon, and returns its error, nil when the keys were written.
func PrintLocalKeysWarnings(p naming.Path, err error) error {
	warnings, err := object.ConsumersInstallWarnings(err)
	if err != nil {
		return err
	}
	PrintKeysWarnings(p, &warnings)
	return nil
}
