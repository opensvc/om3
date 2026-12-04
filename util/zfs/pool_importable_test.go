package zfs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const importOutput = `   pool: other
     id: 1
  state: ONLINE
 action: The pool can be imported using its name or numeric identifier.
 config:

	other       ONLINE
	  sdz       ONLINE

   pool: tank
     id: 16712339184421838120
  state: ONLINE
 action: The pool can be imported using its name or numeric identifier.
 config:

	tank                        ONLINE
	  mirror-0                  ONLINE
	    wwn-0x5000c500a1b2c3d4  ONLINE
	    sdc                     ONLINE
	  raidz2-1                  ONLINE
	    /var/tmp/f1             ONLINE
	logs
	  sdd                       ONLINE
	cache
	  nvme0n1                   ONLINE
	spares
	  sde                       AVAIL
`

// The devices of an importable pool are its leaves, groups and classes left
// out, of that pool alone.
func TestParseImportable(t *testing.T) {
	names, err := parseImportable([]byte(importOutput), "tank")
	require.NoError(t, err)
	assert.Equal(t, []string{"wwn-0x5000c500a1b2c3d4", "sdc", "/var/tmp/f1", "sdd", "nvme0n1", "sde"}, names)

	names, err = parseImportable([]byte(importOutput), "none")
	require.NoError(t, err)
	assert.Empty(t, names)

	names, err = parseImportable(nil, "tank")
	require.NoError(t, err)
	assert.Empty(t, names, "no pool available to import")

	_, err = parseImportable([]byte(importOutput+importOutput), "tank")
	assert.ErrorContains(t, err, "lists 2 importable pools named tank")
}

// A device listed by name is the one of the first directory zpool import
// searches holding it.
func TestResolveVDev(t *testing.T) {
	prev := vdevExists
	t.Cleanup(func() { vdevExists = prev })
	vdevExists = func(p string) bool {
		return p == "/dev/disk/by-id/wwn-0x5000c500a1b2c3d4" || p == "/dev/sdc" || p == "/dev/disk/by-id/sdc"
	}
	for name, want := range map[string]string{
		"wwn-0x5000c500a1b2c3d4": "/dev/disk/by-id/wwn-0x5000c500a1b2c3d4",
		"sdc":                    "/dev/disk/by-id/sdc",
		"/var/tmp/f1":            "/var/tmp/f1",
	} {
		p, err := resolveVDev(name)
		require.NoError(t, err, name)
		assert.Equal(t, want, p)
	}
	for _, name := range []string{"sdx", "../sda", "a/b", ".."} {
		_, err := resolveVDev(name)
		assert.Error(t, err, name)
	}
}
