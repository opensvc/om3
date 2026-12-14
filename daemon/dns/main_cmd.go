package dns

import (
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

const hexDigit = "0123456789abcdef"

var (
	hostnameInfoKey = "hostname"
	exposeInfoKey   = "expose"

	// The SOA of the cluster zones. A secondary asks its primary for
	// changes every refresh seconds, and retry seconds after a failed ask,
	// a NOTIFY asking it at once. The minimum is the TTL of a negative
	// answer: a name looked up before its record exists, as an object
	// started after the client asked, is answered again 5s later.
	serial  = 1
	refresh = 60
	retry   = 5
	minimum = 5

	// defaultExpire is the expiry of the zones when cluster.dns_expire
	// says none.
	defaultExpire = time.Hour

	// The priority and the weight of the SRV records: the same for every
	// instance, so that the records of an instance are the same on every
	// node, whatever the node scores when they are staged.
	defaultPrio   = 0
	defaultWeight = 10
)

func (t *Manager) stateKey(p naming.Path, node string) stateKey {
	return stateKey{
		path: p.String(),
		node: node,
	}
}

// recordKey uniquely identifies a DNS record (excluding TTL and DomainID which are metadata)
type recordKey struct {
	Name    string
	Type    string
	Content string
}

// Key returns the identity of the record, the part of it that TTL and
// DomainID changes don't affect.
func (t Record) Key() recordKey {
	return recordKey{t.Name, t.Type, t.Content}
}

func (t *Manager) onClusterConfigUpdated(c *msgbus.ClusterConfigUpdated) {
	oldZone := t.dnsZone()
	t.clusterConfig = c.Value
	if oldZone != "" && oldZone != t.dnsZone() {
		t.renameZone(oldZone)
	}
	if len(t.clusterConfig.Nodes) > 0 {
		t.endOrphansOfLeftNodes()
	}
	change := false
	if len(t.clusterConfig.DNS) != len(t.status.Nameservers) {
		change = true
	} else {
		for i := 0; i < len(t.status.Nameservers); i++ {
			if t.clusterConfig.DNS[i] != t.status.Nameservers[i] {
				change = true
				break
			}
		}
	}
	if change {
		t.status.ConfiguredAt = time.Now()
		t.publishSubsystemDnsUpdated()
	}
	// Refresh the indexed SOA/NS records, they depend on clusterConfig.DNS
	t.setClusterRecords()
	t.markAllDirty()
	// The records of the instances are made under the zone, by the nodes of
	// the cluster: stage them again on their next status.
	t.markAllStale()
	if t.primaryAddrC != nil {
		t.pushPrimaryAddr()
	}
}

// renameZone moves the records of the instances, the orphans with them, from
// the zone oldZone to the current one: their names were made under it when
// staged.
func (t *Manager) renameZone(oldZone string) {
	t.log.Infof("move the records of the instances from the zone %s to %s", oldZone, t.dnsZone())
	for key, recordMap := range t.state {
		p, err := naming.ParsePath(key.path)
		if err != nil {
			continue
		}
		renamed := make(map[recordKey]Record, len(recordMap))
		for _, record := range recordMap {
			moved := renameRecordZone(record, oldZone, t.dnsZone())
			if moved != record {
				t.pubDeleted(record, p, key.node)
				t.pubUpdated(moved, p, key.node)
			}
			renamed[moved.Key()] = moved
		}
		t.setStateRecords(key, renamed)
	}
}

// renameRecordZone returns the record with its name, and its content naming
// a name, as the target of a SRV or a PTR, moved from the zone oldZone to
// newZone. The name of a PTR is an address under arpa, never made under the
// cluster zone, even one that is a suffix of it, as in-addr.arpa.
func renameRecordZone(record Record, oldZone, newZone string) Record {
	oldSuffix, newSuffix := "."+oldZone+".", "."+newZone+"."
	if s, ok := strings.CutSuffix(record.Name, oldSuffix); ok && record.Type != "PTR" {
		record.Name = s + newSuffix
	}
	if s, ok := strings.CutSuffix(record.Content, oldSuffix); ok {
		record.Content = s + newSuffix
	}
	return record
}

func (t *Manager) pubDeleted(record Record, p naming.Path, node string) {
	t.publisher.Pub(&msgbus.ZoneRecordDeleted{
		Path:    p,
		Node:    node,
		Name:    record.Name,
		Type:    record.Type,
		TTL:     record.TTL,
		Content: record.Content,
	}, pubsub.Label{"node", node}, pubsub.Label{"namespace", p.Namespace}, pubsub.Label{"path", p.String()})
}

func (t *Manager) pubUpdated(record Record, p naming.Path, node string) {
	t.publisher.Pub(&msgbus.ZoneRecordUpdated{
		Path:    p,
		Node:    node,
		Name:    record.Name,
		Type:    record.Type,
		TTL:     record.TTL,
		Content: record.Content,
	}, pubsub.Label{"node", node}, pubsub.Label{"namespace", p.Namespace}, pubsub.Label{"path", p.String()})
}

// onInstanceStatusDeleted deletes the records of the instance, unless its
// node goes away holding it: they are then kept published, as an orphan.
func (t *Manager) onInstanceStatusDeleted(c *msgbus.InstanceStatusDeleted) {
	key := t.stateKey(c.Path, c.Node)
	if reason := t.orphanReason(c); reason != "" {
		if len(t.state[key]) > 0 {
			t.keepOrphan(key, reason)
		}
		// The instance no longer counts in what its peers answer with,
		// which their next status decides again.
		t.delInput(c.Path, c.Node)
		t.markStale(c.Path)
		return
	}
	if _, ok := t.orphans[key]; ok {
		reason := "its node deleted the instance"
		if !c.PeerDropAt.IsZero() {
			reason = "the cluster forgot its node"
		}
		t.endOrphan(key, reason)
		return
	}
	t.deleteInstanceRecords(c.Path, c.Node)
}

// deleteInstanceRecords deletes the records of the instance of the object on
// the node.
func (t *Manager) deleteInstanceRecords(p naming.Path, nodename string) {
	key := t.stateKey(p, nodename)
	if recordMap, ok := t.state[key]; ok {
		for _, record := range recordMap {
			t.pubDeleted(record, p, nodename)
		}
		t.setStateRecords(key, nil)
	}
	// The instance that left may have been the one holding an address the
	// others share, or the one making an address differ. Either way what the
	// object answers is the peers' to decide again.
	t.delInput(p, nodename)
	t.stageObject(p)
}

// onInstanceStatusUpdated stages the records of the instances of the object
// when the status changes what they are made from.
//
// Most statuses change nothing of it: every instance of every node posts one
// a few times a minute in an idle cluster, to say it was looked at. The
// records of the object are then the ones staged already, and are left
// alone.
func (t *Manager) onInstanceStatusUpdated(c *msgbus.InstanceStatusUpdated) {
	key := t.stateKey(c.Path, c.Node)
	o, wasOrphan := t.orphans[key]
	if wasOrphan {
		delete(t.orphans, key)
		t.log.Infof("%s@%s is reported again, its records kept for %s", c.Path, c.Node, time.Since(o.since).Round(time.Second))
	}
	input := stagingInput(c.Value)
	prev, known := t.inputs[c.Path][c.Node]
	_, stale := t.stale[c.Path]
	if wasOrphan || stale || !known || !sameStagingInput(prev, input) {
		t.setInput(c.Path, c.Node, input)
		t.stageObject(c.Path)
	}
	t.endOrphansReplacedBy(c.Path, c.Node, c.Value)
	if c.Node == t.localhost && t.status.RefreshedAt.IsZero() && !t.startedAt.IsZero() {
		t.checkComplete(time.Now())
	}
}

// stagingInput returns the part of the status of an instance its records
// are made from: its availability, and of the resources holding addresses,
// their status, whether they are standby, their addresses, hostname and
// exposes.
//
// It is a copy, kept after the status is replaced, and what tells a status
// changing no record from one changing some.
func stagingInput(value instance.Status) instance.Status {
	input := instance.Status{Avail: value.Avail}
	for rid, rstat := range value.Resources {
		addrs := rstat.IPAddrs()
		if len(addrs) == 0 {
			continue
		}
		info := map[string]any{resource.IPAddrsInfoKey: slices.Clone(addrs)}
		if hostname, ok := rstat.Info[hostnameInfoKey].(string); ok && hostname != "" {
			info[hostnameInfoKey] = hostname
		}
		if exposes, ok := rstat.Info[exposeInfoKey].([]any); ok && len(exposes) > 0 {
			l := make([]any, 0, len(exposes))
			for _, expose := range exposes {
				if s, ok := expose.(string); ok {
					l = append(l, s)
				}
			}
			info[exposeInfoKey] = l
		}
		if input.Resources == nil {
			input.Resources = make(instance.ResourceStatuses)
		}
		input.Resources[rid] = resource.Status{
			Status:    rstat.Status,
			IsStandby: rstat.IsStandby,
			Info:      info,
		}
	}
	return input
}

// sameStagingInput says whether two values of stagingInput are the same.
func sameStagingInput(a, b instance.Status) bool {
	if a.Avail != b.Avail || len(a.Resources) != len(b.Resources) {
		return false
	}
	for rid, ra := range a.Resources {
		rb, ok := b.Resources[rid]
		if !ok || ra.Status != rb.Status || ra.IsStandby != rb.IsStandby {
			return false
		}
		if !slices.Equal(ra.IPAddrs(), rb.IPAddrs()) {
			return false
		}
		if ra.Info[hostnameInfoKey] != rb.Info[hostnameInfoKey] {
			return false
		}
		ea, _ := ra.Info[exposeInfoKey].([]any)
		eb, _ := rb.Info[exposeInfoKey].([]any)
		if !slices.Equal(ea, eb) {
			return false
		}
	}
	return true
}

func (t *Manager) setInput(p naming.Path, node string, input instance.Status) {
	if t.inputs == nil {
		t.inputs = make(map[naming.Path]map[string]instance.Status)
	}
	if t.inputs[p] == nil {
		t.inputs[p] = make(map[string]instance.Status)
	}
	t.inputs[p][node] = input
}

func (t *Manager) delInput(p naming.Path, node string) {
	delete(t.inputs[p], node)
	if len(t.inputs[p]) == 0 {
		delete(t.inputs, p)
		delete(t.stale, p)
	}
}

// markStale has the records of the instances of the object staged again on
// the next status of one of them.
func (t *Manager) markStale(p naming.Path) {
	if _, ok := t.inputs[p]; !ok {
		return
	}
	if t.stale == nil {
		t.stale = make(map[naming.Path]struct{})
	}
	t.stale[p] = struct{}{}
}

func (t *Manager) markAllStale() {
	for p := range t.inputs {
		t.markStale(p)
	}
}

// stageObject stages every instance of the object.
//
// Whether an address answers for the object is decided across the instances,
// so an instance changing can change what another instance publishes: an
// address is only the object's own while every instance reports the same one.
func (t *Manager) stageObject(p naming.Path) {
	delete(t.stale, p)
	addrs := t.objectAddrs(p)
	for node, input := range t.inputs[p] {
		t.stageInstance(p, node, input, addrs)
	}
}

// objectAddr is what the instances of an object report for one resource.
type objectAddr struct {
	// addr is the address every instance reports, and "" when they do not all
	// report the same one.
	addr string

	// owner is the node staging the record of a shared address, so the zone
	// holds it once and not once per instance.
	owner string
}

// addrKey names the address of a rank of a resource, one of the guest of a
// container on several networks.
func addrKey(rid string, rank int) string {
	if rank == 0 {
		return rid
	}
	return fmt.Sprintf("%s!%d", rid, rank)
}

// objectAddrs reports, per resource, whether every instance of the object
// names the same address.
//
// An address that is the same everywhere is the object's own: there is no
// question of which instance it belongs to, so the object answers with it
// whatever the instances are doing. A scoped address differs per instance and
// only the instances serving the object may answer with theirs.
//
// The instances are the ones a status was handled of, not the ones of the
// cache of the statuses, which may be ahead of the events.
func (t *Manager) objectAddrs(p naming.Path) map[string]objectAddr {
	byRID := make(map[string]map[string]string)
	note := func(nodename string, st instance.Status) {
		for rid, rstat := range st.Resources {
			for rank, addr := range rstat.IPAddrs() {
				key := addrKey(rid, rank)
				if byRID[key] == nil {
					byRID[key] = make(map[string]string)
				}
				byRID[key][nodename] = addr
			}
		}
	}
	for node, input := range t.inputs[p] {
		note(node, input)
	}

	addrs := make(map[string]objectAddr, len(byRID))
	for rid, byNode := range byRID {
		var (
			addr  string
			owner string
		)
		for nodename, a := range byNode {
			if addr == "" {
				addr, owner = a, nodename
				continue
			}
			if a != addr {
				addr, owner = "", ""
				break
			}
			if nodename < owner {
				owner = nodename
			}
		}
		addrs[rid] = objectAddr{addr: addr, owner: owner}
	}
	return addrs
}

func (t *Manager) stageInstance(path naming.Path, node string, value instance.Status, objectAddrs map[string]objectAddr) {
	c := &msgbus.InstanceStatusUpdated{Path: path, Node: node, Value: value}
	key := t.stateKey(c.Path, c.Node)
	name := naming.NewFQDN(c.Path, t.dnsZone()).String() + "."
	nameOnNode := fmt.Sprintf("%s.%s.%s.%s.node.%s.", c.Path.Name, c.Path.Namespace, c.Path.Kind, c.Node, t.dnsZone())
	newRecordsMap := make(map[recordKey]Record)
	existingRecordsMap := t.state[key]

	stage := func(record Record) {
		if err := checkRecord(record); err != nil {
			t.warnInvalidRecord(c.Path, c.Node, record, err)
			return
		}
		recKey := record.Key()

		// Check if this record already exists (by identity, not by TTL/DomainID)
		if existingRecord, ok := existingRecordsMap[recKey]; !ok {
			// New record, publish update
			t.pubUpdated(record, c.Path, c.Node)
		} else if existingRecord != record {
			// Record exists but has changed (TTL or DomainID difference)
			t.pubUpdated(record, c.Path, c.Node)
		}
		// Store in new records map (preserves the full Record with current TTL/DomainID)
		newRecordsMap[recKey] = record
	}
	stageSRV := func(s string) error {
		expose, err := ParseExpose(s)
		if err != nil {
			return err
		}
		stage(Record{
			Name:     fmt.Sprintf("_%d._%s.%s", expose.FrontendPort, expose.Network, name),
			DomainID: -1,
			Type:     "SRV",
			TTL:      60,
			Content:  fmt.Sprintf("%d %d %d %s", defaultPrio, defaultWeight, expose.BackendPort, nameOnNode),
		})
		return nil
	}
	stageSRVs := func(rid string, r resource.Status) {
		i, ok := r.Info[exposeInfoKey]
		if !ok {
			return
		}
		switch exposes := i.(type) {
		case []any:
			for _, expose := range exposes {
				if s, ok := expose.(string); ok {
					if err := stageSRV(s); err != nil {
						t.log.Warnf("%s: %s: parse %s=%s: %s", c.Path, rid, exposeInfoKey, s, err)
					}
				}
			}
		}
	}
	// isInstanceServing says whether this instance is one a client should be
	// sent to. It is asked of a standby address only, for the reason below.
	//
	// Frozen does not enter into it: a frozen object stays fully usable by
	// its clients, and freezing does not change the availability this reads.
	isInstanceServing := c.Value.Avail.Is(status.Up, status.Warn, status.StandbyUpWithUp)

	for rid, rstat := range c.Value.Resources {
		// answersForObject says whether this address is one the object's own
		// name resolves to.
		//
		// A resource that is down serves no address, which is what keeps the
		// scoped address of a stopped instance out of the zone.
		//
		// An address kept plumbed on every node cannot say which node serves
		// it: a standby resource is up everywhere by design, so a failover
		// object whose ipaddr is scoped exposes a different address on each
		// node and all of them look alike. There the instance says which one
		// answers for the object.
		//
		// A resource that is not standby is asked nothing more. It is up only
		// where the instance runs, and it stays up when another resource of
		// the same instance dies: a failed database must not make the address
		// unresolvable, or the outage reads as a name resolution problem.
		answersForObject := rstat.Status.Is(status.Up, status.StandbyUp, status.Warn) &&
			(!rstat.IsStandby || isInstanceServing)

		resourceAnswers := answersForObject
		addrs := rstat.IPAddrs()
		for rank, ipAddr := range addrs {
			// An address every instance names is the object's own. There is no
			// question of which instance it belongs to, so the object answers
			// with it whatever the instances are doing - a stopped object keeps
			// resolving, and a client is told the connection is refused rather
			// than that the name does not exist. One instance stages it, so the
			// zone holds the address once and not once per instance.
			answersForObject := resourceAnswers
			if shared, ok := objectAddrs[addrKey(rid, rank)]; ok && shared.addr != "" {
				answersForObject = shared.owner == node
			}

			ip := net.ParseIP(ipAddr)
			if ip == nil {
				continue
			}
			isIPV4 := ip.To4() != nil
			var aType, ptrType string
			if isIPV4 {
				aType = "A"
				ptrType = "PTR"
			} else {
				aType = "AAAA"
				ptrType = "PTR"
			}
			getResNames := func() (string, string) {
				if i, ok := rstat.Info[hostnameInfoKey]; ok {
					hostname, _ := i.(string)
					if isNameUnder(hostname, name) {
						// A hostname naming the object already, or a name
						// under it, is the name of the address: appending the
						// object name doubled it. Any other hostname is put
						// under the object name, as the object's to name: one
						// in the cluster domain, as the cluster apex, a
						// nameserver or the name of another object, would
						// publish the address under a name the object does
						// not own.
						return strings.TrimSuffix(hostname, ".") + ".", ""
					}
					if hostname != "" {
						resName := hostname + "." + name
						resNameOnNode := hostname + "." + nameOnNode
						return resName, resNameOnNode
					}
				}
				if id, err := resourceid.Parse(rid); err == nil {
					resName := id.Index() + "." + name
					resNameOnNode := id.Index() + "." + nameOnNode
					return resName, resNameOnNode
				}
				return "", ""
			}
			resName, resNameOnNode := getResNames()

			// The node agnostic names answer for the object, so they answer with
			// the addresses serving it and no others.
			if answersForObject {
				// Add a direct record (node agnostic)
				stage(Record{
					Name:     name,
					DomainID: -1,
					Type:     aType,
					TTL:      60,
					Content:  ipAddr,
				})
				if resName != "" {
					stage(Record{
						Name:     resName,
						DomainID: -1,
						Type:     aType,
						TTL:      60,
						Content:  ipAddr,
					})
					// Add a reverse record (node agnostic)
					stage(Record{
						Name:     reverseAddr(ip),
						DomainID: -1,
						Type:     ptrType,
						TTL:      60,
						Content:  resName,
					})
				} else {
					// Add a reverse record (node agnostic)
					stage(Record{
						Name:     reverseAddr(ip),
						DomainID: -1,
						Type:     ptrType,
						TTL:      60,
						Content:  name,
					})
				}
			}

			// The node affine names answer for the instance on one node, which is
			// the address that node would serve. They are published whatever the
			// instance is doing, as they were before the availability was read
			// here at all.
			// Add a direct record (node affine)
			stage(Record{
				Name:     nameOnNode,
				DomainID: -1,
				Type:     aType,
				TTL:      60,
				Content:  ipAddr,
			})
			if resNameOnNode != "" {
				stage(Record{
					Name:     resNameOnNode,
					DomainID: -1,
					Type:     aType,
					TTL:      60,
					Content:  ipAddr,
				})
				// Add a reverse record (node affine)
				stage(Record{
					Name:     reverseAddr(ip),
					DomainID: -1,
					Type:     ptrType,
					TTL:      60,
					Content:  resNameOnNode,
				})
			} else {
				// Add a reverse record (node affine)
				stage(Record{
					Name:     reverseAddr(ip),
					DomainID: -1,
					Type:     ptrType,
					TTL:      60,
					Content:  nameOnNode,
				})
			}
		}

		if len(addrs) > 0 {
			stageSRVs(rid, rstat)
		}
	}

	// Delete records that no longer exist
	for recordKey, existingRecord := range existingRecordsMap {
		if _, ok := newRecordsMap[recordKey]; !ok {
			t.pubDeleted(existingRecord, c.Path, c.Node)
		}
	}

	t.setStateRecords(key, newRecordsMap)
}

// isNameUnder says whether the name is the parent name, or a name under it,
// the trailing dots aside.
func isNameUnder(name, parent string) bool {
	name = strings.TrimSuffix(name, ".")
	parent = strings.TrimSuffix(parent, ".")
	return name == parent || strings.HasSuffix(name, "."+parent)
}

func (t *Manager) onCmdGetZone(c cmdGetZone) {
	c.errC <- nil
	c.resp <- t.zoneOf(c.sees)
}

func (t *Manager) zone() Zone {
	return t.zoneOf(nil)
}

// zoneOf returns the records of the cluster, and the ones of the objects of
// the namespaces sees says, every one's when nil.
func (t *Manager) zoneOf(sees func(namespace string) bool) Zone {
	zone := t.clusterRecordZone()
	seen := make(map[recordKey]bool)
	for key, recordMap := range t.state {
		if sees != nil {
			p, err := naming.ParsePath(key.path)
			if err != nil || !sees(p.Namespace) {
				continue
			}
		}
		for _, record := range recordMap {
			key := record.Key()
			if !seen[key] {
				zone = append(zone, record)
				seen[key] = true
			}
		}
	}
	return zone
}

// clusterRecordZone returns the cluster level records: the SOA and the NS of
// the cluster zone and of the reverse zones, and the address of each
// configured nameserver.
func (t *Manager) clusterRecordZone() Zone {
	zoneName := t.dnsZone() + "."
	zone := t.zoneApex(zoneName)
	for i, dns := range t.clusterConfig.DNS {
		recordType := "A"
		if ip := net.ParseIP(dns); ip != nil && ip.To4() == nil {
			recordType = "AAAA"
		}
		zone = append(zone, Record{
			Name:     t.nsName(i),
			DomainID: -1,
			Type:     recordType,
			TTL:      60,
			Content:  dns,
		})
	}
	for _, name := range t.zones() {
		zone = append(zone, t.zoneApex(name+".")...)
	}
	return zone
}

// dnsZone returns the apex of the cluster zone, without its final dot:
// cluster.dns_zone, else the cluster name.
func (t *Manager) dnsZone() string {
	return t.clusterConfig.Zone()
}

// nsName returns the name of the configured nameserver at index i.
func (t *Manager) nsName(i int) string {
	return fmt.Sprintf("ns%d.%s.", i+1, t.dnsZone())
}

// zoneApex returns the SOA of a zone, once, and its NS, one per configured
// nameserver, none when no nameserver is configured.
func (t *Manager) zoneApex(zoneName string) Zone {
	zone := make(Zone, 0, len(t.clusterConfig.DNS)+1)
	if len(t.clusterConfig.DNS) == 0 {
		return zone
	}
	soaContent := fmt.Sprintf("%s %s %d %d %d %d %d", t.nsName(0), t.soaContact(), serial, refresh, retry, int(t.zoneExpire().Seconds()), minimum)
	zone = append(zone, Record{
		Name:     zoneName,
		DomainID: -1,
		Type:     "SOA",
		TTL:      60,
		Content:  soaContent,
	})
	for i := range t.clusterConfig.DNS {
		zone = append(zone, Record{
			Name:     zoneName,
			DomainID: -1,
			Type:     "NS",
			TTL:      3600,
			Content:  t.nsName(i),
		})
	}
	return zone
}

// soaContact returns the mailbox the SOA of the cluster zones names, as a
// domain name: cluster.dns_contact, its local part dots escaped, or the
// hostmaster of the cluster zone.
func (t *Manager) soaContact() string {
	return soaRName(t.clusterConfig.DNSContact, t.dnsZone())
}

// soaRName returns the mailbox as the SOA writes it, a domain name whose
// first label is the local part, as dns-admin.example.com. for
// dns-admin@example.com, the hostmaster of the zone when mailbox is empty.
// A mailbox without @ is taken as written so already.
func soaRName(mailbox, zone string) string {
	if mailbox == "" {
		return "hostmaster." + strings.TrimSuffix(zone, ".") + "."
	}
	local, domain, ok := strings.Cut(mailbox, "@")
	if !ok {
		return strings.TrimSuffix(mailbox, ".") + "."
	}
	return strings.ReplaceAll(local, ".", "\\.") + "." + strings.TrimSuffix(domain, ".") + "."
}

// zones returns the reverse zones the nameservers answer for.
func (t *Manager) zones() []string {
	if p := t.reverseZones.Load(); p != nil {
		return *p
	}
	return nil
}

// reverseZonesOf returns the reverse zones of the addresses the cluster
// networks hand out, which the nameservers answer the reverse lookups of,
// none when cluster.dns_reverse is false. Replaced by the tests.
var reverseZonesOf = func(cfg cluster.Config, log *plog.Logger) []string {
	if !cfg.DNSReverse {
		return nil
	}
	node, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		log.Warnf("reverse zones: %s", err)
		return nil
	}
	l := make([]string, 0)
	for _, nw := range network.Networks(node) {
		zones, err := network.ReverseZones(nw)
		if err != nil {
			log.Warnf("reverse zones of network %s: %s", nw.Name(), err)
			continue
		}
		for _, zone := range zones {
			if !slices.Contains(l, zone) {
				l = append(l, zone)
			}
		}
	}
	slices.Sort(l)
	return l
}

