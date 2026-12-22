package testhelper

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// NodeActionExecID is the id of the exec a NodeActionDaemon answers a
	// freeze and an unfreeze with.
	NodeActionExecID = "22222222-2222-2222-2222-222222222222"

	// NodeActionOrchestrationIDPrefix starts the id of the orchestration a
	// NodeActionDaemon answers a drain and an abort with: the index of the
	// node, on 12 digits, ends it.
	NodeActionOrchestrationIDPrefix = "33333333-3333-3333-3333-"
)

// NodeActionDaemon is the daemon of a cluster of Nodes, scripted to answer
// the node actions: freeze and unfreeze with the session asked and an exec,
// drain and abort with an orchestration, clear with nothing.
//
// Serve it with ServeDaemonSocket.
type NodeActionDaemon struct {
	// Nodes are the nodes of the cluster.
	Nodes []string

	// Refuse gives, by node, the problem the node answers its actions
	// with, in place of accepting them.
	Refuse map[string]NodeActionProblem

	// Delay gives, by node, how long the node takes to answer an action.
	Delay map[string]time.Duration

	// ExecError gives, by node, the error the exec of the action ends
	// with on that node. An exec ends with a success otherwise.
	ExecError map[string]string

	// ExecDuration is how long an exec runs before its end is published.
	ExecDuration time.Duration

	// OrchestrationError gives, by node, the error the orchestration of
	// the node ends with. It succeeds otherwise.
	OrchestrationError map[string]string

	// Logs gives, by node, the messages of the log entries the node
	// streams.
	Logs map[string][]string

	mu       sync.Mutex
	requests []string
	posted   map[string]chan struct{}
}

// NodeActionProblem is a problem a node answers.
type NodeActionProblem struct {
	Status int
	Title  string
	Detail string
}

// Requests returns the actions the daemon was asked, as "<METHOD>
// <node>/<action>", sorted by arrival.
func (d *NodeActionDaemon) Requests() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.requests...)
}

// OrchestrationID returns the id of the orchestration the node answers a
// drain and an abort with.
func (d *NodeActionDaemon) OrchestrationID(nodename string) string {
	for i, s := range d.Nodes {
		if s == nodename {
			return fmt.Sprintf("%s%012d", NodeActionOrchestrationIDPrefix, i+1)
		}
	}
	return ""
}

// postedC returns the channel closed when the action is asked of the node.
func (d *NodeActionDaemon) postedC(nodename string) chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.posted == nil {
		d.posted = make(map[string]chan struct{})
	}
	c, ok := d.posted[nodename]
	if !ok {
		c = make(chan struct{})
		d.posted[nodename] = c
	}
	return c
}

func (d *NodeActionDaemon) answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (d *NodeActionDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/api/node/info" {
		m := make(map[string]any)
		for _, s := range d.Nodes {
			m[s] = map[string]any{"env": "TST", "labels": map[string]string{}}
		}
		d.answer(w, m)
		return
	}
	_, rest, ok := strings.Cut(r.URL.Path, "/api/node/name/")
	if !ok {
		http.Error(w, `{"title":"not found","status":404}`, http.StatusNotFound)
		return
	}
	nodename, what, _ := strings.Cut(rest, "/")
	switch {
	case r.Method == http.MethodPost && strings.HasPrefix(what, "action/"):
		d.serveAction(w, r, nodename, strings.TrimPrefix(what, "action/"))
	case r.Method == http.MethodGet && what == "daemon/event":
		d.serveEvents(w, r, nodename)
	case r.Method == http.MethodGet && what == "log":
		d.serveLogs(w, r, nodename)
	case r.Method == http.MethodGet && strings.HasPrefix(what, "daemon/orchestration/id/"):
		d.serveOrchestration(w, nodename, strings.TrimPrefix(what, "daemon/orchestration/id/"))
	default:
		http.Error(w, `{"title":"not found","status":404}`, http.StatusNotFound)
	}
}

func (d *NodeActionDaemon) serveAction(w http.ResponseWriter, r *http.Request, nodename, action string) {
	d.mu.Lock()
	d.requests = append(d.requests, fmt.Sprintf("%s %s/%s", r.Method, nodename, action))
	d.mu.Unlock()
	if delay, ok := d.Delay[nodename]; ok {
		time.Sleep(delay)
	}
	if problem, ok := d.Refuse[nodename]; ok {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(problem.Status)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": problem.Title, "detail": problem.Detail, "status": problem.Status})
		return
	}
	switch action {
	case "freeze", "unfreeze", "dequeue":
		d.answer(w, map[string]any{"session_id": r.URL.Query().Get("session_id"), "exec_id": NodeActionExecID})
		c := d.postedC(nodename)
		d.mu.Lock()
		select {
		case <-c:
		default:
			close(c)
		}
		d.mu.Unlock()
	case "drain", "abort":
		d.answer(w, map[string]any{"orchestration_id": d.OrchestrationID(nodename), "node": nodename})
	case "clear":
		d.answer(w, nil)
	default:
		http.Error(w, `{"title":"not found","status":404}`, http.StatusNotFound)
	}
}

// serveEvents streams the end of the exec of the action asked of the node,
// once it is asked.
func (d *NodeActionDaemon) serveEvents(w http.ResponseWriter, r *http.Request, nodename string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	select {
	case <-r.Context().Done():
		return
	case <-d.postedC(nodename):
	}
	time.Sleep(d.ExecDuration)
	kind := "ExecSuccess"
	data := map[string]any{"node": nodename, "command": "om node freeze"}
	if errS, ok := d.ExecError[nodename]; ok {
		kind = "ExecFailed"
		data["error"] = errS
	}
	b, _ := json.Marshal(data)
	_, _ = fmt.Fprintf(w, "event: %s\nid: 1\ndata: %s\n\n", kind, b)
	if flusher != nil {
		flusher.Flush()
	}
	<-r.Context().Done()
}

// serveLogs streams the log entries of the node, then holds the stream
// open as a daemon following its journal does.
func (d *NodeActionDaemon) serveLogs(w http.ResponseWriter, r *http.Request, nodename string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, message := range d.Logs[nodename] {
		entry, _ := json.Marshal(map[string]any{"level": "info", "message": message, "node": nodename, "time": time.Now().Format(time.RFC3339Nano)})
		b, _ := json.Marshal(map[string]any{"JSON": string(entry), "MESSAGE": message, "__REALTIME_TIMESTAMP": fmt.Sprint(time.Now().UnixMicro())})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	<-r.Context().Done()
}

func (d *NodeActionDaemon) serveOrchestration(w http.ResponseWriter, nodename, id string) {
	state := "succeeded"
	errS := d.OrchestrationError[nodename]
	if nodename == "localhost" {
		// The daemon asked has not heard of the orchestration of a
		// peer yet: the verdict of the node that accepted it stands.
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"title":"gone","detail":"unknown orchestration","status":410}`))
		return
	}
	if errS != "" {
		state = "failed"
	}
	d.answer(w, map[string]any{
		"orchestration_id": id,
		"node":             nodename,
		"state":            state,
		"error":            errS,
		"started_at":       "2026-12-17T10:00:00Z",
		"ended_at":         "2026-12-17T10:00:05Z",
	})
}
