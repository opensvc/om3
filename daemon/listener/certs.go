package listener

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/catrust"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/filesystems"
	"github.com/opensvc/om3/v3/util/findmnt"
	"github.com/opensvc/om3/v3/util/key"
)

var (
	certFileMode fs.FileMode = 0600
	certDirMode  fs.FileMode = 0700

	caPath   = naming.SecCa
	certPath = naming.SecCert
)

// certAltNames are the names the certificate of system/sec/cert is issued
// for: the cluster nodes, as a client or a peer reaches each of them by its
// name, and a node joining reaches the one enrolling it. The reference is
// evaluated when the certificate is issued, so the certificate the speaker
// renews when the cluster nodes change names the new ones.
const certAltNames = "{clusternodes}"

// caValidity is the validity of the certificate of system/sec/ca, which the
// speaker renews with the same key a fifth of it before its expiry, a year
// at most. Every certificate it signed is refused once it expires, by the
// peers of a node as by its clients: a node away when it was renewed has to
// be back before the former one expires, which a long validity leaves time
// for.
const caValidity = "10y"

// caRenewBefore returns how long before its expiry the certificate of
// system/sec/ca is renewed, for a validity.
func caRenewBefore(validity time.Duration) time.Duration {
	return min(validity/5, 365*24*time.Hour)
}

func (t *T) startCertFS(ctx context.Context) error {
	clusterName, err := getClusterName()
	if err != nil {
		return err
	}
	if err := t.mountCertFS(ctx); err != nil {
		return err
	}

	if err := t.installCaFiles(clusterName); err != nil {
		return err
	}

	if err := t.installCertFiles(clusterName); err != nil {
		return err
	}

	return nil
}

func (t *T) stopCertFS(ctx context.Context) error {
	tmpfs := filesystems.FromType("tmpfs")
	t.log.Infof("unmounting cert fs %s", rawconfig.Paths.Certs)
	if err := tmpfs.Umount(ctx, rawconfig.Paths.Certs); err != nil {
		return err
	}
	t.log.Infof("unmounted cert fs %s", rawconfig.Paths.Certs)
	return nil
}

// mountCertFS mounts the tmpfs of the certificate files, root's alone: the
// root of a tmpfs is everyone's to write in otherwise, as it was, mode 1777.
// A tmpfs already mounted there, as one a daemon stopping uncleanly left,
// and the directory of a node with no findmnt, are made root's alone too,
// before any file is written in them.
func (t *T) mountCertFS(ctx context.Context) error {
	if err := t.mountOrReuseCertFS(ctx); err != nil {
		return err
	}
	return secureCertDir(rawconfig.Paths.Certs)
}

func (t *T) mountOrReuseCertFS(ctx context.Context) error {
	if v, err := findmnt.HasMntWithTypes(ctx, []string{"tmpfs"}, rawconfig.Paths.Certs); err != nil {
		if err1, ok := err.(*exec.Error); ok {
			if err1.Name == "findmnt" && err1.Err == exec.ErrNotFound {
				// fallback when findmnt is not present
				if exists, err := file.ExistsAndDir(rawconfig.Paths.Certs); err != nil {
					return fmt.Errorf("mount cert fs can't detect file type %s: %w", rawconfig.Paths.Certs, err)
				} else if !exists {
					return fmt.Errorf("mount cert fs can't detect mandatory dir %s", rawconfig.Paths.Certs)
				}
				return nil
			}
			return nil
		}
		return err
	} else if v {
		return nil
	}
	tmpfs := filesystems.FromType("tmpfs")
	t.log.Infof("mounting cert fs %s", rawconfig.Paths.Certs)
	if err := tmpfs.Mount(ctx, "none", rawconfig.Paths.Certs, "rw,nosuid,nodev,noexec,relatime,size=1m,mode=0700"); err != nil {
		return fmt.Errorf("mount cert fs can't mount %s: %w", rawconfig.Paths.Certs, err)
	}
	t.log.Infof("mounted cert fs %s", rawconfig.Paths.Certs)
	return nil
}

