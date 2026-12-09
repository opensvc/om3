package node

import (
	"sync"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/util/san"
)

type (
	Gen map[string]uint64

	Dataer interface {
		Config | Monitor | san.Paths | Stats | Status | Gen | PeerCompat | agentinfo.T | Trust
	}

	DataElement[T Dataer] struct {
		Node  string
		Value *T
	}

	// Data defines a shared holder for all nodes Dataer
	Data[T Dataer] struct {
		sync.RWMutex
		data map[string]*T
	}

	deepCopyer[T Dataer] interface {
		DeepCopy() *T
	}
)

var (
	// _ ensures implements the deepCopyer[] interface.
	_ deepCopyer[Config]      = (*Config)(nil)
	_ deepCopyer[Monitor]     = (*Monitor)(nil)
	_ deepCopyer[san.Paths]   = (*san.Paths)(nil)
	_ deepCopyer[Stats]       = (*Stats)(nil)
	_ deepCopyer[Status]      = (*Status)(nil)
	_ deepCopyer[Gen]         = (*Gen)(nil)
	_ deepCopyer[agentinfo.T] = (*agentinfo.T)(nil)
	_ deepCopyer[Trust]       = (*Trust)(nil)

	// ConfigData is the package data holder for all nodes Configs
	ConfigData *Data[Config]

	// MonitorData is the package data holder for all nodes Monitors
	MonitorData *Data[Monitor]

	// OsPathsData is the package data holder for all nodes Os paths data
	OsPathsData *Data[san.Paths]

	// StatsData is the package data holder for all nodes stats
	StatsData *Data[Stats]

	// StatusData is the package data holder for all nodes statuses
	StatusData *Data[Status]

	// GenData is the package data holder for all nodes statuses
	GenData *Data[Gen]

	// CompatData is the package data holder for the data format level
	// each peer says in its hb messages.
	CompatData *Data[PeerCompat]

	// AgentData is the package data holder for what the agent of each
	// node is.
	AgentData *Data[agentinfo.T]

	// TrustData is the package data holder for what each node says of
	// its cluster ca: its own trust, and the one its peers say in their
	// hb messages.
	TrustData *Data[Trust]
)

func NewData[T Dataer]() *Data[T] {
	return &Data[T]{
		data: make(map[string]*T),
	}
}

// Set add or update v for nodename
func (c *Data[T]) Set(nodename string, v *T) {
	c.Lock()
	defer c.Unlock()
	c.data[nodename] = v
}

// Unset existing stored value for nodename
func (c *Data[T]) Unset(nodename string) {
	c.Lock()
	defer c.Unlock()
	delete(c.data, nodename)
}

// GetByNode return the stored value for nodename or nil if not found
func (c *Data[T]) GetByNode(nodename string) *T {
	c.RLock()
	defer c.RUnlock()
	return deepCopy(c.data[nodename])
}

// GetAll returns all stored elements as list of DataElement[T]
func (c *Data[T]) GetAll() []DataElement[T] {
	c.RLock()
	result := make([]DataElement[T], 0)
	for nodename, v := range c.data {
		result = append(result, DataElement[T]{
			Node:  nodename,
			Value: deepCopy(v),
		})
	}
	c.RUnlock()
	return result
}

func DropNode(nodename string) {
	ConfigData.Unset(nodename)
	MonitorData.Unset(nodename)
	OsPathsData.Unset(nodename)
	StatusData.Unset(nodename)
	StatsData.Unset(nodename)
	GenData.Unset(nodename)
	CompatData.Unset(nodename)
	AgentData.Unset(nodename)
	TrustData.Unset(nodename)
}

// InitData reset package node data, it can be used for tests.
func InitData() {
	if ConfigData != nil {
		ConfigData.Lock()
		defer ConfigData.Unlock()
	}
	ConfigData = NewData[Config]()

	if MonitorData != nil {
		MonitorData.Lock()
		defer MonitorData.Unlock()
	}
	MonitorData = NewData[Monitor]()

	if OsPathsData != nil {
		OsPathsData.Lock()
		defer OsPathsData.Unlock()
	}
	OsPathsData = NewData[san.Paths]()

	if StatusData != nil {
		StatusData.Lock()
		defer StatusData.Unlock()
	}
	StatusData = NewData[Status]()

	if StatsData != nil {
		StatsData.Lock()
		defer StatsData.Unlock()
	}
	StatsData = NewData[Stats]()

	if GenData != nil {
		GenData.Lock()
		defer GenData.Unlock()
	}
	GenData = NewData[Gen]()

	if CompatData != nil {
		CompatData.Lock()
		defer CompatData.Unlock()
	}
	CompatData = NewData[PeerCompat]()

	if AgentData != nil {
		AgentData.Lock()
		defer AgentData.Unlock()
	}
	AgentData = NewData[agentinfo.T]()

	if TrustData != nil {
		TrustData.Lock()
		defer TrustData.Unlock()
	}
	TrustData = NewData[Trust]()
}

func (t *Gen) DeepCopy() *Gen {
	r := make(Gen)
	for k, v := range *t {
		r[k] = v
	}
	return &r
}

func deepCopy[T Dataer](t *T) *T {
	if t == nil {
		return t
	}
	var i any = t
	return i.(deepCopyer[T]).DeepCopy()
}

func init() {
	InitData()
}
