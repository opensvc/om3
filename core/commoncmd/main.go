// Package commoncmd provides utilities and shared functionality to facilitate
// operations related to managing remotes objects, nodes, and logs for omcmd
// and oxcmd.
package commoncmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/xmap"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	OptsGlobal struct {
		Color          string
		Output         string
		Sort           string
		ObjectSelector string
		IgnoreNotFound bool
	}

	OptsNodeGlobal struct {
		Color          string
		Output         string
		Sort           string
		NodeSelector   string
		IgnoreNotFound bool
	}
)

func SelectorFromStdin() string {
	var buff strings.Builder
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		b := scanner.Bytes()
		b = bytes.TrimSpace(b)
		if len(b) == 0 {
			continue
		}
		switch b[0] {
		case '#':
			continue
		case ';':
			continue
		}
		b = bytes.TrimSpace(b)
		buff.Write(b)
		buff.Write([]byte(","))
	}
	return buff.String()
}

func MergeSelector(selector string, subsysSelector string, kind string, defaultSelector string) string {
	if kind != "" && kind != naming.KindCcfg.String() {
		selector = KindRelativeSelector(selector, kind, SelectorNamespace)
		subsysSelector = KindRelativeSelector(subsysSelector, kind, SelectorNamespace)
		if SelectorNamespace != "" && selector == "" && subsysSelector == "" && (defaultSelector == "" || defaultSelector == "*/"+kind+"/*") {
			// The namespace alone selects its objects of the kind.
			subsysSelector = SelectorNamespace + naming.Separator + kind + naming.Separator + "*"
		}
	}
	var s string
	switch {
	case selector == "-", subsysSelector == "-":
		return SelectorFromStdin()
	case selector != "":
		s = selector
	case subsysSelector != "":
		s = subsysSelector
	case defaultSelector != "":
		s = defaultSelector
	case kind == naming.KindCcfg.String():
		// The cluster configuration is the one object of its kind: a
		// ccfg command naming none is for it, as "om cluster" is.
		return naming.Cluster.String()
	}
	if p, err := naming.ParsePath(s); err == nil {
		if err == nil {
			if kind == "" {
				return s
			}
			if p.Kind.String() == kind {
				return s
			}
		}
	}
	if (subsysSelector != "") && (kind != "") {
		kindSelector := "*/" + kind + "/*"
		if s == "" {
			s = kindSelector
		} else {
			s += "+" + kindSelector
		}
	}
	return s
}

// ObjectListSelector returns the selector of an object listing, and
// whether the user wrote one: the objects of the kind its -s or its
// namespace select, else every object of the kind, every object of any kind
// for "om any ls". A listing changes nothing, so it selects all its objects
// by default, where an action wants a selector.
func ObjectListSelector(kind, selector string) (string, bool) {
	defaultSelector := "**"
	if kind != "" {
		defaultSelector = fmt.Sprintf("*/%s/*", kind)
	}
	return MergeSelector("", selector, kind, defaultSelector), selector != "" || SelectorNamespace != ""
}

func NodesFromPaths(c *client.T, selector string) ([]string, error) {
	m := make(map[string]any)
	params := api.GetObjectsParams{Path: &selector}
	resp, err := c.GetObjectsWithResponse(context.Background(), &params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("%s", resp.Status())
	}
	for _, item := range resp.JSON200.Items {
		core, err := item.Data.AsObjectCore()
		if err != nil {
			return []string{}, err
		}
		for node := range core.Instances {
			m[node] = nil
		}
	}
	return xmap.Keys(m), nil
}

func AnySingleNode(selector string, c *client.T) (string, error) {
	if selector == "" {
		return "localhost", nil
	}
	nodenames, err := nodeselector.New(selector, nodeselector.WithClient(c)).Expand()
	if err != nil {
		return "", err
	}
	switch len(nodenames) {
	case 0:
		return "", fmt.Errorf("no matching node")
	case 1:
	default:
		return "", fmt.Errorf("more than one matching node: %s", nodenames)
	}
	return nodenames[0], nil
}

