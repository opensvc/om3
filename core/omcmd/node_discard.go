package omcmd

import (
	"context"
	"io"

	"github.com/opensvc/om3/v3/util/blkdiscard"
)

type (
	// CmdNodeDiscard discards the extents of a device a sync of a peer lists.
	CmdNodeDiscard struct {
		Device string
		Stdin  io.Reader
	}
)

func (t *CmdNodeDiscard) Run(ctx context.Context) error {
	l, err := blkdiscard.Read(t.Stdin)
	if err != nil {
		return err
	}
	return blkdiscard.Discard(ctx, t.Device, l)
}
