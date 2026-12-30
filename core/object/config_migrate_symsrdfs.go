package object

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// migrateSymsrdfs renames the sync resources of type symsrdfs as disk ones,
// where the driver is since 3.0.4, and the resource id in the references as
// {sync#1.symdg}, and in the requirements as sync#1(up). The other values naming
// it are noted, for the administrator to read.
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
			m.noteNamedRIDs(k, after, renames)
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
			m.noteNamedRIDs(m.Sets[i].Key, m.Sets[i].Value, renames)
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

var (
	// requirementRegexp matches a condition of a requirement keyword: a
	// resource id, and the states it is required in.
	requirementRegexp = regexp.MustCompile(`([\w#.*?!\[\]-]+)(\([^)]*\))?`)

	// referenceRegexp matches a reference, and the key in it: the modifier, or
	// the # counting the words, comes before, the index of a word after.
	referenceRegexp = regexp.MustCompile(`\{(?:\w+:)?#?([^{}:]+?)(?:\[[0-9]+\])?\}`)
)

// renameInValue returns the value of option with the resources renamed in its
// references and, for a requirement, in the resources required. The resource
// renamed was up or warn and is n/a, so the requirement takes that state too:
// it would never be met.
//
// The name is left elsewhere, as in the --rid of a command: it may be the one
// of a resource of another object, see noteNamedRIDs.
func renameInValue(option, value string, renames map[string]string) string {
	value = renameReferences(value, renames)
	if !strings.HasSuffix(option, "_requires") {
		return value
	}
	return requirementRegexp.ReplaceAllStringFunc(value, func(s string) string {
		name, states, _ := strings.Cut(strings.TrimSuffix(s, ")"), "(")
		renamed, ok := renames[name]
		if !ok {
			return s
		}
		switch {
		case strings.TrimSpace(states) == "":
			states = "up,standby,n/a"
		case !strings.Contains(states, "n/a"):
			states += ",n/a"
		}
		return renamed + "(" + states + ")"
	})
}

// renameReferences returns s with the resources renamed in its references. The
// name of a resource may have dots, so the key is parsed as the reference is:
// {sync#1.b.src} is of sync#1.b, not of sync#1.
func renameReferences(s string, renames map[string]string) string {
	var b strings.Builder
	last := 0
	for _, loc := range referenceRegexp.FindAllStringSubmatchIndex(s, -1) {
		ref := s[loc[2]:loc[3]]
		if !strings.Contains(ref, ".") {
			continue
		}
		section := key.Parse(ref).Section
		if renamed, ok := renames[section]; ok {
			b.WriteString(s[last:loc[2]])
			b.WriteString(renamed)
			last = loc[2] + len(section)
		}
	}
	b.WriteString(s[last:])
	return b.String()
}

// ridRegexp matches a word that may be a resource id.
var ridRegexp = regexp.MustCompile(`[\w#.*?!\[\]-]+`)

// noteNamedRIDs notes the resources renamed whose former name is still a word of
// the value of k, as the --rid of a command.
func (m *Migration) noteNamedRIDs(k key.T, value string, renames map[string]string) {
	if renamed, ok := renames[k.Section]; ok {
		k.Section = renamed
	}
	var noted []string
	for _, word := range ridRegexp.FindAllString(value, -1) {
		if _, ok := renames[word]; ok && !slices.Contains(noted, word) {
			noted = append(noted, word)
			m.Notes = append(m.Notes, fmt.Sprintf("%s still names %s: change it to %s if it is the one of this object", k, word, renames[word]))
		}
	}
}
