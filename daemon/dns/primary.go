package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/netutil"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/discovered"
	"github.com/opensvc/om3/v3/util/netif"
)

// The daemon is the primary of the cluster zones for the nameserver of its
// node, as the Unbound of the DNS template v4: it answers the SOA queries
// and the zone transfers of the cluster zone and of the reverse zones of the
// cluster networks on listener.dns_addr and listener.dns_port, to root and
// to the user of listener.dns_uid, refuses any other query, and notifies the
// nameserver, on the addresses of cluster.dns the node holds, at each change
// of a zone. The nameserver keeps answering from its copy while the daemon
// is down, up to the expiry of the zone.
//
// The serial of a zone is the value of a counter of the node at the last
// change of the zone, a counter which never goes back: it grows by one at
// each change, and never stays behind the time in seconds, and the values
// it may reach are reserved on disk by blocks, so a restarted daemon starts
// past any value it gave, its file lost included while the clock holds. A
// nameserver receiving a serial lower than its copy's keeps its copy.
//
// The zones are served once complete, the daemon refusing every query until
// then, so a nameserver keeps its copy rather than taking a zone missing
// names: once the zones hold every instance of the node, its statuses
// posted since the daemon started, and every peer published as much, or
// was given node.rejoin_grace_period.
//
// A port the daemon can not bind fails nothing: the daemon goes on, the
// error said in the dns subsystem status, and binds it again every
// primaryRetryInterval.

type (
	// cmdPrimary asks the manager the answer to a query of the primary.
	cmdPrimary struct {
		errC
		qname string
		qtype uint16
		resp  chan primaryAnswer
	}

	// cmdPrimaryState tells the manager the state of the primary listener.
	cmdPrimaryState struct {
		addr string
		err  error
	}

	// primaryAnswer is the answer of the primary to a query: the SOA of the
	// zone, and its records for a transfer, unless the rcode refuses it.
	primaryAnswer struct {
		rcode   int
		soa     dns.RR
		records []dns.RR
	}
)

var (
	// primaryRetryInterval is the delay between two binds of a primary
	// address that failed. A variable for the tests.
	primaryRetryInterval = 10 * time.Second

	// serialReserve is the count of serials reserved on disk at once.
	serialReserve uint32 = 1000

	// transferChunk is the count of records of a zone transfer message.
	transferChunk = 300

	// primaryConcurrency is the count of queries the primary handles at
	// once, the others dropped.
	primaryConcurrency = 32

	// primaryTCPConns is the count of tcp connections of root and the
	// nameserver of the node the primary holds at once, the others
	// waiting to be accepted.
	primaryTCPConns = 32

	// primaryShutdownTimeout bounds the wait for the queries in progress
	// when the primary stops serving.
	primaryShutdownTimeout = 5 * time.Second

	// sendNotify notifies the nameserver at target, address:port, of a
	// change of the zone, from the loopback, the address its primary has.
	// A variable for the tests.
	sendNotify = func(zone, target string) error {
		host, _, err := net.SplitHostPort(target)
		if err != nil {
			return err
		}
		local := "127.0.0.1"
		if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
			local = "::1"
		}
		m := new(dns.Msg)
		m.SetNotify(zone)
		c := &dns.Client{
			Timeout: time.Second,
			Dialer:  &net.Dialer{Timeout: time.Second, LocalAddr: &net.UDPAddr{IP: net.ParseIP(local)}},
		}
		_, _, err = c.Exchange(m, target)
		return err
	}
)

// serialFile is the file the serials reserved are recorded in.
func serialFile() string {
	return filepath.Join(rawconfig.DNSDir(), "serial")
}