// WaitAllInstanceMonitor launches a go routine that waits for all instance monitor
// updated events are received for an object within a given timeout, or ctx.Done() reached.
// The result of the wait is sent to the errC channel: nil if the
// InstanceMonitorUpdated event occurs, or a non-nil error otherwise.
//
// It also filters the ObjectConfigUpdated events to get the expected Instance monitor
// updated events from the instance config scope nodes.
//
// If acquiring the event reader fails, WaitInstanceMonitor returns
// the error immediately and does not send anything to errC.
// WaitObjectKnown watches for the daemon to know p, and sends nil on errC
// once it does: listed, which is how a selection names it, and watched by an
// instance monitor, on any node, which is what an action is asked of.
//
// It is started before the configuration of p is written, so no event is
// missed between the write and the wait. The daemon learns of an object a
// moment after its configuration file is written, and a command run in that
// moment is told the object does not exist.
func WaitObjectKnown(ctx context.Context, c *client.T, p naming.Path, timeout time.Duration, errC chan error) error {
	filters := []string{
		"ObjectStatusUpdated,path=" + p.String(),
		"InstanceMonitorUpdated,path=" + p.String(),
	}
	getEvents := c.NewGetEvents().SetFilters(filters)
	if timeout > 0 {
		getEvents = getEvents.SetDuration(timeout)
	}
	evReader, err := getEvents.GetReader(ctx)
	if err != nil {
		return err
	}
	go func() {
		defer func() { _ = evReader.Close() }()
		var listed, monitored bool
		for !listed || !monitored {
			rawEvent, err := evReader.Read()
			if err != nil {
				if errors.Is(err, io.EOF) {
					err = fmt.Errorf("no more events: %w", err)
				}
				errC <- fmt.Errorf("wait for the daemon to know %s: %w", p, err)
				return
			}
			msgEvent, err := msgbus.EventToMessage(*rawEvent)
			if err != nil {
				errC <- fmt.Errorf("wait for the daemon to know %s: %w", p, err)
				return
			}
			switch msgEvent.(type) {
			case *msgbus.ObjectStatusUpdated:
				listed = true
			case *msgbus.InstanceMonitorUpdated:
				monitored = true
			}
		}
		errC <- nil
	}()
	return nil
}

func WaitAllInstanceMonitor(ctx context.Context, c *client.T, p naming.Path, timeout time.Duration, errC chan error) error {
	waitingAt := time.Now()
	filters := []string{
		"InstanceMonitorUpdated,path=" + p.String(),
		"InstanceConfigUpdated,path=" + p.String(),
	}
	getEvents := c.NewGetEvents().SetFilters(filters)
	if timeout > 0 {
		getEvents = getEvents.SetDuration(timeout)
	}
	evReader, err := getEvents.GetReader(ctx)
	if err != nil {
		return err
	}

	go func() {
		var msgEvent any
		monM := make(map[string]struct{})
		nodeM := make(map[string]struct{})
		for {
			rawEvent, err := evReader.Read()
			if err != nil {
				if errors.Is(err, io.EOF) {
					err = fmt.Errorf("no more events: %w", err)
				}
			} else {
				msgEvent, err = msgbus.EventToMessage(*rawEvent)
			}
			if err != nil {
				elapsed := time.Now().Sub(waitingAt)
				err = fmt.Errorf("wait instance monitor update failed on object %s after %s: %w", p, elapsed, err)
				errC <- err
				break
			}
			switch ev := msgEvent.(type) {
			case *msgbus.InstanceConfigUpdated:
				for _, n := range ev.Value.Scope {
					nodeM[n] = struct{}{}
				}
			case *msgbus.InstanceMonitorUpdated:
				monM[ev.Node] = struct{}{}
			}
			if len(monM) == len(nodeM) {
				errC <- nil
				break
			}
		}
		_ = evReader.Close()
		return
	}()
	return nil
}

// WaitInstanceMonitor launches a go routine that waits for a specific
// instance monitor update event within a given timeout, or ctx.Done() reached.
// The result of the wait is sent to the errC channel: nil if the
// InstanceMonitorUpdated event occurs, or a non-nil error otherwise.
//
// If acquiring the event reader fails, WaitInstanceMonitor returns
// the error immediately and does not send anything to errC.
func WaitInstanceMonitor(ctx context.Context, c *client.T, p naming.Path, timeout time.Duration, errC chan error) error {
	waitingAt := time.Now()
	filters := []string{"InstanceMonitorUpdated,path=" + p.String()}
	getEvents := c.NewGetEvents().SetFilters(filters).SetLimit(1)
	if timeout > 0 {
		getEvents = getEvents.SetDuration(timeout)
	}
	evReader, err := getEvents.GetReader(ctx)
	if err != nil {
		return err
	}

	go func() {
		ev, err := evReader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = fmt.Errorf("no more events: %w", err)
			}
		} else {
			_, err = msgbus.EventToMessage(*ev)
		}
		if err != nil {
			elapsed := time.Now().Sub(waitingAt)
			err = fmt.Errorf("wait instance monitor update failed on object %s after %s: %w", p, elapsed, err)
		}
		errC <- err
		_ = evReader.Close()
		return
	}()
	return nil
}

