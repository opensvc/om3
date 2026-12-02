// Package dnsname checks the names the cluster nameservers publish: labels of
// letters, digits, hyphens and underscores, so a name can never carry another
// field of a record, a zone file directive, or a separator a parser reads.
package dnsname

import (
	"fmt"
	"strings"
)

const (
	// maxLabel and maxName are the limits of RFC 1035, the name in its
	// text form without its final dot.
	maxLabel = 63
	maxName  = 253
)

// CheckLabel says whether s is a label of a published name.
func CheckLabel(s string) error {
	if s == "" {
		return fmt.Errorf("empty label")
	}
	if len(s) > maxLabel {
		return fmt.Errorf("label %q longer than %d characters", s, maxLabel)
	}
	return checkChars(s)
}

// checkChars says whether s holds only the characters of a label.
func checkChars(s string) error {
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return fmt.Errorf("label %q holds %q: letters, digits, hyphens and underscores only", s, c)
		}
	}
	return nil
}

// CheckName says whether s is a name to publish, its final dot optional.
func CheckName(s string) error {
	name := strings.TrimSuffix(s, ".")
	if name == "" {
		return fmt.Errorf("empty name")
	}
	if len(name) > maxName {
		return fmt.Errorf("name %q longer than %d characters", s, maxName)
	}
	for _, label := range strings.Split(name, ".") {
		if err := CheckLabel(label); err != nil {
			return fmt.Errorf("name %q: %w", s, err)
		}
	}
	return nil
}

// CheckHostname says whether s may be the hostname of a container: a name,
// without a final dot.
func CheckHostname(s string) error {
	if strings.HasSuffix(s, ".") {
		return fmt.Errorf("hostname %q ends with a dot", s)
	}
	return CheckName(s)
}

// CheckSuffix says whether s may be appended to a hostname to form a name:
// labels and their separators, as "-backend2" or ".backend2", which end the
// last label of the hostname or add labels after it.
func CheckSuffix(s string) error {
	if s == "" {
		return nil
	}
	if strings.HasSuffix(s, ".") {
		return fmt.Errorf("suffix %q ends with a dot", s)
	}
	// The part before the first dot ends the last label of the hostname,
	// the parts after it are labels of their own.
	head, rest, hasDot := strings.Cut(s, ".")
	if err := checkChars(head); err != nil {
		return fmt.Errorf("suffix %q: %w", s, err)
	}
	if !hasDot {
		return nil
	}
	for _, label := range strings.Split(rest, ".") {
		if err := CheckLabel(label); err != nil {
			return fmt.Errorf("suffix %q: %w", s, err)
		}
	}
	return nil
}
