package datarecv

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"
)

// A service account is a user of the system namespace, where the daemon
// authenticates it, whose share admits the namespace of the object: a volume
// installs its keys from system/usr/<name>, or usr/<name> in the deprecated
// secrets keyword, with the mode of a sec key. A user not sharing with the
// namespace is refused.
func TestAServiceAccountIsInstalledWhereItsShareAdmits(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	mkUsr := func(name, conf string) {
		t.Helper()
		p := naming.Path{Name: name, Kind: naming.KindUsr, Namespace: naming.NsSys}
		require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0o755))
		require.NoError(t, os.WriteFile(p.ConfigFile(), []byte(conf), 0o600))
		ds, err := object.NewDataStore(p)
		require.NoError(t, err)
		require.NoError(t, ds.AddKey("certificate", []byte(name)))
	}
	mkUsr("sa1", "[DEFAULT]\nshare = ns1\n")
	mkUsr("root", "[DEFAULT]\ngrant = root\n")

	p := naming.Path{Name: "web", Kind: naming.KindSvc, Namespace: "ns1"}
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0o755))
	require.NoError(t, os.WriteFile(p.ConfigFile(), []byte("[DEFAULT]\nnodes = "+hostname.Hostname()+"\n[volume#1]\nname = {name}\n"), 0o600))
	o, err := object.NewCore(p)
	require.NoError(t, err)

	head := t.TempDir()
	recv := &DataRecv{
		to:      headReceiver{o: o, head: head},
		Install: []string{"/certs/", "from", "system/usr/sa1", "key", "certificate"},
	}
	_, err = recv.install(context.Background())
	require.NoError(t, err)
	fi, err := os.Stat(filepath.Join(head, "certs", "certificate"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), "the mode of a sec key")

	head = t.TempDir()
	recv = &DataRecv{to: headReceiver{o: o, head: head}, Secrets: []string{"usr/sa1/certificate:/sa1/"}}
	_, err = recv.InstallDataByKind(naming.KindSec)
	require.NoError(t, err)
	fi, err = os.Stat(filepath.Join(head, "sa1", "certificate"))
	require.NoError(t, err, "usr/<name> is the user of the system namespace")
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	recv = &DataRecv{to: headReceiver{o: o, head: t.TempDir()}, Install: []string{"/certs/", "from", "system/usr/root", "key", "certificate"}}
	_, err = recv.install(context.Background())
	assert.ErrorContains(t, err, "unauthorized install", "a user not sharing with the namespace")
	recv = &DataRecv{to: headReceiver{o: o, head: t.TempDir()}, Secrets: []string{"usr/root/certificate:/root/"}}
	_, err = recv.InstallDataByKind(naming.KindSec)
	assert.ErrorContains(t, err, "unauthorized install")
}
