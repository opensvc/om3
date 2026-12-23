package commoncmd

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
)

// KeyListOutput is how the keys of datastores are listed, a row per key.
const KeyListOutput = "tab=OBJECT:object,NODE:node,NAME:name,SIZE:size"

// ObjectDataKeys returns the keys of the datastore p matching match, all of
// them when it is empty, as the daemon answers them: it reads them on its
// node when it holds the object, and asks a node holding it otherwise.
func ObjectDataKeys(ctx context.Context, c *client.T, p naming.Path, match string) (api.DataKeyListItems, error) {
	resp, err := c.GetObjectDataKeysWithResponse(ctx, p.Namespace, p.Kind, p.Name, &api.GetObjectDataKeysParams{Filter: ptrOrNil(match)})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, ObjectProblemError(p, "", resp, resp.Body)
	}
	return resp.JSON200.Items, nil
}

// LocalObjectDataKeys returns the keys of the datastore p matching match,
// read from the configuration file of this node, as the daemon of the node
// answers them.
func LocalObjectDataKeys(p naming.Path, match string) (api.DataKeyListItems, error) {
	store, err := object.NewDataStore(p)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	names, err := store.MatchingKeys(match)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	l := make(api.DataKeyListItems, 0, len(names))
	for _, name := range names {
		l = append(l, api.DataKeyListItem{
			Object: p.String(),
			Node:   hostname.Hostname(),
			Name:   name,
			Size:   len(store.Config().GetString(key.New("data", name))),
		})
	}
	return l, nil
}

// ObjectDataKey returns the decoded value of the key name of the datastore
// p, as the daemon answers it, from a node holding the object.
func ObjectDataKey(ctx context.Context, c *client.T, p naming.Path, name string) ([]byte, error) {
	resp, err := c.GetObjectDataKeyWithResponse(ctx, p.Namespace, p.Kind, p.Name, &api.GetObjectDataKeyParams{Name: name})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() == http.StatusOK {
		return resp.Body, nil
	}
	return nil, ObjectProblemError(p, "", resp, resp.Body)
}

// PutObjectDataKey changes the value of the key name of the datastore p to
// the content of the file, through the api, and prints what the write warns
// of.
func PutObjectDataKey(ctx context.Context, c *client.T, p naming.Path, name, file string) error {
	r, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	resp, err := c.PutObjectDataKeyWithBodyWithResponse(ctx, p.Namespace, p.Kind, p.Name, &api.PutObjectDataKeyParams{Name: name}, "application/octet-stream", r)
	if err != nil {
		return err
	}
	if resp.StatusCode() != http.StatusOK {
		return ObjectProblemError(p, "", resp, resp.Body)
	}
	return KeysWarningsOf(p, bytes.NewReader(resp.Body))
}

// InstanceNodes returns the nodes holding an instance of the object p, as
// the daemon knows them, sorted.
func InstanceNodes(ctx context.Context, c *client.T, p naming.Path) ([]string, error) {
	items, err := objectInstances(ctx, c, p)
	if err != nil {
		return nil, err
	}
	nodes := make([]string, 0, len(items))
	for _, item := range items {
		nodes = append(nodes, item.Meta.Node)
	}
	slices.Sort(nodes)
	return nodes, nil
}

// ObjectConfigUpdatedAt returns the most recent modification time of the
// configuration file of the object p, among the nodes holding an instance.
func ObjectConfigUpdatedAt(ctx context.Context, c *client.T, p naming.Path) (time.Time, error) {
	var tm time.Time
	items, err := objectInstances(ctx, c, p)
	if err != nil {
		return tm, err
	}
	for _, item := range items {
		if item.Data.Config != nil && item.Data.Config.UpdatedAt.After(tm) {
			tm = item.Data.Config.UpdatedAt
		}
	}
	if tm.IsZero() {
		return tm, fmt.Errorf("%s: no node says when the configuration was updated", p)
	}
	return tm, nil
}

// objectInstances returns the instances of the object p the daemon knows,
// which is an error when it knows none.
func objectInstances(ctx context.Context, c *client.T, p naming.Path) (api.InstanceItems, error) {
	selector := p.String()
	resp, err := c.GetInstancesWithResponse(ctx, &api.GetInstancesParams{Path: &selector})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, ObjectProblemError(p, "", resp, resp.Body)
	}
	if len(resp.JSON200.Items) == 0 {
		return nil, fmt.Errorf("%s: %w", p, xerrors.InstanceNotFound)
	}
	return resp.JSON200.Items, nil
}

// InstanceConfigValidate returns the alerts of the configuration of the
// object p, validated by node: the checks the drivers make loading the
// resources are the node's.
func InstanceConfigValidate(ctx context.Context, c *client.T, p naming.Path, node string) (api.ConfigAlertItems, error) {
	resp, err := c.GetInstanceConfigValidateWithResponse(ctx, node, p.Namespace, p.Kind, p.Name)
	if err != nil {
		return nil, fmt.Errorf("%s: node %s: %w", p, node, err)
	}
	if resp.JSON200 == nil {
		return nil, ObjectProblemError(p, node, resp, resp.Body)
	}
	return resp.JSON200.Items, nil
}
