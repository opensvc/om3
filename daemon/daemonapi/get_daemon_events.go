package daemonapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/event/sseevent"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/flatten"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	Filter struct {
		Kind   any
		Labels []pubsub.Label

		// DataFilters is a slice of DataFilter used to define filtering data conditions
		// based on key, value, and operator.
		DataFilters DataFilters
	}

	// DataFilter represents a filtering data condition based on a key, value,
	// and an operator.
	DataFilter struct {
		Key   string
		Value string
		Op    string
	}

	// DataFilters is a slice of DataFilter used to define a collection of filtering data conditions.
	DataFilters []DataFilter

	kinder interface {
		Kind() string
	}
)

// replaySnapshotTimeout bounds the wait for the cluster data an events stream
// replays: past it, the stream replays the current cluster data, as before
// the replay waited for the daemondata manager to catch up.
const replaySnapshotTimeout = 5 * time.Second

// GetDaemonEvents feeds node daemon event publications in rss format.
func (a *DaemonAPI) GetDaemonEvents(ctx echo.Context, nodename string, params api.GetDaemonEventsParams) error {
	nodename = a.parseNodename(nodename)
	if nodename == a.localhost {
		return a.getLocalDaemonEvents(ctx, params)
	} else if !clusternode.Has(nodename) {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid nodename", "field 'nodename' with value '%s' is not a cluster node", nodename)
	} else {
		return a.getPeerDaemonEvents(ctx, nodename, params)
	}
}

func (a *DaemonAPI) getPeerDaemonEvents(ctx echo.Context, nodename string, params api.GetDaemonEventsParams) error {
	var (
		handlerName   = "getPeerDaemonEvents"
		limit         uint64
		eventCount    uint64
		clientOptions []funcopt.O
	)
	log := LogHandler(ctx, handlerName)
	evCtx := ctx.Request().Context()
	request := ctx.Request()
	if params.Duration != nil {
		if v, err := converters.Duration.Convert(*params.Duration); err != nil {
			log.Infof("invalid parameter: field 'duration' with value '%s' validation error: %s", *params.Duration, err)
			return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameter", "field 'duration' with value '%s' validation error: %s", *params.Duration, err)
		} else if timeout := *v.(*time.Duration); timeout > 0 {
			var cancel context.CancelFunc
			evCtx, cancel = context.WithTimeout(evCtx, timeout)
			defer cancel()
			clientOptions = append(clientOptions, client.WithTimeout(timeout))
		} else {
			clientOptions = append(clientOptions, client.WithTimeout(0))
		}
	}
	if params.Limit != nil {
		limit = uint64(*params.Limit)
	}
	c, err := a.newProxyClient(ctx, nodename, clientOptions...)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
	}

	resp, err := c.GetDaemonEvents(evCtx, nodename, &params)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
	} else if resp.StatusCode != http.StatusOK {
		return JSONProblemf(ctx, resp.StatusCode, "Request peer", "%s: %s", nodename, err)
	}
	w := ctx.Response()
	if request.Header.Get("accept") == "text/event-stream" {
		setStreamHeaders(w)
	}
	// The events are the peer's: a client keeping the cluster data they
	// carry needs the node serving them, as the peer tells it.
	servedBy := resp.Header.Get(api.HeaderServedBy)
	if servedBy == "" {
		servedBy = nodename
	}
	w.Header().Set(api.HeaderServedBy, servedBy)
	// The peer tells whether it ends its replay with a ReplayDone event,
	// which is forwarded as the other events.
	if v := resp.Header.Get(api.HeaderReplayDone); v != "" {
		w.Header().Set(api.HeaderReplayDone, v)
	}

	w.WriteHeader(http.StatusOK)

	evWriter := newEventsWriter(w)
	// don't wait first event to flush response
	if err := evWriter.Flush(); err != nil {
		logEventWrite(log, err)
		return nil
	}

	evReader := sseevent.NewReadCloser(resp.Body)
	defer func() {
		if err := evReader.Close(); err != nil {
			log.Errorf("event reader close: %s", err)
		}
	}()
	for {
		ev, err := evReader.Read()
		if err != nil {
			log.Tracef("event read: %s", err)
			return nil
		} else if ev == nil {
			return nil
		}
		eventCount++
		if err := evWriter.Write(ev); err != nil {
			logEventWrite(log, err)
			return nil
		}
		if limit > 0 && eventCount >= limit {
			log.Tracef("reach event count limit")
			return nil
		}
	}
}

