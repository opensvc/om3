package array

import (
	"fmt"
	"strings"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	Driver interface {
		Name() string
		SetName(string)
		SetConfig(*xconfig.T)
		Config() *xconfig.T
		Run([]string) error

		// SetObject says the array is the array object p, its
		// keywords in the DEFAULT section of cfg.
		SetObject(p naming.Path, cfg *xconfig.T)

		// Path is the array object, zero for an array of the
		// cluster configuration.
		Path() naming.Path

		// Key is the key of an option of the array in its
		// configuration: in the DEFAULT section of an array object,
		// in the array#<name> section of the cluster configuration.
		Key(option string) key.T
	}
	Array struct {
		name    string
		config  *xconfig.T
		path    naming.Path
		section string
	}
	Disk struct {
		DiskID     string   `json:"disk_id"`
		DevID      string   `json:"dev_id"`
		Mappings   Mappings `json:"mappings"`
		DriverData any      `json:"driver_data"`
	}

	// Mappings is a map of Mapping indexed by "<hbaId>:<tgtId>"
	Mappings map[string]Mapping

	Mapping struct {
		HBAID string `json:"hba_id"`
		TGTID string `json:"tgt_id"`
		LUN   string `json:"lun"`
	}
)

func (c *Mappings) String() string {
	return fmt.Sprintf("%v", *c)
}

func (c *Mappings) Set(value string) error {
	c.Parse(value)
	return nil
}

func (c *Mappings) Type() string {
	return "array.Mappings"
}

// ObjectConfig returns the array object a reference names, and its
// configuration, false when it names none: a name alone is the array object
// of the system namespace. It is set by the object layer, which this
// package can not import.
var ObjectConfig func(ref string) (naming.Path, *xconfig.T, bool)

// Bind makes d the array ref names: the array object a name alone or a
// path names, or else the array#<name> section of config, the configuration
// of the node.
func Bind(d Driver, ref string, config *xconfig.T) {
	if ObjectConfig != nil {
		if p, cfg, ok := ObjectConfig(ref); ok {
			d.SetObject(p, cfg)
			return
		}
	}
	d.SetName(ref)
	d.SetConfig(config)
}

func New() *Array {
	t := &Array{}
	return t
}

func GetDriver(s string) Driver {
	drvID := driver.ID{
		Group: driver.GroupArray,
		Name:  s,
	}
	type allocator interface {
		New() any
	}
	i, ok := driver.Get(drvID)
	if !ok {
		return nil
	}
	if a, ok := i.Allocator.(func() Driver); ok {
		return a()
	}
	return nil
}

func (t Array) Name() string {
	return t.name
}

func (t Array) Config() *xconfig.T {
	return t.config
}

func (t *Array) SetConfig(c *xconfig.T) {
	t.config = c
}

func (t *Array) SetName(s string) {
	if strings.HasPrefix(s, "array#") {
		t.name = s
	} else {
		t.name = "array#" + s
	}
}

// SetObject says the array is the array object p, its keywords in the
// DEFAULT section of cfg. Its name stays array#<name>, as the one of the
// section it replaces.
func (t *Array) SetObject(p naming.Path, cfg *xconfig.T) {
	t.SetName(p.Name)
	t.config = cfg
	t.path = p
	t.section = "DEFAULT"
}

// Path is the array object, zero for an array of the cluster
// configuration.
func (t Array) Path() naming.Path {
	return t.path
}

func (t Array) Key(s string) key.T {
	if t.section != "" {
		return key.T{Section: t.section, Option: s}
	}
	if t.name == "" {
		panic("array has no name")
	}
	return key.T{Section: t.name, Option: s}
}

func ParseMappings(mappings []string) (Mappings, error) {
	m := make(Mappings)
	for _, s := range mappings {
		m, err := m.Parse(s)
		if err != nil {
			return m, err
		}
	}
	return m, nil
}

func (m Mappings) Add(hbaId, tgtId string) Mappings {
	m[hbaId+":"+tgtId] = Mapping{
		HBAID: hbaId,
		TGTID: tgtId,
	}
	return m
}

func (m Mappings) Parse(s string) (Mappings, error) {
	elements := strings.Split(s, ":")
	if len(elements) != 2 {
		return m, fmt.Errorf("invalid mapping: %s: no target part: must be <hba>:<tgt>[,<tgt>...]", s)
	}
	hbaId := elements[0]
	tgtIds := strings.Split(elements[1], ",")
	if len(tgtIds) == 0 {
		return m, fmt.Errorf("invalid mapping: %s: empty target part: must be <hba>:<tgt>[,<tgt>...]", s)
	}
	for _, tgtId := range tgtIds {
		if len(tgtId) == 0 {
			return m, fmt.Errorf("invalid mapping: %s: empty target element: must be <hba>:<tgt>[,<tgt>...]", s)
		}
		m = m.Add(hbaId, tgtId)
	}
	return m, nil
}
