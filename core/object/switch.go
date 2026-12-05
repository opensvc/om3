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
	switchObject struct {
		sec
	}

	// Switch is the switch-kind object.
	//
	// It describes a SAN switch the nodes inventory for the collector, the
	// keywords of a switch#<name> section of the node or cluster
	// configuration in its DEFAULT section, and the keys logging in it,
	// encrypted as the keys of a sec, which its password and key keywords
	// name from . key <key>. The nodes log in it with root's keys, so the
	// switches are root's, in the system namespace.
	Switch interface {
		Sec
	}
)

// NewSwitch allocates a switch kind object.
func NewSwitch(path naming.Path, opts ...funcopt.O) (*switchObject, error) {
	s := &switchObject{}
	s.path = path
	s.path.Kind = naming.KindSwitch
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

func (t *switchObject) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return sectionKindKeywordLookup(k, naming.KindSwitch, sectionType)
}

// Schedules returns the jobs of the switch: the push of its configuration
// to the collector, on the schedule its schedule keyword says, as the node
// pushes a switch#<name> section. One node runs it, the first of the nodes
// keyword that is up and reaches the collector, another one when it is
// gone: the nodes keyword says which nodes reach the switch, and in which
// order they push it.
func (t *switchObject) Schedules() schedule.Table {
	k := key.New("DEFAULT", "schedule")
	entry := schedule.Entry{
		Config: schedule.Config{
			Action:           "pushswitch",
			Key:              k.String(),
			MaxParallel:      1,
			RequireCollector: true,
			OneInstance:      true,
			Schedule:         t.config.GetString(k),
			StatefileKey:     "last_push",
		},
		Node: hostname.Hostname(),
		Path: t.path,
	}
	entry.LastRunAt = entry.LoadLast()
	return schedule.NewTable(entry)
}
