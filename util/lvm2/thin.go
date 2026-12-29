//go:build linux

package lvm2

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/funcopt"
)

type (
	// ThinExtent is a range of a thin volume, in bytes.
	ThinExtent struct {
		Offset int64
		Length int64

		// IsHole says the range has no data: it reads as zeroes.
		IsHole bool
	}

	// ThinPool is a thin pool, whose metadata tells the blocks its volumes
	// map.
	ThinPool struct {
		driver
		LVName string
		VGName string
	}
)

// ThinToolNames are the commands reading the metadata of a thin pool.
var ThinToolNames = []string{"thin_delta", "thin_dump"}

func NewThinPool(vg, lv string, opts ...funcopt.O) *ThinPool {
	t := ThinPool{VGName: vg, LVName: lv}
	_ = funcopt.Apply(&t, opts...)
	return &t
}

// HasThinTools says the node has the commands reading the metadata of a thin
// pool.
func HasThinTools() bool {
	for _, name := range ThinToolNames {
		if _, err := exec.LookPath(name); err != nil {
			return false
		}
	}
	return true
}

// target is the device mapper name of the thin-pool target of the pool, which
// takes the messages.
func (t *ThinPool) target() string {
	return DMName(t.VGName, t.LVName) + "-tpool"
}

func (t *ThinPool) metadataDevPath() string {
	return DMDevPath(t.VGName, t.LVName+"_tmeta")
}

// IsMetadataReserved says the pool has a snapshot of its metadata. It has one at
// most.
func (t *ThinPool) IsMetadataReserved(ctx context.Context) (bool, error) {
	b, err := t.output(ctx, "dmsetup", "status", t.target())
	if err != nil {
		return false, err
	}
	return isMetadataReserved(string(b))
}

// isMetadataReserved reads the status line of a thin-pool target, whose held
// metadata root is "-" without a snapshot of the metadata.
func isMetadataReserved(s string) (bool, error) {
	// <start> <length> thin-pool <transaction> <metadata> <data> <held root> ...
	l := strings.Fields(s)
	if len(l) < 7 || l[2] != "thin-pool" {
		return false, fmt.Errorf("unexpected status of a thin pool: %q", strings.TrimSpace(s))
	}
	return l[6] != "-", nil
}

// ReserveMetadata takes the snapshot of the metadata of the pool the commands
// below read, the pool being in use.
func (t *ThinPool) ReserveMetadata(ctx context.Context) error {
	_, err := t.output(ctx, "dmsetup", "message", t.target(), "0", "reserve_metadata_snap")
	return err
}

func (t *ThinPool) ReleaseMetadata(ctx context.Context) error {
	_, err := t.output(ctx, "dmsetup", "message", t.target(), "0", "release_metadata_snap")
	return err
}

// Changes returns what the thin volume of the device id to has that the one of
// the device id from has not, the metadata being reserved.
func (t *ThinPool) Changes(ctx context.Context, from, to int64) ([]ThinExtent, error) {
	b, err := t.output(ctx, "thin_delta", "-m", "--snap1", strconv.FormatInt(from, 10), "--snap2", strconv.FormatInt(to, 10), t.metadataDevPath())
	if err != nil {
		return nil, err
	}
	return ParseThinDelta(bytes.NewReader(b))
}

// Mapped returns the data of the thin volume of the device id, the metadata
// being reserved.
func (t *ThinPool) Mapped(ctx context.Context, id int64) ([]ThinExtent, error) {
	b, err := t.output(ctx, "thin_dump", "-m", "--dev-id", strconv.FormatInt(id, 10), t.metadataDevPath())
	if err != nil {
		return nil, err
	}
	return ParseThinDump(bytes.NewReader(b))
}

func (t *ThinPool) output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(name),
		command.WithArgs(args),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.DebugLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithBufferedStdout(),
	)
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cmd, err)
	}
	return b, nil
}

// ParseThinDelta reads the report of thin_delta: the blocks different and the
// ones of the second volume only have data, and the ones of the first only have
// none any more.
func ParseThinDelta(r io.Reader) ([]ThinExtent, error) {
	return parseThinReport(r, "diff", func(name string) (begin string, isHole, ok bool) {
		switch name {
		case "different", "right_only":
			return "begin", false, true
		case "left_only":
			return "begin", true, true
		}
		return "", false, false
	})
}

// ParseThinDump reads the report of thin_dump of one volume.
func ParseThinDump(r io.Reader) ([]ThinExtent, error) {
	return parseThinReport(r, "device", func(name string) (begin string, isHole, ok bool) {
		switch name {
		case "range_mapping":
			return "origin_begin", false, true
		case "single_mapping":
			return "origin_block", false, true
		}
		return "", false, false
	})
}

// parseThinReport reads the extents of a report, in the element named parent,
// which it has once. extentOf returns, of an element, the name of the attribute
// of its first block, and ok false when it is not an extent. The extents that
// follow one another are merged.
func parseThinReport(r io.Reader, parent string, extentOf func(name string) (begin string, isHole, ok bool)) ([]ThinExtent, error) {
	const sectorSize = 512
	var (
		l         = make([]ThinExtent, 0)
		blockSize int64
		parents   int
		isEnded   bool
	)
	dec := xml.NewDecoder(r)
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("thin pool metadata report: %w", err)
		}
		if end, ok := token.(xml.EndElement); ok && end.Name.Local == "superblock" {
			isEnded = true
		}
		e, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		attr := func(name string) (int64, error) {
			for _, a := range e.Attr {
				if a.Name.Local == name {
					return strconv.ParseInt(a.Value, 10, 64)
				}
			}
			return 0, fmt.Errorf("thin pool metadata report: no %s in %s", name, e.Name.Local)
		}
		switch e.Name.Local {
		case "superblock":
			sectors, err := attr("data_block_size")
			if err != nil {
				return nil, err
			}
			if blockSize = sectors * sectorSize; blockSize <= 0 {
				return nil, fmt.Errorf("thin pool metadata report: data block size %d", sectors)
			}
			continue
		case parent:
			parents++
			continue
		}
		beginName, isHole, ok := extentOf(e.Name.Local)
		if !ok {
			continue
		}
		begin, err := attr(beginName)
		if err != nil {
			return nil, err
		}
		length := int64(1)
		if e.Name.Local != "single_mapping" {
			if length, err = attr("length"); err != nil {
				return nil, err
			}
		}
		x := ThinExtent{Offset: begin * blockSize, Length: length * blockSize, IsHole: isHole}
		if n := len(l); n > 0 && l[n-1].IsHole == x.IsHole && l[n-1].Offset+l[n-1].Length == x.Offset {
			l[n-1].Length += x.Length
			continue
		}
		l = append(l, x)
	}
	// Taken for one with no change, a report of nothing, or cut, would have a
	// copy said complete that is not.
	if blockSize == 0 || parents != 1 || !isEnded {
		return nil, fmt.Errorf("thin pool metadata report: incomplete, or not of one %s", parent)
	}
	return l, nil
}
