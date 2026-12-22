package daemonapi

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
)

// keyWriteLoaded, set by a test, is run once the datastore of a key write
// is loaded, before the write: what writes or removes the configuration
// meanwhile.
var keyWriteLoaded func(naming.Path)

// keyWriteStore returns the datastore of the object p for a write of its
// keys, landing only over the configuration read here, as a write of the
// configuration does (see configBase).
//
// A key write loads the configuration, reads the value from the request
// body, and writes the whole file. A delete of the object landing in
// between removed the file, and the write created it again, the object back
// on this node with the id of the one deleted: the write is now refused with
// ErrConfigChanged, as one over a configuration another write changed.
//
// The instance config the daemon publishes outlives the file for a moment:
// a file gone already is an object not found, not one to create.
//
// ok is false when the request is answered, with err the error of the
// answer.
func keyWriteStore(ctx echo.Context, p naming.Path) (ks object.DataStore, base configBase, ok bool, err error) {
	base, err = readConfigBase(p)
	if err != nil {
		return nil, base, false, JSONProblemf(ctx, http.StatusInternalServerError, "Read config", "%s", err)
	}
	if !base.exists() {
		return nil, base, false, JSONProblemf(ctx, http.StatusNotFound, "Not found", "object not found: %s: its configuration is gone", p)
	}
	ks, err = object.NewDataStore(p)
	switch {
	case errors.Is(err, object.ErrWrongType):
		return nil, base, false, JSONProblemf(ctx, http.StatusBadRequest, "NewDataStore", "%s", err)
	case err != nil:
		return nil, base, false, JSONProblemf(ctx, http.StatusInternalServerError, "NewDataStore", "%s", err)
	}
	ks.Config().SetBase(base.base)
	if keyWriteLoaded != nil {
		keyWriteLoaded(p)
	}
	return ks, base, true, nil
}