// getLocalDaemonEvents handles requests to retrieve daemon events based on specified filters and parameters.
// It supports real-time streaming through Server-Sent Events (SSE) and applies filters such as kind, labels, selectors, and data filters.
func (a *DaemonAPI) getLocalDaemonEvents(ctx echo.Context, params api.GetDaemonEventsParams) error {
	if v, err := assertRole(ctx, rbac.RoleGuest, rbac.RoleOperator, rbac.RoleAdmin, rbac.RoleRoot, rbac.RoleJoin, rbac.RoleLeave); !v {
		return err
	}
	var (
		handlerName = "GetDaemonEvents"
		limit       uint64
		eventCount  uint64
		err         error

		// hasSelector is true when param.Selector is defined and not ""
		hasSelector bool

		// pathL list of all cluster object paths
		pathL naming.Paths

		// pathM all cluster object paths
		pathM naming.M

		// selector is used to expand param.Selector vs pathL
		selector *objectselector.Selection

		// pathSelected is a map of currently selected object paths
		pathSelected naming.M

		// requestedFilterByFilterIdentifier is a map indexed on requested
		// filter identifiers.
		// It is used to differentiate the requested filters from extra filters
		// added for object selection but not for response event stream.
		requestedFilterByFilterIdentifier = make(map[string]any)

		// dataFiltersByKind is a map of DataFilters indexed on event kind.
		dataFiltersByKind = make(map[string]DataFilters)

		evCtx  = ctx.Request().Context()
		cancel context.CancelFunc
	)
	hasRoot := grantsFromContext(ctx).HasRole(rbac.RoleRoot)
	userGrants := grantsFromContext(ctx)

	log := LogHandler(ctx, handlerName)
	log.Tracef("starting")
	defer log.Tracef("done")

	getSelectedMap := func() (naming.M, error) {
		selected, err := selector.Expand()
		if errors.Is(err, xerrors.ObjectNotFound) {
			// A selector naming an object not there yet selects
			// none: learnPath selects it once created, rather
			// than the stream failing.
			return naming.M{}, nil
		} else if err != nil {
			return nil, err
		}
		return selected.StrMap(), nil
	}

	// needForwardEvent returns true when event needs to be forwarded to
	// response event stream because it matches one of param.Filters
	needForwardEvent := func(kind string, m pubsub.Messager) bool {
		labels := m.GetLabels()
		for _, k := range labels.Keys() {
			// need verify both kind:label and nil:label
			for _, s := range []string{kind + ":" + k, kind + ":" + k} {
				if _, ok := requestedFilterByFilterIdentifier[s]; ok {
					return true
				}
			}
		}
		return false
	}

	// allowedOn says whether the user is a guest of a namespace, the
	// verdict of each namespace kept for the stream.
	allowedOn := guestOn(userGrants)

	// isAllowed returns false if a message is about a namespace that
	// doesn't match any of the user's guest grant.
	seesNetworks := seesNetworkSetup(userGrants)
	// A role on no namespace in particular reads the instances of every
	// namespace, as in the cluster status, and so do the join and leave
	// tokens of a node.
	seesAllInstances := userGrants.HasRoleOn("", rbac.RoleRoot, rbac.RoleAdmin, rbac.RoleOperator, rbac.RoleGuest, rbac.RoleJoin, rbac.RoleLeave)
	isAllowed := func(msg pubsub.Messager) bool {
		if hasRoot {
			return true
		}
		if !seesNetworks && isNetworkSetupEvent(msg) {
			return false
		}
		if isNodeExecEvent(msg) {
			return false
		}
		return isEventAllowedOn(allowedOn, msg)
	}

	// learnPath adds the object path p to the paths the selector expands
	// against, and to the selection when the selector selects it.
	//
	// The selection is first computed from the object statuses known when
	// the stream starts, and grown by the ObjectCreated events received
	// after. An object announced before the stream started, but with no
	// status yet, as while the daemon discovers the objects after a
	// restart, is in neither: so the path of any event not known yet is
	// learnt, instead of dropping the events of that object for the life of
	// the stream.
	learnPath := func(p naming.Path) error {
		s := p.String()
		if pathM.Has(s) {
			return nil
		}
		pathL = pathL.Merge([]naming.Path{p})
		pathM[s] = nil
		selector.SetPaths(pathL)
		selected, err := getSelectedMap()
		if err != nil {
			return err
		}
		if selected.Has(s) {
			log.Tracef("add object %s to selection", s)
			pathSelected[s] = nil
		}
		return nil
	}

	// isSelected returns true when msg has path label that is selected or
	// doesn't have a path label.
	isSelected := func(msg pubsub.Messager) bool {
		labels := msg.GetLabels()
		if s, ok := labels["path"]; ok {
			if !pathM.Has(s) {
				if p, err := naming.ParsePath(s); err == nil {
					if err := learnPath(p); err != nil {
						log.Warnf("can't add object %s to selection: %s", s, err)
					}
				}
			}
			if pathSelected.Has(s) {
				// path label is selected
				return true
			}
			// path label is not selected
			return false
		}
		// no path label
		return true
	}

	if params.Selector != nil && *params.Selector != "" {
		hasSelector = true
	}
	if params.Limit != nil {
		limit = uint64(*params.Limit)
	}
	if params.Duration != nil {
		if v, err := converters.Duration.Convert(*params.Duration); err != nil {
			log.Infof("invalid parameter: field 'duration' with value '%s' validation error: %s", *params.Duration, err)
			return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameter", "field 'duration' with value '%s' validation error: %s", *params.Duration, err)
		} else if timeout := *v.(*time.Duration); timeout > 0 {
			evCtx, cancel = context.WithTimeout(evCtx, timeout)
			defer cancel()
		}
	}

	filters, err := parseFilters(params)
	if err != nil {
		log.Infof("invalid parameter: field 'filter' with value '%s' validation error: %s", *params.Filter, err)
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameter", "field 'filter' with value '%s' validation error: %s", *params.Filter, err)
	}

	r := ctx.Request()
	w := ctx.Response()
	if r.Header.Get("accept") == "text/event-stream" {
		setStreamHeaders(w)
	}

	name := fmt.Sprintf("api.get_daemon_event from %s %s", ctx.Request().RemoteAddr, ctx.Get("uuid"))
	if params.Filter != nil && len(*params.Filter) > 0 {
		name += " filters: [" + strings.Join(*params.Filter, " ") + "]"
	}

	a.announceSub(name)
	defer a.announceUnsub(name)

	sub := a.Bus.Sub(name, pubsub.Timeout(time.Second), a.SubQS)

	var subFilters pubsub.Filters
	for _, filter := range filters {
		if filter.Kind == nil {
			log.Tracef("filtering %v %v", filter.Kind, filter.Labels)
			requestedFilterByFilterIdentifier[pubsub.FilterFmt("", filter.Labels...)] = nil
		} else if kind, ok := filter.Kind.(event.Kinder); ok {
			requestedFilterByFilterIdentifier[pubsub.FilterFmt(kind.Kind(), filter.Labels...)] = nil

			if len(filter.DataFilters) > 0 {
				log.Tracef("filtering %s label:%v data:%v", kind.Kind(), filter.Labels, filter.DataFilters)
				dataFiltersByKind[kind.Kind()] = filter.DataFilters
			} else {
				log.Tracef("filtering %s label:%v", kind.Kind(), filter.Labels)
				log.Tracef("filtering %s %v", kind.Kind(), filter.Labels)
			}
		} else {
			log.Warnf("skip filtering of %s %v", reflect.TypeOf(filter.Kind), filter.Labels)
			continue
		}
		subFilters.Add(filter.Kind, filter.Labels...)
	}
	if hasSelector && len(requestedFilterByFilterIdentifier) == 0 {
		// no filters => all events must be forwarded, add ObjectCreated &
		// ObjectDeleted to requestedFilterByFilterIdentifier to simulate client has asked for them
		requestedFilterByFilterIdentifier["ObjectCreated:"] = nil
		requestedFilterByFilterIdentifier["ObjectDeleted:{node="+a.localhost+"}"] = nil
	}

	if hasSelector {
		// when request filters don't match ObjectCreated or
		// ObjectDeleted,node=<localhost>. We create "hidden" filter for them.
		// "hidden" because such messages don't require to be forwarded
		// to response event stream.
		createdMsg := &msgbus.ObjectCreated{}
		createdMsg.AddLabels(a.LabelLocalhost)
		if !needForwardEvent("ObjectCreated", createdMsg) {
			log.Tracef("add hidden filtering: ObjectCreated")
			subFilters.Add(&msgbus.ObjectCreated{})
		}
		deleteMsg := &msgbus.ObjectDeleted{}
		deleteMsg.AddLabels(a.LabelLocalhost)
		if !needForwardEvent("ObjectDeleted", deleteMsg) {
			log.Tracef("add hidden filtering: ObjectDeleted,node=%s", a.localhost)
			subFilters.Add(&msgbus.ObjectDeleted{}, a.LabelLocalhost)
		}
	}
	// One operation of the bus for all the filters a client asks for.
	sub.AddFilters(subFilters)
	sub.Start()
	defer func() {
		if err := sub.Stop(); err != nil {
			log.Tracef("sub.Stop: %s", err)
		}
	}()
	if hasSelector {
		pathL = object.StatusData.GetPaths()
		pathM = pathL.StrMap()
		selector = objectselector.New(
			*params.Selector,
			objectselector.WithPaths(pathL),
			objectselector.WithLocal(true),
			objectselector.WithConfigFilterDisabled(),
		)
		if err := selector.CheckFilters(); err != nil {
			return JSONProblemf(ctx, http.StatusBadRequest,
				"Invalid filters", "%s", err)
		}
		if selected, err := getSelectedMap(); err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError,
				"get object paths", "from selector %s: %s",
				*params.Selector, err)
		} else {
			pathSelected = selected
		}
	}
	// defines replay from the primary replay option, fallback to the deprecated
	// cache value if any.
	var replay bool
	if params.Replay != nil && *params.Replay {
		replay = true
	} else if params.Cache != nil && *params.Cache {
		replay = true
	}
	// replayDone sends a ReplayDone event once the replay is written, which
	// the response header tells the client before.
	replayDone := replay && params.ReplayDone != nil && *params.ReplayDone

	w.Header().Add(api.HeaderServedBy, a.localhost)
	if replayDone {
		w.Header().Set(api.HeaderReplayDone, "true")
	}
	w.WriteHeader(http.StatusOK)

	evWriter := newEventsWriter(w)
	// don't wait first event to flush response
	if err := evWriter.Flush(); err != nil {
		logEventWrite(log, err)
		return nil
	}

	doEvent := func(i any) error {
		kind, data, ok := evWriter.Encode(i, eventCount)
		if !ok {
			// not an event
			return nil
		}
		if dataFilter, ok := dataFiltersByKind[kind]; ok {
			v := make(map[string]any)
			if err := json.Unmarshal(data, &v); err != nil {
				return err
			}
			if !dataFilter.match(v) {
				return nil
			}
		}
		eventCount++
		if err := evWriter.WriteEncoded(); err != nil {
			logEventWrite(log, err)
			return err
		}
		return nil
	}

	if replay {
		replayStart := eventCount
		// Taken once the daemondata manager processed what was published
		// before the subscription started: a message published then, but
		// not processed yet, would be in neither the replay nor the
		// subscription.
		snapshot, ok := a.Daemondata.ClusterDataAfterPublished(a.Bus, replaySnapshotTimeout)
		if !ok {
			log.Warnf("the cluster data manager did not answer within %s, replay its current cluster data", replaySnapshotTimeout)
			snapshot = a.Daemondata.ClusterData()
		}
		data := msgbus.NewClusterData(snapshot)
		if len(filters) == 0 {
			// Filters are not specified => all events are filtered,
			// So automatically use all extractable events.
			filters = make([]Filter, 0, len(msgbus.ExtractableEvents))
			for _, kind := range msgbus.ExtractableEvents {
				filters = append(filters, Filter{Kind: kind})
			}
		}
		for _, filter := range filters {
			labels := pubsub.Labels{}
			for _, lab := range filter.Labels {
				labels[lab[0]] = lab[1]
			}
			anyL, err := data.ExtractEvents(filter.Kind, labels)
			if err != nil {
				return fmt.Errorf("get cached data: %w", err)
			}
			for _, anyE := range anyL {
				if msg, ok := anyE.(pubsub.Messager); ok {
					if !isAllowed(msg) {
						continue
					}
					if hasSelector && !isSelected(msg) {
						continue
					}
				} else {
					// unexpected event type, skip it
					continue
				}
				anyE = redactNodeData(anyE, seesNetworks, seesAllInstances, allowedOn)
				if err := doEvent(anyE); err != nil {
					log.Tracef("do event failed on %v: %s", anyE, err)
					return nil
				}
				if limit > 0 && eventCount >= limit {
					log.Tracef("reach event count limit")
					return nil
				}
			}
		}
		if replayDone {
			// Written as an event of the stream, after the replayed
			// ones: a client applying the events in order knows its
			// cluster dataset is complete when it reads it. It is not
			// filtered, nor selected: an empty replay ends with it too.
			b, _ := json.Marshal(event.ReplayDone{Count: eventCount - replayStart})
			ev := &event.Event{Kind: event.KindReplayDone, ID: eventCount, At: time.Now(), Data: b}
			eventCount++
			if err := evWriter.Write(ev); err != nil {
				logEventWrite(log, err)
				return nil
			}
			if limit > 0 && eventCount >= limit {
				log.Tracef("reach event count limit")
				return nil
			}
		}
	}

	for {
		select {
		case <-evCtx.Done():
			return nil
		case i, ok := <-sub.C:
			if !ok {
				// The bus stopped the subscription, its events not
				// read within its timeout: the stream ends, for the
				// client to reconnect and read the dataset again,
				// rather than going on without the events lost.
				log.Infof("end the stream: its client did not read the events in time")
				return nil
			}
			if _, ok := i.(*msgbus.ClusterDataSnapshotRequest); ok {
				// a request of an events stream to the daemondata manager,
				// not an event
				continue
			}
			if ev, ok := i.(pubsub.Messager); ok {
				if !isAllowed(ev) {
					continue
				}
			}
			if hasSelector {
				switch ev := i.(type) {
				case *msgbus.ObjectCreated:
					if err := learnPath(ev.Path); err != nil {
						log.Errorf("can't filter on object created")
						return err
					}
					if !needForwardEvent("ObjectCreated", ev) {
						// not required on response stream
						continue
					}
					if !isSelected(ev) {
						// message is not for selected path
						continue
					}
					// message will be forwarded
				case *msgbus.ObjectDeleted:
					notAnymoreSelected := false
					if ev.GetLabels()["node"] == a.localhost {
						s := ev.Path.String()
						if pathSelected.Has(s) {
							notAnymoreSelected = true
							log.Tracef("remove deleted object %s from selection", s)
							delete(pathSelected, s)
						}
						if _, ok := pathM[s]; ok {
							delete(pathM, s)
							// TODO implement naming.Paths.Drop(p naming.Path)
							newPathL := make(naming.Paths, 0)
							for _, p := range pathL {
								if p.Equal(ev.Path) {
									continue
								}
								newPathL = append(newPathL, p)
							}
							pathL = newPathL
						}
					}
					if !needForwardEvent("ObjectDeleted", ev) {
						// not required on response stream
						continue
					}
					if notAnymoreSelected {
						// message from a previously selected path, that will
						// be now discarted, we have to send this last message
					} else if !isSelected(ev) {
						// message is not for selected path
						continue
					}
					// message will be forwarded
				case pubsub.Messager:
					if !isSelected(ev) {
						// message is not for selected path
						continue
					}
					// message will be forwarded
				}
			}

			i = redactNodeData(i, seesNetworks, seesAllInstances, allowedOn)
			if err := doEvent(i); err != nil {
				log.Warnf("doEvent error for %v: %s", i, err)
				return nil
			}
			if limit > 0 && eventCount >= limit {
				log.Tracef("reach event count limit")
				return nil
			}
		}
	}
}