// secureCertDir makes the directory of the certificate files the daemon
// user's, mode 0700, and removes the file of the private key of the cluster
// authority a former version installed there: the key is read from
// system/sec/ca where it signs.
func secureCertDir(dir string) error {
	if err := os.Chown(dir, os.Geteuid(), os.Getegid()); err != nil {
		return fmt.Errorf("secure cert dir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, certDirMode); err != nil {
		return fmt.Errorf("secure cert dir %s: %w", dir, err)
	}
	if err := os.Remove(filepath.Join(dir, "ca_private_key")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("secure cert dir %s: %w", dir, err)
	}
	return nil
}

// writeCertFile writes b to the certificate file p, through a new file
// renamed over it: a file someone made at p, or holds open, never receives
// the content, and the listeners reading p never read it half written.
func writeCertFile(p string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(certFileMode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// keyDecoder is a sec, decoding its keys.
type keyDecoder interface {
	DecodeKey(name string) ([]byte, error)
}

// installSecKey writes the key name of the sec to the certificate file p.
func installSecKey(sec keyDecoder, name, p string) error {
	b, err := sec.DecodeKey(name)
	if err != nil {
		return err
	}
	return writeCertFile(p, b)
}

func (t *T) installCaFiles(clusterName string) error {
	if !caPath.Exists() {
		if ok, err := t.migrateCaPathV2(clusterName); err != nil {
			return err
		} else if !ok {
			// Each node bootstrapping its own ca makes a ca of its own:
			// the peers refuse each other's certificate and token until
			// they share one.
			// The marker makes the node say its ca new in its hb
			// messages, for the nodes to agree on one: see catrust. It
			// is written first, as the ca bootstrapped is never again:
			// a node failing to write it, or stopping in between, would
			// say its own ca established for ever.
			marked := false
			if nodes := cluster.ConfigData.Get().Nodes; len(nodes) > 1 {
				if err := catrust.WriteMarker(time.Now()); err != nil {
					return fmt.Errorf("install ca files can't bootstrap initial %s: %w", caPath, err)
				}
				marked = true
				t.log.Warnf("install ca files bootstraps a new %s on a cluster of %d nodes: the peers must share one ca, the nodes of a new ca agree on one", caPath, len(nodes))
			}
			t.log.Infof("install ca files bootstrap initial %s", caPath)
			if err := t.bootStrapCaPath(clusterName); err != nil {
				if marked {
					if err := catrust.RemoveMarker(); err != nil {
						t.log.Warnf("install ca files: %s", err)
					}
				}
				return fmt.Errorf("install ca files can't bootstrap initial %s: %w", caPath, err)
			}
		}
	}
	caSec, err := object.NewSec(caPath, object.WithVolatile(true))
	if err != nil {
		return fmt.Errorf("install ca files can't get %s: %w", caPath, err)
	}

	if err := installSecKey(caSec, "certificate_chain", daemonenv.CACertChainFile()); err != nil {
		return fmt.Errorf("install ca files can't dump ca certificate_chain to %s: %w", daemonenv.CACertChainFile(), err)
	}
	t.log.Infof("install ca files dump ca certificate_chain to %s", daemonenv.CACertChainFile())

	// ca_certificates
	var b []byte
	validCA := make([]string, 0)
	caList := []string{caPath.String()}
	caList = append(caList, cluster.ConfigData.Get().CASecPaths...)
	for _, p := range caList {
		caPath, err := naming.ParsePath(p)
		if err != nil {
			t.log.Warnf("install ca files parse ca %s skipped: %s", p, err)
			continue
		}
		if !caPath.Exists() {
			t.log.Warnf("install ca files skip %s ca: sec object does not exist", caPath)
			continue
		}
		caSec, err := object.NewSec(caPath, object.WithVolatile(true))
		if err != nil {
			return fmt.Errorf("install ca files can't get %s for cert: %w", caPath, err)
		}
		chain, err := caSec.DecodeKey("certificate_chain")
		if err != nil {
			return fmt.Errorf("install ca files can't decode %s certificate_chain for cert: %w", caPath, err)
		}
		b = append(b, chain...)
		validCA = append(validCA, p)
	}
	if len(b) > 0 {
		dst := daemonenv.CAsCertFile()
		if err := writeCertFile(dst, b); err != nil {
			return fmt.Errorf("install ca files can't create %s: %w", dst, err)
		}
		t.log.Infof("install ca files updated %s ca:%s", dst, validCA)
	}

	// TODO: ca_crl
	return nil
}

func (t *T) installCertFiles(clusterName string) error {
	// The listener certificate of a v2 cluster, system/sec/cert-<cluster>,
	// is not system/sec/cert: its alt_names are the names its clients
	// asked, as the one of the virtual address, where the peers of v3
	// verify the names of the nodes. It is kept as it is, presented to
	// the clients asking its names once om cluster config migrate lists it
	// in listener.tls_secs, and system/sec/cert is made for the nodes.
	if !certPath.Exists() {
		t.log.Infof("install cert files bootstrap initial %s", certPath)
		if err := t.bootStrapCertPath(); err != nil {
			return fmt.Errorf("install cert files can't bootstrap %s: %w", certPath, err)
		}
	}
	certSec, err := object.NewSec(certPath, object.WithVolatile(true))
	if err != nil {
		return fmt.Errorf("install cert files can't get %s: %w", certPath, err)
	}

	if err := installSecKey(certSec, "private_key", daemonenv.KeyFile()); err != nil {
		return fmt.Errorf("install cert files can't dump cert private_key to %s: %w", daemonenv.KeyFile(), err)
	}
	t.log.Infof("install cert files dump cert private_key to %s", daemonenv.KeyFile())

	if err := installSecKey(certSec, "certificate_chain", daemonenv.CertChainFile()); err != nil {
		return fmt.Errorf("install cert files can't dump cert certificate_chain to %s: %w", daemonenv.CertChainFile(), err)
	}
	t.log.Infof("install cert files dump cert certificate_chain to %s", daemonenv.CertChainFile())

	return nil
}

// bootStrapCaPath makes the ca of the cluster, named after it, so a client
// inspecting it, or a trust store holding it, tells it apart from the ca of
// another cluster. A ca made before keeps its subject, which is the issuer
// of the certificates it signed.
func (t *T) bootStrapCaPath(clusterName string) error {
	p := caPath
	t.log.Infof("bootstrapping ca %s", p)
	caSec, err := object.NewSec(p, object.WithVolatile(false))
	if err != nil {
		return err
	}
	ops := []*keyop.T{
		keyop.New(key.New("DEFAULT", "validity"), keyop.Set, caValidity, 0),
		keyop.New(key.New("DEFAULT", "cn"), keyop.Set, clusterName+" CA", 0),
		keyop.New(key.New("DEFAULT", "o"), keyop.Set, "OpenSVC", 0),
	}
	for _, op := range ops {
		if err := caSec.Config().PrepareSet(*op); err != nil {
			return err
		}
	}
	t.log.Infof("bootstrap ca generating cert %s", p)
	return caSec.GenCert()
}

// migrateCaPathV2 migrates v2 ca to v3+ cert
//
//	return true, nil when v2 ca is migrated to v3
//	return false, nil when no v2 ca exists
//	return true, != nil when migration fails
func (t *T) migrateCaPathV2(clusterName string) (ok bool, err error) {
	caPathV2 := naming.Path{Name: "ca-" + clusterName, Namespace: naming.NsSys, Kind: naming.KindSec}
	ok = caPathV2.Exists()
	if !ok {
		return
	}
	t.log.Infof("migrate ca from %s to %s", caPathV2, caPath)
	if err = os.Rename(caPathV2.ConfigFile(), caPath.ConfigFile()); err != nil {
		err = fmt.Errorf("migrate ca %s to %s: %w", caPathV2, caPath, err)
		return
	}
	if err := os.RemoveAll(caPathV2.VarDir()); err != nil {
		// Ignore errors when deleting the directory; log a warning instead.
		t.log.Warnf("migrate previous ca %s can't remove directory %s: %s", caPathV2, caPathV2.VarDir(), err)
	}
	return
}

func (t *T) bootStrapCertPath() error {
	p := certPath
	t.log.Infof("create %s", p)
	certSec, err := object.NewSec(p, object.WithVolatile(false))
	if err != nil {
		return err
	}
	ops := []*keyop.T{
		keyop.New(key.New("DEFAULT", "ca"), keyop.Set, caPath.String(), 0),
		keyop.New(key.New("DEFAULT", "alt_names"), keyop.Set, certAltNames, 0),
	}
	for _, op := range ops {
		if err := certSec.Config().PrepareSet(*op); err != nil {
			return err
		}
	}
	t.log.Infof("gencert %s", p)
	return certSec.GenCert()
}

func getClusterName() (string, error) {
	clusterCfg, err := object.NewCluster(object.WithVolatile(true))
	if err != nil {
		return "", err
	}
	return clusterCfg.Name(), nil
}
