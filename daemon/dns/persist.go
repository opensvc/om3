package dns

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/hb/hbctrl"
)

// The records of the instances of the peers outlive a restart of the daemon:
// a daemon restarting while a peer is down, as when the daemons of the
// cluster are upgraded at once, would otherwise declare its zones complete
// without the names of the peer, past node.rejoin_grace_period, and the
// nameserver of its node, taking the zones, answer the names of the running
// containers of the peer as not existing.
//
// The daemon writes the records it publishes to a file, synced, at most
// every orphanSweepInterval when they changed, and when it stops. A daemon
// starting reads it, and keeps publishing the records of the instances of the
// peers, as orphans: the instance of a peer reported again replaces them, and
// the rules ending the orphans of a node away end them, as the node back
// not holding the object. Those of a peer not heard from since the daemon
// started end past the delay the heartbeats hold a peer stale after and
// node.maintenance_grace_period, as a running daemon forgets a peer down. A
// file older than the expiry of the zones is not read: the nameservers
// dropped their copies by then.

type (
	// savedRecords is the content of the file of the records.
	savedRecords struct {
		SavedAt time.Time `json:"saved_at"`

		// Zone is the cluster zone the records were named under.
		Zone string `json:"zone"`

		// Nodes are the peers whose instances the file holds all of:
		// the ones that published their zones refreshed, which they do
		// once the daemon received every instance of theirs, and the
		// ones the file read at start held all of.
		Nodes []string `json:"nodes"`

		Instances []savedInstance `json:"instances"`
	}

	savedInstance struct {
		Path    string   `json:"path"`
		Node    string   `json:"node"`
		Records []Record `json:"records"`
	}
)

const (
	// orphanReasonLoaded is the reason of the orphans read from the file.
	orphanReasonLoaded = "its node not heard from since the daemon started"
)

var (
	// staleAfter returns the delay after which the heartbeats hold a peer
	// not heard from stale. A variable for the tests.
	staleAfter = hbctrl.StaleAfter

	// defaultStaleAfter is the delay the heartbeats hold a peer stale
	// after when no receiving heartbeat runs, hb.timeout by default.
	defaultStaleAfter = 15 * time.Second
)

// recordsFile is the file the records published are written to.
func recordsFile() string {
	return filepath.Join(rawconfig.DNSDir(), "records.json")
}

// saveRecords writes the records published to the file, if they changed
// since the last write.
func (t *Manager) saveRecords() {
	if !t.stateChanged {
		return
	}
	data := savedRecords{SavedAt: time.Now(), Zone: t.dnsZone(), Instances: make([]savedInstance, 0, len(t.state))}
	if t.nodesSaved == nil {
		t.nodesSaved = make(map[string]struct{})
	}
	for _, nodename := range t.clusterConfig.Nodes {
		if d := daemonsubsystem.DataDns.Get(nodename); nodename != t.localhost && d != nil && !d.RefreshedAt.IsZero() {
			t.nodesSaved[nodename] = struct{}{}
		}
	}
	for key, recordMap := range t.state {
		records := make([]Record, 0, len(recordMap))
		for _, record := range recordMap {
			records = append(records, record)
		}
		sort.Slice(records, func(i, j int) bool {
			a, b := records[i], records[j]
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			if a.Type != b.Type {
				return a.Type < b.Type
			}
			return a.Content < b.Content
		})
		data.Instances = append(data.Instances, savedInstance{Path: key.path, Node: key.node, Records: records})
	}
	for _, nodename := range t.clusterConfig.Nodes {
		if _, ok := t.nodesSaved[nodename]; ok {
			data.Nodes = append(data.Nodes, nodename)
		}
	}
	sort.Strings(data.Nodes)
	sort.Slice(data.Instances, func(i, j int) bool {
		a, b := data.Instances[i], data.Instances[j]
		if a.Node != b.Node {
			return a.Node < b.Node
		}
		return a.Path < b.Path
	})
	b, err := json.Marshal(data)
	if err != nil {
		t.log.Warnf("save the records: %s", err)
		return
	}
	if err := writeSynced(recordsFile(), b); err != nil {
		t.log.Warnf("save the records: %s", err)
		return
	}
	t.stateChanged = false
}