// isEventAllowedForGuest returns false if msg is about a namespace that
// doesn't match any of grants guest grant.
//
// The namespace is read from the namespace label, else from the path label:
// the events replayed from the cluster data, as the instance status and
// config ones, carry a path label and no namespace label. A message with
// neither, or with the empty path of the node configuration, is not about a
// namespace.
func isEventAllowedForGuest(grants rbac.Grants, msg pubsub.Messager) bool {
	return isEventAllowedOn(func(namespace string) bool {
		return hasRoleGuestOn(grants, namespace)
	}, msg)
}

// isNetworkSetupEvent says msg tells how a network is set up on a node, the
// addresses the nodes reach each other at included, which the root and
// inspector grants read only. It carries no namespace, and would reach every
// guest else.
func isNetworkSetupEvent(msg pubsub.Messager) bool {
	switch msg.(type) {
	case *msgbus.NodeNetworkStatusUpdated, *msgbus.NodeNetworkStatusDeleted:
		return true
	default:
		return false
	}
}

// isNodeExecEvent says msg tells of an exec of the node, as an action of the
// node or of its monitor, and of no object: it carries neither a namespace
// nor a path, and would reach every user of the stream with its command line,
// where the records and the log entries of these execs are root's.
func isNodeExecEvent(msg pubsub.Messager) bool {
	switch msg.(type) {
	case *msgbus.Exec, *msgbus.ExecSuccess, *msgbus.ExecFailed:
	default:
		return false
	}
	labels := msg.GetLabels()
	if _, ok := labels["namespace"]; ok {
		return false
	}
	return labels["path"] == ""
}

