// Package dns is responsible for the cluster dns zone management.
//
// This zone contains the records needed to address a svc with
// cni ip addresses, which are randomly changing on restart.
package dns

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/draincommand"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	Record struct {
		Name     string `json:"qname"`
		Type     string `json:"qtype"`
		TTL      int    `json:"ttl"`
		Content  string `json:"content"`
		DomainID int    `json:"domain_id"`
	}
	Zone []Record

	stateKey struct {
		path string
		node string
	}

	Manager struct {
		drainDuration time.Duration

		// state is a map indexed by object path where the key is a zone fragment regrouping all records created for this object.
		// Using this map layout permits fast records drop on InstanceStatusDeleted and safeguards against duplicate records.
		// The zone data is obtained by merging all map values.
		state map[stateKey]map[recordKey]Record

		// nameIndex maps record names to their records for O(1) lookups.
		// It is maintained incrementally: a state change only reindexes
		// the records of the state key it changes, and a cluster config
		// change only the cluster records.
		nameIndex map[string][]Record

		// clusterRecords is the cluster level records (zone SOA, nameservers
		// NS and A) currently indexed in nameIndex.
		clusterRecords Zone

		// reverseZones are the reverse zones the nameservers answer for,
		// read by the backend socket handlers, which run apart.
		reverseZones atomic.Pointer[[]string]

		// served is the zones served, built again when the zone of the
		// cluster or the reverse zones change, see servedZones.
		served servedZonesCache

		clusterConfig cluster.Config
		ctx           context.Context
		cancel        context.CancelFunc
		cmdC          chan any
		publisher     pubsub.Publisher
		log           *plog.Logger
		startedAt     time.Time

		pendingCtx    context.Context
		pendingCancel context.CancelFunc

		sub   *pubsub.Subscription
		subQS pubsub.QueueSizer

		wg sync.WaitGroup

		// status is the daemon dns subsystem status
		//    - state: "running" when started, or ""
		//    - configured_at: is the time of last chown on dns socket
		//    - updated_at: is the time of last update (chown on dns socket or NameServers)
		//    - NameServers: is the list of name servers from the cluster dns configuration
		status daemonsubsystem.Dns

		localhost string

		// inputs is, per object and node, what the records of the
		// instance are made from: the part of its last status the
		// staging reads, see stagingInput. An instance of an orphan
		// has none.
		inputs map[naming.Path]map[string]instance.Status

		// stale are the objects to stage again on the next status of
		// one of their instances, whatever it holds.
		stale map[naming.Path]struct{}

		// orphans are the instances whose records stay published while
		// their node is away.
		orphans map[stateKey]orphan

		// nodesBack are the nodes holding orphans back answering their
		// objects, and since when.
		nodesBack map[string]time.Time

		// serial is the counter the serials of the zones take their
		// value from, serialReserved the value reserved on disk it
		// stays below.
		serial         uint32
		serialReserved uint32

		// zoneSerials are the serials of the zones served, dirtyZones
		// the zones changed since their serial was given.
		zoneSerials map[string]uint32
		dirtyZones  map[string]struct{}

		// primaryAddrC hands the address to serve the zones on to the
		// primary listener.
		primaryAddrC chan string

		// primaryUID is listener.dns_uid, the user the primary answers
		// beside root, read by the goroutines of the listener.
		primaryUID atomic.Int64

		// refusals says the users the primary refuses.
		refusals refusalLog

		// refusedClients are the udp clients the primary refused lately.
		refusedClients refusedCache

		// invalidNames are the records of instances refused for their
		// names, said once.
		invalidNames map[string]struct{}

		// nameserverAsked says the nameserver of the node told its
		// serials once, or had none to tell: the zones are not complete
		// before.
		nameserverAsked bool

		// stateChanged says the records published changed since they
		// were last saved.
		stateChanged bool

		// nodesSaved are the peers whose instances the records hold
		// all of: the ones the file read at start held all of, and the
		// ones that published their zones refreshed since.
		nodesSaved map[string]struct{}

		// zoneRRCache are the records of the zones as last built, by
		// zone, with the serial they were built for.
		zoneRRCache map[string]zoneRRsCache
	}

	cmdGetZone struct {
		errC
		resp chan Zone

		// sees says whether the records of the objects of a namespace
		// are given, every one's when nil.
		sees func(namespace string) bool
	}

	errC draincommand.ErrC

	zoneRRsCache struct {
		serial uint32
		rrs    []dns.RR
	}
)

