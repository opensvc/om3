package object

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// migrateSymsrdfs renames the sync resources of type symsrdfs as disk ones,
// where the driver is since 3.0.4, and the resource id in every value naming
// it: a reference as {sync#1.symdg}, or a requirement as sync#1(up).
//
// It is the last of the rules: it renames in what the ones before it write.
func migrateSymsrdfs(cfg *xconfig.T, m *Migration) {
	sections := cfg.SectionStrings()
	renames := make(map[string]string)
	taken := slices.Clone(sections)
	for _, op := range m.Sets {
		// The disk another rule makes, as the volume of a filesystem.
		taken = append(taken, op.Key.Section)
	}
	var olds, unnamed []string
	rename := func(section, renamed string) {
		taken = append(taken, renamed)
		renames[section] = renamed
	}
	for _, section := range sections {
		name, ok := strings.CutPrefix(section, "sync#")
		if !ok || strings.TrimSpace(rawValue(cfg, key.New(section, "type"))) != "symsrdfs" {
			continue
		}
		olds = append(olds, section)
		if renamed := "disk#" + name; !slices.Contains(taken, renamed) {
			rename(section, renamed)
		} else {
			unnamed = append(unnamed, section)
		}
	}
	// The free names are given once the others have theirs.
	for _, section := range unnamed {
		i := 0
		for slices.Contains(taken, fmt.Sprintf("disk#%d", i)) {
			i++
		}
		rename(section, fmt.Sprintf("disk#%d", i))
	}
	if len(renames) == 0 {
		return
	}
	if m.maxCompat > 0 && m.maxCompat < agentinfo.ConfigCompatDiskSymsrdfs {
		for _, section := range olds {
			m.Waiting = append(m.Waiting, fmt.Sprintf("%s is kept until every node knows the disk.symsrdfs driver: it becomes %s then", section, renames[section]))
		}
		return
	}
	m.Compat = max(m.Compat, agentinfo.ConfigCompatDiskSymsrdfs)

	written := make(map[key.T]int)
	for i, op := range m.Sets {
		if op.Op == keyop.Set {
			written[op.Key] = i
		}
	}
	for _, section := range sections {
		renamed, isRenamed := renames[section]
		for _, option := range cfg.Keys(section) {
			k := key.New(section, option)
			if slices.Contains(m.Unsets, k) {
				continue
			}
			if _, ok := written[k]; ok {
				// Renamed with the other changes, below.
				continue
			}
			base, _ := cutScope(option)
			if isRenamed && (base == "max_delay" || base == "sync_max_delay") {
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: nothing reads it", k))
				continue
			}
			before := rawValue(cfg, k)
			after := renameInValue(base, before, renames)
			switch {
			case isRenamed:
				m.Sets = append(m.Sets, set(renamed, option, after))
			case after != before:
				m.Sets = append(m.Sets, set(section, option, after))
				m.Notes = append(m.Notes, fmt.Sprintf("%s becomes %s", k, after))
			}
		}
	}
	for i := range m.Sets {
		if _, ok := written[m.Sets[i].Key]; ok {
			base, _ := cutScope(m.Sets[i].Key.Option)
			m.Sets[i].Value = renameInValue(base, m.Sets[i].Value, renames)
		}
		if renamed, ok := renames[m.Sets[i].Key.Section]; ok {
			m.Sets[i].Key.Section = renamed
		}
	}
	m.Unsets = slices.DeleteFunc(m.Unsets, func(k key.T) bool {
		_, ok := renames[k.Section]
		return ok
	})
	for _, section := range olds {
		m.Deletes = append(m.Deletes, section)
		m.Notes = append(m.Notes, fmt.Sprintf("%s becomes %s: change the commands run with --rid %s, "+
			"and run an instance update for the peers to receive its device group", section, renames[section], section))
	}
}

// requirementRegexp matches a condition of a requirement keyword: a resource
// id, and the states it is required in.
var requirementRegexp = regexp.MustCompile(`([\w#.-]+)(\([^)]*\))?`)

// renameInValue returns the value of option with the resources renamed. The
// resource renamed was up or warn and is n/a, so a requirement naming it takes
// that state too: it would never be met.
func renameInValue(option, value string, renames map[string]string) string {
	value = renameRIDs(value, renames)
	if !strings.HasSuffix(option, "_requires") {
		return value
	}
	names := slices.Collect(maps.Values(renames))
	return requirementRegexp.ReplaceAllStringFunc(value, func(s string) string {
		name, states, _ := strings.Cut(strings.TrimSuffix(s, ")"), "(")
		switch {
		case !slices.Contains(names, name):
			return s
		case strings.TrimSpace(states) == "":
			states = "up,standby"
		case strings.Contains(states, "n/a"):
			return s
		}
		return name + "(" + states + ",n/a)"
	})
}

// renameRIDs returns s with the resource ids of renames replaced, where they
// are whole: sync#1 is not renamed in sync#10 nor in sync#1-a.
func renameRIDs(s string, renames map[string]string) string {
	isName := func(c byte) bool {
		return c == '-' || c == '_' || c == '#' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if !isName(s[i]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i
		for j < len(s) && isName(s[j]) {
			j++
		}
		word := s[i:j]
		if renamed, ok := renames[word]; ok {
			word = renamed
		}
		b.WriteString(word)
		i = j
	}
	return b.String()
}