// redactNodeData returns the event i as the user reads it: the node data of
// a NodeDataUpdated without how the networks are set up on the node unless
// seesNetworks, and with the instances of the namespaces allowedOn accepts
// only unless seesAllInstances, as the cluster status filters them. It
// carries no namespace, and gave every guest the instances of every
// namespace and the addresses the nodes reach each other at.
//
// The event is copied, not modified: the message is shared with the other
// subscribers. Any other event is returned as is.
func redactNodeData(i any, seesNetworks, seesAllInstances bool, allowedOn func(string) bool) any {
	msg, ok := i.(*msgbus.NodeDataUpdated)
	if !ok || (seesNetworks && seesAllInstances) {
		return i
	}
	c := *msg
	if !seesNetworks {
		c.Value.Network = nil
	}
	if !seesAllInstances && msg.Value.Instance != nil {
		c.Value.Instance = make(map[string]instance.Instance, len(msg.Value.Instance))
		for ps, inst := range msg.Value.Instance {
			p, err := naming.ParsePath(ps)
			if err != nil || !allowedOn(p.Namespace) {
				continue
			}
			c.Value.Instance[ps] = inst
		}
	}
	return &c
}

// isEventAllowedOn returns false if msg is about a namespace allowedOn
// refuses, read as isEventAllowedForGuest reads it.
func isEventAllowedOn(allowedOn func(string) bool, msg pubsub.Messager) bool {
	labels := msg.GetLabels()
	if namespace, ok := labels["namespace"]; ok {
		return allowedOn(namespace)
	}
	s, ok := labels["path"]
	if !ok || s == "" {
		return true
	}
	p, err := naming.ParsePath(s)
	if err != nil {
		return false
	}
	return allowedOn(p.Namespace)
}

