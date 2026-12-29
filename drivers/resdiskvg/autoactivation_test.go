//go:build linux

package resdiskvg

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type autoActivatedVG struct {
	VGDriver
	err      error
	disabled int
}

func (t *autoActivatedVG) FQN() string { return "data" }

func (t *autoActivatedVG) DisableAutoActivation(context.Context) error {
	t.disabled++
	return t.err
}

// The activation of a volume group just made is left to om, unless the create
// options choose, and a lvm refusing it does not fail the provision.
func TestAVGJustMadeIsNotActivatedByTheSystem(t *testing.T) {
	for _, c := range []struct {
		options []string
		err     error
		want    int
	}{
		{nil, nil, 1},
		{[]string{"--zero=y"}, errors.New("exit 3"), 1},
		{[]string{"--setautoactivation", "y"}, nil, 0},
		{[]string{"--setautoactivation=y"}, nil, 0},
	} {
		vg := &autoActivatedVG{err: c.err}
		(&T{Options: c.options}).disableAutoActivation(context.Background(), vg)
		require.Equal(t, c.want, vg.disabled, "%v", c.options)
	}
	(&T{}).disableAutoActivation(context.Background(), &fakeStaleVG{})
}