// loadSerial starts the counter of the serials past any value it gave, and
// past the time in seconds.
func (t *Manager) loadSerial() {
	t.serial = uint32(time.Now().Unix())
	if b, err := os.ReadFile(serialFile()); err == nil && len(b) == 4 {
		if v := binary.BigEndian.Uint32(b); serialAfter(v, t.serial) {
			t.serial = v
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.log.Warnf("read the reserved serial: %s", err)
	}
	t.reserveSerials(t.serial)
}

// reserveSerials records on disk that the serials up to s plus the reserve
// may be given, synced before any of them is.
func (t *Manager) reserveSerials(s uint32) {
	t.serialReserved = s + serialReserve
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, t.serialReserved)
	if err := writeSynced(serialFile(), b); err != nil {
		t.log.Warnf("reserve the serials up to %d: %s", t.serialReserved, err)
	}
}

// writeSynced writes the file by a rename of a synced temporary file.
func writeSynced(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	// The rename is durable once the directory is synced.
	d, err := os.Open(filepath.Dir(p))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// nextSerial returns the next value of the counter of the serials.
func (t *Manager) nextSerial() uint32 {
	s := t.serial + 1
	if now := uint32(time.Now().Unix()); serialAfter(now, s) {
		s = now
	}
	if !serialAfter(t.serialReserved, s) {
		t.reserveSerials(s)
	}
	t.serial = s
	return s
}

// servedZonesCache is the zones served, and the zone of the cluster and the
// reverse zones they were built of.
type servedZonesCache struct {
	zone    string
	reverse []string
	zones   []string
}

// servedZones returns the zones the primary serves, as absolute names, read
// only: the list is shared by the calls until the zone of the cluster or the
// reverse zones change, as every record indexed asks the zone of its name.
func (t *Manager) servedZones() []string {
	zone, reverse := t.dnsZone(), t.zones()
	if c := t.served; c.zones != nil && c.zone == zone && slices.Equal(c.reverse, reverse) {
		return c.zones
	}
	l := []string{zone + "."}
	for _, z := range reverse {
		l = append(l, strings.TrimSuffix(z, ".")+".")
	}
	t.served = servedZonesCache{zone: zone, reverse: slices.Clone(reverse), zones: l}
	return l
}

// zoneOfName returns the served zone the name is in, the longest one, empty
// when it is in none.
func (t *Manager) zoneOfName(name string) string {
	return zoneOfNameIn(name, t.servedZones())
}

// zoneOfNameIn returns the zone of zones the name is in, the longest, empty
// when none.
func zoneOfNameIn(name string, zones []string) string {
	name = strings.ToLower(dns.Fqdn(name))
	zone := ""
	for _, z := range zones {
		if name != z && !strings.HasSuffix(name, "."+z) {
			continue
		}
		if len(z) > len(zone) {
			zone = z
		}
	}
	return zone
}

// markDirty records the zone of the name as changed.
func (t *Manager) markDirty(name string) {
	zone := t.zoneOfName(name)
	if zone == "" {
		return
	}
	if t.dirtyZones == nil {
		t.dirtyZones = make(map[string]struct{})
	}
	t.dirtyZones[zone] = struct{}{}
}

// markAllDirty records every served zone as changed, as on a change of the
// cluster configuration.
func (t *Manager) markAllDirty() {
	for _, zone := range t.servedZones() {
		t.markDirty(zone)
	}
}

// flushDirtyZones gives the zones changed a new serial, and notifies the
// nameserver of the node of them once the zones are complete.
func (t *Manager) flushDirtyZones() {
	if len(t.dirtyZones) == 0 {
		return
	}
	if t.zoneSerials == nil {
		t.zoneSerials = make(map[string]uint32)
	}
	zones := make([]string, 0, len(t.dirtyZones))
	for zone := range t.dirtyZones {
		t.zoneSerials[zone] = t.nextSerial()
		zones = append(zones, zone)
	}
	clear(t.dirtyZones)
	if !t.status.CompletedAt.IsZero() {
		t.notifyZones(zones)
	}
}

// zoneSerial returns the serial of the zone.
func (t *Manager) zoneSerial(zone string) uint32 {
	if s, ok := t.zoneSerials[zone]; ok {
		return s
	}
	if t.zoneSerials == nil {
		t.zoneSerials = make(map[string]uint32)
	}
	t.zoneSerials[zone] = t.serial
	return t.serial
}

// notifyTargets returns the addresses the nameserver of the node listens on:
// the addresses of cluster.dns an interface of the node holds, on
// listener.dns_notify_port.
func (t *Manager) notifyTargets() []string {
	port := t.clusterConfig.Listener.DNSNotifyPort
	if port <= 0 {
		port = 53
	}
	local, _ := netif.SplitLocal(t.clusterConfig.DNS)
	l := make([]string, 0, len(local))
	for _, addr := range local {
		l = append(l, net.JoinHostPort(addr, strconv.Itoa(port)))
	}
	return l
}

// notifyZones notifies the nameserver of the node of the changes of the
// zones, apart from the manager loop.
func (t *Manager) notifyZones(zones []string) {
	targets := t.notifyTargets()
	if len(targets) == 0 || len(zones) == 0 {
		return
	}
	log := t.log
	go func() {
		for _, zone := range zones {
			for _, target := range targets {
				if err := sendNotify(zone, target); err != nil {
					log.Tracef("notify %s of the change of %s: %s", target, zone, err)
				}
			}
		}
	}()
}

// soaRR returns the SOA of the zone, with its serial.
func (t *Manager) soaRR(zone string) (dns.RR, error) {
	for _, record := range t.nameIndex[zone] {
		if record.Type != "SOA" {
			continue
		}
		return rrOf(record, t.zoneSerial(zone))
	}
	return nil, fmt.Errorf("no SOA for %s", zone)
}

// zoneRRs returns the records of the zone but its SOA, each once, sorted,
// built once per serial of the zone: the transfers of a zone not changed
// share them, the records read only.
func (t *Manager) zoneRRs(zone string) []dns.RR {
	serial := t.zoneSerial(zone)
	if c, ok := t.zoneRRCache[zone]; ok && c.serial == serial {
		return c.rrs
	}
	zones := t.servedZones()
	seen := make(map[recordKey]struct{})
	records := make([]Record, 0)
	for name, l := range t.nameIndex {
		if zoneOfNameIn(name, zones) != zone {
			continue
		}
		for _, record := range l {
			if record.Type == "SOA" {
				continue
			}
			if _, ok := seen[record.Key()]; ok {
				continue
			}
			seen[record.Key()] = struct{}{}
			records = append(records, record)
		}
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
	rrs := make([]dns.RR, 0, len(records))
	for _, record := range records {
		rr, err := rrOf(record, 0)
		if err != nil {
			t.log.Warnf("zone %s: skip the record %s %s %s: %s", zone, record.Name, record.Type, record.Content, err)
			continue
		}
		rrs = append(rrs, rr)
	}
	if t.zoneRRCache == nil {
		t.zoneRRCache = make(map[string]zoneRRsCache)
	}
	t.zoneRRCache[zone] = zoneRRsCache{serial: serial, rrs: rrs}
	return rrs
}

// primaryAnswerOf returns the answer of the primary to the query: the SOA of
// a served zone, and its records for a transfer, once the zones are
// complete, refused otherwise.
func (t *Manager) primaryAnswerOf(qname string, qtype uint16) primaryAnswer {
	zone := strings.ToLower(dns.Fqdn(qname))
	if t.zoneOfName(zone) != zone || t.status.CompletedAt.IsZero() {
		return primaryAnswer{rcode: dns.RcodeRefused}
	}
	switch qtype {
	case dns.TypeSOA, dns.TypeAXFR, dns.TypeIXFR:
	default:
		return primaryAnswer{rcode: dns.RcodeRefused}
	}
	soa, err := t.soaRR(zone)
	if err != nil {
		t.log.Warnf("%s", err)
		return primaryAnswer{rcode: dns.RcodeServerFailure}
	}
	answer := primaryAnswer{rcode: dns.RcodeSuccess, soa: soa}
	if qtype != dns.TypeSOA {
		answer.records = t.zoneRRs(zone)
	}
	return answer
}

func (t *Manager) onCmdPrimary(c cmdPrimary) {
	c.errC <- nil
	c.resp <- t.primaryAnswerOf(c.qname, c.qtype)
}

// askPrimary asks the manager the answer to the query.
func (t *Manager) askPrimary(ctx context.Context, qname string, qtype uint16) (primaryAnswer, error) {
	errC := make(chan error, 1)
	c := cmdPrimary{errC: errC, qname: qname, qtype: qtype, resp: make(chan primaryAnswer, 1)}
	select {
	case t.cmdC <- c:
	case <-ctx.Done():
		return primaryAnswer{}, ctx.Err()
	}
	select {
	case err := <-errC:
		if err != nil {
			return primaryAnswer{}, err
		}
	case <-ctx.Done():
		return primaryAnswer{}, ctx.Err()
	}
	select {
	case answer := <-c.resp:
		return answer, nil
	case <-ctx.Done():
		return primaryAnswer{}, ctx.Err()
	}
}

// servePrimary answers a query to the primary from root or the nameserver
// of the node: the SOA of a zone over udp and tcp, and its transfer over
// tcp, an IXFR answered with the whole zone. The tcp clients are checked as
// their connections are accepted. The queries the checks cost nothing to
// refuse are refused first, and a udp query of another user is answered
// nothing, as a query past the count the primary handles at once.
func (t *Manager) servePrimary(ctx context.Context, sem chan struct{}, w dns.ResponseWriter, r *dns.Msg) {
	_, udp := w.LocalAddr().(*net.UDPAddr)
	m := new(dns.Msg)
	m.SetReply(r)
	m.Authoritative = true
	if r.Opcode != dns.OpcodeQuery || len(r.Question) != 1 {
		m.Rcode = dns.RcodeRefused
		_ = w.WriteMsg(m)
		return
	}
	q := r.Question[0]
	switch q.Qtype {
	case dns.TypeSOA, dns.TypeAXFR, dns.TypeIXFR:
	default:
		m.Rcode = dns.RcodeRefused
		_ = w.WriteMsg(m)
		return
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		if !udp {
			_ = w.Close()
		}
		return
	}
	answer, err := t.askPrimary(ctx, q.Name, q.Qtype)
	if err != nil {
		m.Rcode = dns.RcodeServerFailure
		_ = w.WriteMsg(m)
		return
	}
	if answer.rcode != dns.RcodeSuccess {
		m.Rcode = answer.rcode
		_ = w.WriteMsg(m)
		return
	}
	if q.Qtype == dns.TypeSOA || udp {
		// A transfer asked over udp is answered the SOA: the client
		// compares the serial, then transfers over tcp.
		m.Answer = []dns.RR{answer.soa}
		_ = w.WriteMsg(m)
		return
	}
	// The channel holds every message of the transfer: a transfer the
	// client aborts returns at its first write error, reading the channel
	// no more, and must not leave this handler waiting to send, which the
	// shutdown of the listener waits for.
	rrs := append([]dns.RR{answer.soa}, answer.records...)
	ch := make(chan *dns.Envelope, len(rrs)/transferChunk+2)
	for i := 0; i < len(rrs); i += transferChunk {
		ch <- &dns.Envelope{RR: rrs[i:min(i+transferChunk, len(rrs))]}
	}
	ch <- &dns.Envelope{RR: []dns.RR{answer.soa}}
	close(ch)
	if err := new(dns.Transfer).Out(w, r, ch); err != nil {
		t.log.Warnf("transfer %s to %s: %s", q.Name, w.RemoteAddr(), err)
	}
	_ = w.Close()
}

// primaryAddr returns the address the primary is to serve on, empty when
// the zones are to be served to no nameserver: cluster.dns names none, or
// listener.dns_port is negative. A configuration decides it, not the
// addresses the node holds: no port is bound on a node of a cluster with no
// nameserver.
func (t *Manager) primaryAddr() string {
	if t.primaryOffReason() != "" {
		return ""
	}
	port := t.clusterConfig.Listener.DNSPort
	if port == 0 {
		port = 335
	}
	addr := t.clusterConfig.Listener.DNSAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	return net.JoinHostPort(addr, strconv.Itoa(port))
}

// primaryOffReason says why the zones are served to no nameserver, empty
// when they are.
func (t *Manager) primaryOffReason() string {
	switch {
	case len(t.clusterConfig.DNS) == 0:
		return "cluster.dns names no nameserver"
	case t.clusterConfig.Listener.DNSPort < 0:
		return "listener.dns_port is negative"
	}
	return ""
}

// pushPrimaryAddr hands the address to serve on to the primary listener,
// replacing one it has not read yet, and the user it answers beside root.
func (t *Manager) pushPrimaryAddr() {
	t.primaryUID.Store(int64(t.clusterConfig.Listener.DNSUID))
	addr := t.primaryAddr()
	select {
	case <-t.primaryAddrC:
	default:
	}
	t.primaryAddrC <- addr
}

// runPrimary serves the zones on the address the manager hands, binding it
// again every primaryRetryInterval while it can not, until ctx is done.
func (t *Manager) runPrimary(ctx context.Context) {
	var (
		addr    string
		servers []*dns.Server
		retryC  <-chan time.Time
	)
	sem := make(chan struct{}, primaryConcurrency)
	stop := func() {
		for _, srv := range servers {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), primaryShutdownTimeout)
			if err := srv.ShutdownContext(shutdownCtx); err != nil {
				t.log.Warnf("stop serving the zones on %s: %s", addr, err)
			}
			cancel()
		}
		servers = nil
	}
	report := func(addr string, err error) {
		select {
		case t.cmdC <- cmdPrimaryState{addr: addr, err: err}:
		case <-ctx.Done():
		}
	}
	bind := func() {
		retryC = nil
		if addr == "" {
			report("", nil)
			return
		}
		handler := dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) { t.servePrimary(ctx, sem, w, r) })
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			report(addr, err)
			retryC = time.After(primaryRetryInterval)
			return
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			_ = pc.Close()
			report(addr, err)
			retryC = time.After(primaryRetryInterval)
			return
		}
		servers = []*dns.Server{
			{PacketConn: peerPacketConn{PacketConn: pc, t: t}, Handler: handler},
			{Listener: netutil.LimitListener(peerListener{Listener: ln, t: t}, primaryTCPConns), Handler: handler},
		}
		for _, srv := range servers {
			go func(srv *dns.Server) {
				if err := srv.ActivateAndServe(); err != nil && ctx.Err() == nil {
					t.log.Warnf("serve the zones on %s: %s", addr, err)
				}
			}(srv)
		}
		report(addr, nil)
	}
	for {
		select {
		case <-ctx.Done():
			stop()
			return
		case a := <-t.primaryAddrC:
			if a == addr && (len(servers) > 0 || retryC != nil) {
				continue
			}
			stop()
			addr = a
			bind()
		case <-retryC:
			bind()
		}
	}
}