// parseFilters return filters from b.Filter
func parseFilters(params api.GetDaemonEventsParams) (filters []Filter, err error) {
	var more []Filter
	matchKind := make(map[string]bool)

	if params.Filter == nil {
		return
	}

	for _, s := range *params.Filter {
		if len(s) == 0 {
			continue
		}
		more, err = parseFilter(s)
		if err != nil {
			return
		}
		for _, filter := range more {
			if filter.IsZero() {
				continue
			}
			if k, ok := filter.Kind.(kinder); ok {
				kind := k.Kind()
				hasMatcher, alreadyFiltered := matchKind[kind]
				if hasMatcher || (alreadyFiltered && len(filter.DataFilters) > 0) {
					return nil, fmt.Errorf("can't filter same kind multiple times when it has a value matcher: %s", kind)
				}
				matchKind[kind] = len(filter.DataFilters) > 0
			}
			filters = append(filters, filter)
		}
	}
	return
}

// parseFilter return filter from s
//
// filter syntax is: [kind][,label=value][,.abcd.efgh=value]*
func parseFilter(filterStr string) ([]Filter, error) {
	var (
		filter Filter
		kinds  []any
	)

	parseLabelFilter := func(s string) (pubsub.Label, error) {
		split := strings.SplitN(s, "=", 2)
		if len(split) != 2 {
			return pubsub.Label{}, fmt.Errorf("invalid label filter expression: %s (expecting <key><op><value>)", s)
		}
		key := strings.TrimSpace(split[0])
		value := strings.TrimSpace(split[1])
		if len(key) == 0 {
			return pubsub.Label{}, fmt.Errorf("invalid label filter expression: %s (empty key)", s)
		}
		return pubsub.Label{key, value}, nil
	}

	parseDataFilter := func(s string) (DataFilter, error) {
		ops := []string{
			"!=", ">=", "<=", // keep longer operators first
			"=", ">", "<",
		}
		for _, op := range ops {
			split := strings.SplitN(s, op, 2)
			if len(split) != 2 {
				continue
			}
			key := strings.TrimSpace(split[0])
			value := strings.TrimSpace(split[1])
			return DataFilter{Key: key, Value: value, Op: op}, nil
		}
		return DataFilter{}, fmt.Errorf("invalid filter expression: %s (unknown operator)", s)
	}

	for _, filterElement := range strings.Split(filterStr, ",") {
		switch {
		case len(filterElement) == 0:
			continue
		case strings.HasPrefix(filterElement, "."):
			dataFilter, err := parseDataFilter(strings.TrimPrefix(filterElement, "."))
			if err != nil {
				return nil, err
			}
			filter.DataFilters = append(filter.DataFilters, dataFilter)
		case strings.Contains(filterElement, "="):
			label, err := parseLabelFilter(filterElement)
			if err != nil {
				return nil, err
			}
			filter.Labels = append(filter.Labels, label)
		default:
			kind, err := msgbus.KindToT(filterElement)
			if err != nil {
				return nil, err
			}
			kinds = append(kinds, kind)
		}
	}
	if kinds == nil {
		return []Filter{filter}, nil
	}
	var filters []Filter
	for _, kind := range kinds {
		filters = append(filters, Filter{
			Kind:        kind,
			Labels:      filter.Labels,
			DataFilters: filter.DataFilters,
		})
	}
	return filters, nil
}