var (
	cmdC chan any
)

func init() {
	cmdC = make(chan any)
}

func NewManager(d time.Duration, subQS pubsub.QueueSizer) *Manager {
	return &Manager{
		cmdC:          make(chan any),
		drainDuration: d,
		state:         make(map[stateKey]map[recordKey]Record),
		nameIndex:     make(map[string][]Record),
		orphans:       make(map[stateKey]orphan),
		nodesBack:     make(map[string]time.Time),
		nodesSaved:    make(map[string]struct{}),
		zoneSerials:   make(map[string]uint32),
		dirtyZones:    make(map[string]struct{}),
		primaryAddrC:  make(chan string, 1),
		subQS:         subQS,

		status: daemonsubsystem.Dns{
			Status:      daemonsubsystem.Status{ID: "dns", CreatedAt: time.Now()},
			Nameservers: make([]string, 0),
		},
		localhost: hostname.Hostname(),
	}
}

// Start launches the dns worker goroutine
func (t *Manager) Start(parent context.Context) error {
	t.log = plog.NewDefaultLogger().WithPrefix("daemon: dns: ").Attr("pkg", "daemon/dns")
	t.log.Infof("starting")
	t.ctx, t.cancel = context.WithCancel(parent)
	t.publisher = pubsub.PubFromContext(t.ctx)

	t.status.State = "running"

	t.startSubscriptions()
	t.clusterConfig = *cluster.ConfigData.Get()
	t.setClusterRecords()
	t.status.ConfiguredAt = time.Now()

	// The socket the daemon served the pdns nameserver of the DNS template
	// v3 on, left by a former version.
	if err := os.Remove(filepath.Join(rawconfig.DNSDir(), "pdns.sock")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.log.Warnf("remove the former pdns backend socket: %s", err)
	}

	t.loadSerial()
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.runPrimary(t.ctx)
	}()
	t.pushPrimaryAddr()

	t.wg.Add(1)
	go func() {
		defer func() {
			if err := t.sub.Stop(); err != nil && !errors.Is(err, context.Canceled) {
				t.log.Errorf("subscription stop: %s", err)
			}
			t.status.State = ""
			t.publishSubsystemDnsUpdated()
			draincommand.Do(t.cmdC, t.drainDuration)
			t.wg.Done()
		}()
		t.worker()
	}()

	// start serving
	cmdC = t.cmdC

	t.log.Infof("started")
	return nil
}

func (t *Manager) Stop() error {
	t.log.Infof("stopping")
	defer t.log.Infof("stopped")
	t.cancel()
	t.wg.Wait()
	return nil
}

func (t *Manager) startSubscriptions() {
	sub := pubsub.SubFromContext(t.ctx, "daemon.dns", t.subQS)
	sub.AddFilter(&msgbus.AuditStart{})
	sub.AddFilter(&msgbus.AuditStop{})
	sub.AddFilter(&msgbus.InstanceStatusUpdated{})
	sub.AddFilter(&msgbus.InstanceStatusDeleted{})
	sub.AddFilter(&msgbus.ClusterConfigUpdated{})
	sub.AddFilter(&msgbus.NodeMonitorUpdated{})
	sub.AddFilter(&msgbus.InstanceConfigDeleted{})
	sub.AddFilter(&msgbus.ForgetPeer{})
	sub.Start()
	t.sub = sub
}