// unprivilegedPortStart returns the first port any user of the node may bind,
// net.ipv4.ip_unprivileged_port_start, 1024 on a kernel not saying it. A
// variable for the tests.
var unprivilegedPortStart = func() int {
	b, err := os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
	if err != nil {
		return 1024
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 1024
	}
	return v
}

// unprotectedPortWarning says, for the primary serving on addr, that its port
// is one any user of the node may bind, empty when it is privileged: the
// nameserver of the node trusts whoever answers there, and a user binding it
// while the daemon is down serves it the zones.
func unprotectedPortWarning(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return ""
	}
	if start := unprivilegedPortStart(); port >= start {
		return fmt.Sprintf("the port %d is not privileged, net.ipv4.ip_unprivileged_port_start being %d: any user of the node may bind it while the daemon is down, and serve the nameserver zones of its own", port, start)
	}
	return ""
}

// onCmdPrimaryState records the state of the primary listener in the dns
// subsystem status, saying a change of it once.
func (t *Manager) onCmdPrimaryState(c cmdPrimaryState) {
	errS := ""
	if c.err != nil {
		errS = c.err.Error()
	}
	primary := c.addr
	if c.err != nil {
		primary = ""
	}
	if c.addr == "" && c.err == nil {
		errS = t.primaryOffReason()
	}
	warning := ""
	if primary != "" {
		warning = unprotectedPortWarning(primary)
		errS = warning
	}
	if primary == t.status.Primary && errS == t.status.PrimaryError {
		return
	}
	switch {
	case c.err != nil:
		t.log.Warnf("can not serve the zones on %s, trying again every %s: %s", c.addr, primaryRetryInterval, c.err)
	case c.addr == "":
		t.log.Infof("serve the zones to no nameserver: %s", t.primaryOffReason())
		t.nameserverAsked = true
	default:
		t.log.Infof("serve the zones on %s", c.addr)
		if warning != "" {
			t.log.Warnf("%s", warning)
		}
		t.askNameserverSerials(t.ctx)
	}
	t.status.Primary = primary
	t.status.PrimaryError = errS
	t.publishSubsystemDnsUpdated()
}

