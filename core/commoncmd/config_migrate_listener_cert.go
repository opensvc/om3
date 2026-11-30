package commoncmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

var (
	// listenerCertCA is the cluster authority of v3, which the v2 one,
	// system/sec/ca-<cluster>, becomes at the first start of a node.
	listenerCertCA = naming.Path{Namespace: naming.NsSys, Kind: naming.KindSec, Name: "ca"}

	keyClusterName     = key.New("cluster", "name")
	keyListenerTLSSecs = key.New("listener", "tls_secs")
	keyListenerCertCA  = key.New("DEFAULT", "ca")
)

// secRef returns the sec a ca or a listener.tls_secs value names: a path, or
// a name in the system namespace.
func secRef(s string) (naming.Path, bool) {
	l := object.ListenerTLSSecs([]string{s})
	if len(l) == 0 {
		return naming.Path{}, false
	}
	return l[0], true
}

// listenerCertV2Sets returns the changes making the listener certificate of a
// v2 cluster, system/sec/cert-<cluster>, a certificate of listener.tls_secs:
// the listener presents it to the clients asking one of its names, as the
// name of the virtual address, and system/sec/cert, which names the cluster
// nodes, to the others. The ca it names, the v2 one, is the v3 one.
//
// The certificate v2 issued may name none of its alt_names: the cert watch
// issues it again, the sec being listed.
func listenerCertV2Sets(clusterCfg, certCfg *xconfig.T, cert naming.Path, clusterName string) (clusterSets, certSets []string) {
	v, _ := clusterCfg.GetStrict(keyListenerTLSSecs)
	tlsSecs := strings.Fields(v)
	if !slices.Contains(object.ListenerTLSSecs(tlsSecs), cert) {
		clusterSets = append(clusterSets, keyListenerTLSSecs.String()+"="+strings.Join(append(tlsSecs, cert.String()), " "))
	}
	caV2 := naming.Path{Namespace: naming.NsSys, Kind: naming.KindSec, Name: "ca-" + clusterName}
	caRef, _ := certCfg.GetStrict(keyListenerCertCA)
	if ca, ok := secRef(caRef); !ok || ca == caV2 {
		certSets = append(certSets, keyListenerCertCA.String()+"="+listenerCertCA.String())
	}
	return clusterSets, certSets
}

// migrateListenerCertV2 lists the listener certificate of a v2 cluster in
// listener.tls_secs, its ca set to the one of v3: see listenerCertV2Sets.
// The listener of v3 presents system/sec/cert to the clients asking no other
// name, which names the cluster nodes the peers verify.
func (t *CmdObjectConfigMigrate) migrateListenerCertV2(c *client.T, clusterPath naming.Path, cluster []byte) error {
	clusterCfg, err := xconfig.NewObject("", cluster)
	if err != nil {
		return fmt.Errorf("cluster: %w", err)
	}
	clusterName, _ := clusterCfg.GetStrict(keyClusterName)
	if clusterName == "" {
		return nil
	}
	cert := naming.Path{Namespace: naming.NsSys, Kind: naming.KindSec, Name: "cert-" + clusterName}
	b, err := configFile(c, cert)
	if errors.Is(err, errConfigNotFound) {
		// No listener certificate of v2.
		return nil
	} else if err != nil {
		return err
	}
	certCfg, err := xconfig.NewObject("", b)
	if err != nil {
		return fmt.Errorf("%s: %w", cert, err)
	}
	clusterSets, certSets := listenerCertV2Sets(clusterCfg, certCfg, cert, clusterName)
	if len(clusterSets) == 0 && len(certSets) == 0 {
		return nil
	}
	for _, s := range certSets {
		fmt.Printf("%s: set %s, the authority of v3\n", cert, s)
	}
	for _, s := range clusterSets {
		fmt.Printf("%s: set %s, %s presented to the clients asking one of its names\n", clusterPath, s, cert)
	}
	if t.DryRun {
		return nil
	}
	if len(certSets) > 0 {
		backup, err := backupConfig(objectBackupName(cert), b)
		if err != nil {
			return fmt.Errorf("%s: keep a copy of the configuration before changing it: %w", cert, err)
		}
		fmt.Printf("%s: the configuration as it was is kept in %s\n", cert, backup)
		if err := patchConfig(c, cert, certSets, nil); err != nil {
			return err
		}
	}
	if len(clusterSets) > 0 {
		backup, err := backupConfig(objectBackupName(clusterPath), cluster)
		if err != nil {
			return fmt.Errorf("%s: keep a copy of the configuration before changing it: %w", clusterPath, err)
		}
		fmt.Printf("%s: the configuration as it was is kept in %s\n", clusterPath, backup)
		if err := patchConfig(c, clusterPath, clusterSets, nil); err != nil {
			return err
		}
	}
	return nil
}
