//go:build linux

package resdisklv

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type autoActivatedLV struct {
	LVDriver
	err      error
	disabled int
}

func (t *autoActivatedLV) FQN() string { return "data/lv1" }

func (t *autoActivatedLV) DisableAutoActivation(context.Context) error {
	t.disabled++
	return t.err
}

// The activation of a logical volume just made is left to om, unless the create
// options choose, and a lvm refusing it does not fail the provision.
func TestAnLVJustMadeIsNotActivatedByTheSystem(t *testing.T) {
	for _, c := range []struct {
		options []string
		err     error
		want    int
	}{
		{nil, nil, 1},
		{[]string{"--type raid1"}, errors.New("exit 3"), 1},
		{[]string{"--setautoactivation", "y"}, nil, 0},
		{[]string{"--setautoactivation=y"}, nil, 0},
	} {
		lv := &autoActivatedLV{err: c.err}
		(&T{CreateOptions: c.options}).disableAutoActivation(context.Background(), lv)
		require.Equal(t, c.want, lv.disabled, "%v", c.options)
	}
}
