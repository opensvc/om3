package instance

import (
	"sync"

	"github.com/opensvc/om3/v3/core/naming"
)

type (
	Dataer interface {
		Status | Monitor | Config
	}

	DataElement[T Dataer] struct {
		Path  naming.Path
		Node  string
		Value *T
	}

	// Data defines a shared holder for all instances Dataer
	Data[T Dataer] struct {
		sync.RWMutex
		nodeToPath map[string]map[naming.Path]struct{}
		pathToNode map[naming.Path]map[string]struct{}
		data       map[string]*T
	}

	deepCopyer[T Dataer] interface {
		DeepCopy() *T
	}
)

var (
	// _ ensures that *Status, *Monitor and *Config implements the deepCopyer[Status] interface.
	_ deepCopyer[Status]  = (*Status)(nil)
	_ deepCopyer[Monitor] = (*Monitor)(nil)
	_ deepCopyer[Config]  = (*Config)(nil)

	// StatusData is the package data holder for all instances statuses
	StatusData *Data[Status]

	// MonitorData is the package data holder for all instances monitors
	MonitorData *Data[Monitor]

	// ConfigData is the package data holder for all instances configs
	ConfigData *Data[Config]
)

// Set will add or update instance data
func (c *Data[T]) Set(p naming.Path, nodename string, v *T) {
	c.Lock()
	defer c.Unlock()
	if _, ok := c.nodeToPath[nodename]; !ok {
		c.nodeToPath[nodename] = make(map[naming.Path]struct{})
	}
	if _, ok := c.pathToNode[p]; !ok {
		c.pathToNode[p] = make(map[string]struct{})
	}
	c.nodeToPath[nodename][p] = struct{}{}
	c.pathToNode[p][nodename] = struct{}{}
	c.data[InstanceString(p, nodename)] = v
}

// Unset removes an instance data
func (c *Data[T]) Unset(p naming.Path, nodename string) {
	c.Lock()
	defer c.Unlock()
	delete(c.nodeToPath[nodename], p)
	if len(c.nodeToPath[nodename]) == 0 {
		delete(c.nodeToPath, nodename)
	}
	delete(c.pathToNode[p], nodename)
	if len(c.pathToNode[p]) == 0 {
		delete(c.pathToNode, p)
	}
	delete(c.data, InstanceString(p, nodename))
}

// DropNode removes node instances
func (c *Data[T]) DropNode(nodename string) {
	c.Lock()
	defer c.Unlock()
	for p := range c.nodeToPath[nodename] {
		delete(c.pathToNode[p], nodename)
		delete(c.data, InstanceString(p, nodename))
	}
	delete(c.nodeToPath, nodename)
}

// GetByPathAndNode returns an instance data or nil if data is not found
func (c *Data[T]) GetByPathAndNode(p naming.Path, nodename string) *T {
	c.RLock()
	defer c.RUnlock()
	return deepCopy(c.data[InstanceString(p, nodename)])
}

// GetByNode returns a map (indexed by path) of instance data for nodename
func (c *Data[T]) GetByNode(nodename string) map[naming.Path]*T {
	c.RLock()
	result := make(map[naming.Path]*T)
	for p := range c.nodeToPath[nodename] {
		result[p] = deepCopy(c.data[InstanceString(p, nodename)])
	}
	c.RUnlock()
	return result
}

// GetPathsByNode returns the paths of the instance data held for nodename
func (c *Data[T]) GetPathsByNode(nodename string) []naming.Path {
	c.RLock()
	defer c.RUnlock()
	result := make([]naming.Path, 0, len(c.nodeToPath[nodename]))
	for p := range c.nodeToPath[nodename] {
		result = append(result, p)
	}
	return result
}

// GetByPath returns a map (indexed by nodename) of instance data for path p
func (c *Data[T]) GetByPath(p naming.Path) map[string]*T {
	c.RLock()
	result := make(map[string]*T)
	for nodename := range c.pathToNode[p] {
		result[nodename] = deepCopy(c.data[InstanceString(p, nodename)])
	}
	c.RUnlock()
	return result
}

// GetNodesByPath returns the nodes holding instance data of the path,
// copying none of it: for a caller asking which nodes hold some, not what.
func (c *Data[T]) GetNodesByPath(p naming.Path) []string {
	c.RLock()
	defer c.RUnlock()
	result := make([]string, 0, len(c.pathToNode[p]))
	for nodename := range c.pathToNode[p] {
		result = append(result, nodename)
	}
	return result
}

// HasPath says whether a node holds instance data of the path.
func (c *Data[T]) HasPath(p naming.Path) bool {
	c.RLock()
	defer c.RUnlock()
	return len(c.pathToNode[p]) > 0
}

// GetAll returns all instance data as a list of DataElements
func (c *Data[T]) GetAll() []DataElement[T] {
	c.RLock()
	result := make([]DataElement[T], 0)
	for nodename, v := range c.nodeToPath {
		for p := range v {
			result = append(result, DataElement[T]{
				Path:  p,
				Node:  nodename,
				Value: deepCopy(c.data[InstanceString(p, nodename)]),
			})
		}
	}
	c.RUnlock()
	return result
}

// Range calls fn with the data of each instance, under the read lock of the
// holder, until fn returns false: the values are the ones held, not copies,
// for a reader taking a few fields of every instance without copying them
// all, as GetAll does. fn must not keep a value, change it, or call the
// holder.
func (c *Data[T]) Range(fn func(p naming.Path, nodename string, v *T) bool) {
	c.RLock()
	defer c.RUnlock()
	for nodename, v := range c.nodeToPath {
		for p := range v {
			if !fn(p, nodename, c.data[InstanceString(p, nodename)]) {
				return
			}
		}
	}
}

func NewData[T Dataer]() *Data[T] {
	return &Data[T]{
		nodeToPath: make(map[string]map[naming.Path]struct{}),
		pathToNode: make(map[naming.Path]map[string]struct{}),
		data:       make(map[string]*T),
	}
}

func DropNode(nodename string) {
	MonitorData.DropNode(nodename)
	ConfigData.DropNode(nodename)
	StatusData.DropNode(nodename)
}

// InitData reset package instances data, it can be used for tests.
func InitData() {
	if StatusData != nil {
		StatusData.Lock()
		defer StatusData.Unlock()
	}
	StatusData = NewData[Status]()

	if MonitorData != nil {
		MonitorData.Lock()
		defer MonitorData.Unlock()
	}
	MonitorData = NewData[Monitor]()

	if ConfigData != nil {
		ConfigData.Lock()
		defer ConfigData.Unlock()
	}
	ConfigData = NewData[Config]()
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

func InstanceString(p naming.Path, nodename string) string {
	return p.String() + "@" + nodename
}

// NodesWithInstance returns the nodes holding an instance of the object of
// p, as their config, status or monitor says, copying none of them.
func NodesWithInstance(p naming.Path) map[string]bool {
	m := make(map[string]bool)
	for _, n := range ConfigData.GetNodesByPath(p) {
		m[n] = true
	}
	for _, n := range StatusData.GetNodesByPath(p) {
		m[n] = true
	}
	for _, n := range MonitorData.GetNodesByPath(p) {
		m[n] = true
	}
	return m
}