// setClusterRecords replaces the cluster level records in the name index
// with the ones the current cluster config yields.
func (t *Manager) setClusterRecords() {
	zones := reverseZonesOf(t.clusterConfig, t.log)
	t.reverseZones.Store(&zones)
	for _, record := range t.clusterRecords {
		t.delIndexRecord(record)
	}
	t.clusterRecords = t.clusterRecordZone()
	for _, record := range t.clusterRecords {
		t.addIndexRecord(record)
	}
}

// setStateRecords replaces the records of a state key, and keeps the name
// index in sync: only the records of this key are reindexed, so the cost
// doesn't grow with the number of objects in the cluster.
//
// A nil recordMap drops the state key.
//
// Records the same as the ones of the key are left alone: their zones keep
// their serial, and the nameservers transfer nothing. Every instance status
// update of every node stages its records again, a few times a minute in an
// idle cluster.
func (t *Manager) setStateRecords(key stateKey, recordMap map[recordKey]Record) {
	if maps.Equal(t.state[key], recordMap) {
		return
	}
	t.stateChanged = true
	for _, record := range t.state[key] {
		t.delIndexRecord(record)
	}
	for _, record := range recordMap {
		t.addIndexRecord(record)
	}
	if len(recordMap) > 0 {
		t.state[key] = recordMap
	} else {
		delete(t.state, key)
	}
}

