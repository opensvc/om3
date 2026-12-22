package object

import (
	"context"
	"fmt"
	"sync"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/compliance"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	// core is the base struct embedded in all kinded objects.
	core struct {
		sync.Mutex

		path naming.Path

		// private
		volatile bool
		log      *plog.Logger

		// actionWrites says an action changing the state of the
		// instance took the object: the configuration it writes is the
		// record of what it did, see configWriteGuard.
		actionWrites bool

		// staticReferences has the references evaluating only at run
		// time refused rather than evaluated: what another resource
		// exposes, the head of a volume, a pool's space, a dns lookup.
		staticReferences bool

		// caches
		id         uuid.UUID
		configFile string
		configData any

		// configCsum is the checksum of the configuration the object
		// loaded, as the daemon computes it of the file.
		configCsum string
		config     *xconfig.T
		node       *Node
		nodeMu     sync.Mutex
		cluster    *Ccfg
		paths      struct {
			varDir string
			logDir string
			tmpDir string
		}

		// method plugs
		postCommit func() error
	}

	compliancer interface {
		NewCompliance() (*compliance.T, error)
	}

	volatiler interface {
		IsVolatile() bool
		SetVolatile(v bool)
	}

	// Core is implemented by all object kinds.
	Core interface {
		Configurer
		compliancer
		volatiler
		Nodes() ([]string, error)
		Path() naming.Path
		FQDN() string

		FreshStatus(context.Context) (instance.Status, error)
		MonitorStatus(context.Context) (instance.Status, error)
		Status(context.Context) (instance.Status, error)
	}
)

func (t *core) ConfigData() any {
	return t.configData
}

func (t *core) PostCommit() error {
	if t.postCommit == nil {
		return nil
	}
	return t.postCommit()
}

func (t *core) SetPostCommit(fn func() error) {
	t.postCommit = fn
}

// List returns the stringified path as data
func (t *core) List() (string, error) {
	return t.path.String(), nil
}

func (t *core) init(referrer xconfig.Referrer, path naming.Path, opts ...funcopt.O) error {
	t.configFile = t.path.ConfigFile()
	if err := funcopt.Apply(t, opts...); err != nil {
		return err
	}
	t.log = naming.LogWithPath(plog.NewDefaultLogger(), t.path).WithPrefix(fmt.Sprintf("instance: %s: ", t.path))
	if o := xsession.OrchestrationID(); !o.IsZero() {
		t.log = t.log.Attr("orchestration_id", o.String())
	}
	if err := t.loadConfig(referrer); err != nil {
		return err
	}
	return nil
}

func (t *core) String() string {
	return t.path.String()
}

func (t *core) SetVolatile(v bool) {
	t.volatile = v
}

func (t *core) IsVolatile() bool {
	return t.volatile
}

func (t *core) Path() naming.Path {
	return t.path
}

// ConfigFile returns the absolute path of an opensvc object configuration
// file.
func (t *core) ConfigFile() string {
	return t.configFile
}

// Node returns a cached Node struct pointer. If none is already cached,
// allocate a new Node{} and cache it.
//
// The node configuration is loaded by the first caller, which the load of the
// object configuration is not: most objects made never refer to the node.
// The resources of an object run in parallel, so the first callers may be
// many.
func (t *core) Node() (*Node, error) {
	t.nodeMu.Lock()
	defer t.nodeMu.Unlock()
	if t.node != nil {
		return t.node, nil
	}
	if n, err := NewNode(); err != nil {
		return nil, err
	} else {
		t.node = n
		return t.node, nil
	}
}

// Cluster returns a cached Ccfg struct pointer. If none is already cached,
// allocate a new Ccfg{} and cache it.
func (t *core) Cluster() (*Ccfg, error) {
	if t.cluster != nil {
		return t.cluster, nil
	}
	if n, err := NewCluster(); err != nil {
		return nil, err
	} else {
		t.cluster = n
		return t.cluster, nil
	}
}

func (t *core) Log() *plog.Logger {
	return t.log
}
