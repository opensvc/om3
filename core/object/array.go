package object

import (
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	arrayObject struct {
		sec
	}

	// Array is the array-kind object.
	//
	// It describes a storage array the cluster offers, the keywords of an
	// array#<name> section of the cluster configuration in its DEFAULT
	// section, and the keys reaching it, encrypted as the keys of a sec,
	// which its keywords name from . key <key>. The pools of the arrays
	// set up the disks of the volumes as root on every node, so the arrays
	// are root's, in the system namespace.
	Array interface {
		Sec
	}
)

// NewArray allocates an array kind object.
func NewArray(path naming.Path, opts ...funcopt.O) (*arrayObject, error) {
	s := &arrayObject{}
	s.path = path
	s.path.Kind = naming.KindArray
	if err := s.init(s, path, opts...); err != nil {
		return s, err
	}
	ed, err := GetSecEncryptDecrypter()
	if err != nil {
		return s, err
	}
	s.encodeDecoder = &secEncodeDecode{
		encryptDecrypter: ed,
	}
	s.Config().RegisterPostCommit(s.postCommit)
	return s, nil
}

func (t *arrayObject) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return sectionKindKeywordLookup(k, naming.KindArray, sectionType)
}

// Schedules returns the jobs of the array: the push of its configuration to
// the collector, on the schedule its schedule keyword says, as the node
// pushes an array#<name> section of the cluster configuration. Each node
// the array is configured on runs it, as each node runs the one of a
// section: the nodes keyword says which nodes reach the array.
func (t *arrayObject) Schedules() schedule.Table {
	k := key.New("DEFAULT", "schedule")
	entry := schedule.Entry{
		Config: schedule.Config{
			Action:           "pusharray",
			Key:              k.String(),
			MaxParallel:      1,
			RequireCollector: true,
			Schedule:         t.config.GetString(k),
			StatefileKey:     "last_push",
		},
		Node: hostname.Hostname(),
		Path: t.path,
	}
	entry.LastRunAt = entry.LoadLast()
	return schedule.NewTable(entry)
}