// WaitInstanceStatusUpdated launches a go routine that waits for a specific
// instance status update event within a given timeout, or ctx.Done() reached.
// The result of the wait is sent to the errC channel: nil if the
// InstanceStatusUpdated event occurs, or a non-nil error otherwise.
//
// If acquiring the event reader fails, WaitInstanceStatusUpdated returns
// the error immediately and does not send anything to errC.
func WaitInstanceStatusUpdated(ctx context.Context, c *client.T, nodename string, p naming.Path, timeout time.Duration, errC chan error) error {
	waitingAt := time.Now()
	filter := fmt.Sprintf("InstanceStatusUpdated,path=%s", p)
	if nodename != "" {
		filter += fmt.Sprintf(",node=%s", nodename)
	}
	getEvents := c.NewGetEvents().SetFilter(filter).SetLimit(1)
	if timeout > 0 {
		getEvents = getEvents.SetDuration(timeout)
	}
	evReader, err := getEvents.GetReader(ctx)
	if err != nil {
		return err
	}

	go func() {
		ev, err := evReader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = fmt.Errorf("no more events: %w", err)
			}
		} else {
			_, err = msgbus.EventToMessage(*ev)
		}
		if err != nil {
			elapsed := time.Now().Sub(waitingAt)
			err = fmt.Errorf("wait instance status update failed on %s@%s after %s: %w", p, nodename, elapsed, err)
		}
		errC <- err
		_ = evReader.Close()
	}()
	return nil
}

// StatusRefreshTimeout is how long a command refreshing the instance
// statuses cluster-wide waits for the nodes to publish them.
const StatusRefreshTimeout = 30 * time.Second

