package omcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"
)

const (
	peerOnlyPath = "test/cfg/peer"
	localPath    = "test/cfg/here"
	unknownPath  = "test/cfg/nope"
)

// peerDaemon is the daemon of a node of a cluster holding test/cfg/peer on
// peer1 only, and test/cfg/here on this node. It records the writes it is
// asked.
type peerDaemon struct {
	mu       sync.Mutex
	requests []string
}

func (d *peerDaemon) record(format string, a ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = append(d.requests, fmt.Sprintf(format, a...))
}

// recorded returns the writes the daemon was asked, and not the reads the
// local actions make of it.
func (d *peerDaemon) recorded() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := make([]string, 0)
	for _, s := range d.requests {
		if !strings.HasPrefix(s, "UNEXPECTED GET ") {
			l = append(l, s)
		}
	}
	return l
}

func (d *peerDaemon) answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (d *peerDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const prefix = "/api/object/path/" + peerOnlyPath
	const nodePrefix = "/api/node/name/peer1/instance/path/" + peerOnlyPath
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/object/path":
		items := make([]string, 0)
		for _, selector := range strings.Split(r.URL.Query().Get("path"), ",") {
			for _, s := range []string{localPath, peerOnlyPath} {
				p, _ := naming.ParsePath(s)
				if s == selector || (strings.Contains(selector, "*") && p.Match(selector)) {
					items = append(items, s)
				}
			}
		}
		d.answer(w, map[string]any{"kind": "ObjectPathList", "items": items})
	case r.Method == http.MethodGet && r.URL.Path == "/api/object/path/"+localPath+"/data/keys":
		d.answer(w, map[string]any{"kind": "DataKeyList", "items": []map[string]any{
			{"object": localPath, "node": hostname.Hostname(), "name": "h1", "size": 10},
		}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/data/keys":
		d.answer(w, map[string]any{"kind": "DataKeyList", "items": []map[string]any{
			{"object": peerOnlyPath, "node": "peer1", "name": "k1", "size": 10},
			{"object": peerOnlyPath, "node": "peer1", "name": "k2", "size": 10},
		}})
	case r.Method == http.MethodGet && r.URL.Path == prefix+"/data/key":
		if name := r.URL.Query().Get("name"); name == "nokey" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"title":"DecodeKey","detail":"key nokey does not exist","status":404}`))
			return
		}
		_, _ = w.Write([]byte("value of " + r.URL.Query().Get("name")))
	case r.Method == http.MethodPut && r.URL.Path == prefix+"/data/key":
		d.record("PUT %s=%s", r.URL.Query().Get("name"), body)
		d.answer(w, map[string]any{"is_changed": true})
	case r.Method == http.MethodPatch && r.URL.Path == prefix+"/data":
		d.record("PATCH %s", body)
		d.answer(w, map[string]any{"is_changed": true})
	case r.Method == http.MethodGet && r.URL.Path == "/api/instance":
		if r.URL.Query().Get("path") != peerOnlyPath {
			d.answer(w, map[string]any{"kind": "InstanceList", "items": []any{}})
			return
		}
		d.answer(w, map[string]any{"kind": "InstanceList", "items": []map[string]any{{
			"kind": "InstanceItem",
			"meta": map[string]any{"node": "peer1", "object": peerOnlyPath},
			"data": map[string]any{"config": map[string]any{"updated_at": "2026-12-21T10:00:00Z"}},
		}}})
	case r.Method == http.MethodPost && r.URL.Path == nodePrefix+"/action/key/install":
		d.record("INSTALL peer1 %s", r.URL.Query().Get("name"))
		d.answer(w, map[string]any{
			"session_id": "11111111-1111-1111-1111-111111111111",
			"exec_id":    "22222222-2222-2222-2222-222222222222",
		})
	case r.Method == http.MethodGet && r.URL.Path == nodePrefix+"/config/validate":
		d.answer(w, map[string]any{"kind": "ConfigAlertList", "items": []map[string]any{{
			"node": "peer1", "path": peerOnlyPath, "level": "warning", "kind": "unknown keyword",
			"key": "env.x", "driver": "", "comment": "from peer1",
		}}})
	default:
		d.record("UNEXPECTED %s %s", r.Method, r.URL)
		http.Error(w, `{"title":"not found","status":404}`, http.StatusNotFound)
	}
}

// setupPeerCluster makes a node holding test/cfg/here, with the key h1, in a
// cluster whose daemon knows test/cfg/peer on peer1 only. The daemon is
// served unless down.
func setupPeerCluster(t *testing.T, down bool) *peerDaemon {
	t.Helper()
	testhelper.Setup(t)
	p, err := naming.ParsePath(localPath)
	require.NoError(t, err)
	cf := p.ConfigFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(cf), 0o755))
	require.NoError(t, os.WriteFile(cf, []byte("[DEFAULT]\n\n[data]\nh1 = literal:v1\n"), 0o600))
	d := &peerDaemon{}
	if !down {
		testhelper.ServeDaemonSocket(t, d)
	}
	return d
}

func optsFor(selector, output string) OptsGlobal {
	return OptsGlobal{OptsGlobal: commoncmd.OptsGlobal{ObjectSelector: selector, Output: output}}
}

func localConfig(t *testing.T) string {
	t.Helper()
	p, err := naming.ParsePath(localPath)
	require.NoError(t, err)
	b, err := os.ReadFile(p.ConfigFile())
	require.NoError(t, err)
	return string(b)
}

// The keys of an object no instance of which is on this node are listed,
// as ox lists them: the daemon knows the object, and asks a node holding it.
func TestKeyListOfAnObjectHeldByAPeerOnly(t *testing.T) {
	setupPeerCluster(t, false)
	cmd := CmdObjectKeyList{OptsGlobal: optsFor(peerOnlyPath, "json")}
	var err error
	out := captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	kind, items := listOf(t, out)
	assert.Equal(t, "DataKeyList", kind)
	require.Len(t, items, 2)
	assert.Equal(t, map[string]any{"object": peerOnlyPath, "node": "peer1", "name": "k1", "size": float64(10)}, items[0])

	cmd = CmdObjectKeyList{OptsGlobal: optsFor(peerOnlyPath, "auto")}
	out = captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	assert.Regexp(t, `OBJECT\s+NODE\s+NAME\s+SIZE`, out)
	assert.Regexp(t, `test/cfg/peer\s+peer1\s+k1\s+10`, out)
}

// A selection matching objects of this node and of peers lists the keys of
// both.
func TestKeyListOfAGlobIncludesTheObjectsOfPeers(t *testing.T) {
	setupPeerCluster(t, false)
	cmd := CmdObjectKeyList{OptsGlobal: optsFor("test/cfg/*", "json")}
	var err error
	out := captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	_, items := listOf(t, out)
	objects := make(map[string]int)
	for _, item := range items {
		objects[item["object"].(string)]++
	}
	assert.Equal(t, map[string]int{localPath: 1, peerOnlyPath: 2}, objects)
}

// With the daemon down, the keys of an object this node holds are still
// listed, from its configuration file, in the same shape.
func TestKeyListOfALocalObjectWithTheDaemonDown(t *testing.T) {
	setupPeerCluster(t, true)
	cmd := CmdObjectKeyList{OptsGlobal: optsFor(localPath, "json")}
	var err error
	out := captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	_, items := listOf(t, out)
	require.Len(t, items, 1)
	assert.Equal(t, localPath, items[0]["object"])
	assert.Equal(t, hostname.Hostname(), items[0]["node"])
	assert.Equal(t, "h1", items[0]["name"])
}

// The hidden keys command of the 2.1 users lists the keys of an object of a
// peer too, and keeps its output: a name per line, and an entry per object
// in the machine formats.
func TestLegacyKeysOfAnObjectHeldByAPeerOnly(t *testing.T) {
	setupPeerCluster(t, false)
	cmd := CmdObjectKeyList{OptsGlobal: optsFor(peerOnlyPath, "auto"), Legacy: true}
	var err error
	out := captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	assert.Equal(t, "k1\nk2\n", out)

	cmd = CmdObjectKeyList{OptsGlobal: optsFor(peerOnlyPath, "json"), Legacy: true}
	out = captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	var l []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &l))
	assert.Equal(t, []map[string]any{{"nodename": "peer1", "path": peerOnlyPath, "data": []any{"k1", "k2"}}}, l)
}

// The legacy output of an object of this node is what it was, with the
// daemon up or down.
func TestLegacyKeysOfALocalObject(t *testing.T) {
	for _, down := range []bool{false, true} {
		setupPeerCluster(t, down)
		cmd := CmdObjectKeyList{OptsGlobal: optsFor(localPath, "json"), Legacy: true}
		var err error
		out := captureStdout(t, func() { err = cmd.Run("") })
		require.NoError(t, err)
		var l []map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &l))
		assert.Equal(t, []map[string]any{{"nodename": hostname.Hostname(), "path": localPath, "data": []any{"h1"}}}, l)
	}
}

// A key of an object of a peer is decoded by a node holding it, and one of
// an object of this node from its file, the daemon asked nothing.
func TestKeyDecode(t *testing.T) {
	d := setupPeerCluster(t, false)
	cmd := CmdObjectKeyDecode{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "k1"}
	var err error
	out := captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	assert.Equal(t, "value of k1", out)

	cmd = CmdObjectKeyDecode{OptsGlobal: optsFor(localPath, "auto"), Name: "h1"}
	out = captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	assert.Equal(t, "v1", out)
	assert.Empty(t, d.recorded())
}

// The key writes of an object of a peer go through the daemon, which has a
// node holding it write them.
func TestKeyWritesOfAnObjectHeldByAPeerOnly(t *testing.T) {
	d := setupPeerCluster(t, false)
	value := "v"
	require.NoError(t, (&CmdObjectKeyAdd{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "k3", Value: &value}).Run(""))
	require.NoError(t, (&CmdObjectKeyChange{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "k1", Value: &value}).Run(""))
	require.NoError(t, (&CmdObjectKeyRename{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "k1", To: "k4"}).Run(""))
	require.NoError(t, (&CmdObjectKeyRemove{OptsGlobal: optsFor(peerOnlyPath, "auto"), Names: []string{"k2"}}).Run(""))
	requests := d.recorded()
	require.Len(t, requests, 4)
	type op struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		String string `json:"string"`
		To     string `json:"to"`
	}
	want := []op{
		{Action: "add", Name: "k3", String: "v"},
		{Action: "change", Name: "k1", String: "v"},
		{Action: "rename", Name: "k1", To: "k4"},
		{Action: "remove", Name: "k2"},
	}
	for i, request := range requests {
		require.True(t, strings.HasPrefix(request, "PATCH "), request)
		var ops []op
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(request, "PATCH ")), &ops))
		assert.Equal(t, []op{want[i]}, ops)
	}
}

// The key writes of an object of this node stay writes of its file, with
// the daemon up, which is asked no write, or down.
func TestKeyWritesOfALocalObjectStayLocal(t *testing.T) {
	for _, down := range []bool{false, true} {
		d := setupPeerCluster(t, down)
		value := "v"
		require.NoError(t, (&CmdObjectKeyAdd{OptsGlobal: optsFor(localPath, "auto"), Name: "h2", Value: &value}).Run(""))
		require.NoError(t, (&CmdObjectKeyRename{OptsGlobal: optsFor(localPath, "auto"), Name: "h2", To: "h3"}).Run(""))
		require.NoError(t, (&CmdObjectKeyRemove{OptsGlobal: optsFor(localPath, "auto"), Names: []string{"h1"}}).Run(""))
		cf := localConfig(t)
		assert.Contains(t, cf, "h3 = ")
		assert.NotContains(t, cf, "h1 = ")
		assert.NotContains(t, cf, "h2 = ")
		assert.Empty(t, d.recorded())
	}
}

// With no node named, the keys are installed on this node: a datastore of a
// peer has no instance to install here, which is said, and no node holding
// it is asked to.
func TestKeyInstallOfAnObjectHeldByAPeerOnly(t *testing.T) {
	d := setupPeerCluster(t, false)
	cmd := CmdObjectKeyInstall{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "k1"}
	err := cmd.Run("")
	require.ErrorIs(t, err, xerrors.InstanceNotFound)
	assert.EqualError(t, err, "test/cfg/peer: no instance on this node")
	assert.Empty(t, d.recorded())
}

// The time the configuration of an object of a peer was modified is the one
// its nodes say.
func TestConfigMtimeOfAnObjectHeldByAPeerOnly(t *testing.T) {
	setupPeerCluster(t, false)
	cmd := CmdObjectConfigMtime{OptsGlobal: optsFor(peerOnlyPath, "auto")}
	var err error
	out := captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	want := fmt.Sprintf("%d.", time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC).Unix())
	assert.True(t, strings.HasPrefix(out, want), out)
}

// The configuration of an object of a peer is validated by the nodes
// holding it, and their alerts name them.
func TestConfigValidateOfAnObjectHeldByAPeerOnly(t *testing.T) {
	setupPeerCluster(t, false)
	cmd := CmdObjectConfigValidate{OptsGlobal: optsFor(peerOnlyPath, "json")}
	var err error
	out := captureStdout(t, func() { err = cmd.Run("") })
	require.NoError(t, err)
	kind, items := listOf(t, out)
	assert.Equal(t, "ConfigAlertList", kind)
	require.Len(t, items, 1)
	assert.Equal(t, "peer1", items[0]["node"])
	assert.Equal(t, "from peer1", items[0]["comment"])
}

// A key of an object of a peer is edited through the daemon: its value is
// fetched, and pushed once changed.
func TestKeyEditOfAnObjectHeldByAPeerOnly(t *testing.T) {
	d := setupPeerCluster(t, false)
	editor := filepath.Join(t.TempDir(), "editor.sh")
	require.NoError(t, os.WriteFile(editor, []byte("#!/bin/sh\nprintf edited >\"$1\"\n"), 0o755))
	t.Setenv("EDITOR", editor)
	cmd := CmdObjectKeyEdit{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "k1"}
	require.NoError(t, cmd.Run(""))
	assert.Equal(t, []string{"PUT k1=edited"}, d.recorded())
}

// A local action on an object the cluster knows, with no instance on this
// node, says so and names it, where an object no node knows is not found.
func TestALocalOnlyActionSaysNoInstanceOnThisNode(t *testing.T) {
	setupPeerCluster(t, false)
	update := func(selector string) error {
		cmd := CmdObjectConfigUpdate{OptsGlobal: optsFor(selector, ""), Local: true, Set: []string{"env.a=1"}}
		return cmd.Run("")
	}
	type exitCoder interface{ ExitCode() int }
	var xc exitCoder

	err := update(peerOnlyPath)
	require.ErrorIs(t, err, xerrors.InstanceNotFound)
	assert.Equal(t, "test/cfg/peer: no instance on this node", err.Error())
	require.ErrorAs(t, err, &xc)
	assert.Equal(t, 3, xc.ExitCode())

	err = update(unknownPath)
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.Equal(t, "test/cfg/nope: object not found", err.Error())
	require.ErrorAs(t, err, &xc)
	assert.Equal(t, 2, xc.ExitCode())

	// A command with an api path for the objects of peers too.
	value := "v"
	err = (&CmdObjectKeyAdd{OptsGlobal: optsFor(unknownPath, ""), Name: "k", Value: &value}).Run("")
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.Contains(t, err.Error(), unknownPath)

	err = (&CmdObjectKeyList{OptsGlobal: optsFor(unknownPath, "")}).Run("")
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.Contains(t, err.Error(), unknownPath)
}

// With the daemon down, an object with no file on this node is not found:
// nothing says the cluster knows it.
func TestALocalOnlyActionWithTheDaemonDown(t *testing.T) {
	setupPeerCluster(t, true)
	value := "v"
	err := (&CmdObjectKeyAdd{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "k", Value: &value}).Run("")
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.Contains(t, err.Error(), peerOnlyPath)
}

// The alerts of the objects of this node are listed as the api answers
// them, naming the node, with the daemon up or down.
func TestConfigValidateOfALocalObjectListsAsTheAPI(t *testing.T) {
	for _, down := range []bool{false, true} {
		setupPeerCluster(t, down)
		p, err := naming.ParsePath(localPath)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p.ConfigFile(), []byte("[DEFAULT]\nnosuchkeyword = 1\n"), 0o600))

		cmd := CmdObjectConfigValidate{OptsGlobal: optsFor(localPath, "json")}
		out := captureStdout(t, func() { err = cmd.Run("") })
		kind, items := listOf(t, out)
		assert.Equal(t, "ConfigAlertList", kind)
		require.NotEmpty(t, items, "down=%v: %v", down, err)
		assert.Equal(t, hostname.Hostname(), items[0]["node"])
		assert.Equal(t, localPath, items[0]["path"])
		assert.IsType(t, "", items[0]["level"])
		assert.Contains(t, items[0]["key"], "nosuchkeyword")

		cmd = CmdObjectConfigValidate{OptsGlobal: optsFor(localPath, "auto")}
		out = captureStdout(t, func() { _ = cmd.Run("") })
		assert.Regexp(t, `LEVEL\s+PATH\s+NODE\s+DRIVER\s+KEY\s+KIND\s+COMMENT`, out)
	}
}

// A key that does not exist is said the same way for an object of this
// node, read in its file, and for an object of a peer, the daemon asked:
// "<path>: key <name> does not exist", with no status nor operation name.
func TestKeyDecodeOfAKeyThatDoesNotExist(t *testing.T) {
	setupPeerCluster(t, false)
	err := (&CmdObjectKeyDecode{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "nokey"}).Run("")
	assert.EqualError(t, err, "test/cfg/peer: key nokey does not exist")
	err = (&CmdObjectKeyDecode{OptsGlobal: optsFor(localPath, "auto"), Name: "nokey"}).Run("")
	assert.EqualError(t, err, "test/cfg/here: key nokey does not exist")

	editor := filepath.Join(t.TempDir(), "editor.sh")
	require.NoError(t, os.WriteFile(editor, []byte("#!/bin/sh\nexit 1\n"), 0o755))
	t.Setenv("EDITOR", editor)
	err = (&CmdObjectKeyEdit{OptsGlobal: optsFor(peerOnlyPath, "auto"), Name: "nokey"}).Run("")
	assert.EqualError(t, err, "test/cfg/peer: key nokey does not exist")
}