// loadRecords publishes the records of the instances of the peers the file
// holds, as orphans, and records the peers it covers.
func (t *Manager) loadRecords() {
	b, err := os.ReadFile(recordsFile())
	if errors.Is(err, os.ErrNotExist) {
		return
	} else if err != nil {
		t.log.Warnf("read the records saved: %s", err)
		return
	}
	var data savedRecords
	if err := json.Unmarshal(b, &data); err != nil {
		t.log.Warnf("read the records saved: %s", err)
		return
	}
	if age := time.Since(data.SavedAt); age > t.zoneExpire() {
		t.log.Infof("do not read the records saved %s ago, past the expiry of the zones", age.Round(time.Second))
		return
	}
	count := 0
	for _, inst := range data.Instances {
		if inst.Node == t.localhost || !slices.Contains(t.clusterConfig.Nodes, inst.Node) {
			continue
		}
		key := stateKey{path: inst.Path, node: inst.Node}
		recordMap := make(map[recordKey]Record, len(inst.Records))
		for _, record := range inst.Records {
			if data.Zone != "" && data.Zone != t.dnsZone() {
				// The zone was renamed while the daemon was down.
				record = renameRecordZone(record, data.Zone, t.dnsZone())
			}
			if err := checkRecord(record); err != nil {
				continue
			}
			recordMap[record.Key()] = record
		}
		if len(recordMap) == 0 {
			continue
		}
		t.setStateRecords(key, recordMap)
		t.keepOrphan(key, orphanReasonLoaded)
		count++
	}
	if t.nodesSaved == nil {
		t.nodesSaved = make(map[string]struct{})
	}
	for _, nodename := range data.Nodes {
		if nodename != t.localhost {
			t.nodesSaved[nodename] = struct{}{}
		}
	}
	t.log.Infof("publish the records of %d instances of the peers saved %s ago, until their nodes report them", count, time.Since(data.SavedAt).Round(time.Second))
}

// forgetDelay returns the delay after its start past which the daemon
// forgets the peers it has not heard from: the delay the heartbeats hold a
// peer stale after, and node.maintenance_grace_period, the one past which a
// running daemon drops a peer in maintenance whose heartbeats went stale. A
// daemon starting can not tell a peer down from one in maintenance, and
// leans to the longer: the cluster holds the instances of a peer lost then,
// and starts its failover objects elsewhere, as the records follow.
func (t *Manager) forgetDelay() time.Duration {
	maintenance := defaultMaintenanceGracePeriod
	if cfg := node.ConfigData.GetByNode(t.localhost); cfg != nil && cfg.MaintenanceGracePeriod > 0 {
		maintenance = cfg.MaintenanceGracePeriod
	}
	stale := staleAfter()
	if stale <= 0 {
		stale = defaultStaleAfter
	}
	return stale + maintenance
}

// expireUnheardOrphans ends the orphans read from the file of the peers not
// heard from since the daemon started, past the forget delay.
func (t *Manager) expireUnheardOrphans(now time.Time) {
	if t.startedAt.IsZero() || now.Sub(t.startedAt) < t.forgetDelay() {
		return
	}
	for key, o := range t.orphans {
		if o.reason != orphanReasonLoaded || node.MonitorData.GetByNode(key.node) != nil {
			continue
		}
		t.endOrphan(key, "its node not heard from since the daemon started, past the grace periods")
	}
}

// zoneExpire returns the expiry of the zones, cluster.dns_expire, which
// the SOA says and the records saved are kept for. A value out of bounds,
// as in a configuration edited by hand, is brought back in: a SOA the
// nameservers refuse would fail every zone.
func (t *Manager) zoneExpire() time.Duration {
	expire := t.clusterConfig.DNSExpire
	if expire <= 0 {
		expire = defaultExpire
	}
	return min(cluster.DNSExpireMax, max(cluster.DNSExpireMin, expire))
}