// worker watch for local dns updates
func (t *Manager) worker() {
	defer t.log.Tracef("done")

	t.loadRecords()
	for _, v := range instance.StatusData.GetAll() {
		t.onInstanceStatusUpdated(&msgbus.InstanceStatusUpdated{Node: v.Node, Path: v.Path, Value: *v.Value})
	}

	t.startedAt = time.Now()

	orphanSweep := time.NewTicker(orphanSweepInterval)
	defer orphanSweep.Stop()

	for {
		select {
		case <-t.ctx.Done():
			t.saveRecords()
			return
		case now := <-orphanSweep.C:
			t.expireOrphans(now)
			t.expireUnheardOrphans(now)
			t.checkComplete(now)
			t.saveRecords()
		case i := <-t.sub.C:
			switch c := i.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(c.Q, c.Subsystems, "dns")
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(c.Q, c.Subsystems, "dns")
			case *msgbus.InstanceStatusUpdated:
				t.onInstanceStatusUpdated(c)
			case *msgbus.InstanceStatusDeleted:
				t.onInstanceStatusDeleted(c)
			case *msgbus.ClusterConfigUpdated:
				t.onClusterConfigUpdated(c)
			case *msgbus.NodeMonitorUpdated:
				t.onNodeMonitorUpdated(c)
			case *msgbus.InstanceConfigDeleted:
				t.onInstanceConfigDeleted(c)
			case *msgbus.ForgetPeer:
				t.onForgetPeer(c)
			}
		case i := <-t.cmdC:
			switch c := i.(type) {
			case cmdGetZone:
				t.onCmdGetZone(c)
			case cmdPrimary:
				t.onCmdPrimary(c)
			case cmdPrimaryState:
				t.onCmdPrimaryState(c)
			case cmdNameserverSerials:
				t.onCmdNameserverSerials(c)
			}
		}
		t.flushDirtyZones()
	}
}

func (t *Manager) publishSubsystemDnsUpdated() {
	t.status.UpdatedAt = time.Now()
	t.status.Nameservers = append([]string{}, t.clusterConfig.DNS...)
	daemonsubsystem.DataDns.Set(t.localhost, t.status.DeepCopy())
	t.publisher.Pub(&msgbus.DaemonDnsUpdated{Node: t.localhost, Value: *t.status.DeepCopy()}, pubsub.Label{"node", t.localhost})
}

func GetZone() Zone {
	return GetZoneOf(nil)
}

// GetZoneOf returns the zone with the records of the objects of the
// namespaces sees says, the records of the cluster, its apex and its
// nameservers, which name no object, with them. Every object's are given
// when sees is nil.
func GetZoneOf(sees func(namespace string) bool) Zone {
	err := make(chan error, 1)
	c := cmdGetZone{
		errC: err,
		resp: make(chan Zone),
		sees: sees,
	}
	cmdC <- c
	if <-err != nil {
		return Zone{}
	}
	return <-c.resp
}

func (t Zone) Render() string {
	type widthsMap struct {
		Name int
		Type int
		TTL  int
	}
	var (
		widths widthsMap
	)
	for _, record := range t {
		if n := len(record.Name) + 1; n > widths.Name {
			widths.Name = n
		}
		if n := len(record.Type) + 1; n > widths.Type {
			widths.Type = n
		}
		if n := len(fmt.Sprint(record.TTL)) + 1; n > widths.TTL {
			widths.TTL = n
		}
	}
	lines := make([]string, len(t))
	for i, record := range t {
		lineFormat := "%-" + fmt.Sprint(widths.Name) + "s  IN  %-" + fmt.Sprint(widths.Type) + "s %-" + fmt.Sprint(widths.TTL) + "d %s\n"
		lines[i] = fmt.Sprintf(lineFormat, record.Name, record.Type, record.TTL, record.Content)
	}
	sort.Sort(sort.StringSlice(lines))
	return strings.Join(lines, "")
}
