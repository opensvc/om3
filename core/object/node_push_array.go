package object

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/array"
	"github.com/opensvc/om3/v3/core/oc3path"
	"github.com/opensvc/om3/v3/util/httphelper"
)

type (
	// ArrayPush is what came of pushing one array to the collector.
	ArrayPush struct {
		Name string `json:"name"`
		Type string `json:"type"`

		// Result is pushed, skipped, for a driver reporting nothing to
		// the collector, or failed.
		Result string `json:"result"`

		// Sections is the number of sections of the configuration of
		// the array pushed, as its driver reports them.
		Sections int `json:"sections"`

		// Message says why the array was skipped, or why its push
		// failed.
		Message string `json:"message,omitempty"`
	}

	// oc3ArrayBody is what an array pushes: its name, its type, and the
	// sections its driver reports, by name.
	oc3ArrayBody struct {
		Name string         `json:"name"`
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
)

// The results of the push of an array.
const (
	ArrayPushPushed  = "pushed"
	ArrayPushSkipped = "skipped"
	ArrayPushFailed  = "failed"
)

// pushArrayTimeout bounds the post of one array, whose configuration can
// weigh tens of megabytes.
var pushArrayTimeout = 2 * time.Minute

// PushArrays reports the configuration of the arrays of the cluster to the
// collector.
//
// Each array is posted to the array feed of the oc3 feeder, compressed: the
// sections its driver reports, under the names v2 sent them, which the
// collector parses by type.
//
// One array failing does not stop the others: an array that is down or whose
// credentials have expired must not keep the ones that are reachable from
// being reported. What failed is in the result, and in the error.
func (t Node) PushArrays(ctx context.Context, name string) ([]ArrayPush, error) {
	// The name is the section, with or without its "array#" prefix, because
	// both spellings reach here: the scheduler names the section it read the
	// schedule from, an operator usually names the array alone. Node.Array
	// accepts both already.
	name = strings.TrimPrefix(name, "array#")
	items := make([]ArrayItem, 0)
	for _, item := range t.ListArrays() {
		if name != "" && item.Name != name {
			continue
		}
		items = append(items, item)
	}
	if name != "" && len(items) == 0 {
		return nil, fmt.Errorf("no array found matching %s in the node or cluster config", name)
	}
	return t.PushArrayItems(ctx, items)
}

// PushArrayItems reports the configuration of the arrays items to the
// collector, as PushArrays does for the arrays it names.
func (t Node) PushArrayItems(ctx context.Context, items []ArrayItem) ([]ArrayPush, error) {
	oc3, err := t.CollectorFeeder()
	if err != nil {
		return nil, err
	}
	l := make([]ArrayPush, 0)
	var errs error
	for _, item := range items {
		push := ArrayPush{Name: item.Name, Type: item.Type}
		if err := t.pushArray(ctx, oc3, item, &push); err != nil {
			push.Result = ArrayPushFailed
			push.Message = err.Error()
			t.Log().Attr("array", item.Name).Warnf("push array %s: %s", item.Name, err)
			errs = errors.Join(errs, fmt.Errorf("array %s: %w", item.Name, err))
		}
		l = append(l, push)
	}
	return l, errs
}

// pushArray reports one array.
func (t Node) pushArray(ctx context.Context, oc3 *httphelper.T, item ArrayItem, push *ArrayPush) error {
	// The path names the array object, a name alone the one of the system
	// namespace: an array of another namespace is not replaced by a system
	// array of the same name.
	ref := item.Name
	if item.Path != "" {
		ref = item.Path
	}
	drv := t.Array(ref)
	if drv == nil {
		return fmt.Errorf("no array driver found matching type %s", item.Type)
	}
	return t.pushArrayWithDriver(ctx, oc3, drv, item, push)
}

// pushArrayWithDriver reports one array through a driver already resolved.
func (t Node) pushArrayWithDriver(ctx context.Context, oc3 *httphelper.T, drv array.Driver, item ArrayItem, push *ArrayPush) error {
	reporter, ok := drv.(array.Reporter)
	if !ok {
		// Nothing to push is no failure: a push of every array, as the
		// scheduler runs, is not to fail on an array whose driver has
		// no report, as freenas or ceph.
		push.Result = ArrayPushSkipped
		push.Message = fmt.Sprintf("the %s driver reports nothing to the collector", item.Type)
		return nil
	}
	data, err := array.Collect(ctx, reporter)
	if err != nil {
		return err
	}
	body := oc3ArrayBody{Name: item.Name, Type: item.Type, Data: make(map[string]any, len(data.Keys))}
	for i, k := range data.Keys {
		body.Data[k] = data.Values[i]
	}
	if err := t.postArray(ctx, oc3, body); err != nil {
		return err
	}
	push.Result = ArrayPushPushed
	push.Sections = len(data.Keys)
	return nil
}

// postArray posts the configuration of an array to the oc3 array feed,
// compressed.
func (t Node) postArray(ctx context.Context, oc3 *httphelper.T, body oc3ArrayBody) error {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		return fmt.Errorf("encode request body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("compress request body: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, pushArrayTimeout)
	defer cancel()
	method, path := http.MethodPost, oc3path.FeedArray
	req, err := oc3.NewRequestWithContext(ctx, method, path, &buf)
	if err != nil {
		return fmt.Errorf("create collector request %s %s: %w", method, path, err)
	}
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := oc3.Do(req)
	if err != nil {
		return fmt.Errorf("collector %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return CollectorResponseStatusCheck(resp, method, path, []int{http.StatusAccepted})
}