// addIndexRecord adds a record to the name index
func (t *Manager) addIndexRecord(record Record) {
	t.nameIndex[record.Name] = append(t.nameIndex[record.Name], record)
	t.markDirty(record.Name)
}

// delIndexRecord removes one occurrence of record from the name index.
// The same record can be indexed more than once, when several state keys
// or several nameservers yield it, so the other occurrences are kept.
func (t *Manager) delIndexRecord(record Record) {
	records, ok := t.nameIndex[record.Name]
	if !ok {
		return
	}
	t.markDirty(record.Name)
	key := record.Key()
	for i, indexed := range records {
		if indexed.Key() != key {
			continue
		}
		records[i] = records[len(records)-1]
		records = records[:len(records)-1]
		if len(records) == 0 {
			delete(t.nameIndex, record.Name)
		} else {
			t.nameIndex[record.Name] = records
		}
		return
	}
}

func uitoa(val uint) string {
	if val == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf) - 1
	for val >= 10 {
		q := val / 10
		buf[i] = byte('0' + val - q*10)
		i--
		val = q
	}
	buf[i] = byte('0' + val)
	return string(buf[i:])
}

func reverseAddr(ip net.IP) (arpa string) {
	if ip.To4() != nil {
		return uitoa(uint(ip[15])) + "." + uitoa(uint(ip[14])) + "." + uitoa(uint(ip[13])) + "." + uitoa(uint(ip[12])) + ".in-addr.arpa."
	}

	buf := make([]byte, 0, len(ip)*4+len("ip6.arpa."))
	for i := len(ip) - 1; i >= 0; i-- {
		v := ip[i]
		buf = append(buf, hexDigit[v&0xF])
		buf = append(buf, '.')
		buf = append(buf, hexDigit[v>>4])
		buf = append(buf, '.')
	}
	buf = append(buf, "ip6.arpa."...)
	return string(buf)
}