// localRefreshed says whether every instance of the node posted its status
// since the daemon started, the objects of its configuration files all
// discovered: before, the node may hold instances the daemon does not know
// yet, and the zones would miss their names.
func (t *Manager) localRefreshed() bool {
	if !discovered.Settled() {
		return false
	}
	for p := range instance.ConfigData.GetByNode(t.localhost) {
		st := instance.StatusData.GetByPathAndNode(p, t.localhost)
		if st == nil || st.UpdatedAt.Before(t.startedAt) {
			return false
		}
	}
	return true
}

// peersRefreshed says whether every peer published its zones refreshed, or,
// past the grace period since the daemon started, has its instances in the
// records the daemon read at start, or was not heard from past the forget
// delay: a peer down otherwise would leave its names out of the zones while
// its containers run.
func (t *Manager) peersRefreshed(now time.Time, grace bool) bool {
	for _, nodename := range t.clusterConfig.Nodes {
		if nodename == t.localhost {
			continue
		}
		if d := daemonsubsystem.DataDns.Get(nodename); d != nil && !d.RefreshedAt.IsZero() {
			continue
		}
		if !grace {
			return false
		}
		if _, ok := t.nodesSaved[nodename]; ok {
			continue
		}
		if now.Sub(t.startedAt) >= t.forgetDelay() {
			continue
		}
		return false
	}
	return true
}

// checkComplete records the zones refreshed, then complete, and notifies the
// nameserver of the node of every zone once complete.
func (t *Manager) checkComplete(now time.Time) {
	if !t.status.CompletedAt.IsZero() {
		return
	}
	grace := now.Sub(t.startedAt) >= t.rejoinGracePeriod()
	change := false
	if t.status.RefreshedAt.IsZero() && (grace || t.localRefreshed()) {
		t.status.RefreshedAt = now
		change = true
		t.log.Infof("the zones hold every instance of the node")
	}
	if !t.status.RefreshedAt.IsZero() && t.nameserverAsked && t.peersRefreshed(now, grace) {
		t.status.CompletedAt = now
		change = true
		t.log.Infof("the zones are complete: serve them to the nameserver of the node")
		t.notifyZones(t.servedZones())
	}
	if change {
		t.publishSubsystemDnsUpdated()
	}
}
