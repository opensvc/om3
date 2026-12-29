// Package blkdiscard discards extents of a block device, all of them in one
// process: the command of the system of this name takes one, and starting it for
// each of the thousands a filesystem may free takes longer than the discards.
package blkdiscard

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type (
	// Extent is a range of a device, in bytes.
	Extent struct {
		Offset int64
		Length int64
	}
)

// lastLine ends a list of extents: one cut before it is not to be applied.
const lastLine = "end"

// Write writes the extents to w, as Read reads them: one by line, its offset
// and its length.
func Write(w io.Writer, l []Extent) error {
	b := bufio.NewWriter(w)
	for _, x := range l {
		fmt.Fprintf(b, "%d %d\n", x.Offset, x.Length)
	}
	fmt.Fprintln(b, lastLine)
	return b.Flush()
}

// Read reads the extents Write wrote to r.
func Read(r io.Reader) ([]Extent, error) {
	l := make([]Extent, 0)
	s := bufio.NewScanner(r)
	for s.Scan() {
		line := s.Text()
		if line == lastLine {
			return l, nil
		}
		x, err := parseExtent(line)
		if err != nil {
			return nil, err
		}
		l = append(l, x)
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("the list of extents is cut after %d: %w", len(l), io.ErrUnexpectedEOF)
}

func parseExtent(line string) (Extent, error) {
	offset, length, _ := strings.Cut(line, " ")
	var x Extent
	var err error
	if x.Offset, err = strconv.ParseInt(offset, 10, 64); err != nil || x.Offset < 0 {
		return Extent{}, fmt.Errorf("extent %q: invalid offset", line)
	}
	if x.Length, err = strconv.ParseInt(length, 10, 64); err != nil || x.Length <= 0 {
		return Extent{}, fmt.Errorf("extent %q: invalid length", line)
	}
	return x, nil
}
