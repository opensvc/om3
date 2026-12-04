package object

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/oc3path"
	"github.com/opensvc/om3/v3/core/sanswitch"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	// SwitchPush is what came of pushing one SAN switch to the collector.
	SwitchPush struct {
		Name string `json:"name"`
		Type string `json:"type"`

		// Result is pushed or failed.
		Result string `json:"result"`

		// Commands is the number of switch commands whose output was
		// pushed.
		Commands int `json:"commands"`

		// Message says why the push failed.
		Message string `json:"message,omitempty"`
	}

	// SwitchItem is a switch of the node: a switch#<name> section of the
	// node or cluster configuration, or a switch object.
	SwitchItem struct {
		Name string `json:"name"`
		Type string `json:"type"`

		// Path is the switch object, empty for a switch of the node or
		// cluster configuration.
		Path string `json:"path,omitempty"`
	}

	oc3SANSwitchBody struct {
		Name string            `json:"name"`
		Type string            `json:"type"`
		Data map[string]string `json:"data"`
	}
)

// The results of the push of a switch.
const (
	SwitchPushPushed = "pushed"
	SwitchPushFailed = "failed"
)

// pushSwitchTimeout bounds the post of one switch, whose zoning can weigh
// megabytes.
var pushSwitchTimeout = 30 * time.Second

// switchObjectPaths returns the switch objects of the system namespace
// installed on the node. It is replaced by the tests.
var switchObjectPaths = func() naming.Paths {
	return installedSystemObjects(naming.KindSwitch)
}

// switchObjectConfig returns the switch object a name or a path names, and
// its configuration: a name alone is system/switch/<name>, false when that
// object does not exist, the switch#<name> section of the node or cluster
// configuration then naming the switch. A switch is an object of the system
// namespace alone.
func switchObjectConfig(ref string) (naming.Path, *xconfig.T, bool) {
	ref = strings.TrimPrefix(ref, "switch#")
	p, err := naming.ParseRef(ref, naming.KindSwitch, naming.NsSys)
	if err != nil || p.Namespace != naming.NsSys || !p.Exists() {
		return p, nil, false
	}
	o, err := NewSwitch(p, WithVolatile(true))
	if err != nil {
		return p, nil, false
	}
	return p, o.Config(), true
}

// ListSwitches returns the switches of the node: the switch#<name> sections
// of the node and cluster configuration, in their order, a switch object of
// the system namespace replacing the section of its name, then the other
// switch objects by name.
func (t *Node) ListSwitches() []SwitchItem {
	objects := make(map[string]SwitchItem)
	paths := switchObjectPaths()
	for _, p := range paths {
		item := SwitchItem{Name: p.Name, Path: p.String()}
		if o, err := NewSwitch(p, WithVolatile(true)); err == nil {
			item.Type = o.Config().GetString(key.New("DEFAULT", "type"))
		}
		objects[p.Name] = item
	}
	l := make([]SwitchItem, 0)
	for _, s := range t.MergedConfig().SectionStrings() {
		name, ok := strings.CutPrefix(s, "switch#")
		if !ok {
			continue
		}
		if item, ok := objects[name]; ok {
			l = append(l, item)
			delete(objects, name)
			continue
		}
		l = append(l, SwitchItem{
			Name: name,
			Type: t.MergedConfig().Get(key.New(s, "type")),
		})
	}
	for _, p := range paths {
		if item, ok := objects[p.Name]; ok {
			l = append(l, item)
		}
	}
	return l
}

// Switch returns the driver of the switch a name or a path names, nil when
// none does or no driver serves its type: the switch object of the system
// namespace a name alone names, or else the switch#<name> section of the
// node or cluster configuration. The name of a section may carry its
// "switch#" prefix.
func (t *Node) Switch(name string) sanswitch.Driver {
	if p, cfg, ok := switchObjectConfig(name); ok {
		drv := sanswitch.GetDriver(cfg.GetString(key.New("DEFAULT", "type")))
		if drv == nil {
			return nil
		}
		drv.SetObject(p, cfg)
		return drv
	}
	if !strings.HasPrefix(name, "switch#") {
		name = "switch#" + name
	}
	switchType := t.MergedConfig().Get(key.New(name, "type"))
	if switchType == "" {
		return nil
	}
	drv := sanswitch.GetDriver(switchType)
	if drv == nil {
		return nil
	}
	drv.SetName(name)
	drv.SetConfig(t.MergedConfig())
	return drv
}

// PushSwitches inventories the SAN switches of the node, all of them or the
// one named, and reports their configuration to the collector, as
// PushSwitchItems does.
func (t Node) PushSwitches(ctx context.Context, name string) ([]SwitchPush, error) {
	// The name is the section, with or without its "switch#" prefix,
	// both spellings reaching here.
	name = strings.TrimPrefix(name, "switch#")
	items := make([]SwitchItem, 0)
	for _, item := range t.ListSwitches() {
		if name != "" && item.Name != name {
			continue
		}
		items = append(items, item)
	}
	if name != "" && len(items) == 0 {
		return nil, fmt.Errorf("no switch found matching %s in the node or cluster config", name)
	}
	return t.PushSwitchItems(ctx, items)
}

// PushSwitchItems inventories the SAN switches items and reports their
// configuration to the switch feed of the oc3 feeder.
//
// One switch failing does not stop the others: a switch out of reach must
// not keep the reachable ones from being reported. What failed is in the
// result, and in the error.
func (t Node) PushSwitchItems(ctx context.Context, items []SwitchItem) ([]SwitchPush, error) {
	l := make([]SwitchPush, 0)
	var errs error
	for _, item := range items {
		push := SwitchPush{Name: item.Name, Type: item.Type}
		if err := t.pushSwitch(ctx, item, &push); err != nil {
			push.Result = SwitchPushFailed
			push.Message = err.Error()
			t.Log().Attr("switch", item.Name).Warnf("push switch %s: %s", item.Name, err)
			errs = errors.Join(errs, fmt.Errorf("switch %s: %w", item.Name, err))
		}
		l = append(l, push)
	}
	return l, errs
}

func (t Node) pushSwitch(ctx context.Context, item SwitchItem, push *SwitchPush) error {
	drv := t.Switch(item.Name)
	if drv == nil {
		return fmt.Errorf("no switch driver found matching type %s", item.Type)
	}
	data, err := drv.Report(ctx)
	if err != nil {
		return err
	}
	push.Commands = len(data)
	if err := t.postSANSwitch(ctx, drv.ReportName(), item.Type, data); err != nil {
		return err
	}
	push.Result = SwitchPushPushed
	return nil
}

// postSANSwitch posts the switch report to the oc3 switch feed.
func (t Node) postSANSwitch(ctx context.Context, name, switchType string, data map[string]string) error {
	oc3, err := t.CollectorFeeder()
	if err != nil {
		return err
	}
	b, err := json.Marshal(oc3SANSwitchBody{Name: name, Type: switchType, Data: data})
	if err != nil {
		return fmt.Errorf("encode request body: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, pushSwitchTimeout)
	defer cancel()
	method, path := http.MethodPost, oc3path.FeedSANSwitch
	req, err := oc3.NewRequestWithContext(ctx, method, path, bytes.NewBuffer(b))
	if err != nil {
		return fmt.Errorf("create collector request %s %s: %w", method, path, err)
	}
	resp, err := oc3.Do(req)
	if err != nil {
		return fmt.Errorf("collector %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return CollectorResponseStatusCheck(resp, method, path, []int{http.StatusAccepted})
}