func (f Filter) IsZero() bool {
	return f.Kind == nil && len(f.DataFilters) == 0 && len(f.Labels) == 0
}

func (df DataFilters) match(i any) bool {
	keys := flatten.Flatten(i)

	intLessOrEqual := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.Atoi(str1)
		num2, err2 := strconv.Atoi(str2)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid integers")
		}
		return num1 <= num2, nil
	}

	intLess := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.Atoi(str1)
		num2, err2 := strconv.Atoi(str2)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid integers")
		}
		return num1 < num2, nil
	}

	intGreaterOrEqual := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.Atoi(str1)
		num2, err2 := strconv.Atoi(str2)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid integers")
		}
		return num1 >= num2, nil
	}

	intGreater := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.Atoi(str1)
		num2, err2 := strconv.Atoi(str2)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid integers")
		}
		return num1 > num2, nil
	}

	float64LessOrEqual := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.ParseFloat(str1, 64)
		num2, err2 := strconv.ParseFloat(str2, 64)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid float64")
		}
		return num1 <= num2, nil
	}

	float64Less := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.ParseFloat(str1, 64)
		num2, err2 := strconv.ParseFloat(str2, 64)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid float64")
		}
		return num1 < num2, nil
	}

	float64GreaterOrEqual := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.ParseFloat(str1, 64)
		num2, err2 := strconv.ParseFloat(str2, 64)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid float64")
		}
		return num1 >= num2, nil
	}

	float64Greater := func(str1, str2 string) (bool, error) {
		num1, err1 := strconv.ParseFloat(str1, 64)
		num2, err2 := strconv.ParseFloat(str2, 64)
		if err1 != nil || err2 != nil {
			return false, fmt.Errorf("invalid input: both strings must be valid float64")
		}
		return num1 > num2, nil
	}

	matchDataFilter := func(m DataFilter) bool {
		s, ok := keys[m.Key]
		if !ok {
			return false
		}
		s = strings.TrimSpace(s)
		switch m.Op {
		case "=":
			return s == m.Value
		case "!=":
			return s != m.Value
		case "<":
			if v, err := intLess(s, m.Value); err == nil {
				return v
			}
			if v, err := float64Less(s, m.Value); err == nil {
				return v
			}
			return s < m.Value
		case ">":
			if v, err := intGreater(s, m.Value); err == nil {
				return v
			}
			if v, err := float64Greater(s, m.Value); err == nil {
				return v
			}
			return s > m.Value
		case "<=":
			if v, err := intLessOrEqual(s, m.Value); err == nil {
				return v
			}
			if v, err := float64LessOrEqual(s, m.Value); err == nil {
				return v
			}
			return s <= m.Value
		case ">=":
			if v, err := intGreaterOrEqual(s, m.Value); err == nil {
				return v
			}
			if v, err := float64GreaterOrEqual(s, m.Value); err == nil {
				return v
			}
			return s >= m.Value
		default:
			return false
		}
	}

	for _, m := range df {
		if !matchDataFilter(m) {
			return false
		}
	}
	return true
}