// RefreshInstanceStatusFromClusterStatus asks every node to evaluate again
// the status of its instances the cluster status lists, and returns once
// each node published the status, so the caller reads the fresh ones.
//
// The instances are refreshed in parallel, and the error joins the ones of
// the instances whose status could not be refreshed, a node that did not
// publish it before ctx is done included.
func RefreshInstanceStatusFromClusterStatus(ctx context.Context, clusterStatus clusterdump.Data) error {
	sessionID := api.SessionID(xsession.SessionID().UUID())
	params := &api.PostInstanceActionStatusParams{
		SessionID: &sessionID,
	}
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return err
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs error
	)
	for nodename, node := range clusterStatus.Cluster.Node {
		for ps, inst := range node.Instance {
			if inst.IsZero() {
				continue
			}
			p, err := naming.ParsePath(ps)
			if err != nil {
				mu.Lock()
				errs = errors.Join(errs, err)
				mu.Unlock()
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := refreshInstanceStatus(ctx, c, nodename, p, params); err != nil {
					mu.Lock()
					errs = errors.Join(errs, err)
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	return errs
}

// refreshInstanceStatus asks the node to evaluate again the status of its
// instance of p, and returns once the node published it.
func refreshInstanceStatus(ctx context.Context, c *client.T, nodename string, p naming.Path, params *api.PostInstanceActionStatusParams) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Listen before asking, so the status the node publishes is not missed.
	errC := make(chan error, 1)
	if err := WaitInstanceStatusUpdated(ctx, c, nodename, p, 0, errC); err != nil {
		return fmt.Errorf("%s@%s: wait status refresh: %w", p, nodename, err)
	}
	response, err := c.PostInstanceActionStatusWithResponse(ctx, nodename, p.Namespace, p.Kind, p.Name, params)
	if err != nil {
		return fmt.Errorf("%s@%s: post status refresh: %w", p, nodename, err)
	}
	if response.StatusCode() != http.StatusOK {
		// Add the problem that the daemon answered, when there is one. The
		// http status alone does not say why the refresh failed; the problem
		// does, for example when the node could not reach the peer to relay
		// the request.
		if problem := problemString(response.Body); problem != "" {
			return fmt.Errorf("%s@%s: post status refresh: %s: %s", p, nodename, response.Status(), problem)
		}
		return fmt.Errorf("%s@%s: post status refresh: %s", p, nodename, response.Status())
	}
	return <-errC
}

func InstanceStatusUpdatedWaiter(ctx context.Context, paths naming.Paths) (func(), error) {
	var wg sync.WaitGroup
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return func() {}, err
	}

	for _, path := range paths {
		// errC must be buffered because of early return if an error occurs
		// during PostInstanceActionStatusWithResponse
		errC := make(chan error, 1)

		if err := WaitInstanceStatusUpdated(ctx, c, "", path, 0, errC); err != nil {
			// TODO: accumulate or ignore error ?
		} else {
			wg.Add(1)
			go func(c <-chan error) {
				_ = <-c
				wg.Done()
			}(errC)
		}
	}
	return func() { wg.Wait() }, nil
}

// SetKeywordsFromArgs adds the keywords named as positional arguments to the
// ones the --kw flag named.
//
// Naming a keyword is what these commands are for, so it is the argument, and
// --kw is kept for the scripts written before it was.
func SetKeywordsFromArgs(keywords *[]string, args []string) {
	if keywords == nil {
		panic("SetKeywordsFromArgs call with a nil keywords pointer")
	}
	*keywords = append(*keywords, args...)
}

// SetSectionsFromArgs adds the sections named as positional arguments to the
// ones the --section flag named.
//
// Naming a section is how this command is narrowed, so it is the argument, and
// --section is kept for the scripts written before it was.
func SetSectionsFromArgs(sections *[]string, args []string) {
	if sections == nil {
		panic("SetSectionsFromArgs call with a nil sections pointer")
	}
	*sections = append(*sections, args...)
}

func SetRIDFromArgs(rid *string, args []string, group, defaultRID string) {
	if rid == nil {
		panic("SetRIDFromArgs call with a nil rid pointer")
	} else if len(args) > 0 {
		*rid = parseRIDFromArgs(args, group)
	} else if *rid == "" {
		*rid = defaultRID
	}
}

func parseRIDFromArgs(args []string, group string) string {
	return parseRIDFromArg(strings.Join(args, ","), group)
}

func parseRIDFromArg(s, group string) string {
	if group == "" {
		return s
	}
	var sb strings.Builder
	if !strings.Contains(s, ",") {
		sb.WriteString(group)
		sb.WriteString("#")
		sb.WriteString(s)
		return sb.String()
	}
	elements := strings.Split(s, ",")
	n := len(elements) - 1
	for i, element := range elements {
		if element == "" {
			continue
		}
		sb.WriteString(group)
		sb.WriteString("#")
		sb.WriteString(element)
		if i < n {
			sb.WriteString(",")
		}
	}
	return sb.String()
}

// SelectorNamespace is the namespace the --namespace flag of a kind command
// names, empty when it names none: the namespace of the names a selector of
// the command writes alone, and, with no selector, the one whose objects of
// the kind the command selects.
var SelectorNamespace string

// selectorFilterChars are the characters of a selector element filtering on
// the configuration rather than naming a path, as env=prod.
const selectorFilterChars = "=:><"

// KindRelativeSelector returns the selector s of a command of the kind, its
// elements naming objects of the kind by their name written as their paths:
//
//   - <namespace>//<name>, as test//tb* or *//tb*, is
//     <namespace>/<kind>/<name>, the kind implied;
//   - a name alone, as tb*, is the object of that name of the namespace
//     given, or with none, of the system namespace for a kind the system
//     namespace offers, as a keyword naming one reads it, of any namespace
//     for the others.
//
// An element naming a path, with a /, or a filter is kept as written, so
// are the operators of the expression, the , of a union, the + of an
// intersection and the ! of a negation.
//
// A name alone of a svc is the svc of the root namespace, as om <name>
// reads it: it is written in the namespace given only, never in any
// namespace, so a command acting on a svc named does not act on the svcs of
// that name of the other namespaces.
func KindRelativeSelector(s, kind, namespace string) string {
	if s == "" || s == "-" {
		return s
	}
	keepNames := false
	if namespace == "" {
		switch {
		case kind == naming.KindSvc.String():
			keepNames = true
		case naming.Kind(kind).IsOfferedBySystem():
			namespace = naming.NsSys
		default:
			namespace = "*"
		}
	}
	ors := strings.Split(s, ",")
	for i, or := range ors {
		ands := strings.Split(or, "+")
		for j, element := range ands {
			name := strings.TrimLeft(element, "!")
			negation := element[:len(element)-len(name)]
			if strings.ContainsAny(name, selectorFilterChars) {
				// A filter, its value possibly holding a //, as
				// env=https://x.
				continue
			}
			if ns, n, ok := naming.CutKindRef(name); ok {
				ands[j] = negation + ns + naming.Separator + kind + naming.Separator + n
				continue
			}
			if keepNames || name == "" || strings.Contains(name, naming.Separator) {
				continue
			}
			ands[j] = negation + namespace + naming.Separator + kind + naming.Separator + name
		}
		ors[i] = strings.Join(ands, "+")
	}
	return strings.Join(ors, ",")
}
