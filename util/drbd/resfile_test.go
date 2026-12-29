package drbd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testRes = `resource r1 {

    on n1 {
        device    /dev/drbd3;
        disk      /dev/data/r1;
        meta-disk internal;
        address   ipv4 10.0.0.1:7289;
        node-id   0;
    }

    on n3 {
        device    /dev/drbd5;
        disk      /dev/data/r1;
        meta-disk internal;
        address   ipv4 10.0.0.3:7290;
        node-id   2;
    }

    connection-mesh {
        hosts n1 n3;
    }
    net {
        rr-conflict retry-connect;
    }
}
`

// A member joins with the least node-id the members do not hold, its on
// section before the mesh, which names it after the members.
func TestResAddHost(t *testing.T) {
	b := []byte(testRes)
	assert.Equal(t, []string{"n1", "n3"}, ResHosts(b))
	assert.Equal(t, 1, ResNextNodeID(b))
	section := "    on n2 {\n        node-id   1;\n    }\n"
	got, err := ResAddHost(b, "n2", section)
	require.NoError(t, err)
	assert.Equal(t, []string{"n1", "n3", "n2"}, ResHosts(got))
	assert.Contains(t, string(got), "    on n2 {\n        node-id   1;\n    }\n    connection-mesh {\n        hosts n1 n3 n2;\n")
	assert.Equal(t, 3, ResNextNodeID(got))
	assert.Empty(t, ResMissingHosts(b, got), "a superset")
	assert.Equal(t, []string{"n2"}, ResMissingHosts(got, b))

	again, err := ResAddHost(got, "n2", section)
	require.NoError(t, err)
	assert.Equal(t, got, again, "a member already")

	_, err = ResAddHost([]byte("resource r { on n1 { node-id 0; } on n2 { node-id 1; } }"), "n3", section)
	assert.ErrorContains(t, err, "connection-mesh")
}

// The max-peers of the members is said once, at the start of the
// configuration, which a node joining reads.
func TestResMaxPeers(t *testing.T) {
	b := []byte(testRes)
	_, ok := ResMaxPeers(b)
	assert.False(t, ok, "a resource made before")
	b = ResWithMaxPeers(b, 3)
	v, ok := ResMaxPeers(b)
	assert.True(t, ok)
	assert.Equal(t, 3, v)
	assert.Equal(t, b, ResWithMaxPeers(b, 5), "said once")
	assert.Equal(t, []string{"n1", "n3"}, ResHosts(b))
}

// The disk of a node is replaced in its section alone, and a section not
// naming one disk is refused.
func TestResSetDisk(t *testing.T) {
	b := []byte(testRes)
	got, err := ResSetDisk(b, "n3", "/dev/opensvc/8a39/disk.0.0")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(testRes, "/dev/drbd5;\n        disk      /dev/data/r1;", "/dev/drbd5;\n        disk      /dev/opensvc/8a39/disk.0.0;", 1), string(got))
	assert.NotEqual(t, testRes, string(got))
	assert.Equal(t, testRes, string(b), "the configuration given is not changed")

	_, err = ResSetDisk(b, "n2", "/dev/a")
	assert.ErrorContains(t, err, "no on section")
	_, err = ResSetDisk(b, "n", "/dev/a")
	assert.ErrorContains(t, err, "no on section")

	volumes := "resource r {\n  on n1 {\n    volume 0 {\n      disk /dev/a;\n    }\n    volume 1 {\n      disk /dev/b;\n    }\n  }\n}\n"
	_, err = ResSetDisk([]byte(volumes), "n1", "/dev/c")
	assert.ErrorContains(t, err, "names 2 disks")

	options := "resource r {\n  on n1 {\n    disk {\n      on-io-error detach;\n    }\n    disk /dev/a;\n  }\n  on n2 {\n    disk /dev/a;\n  }\n}\n"
	got, err = ResSetDisk([]byte(options), "n1", "/dev/c")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(options, "/dev/a", "/dev/c", 1), string(got))
}
