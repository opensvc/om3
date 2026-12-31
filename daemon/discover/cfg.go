package discover

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/flagfile"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/configannounce"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/icfg"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/remoteconfig"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

func (t *Manager) startSubscriptions() *pubsub.Subscription {
	sub := pubsub.SubFromContext(t.ctx, "daemon.discover.cfg", t.subQS)

	sub.AddFilter(&msgbus.ClusterConfigUpdated{})
	sub.AddFilter(&msgbus.ConfigFileUpdated{})

	sub.AddFilter(&msgbus.HeartbeatMessageTypeUpdated{}, t.labelLocalhost)

	// The events saying a peer may serve the configurations again, which
	// the fetches parked from it are probed on: see cfg_park.go.
	sub.AddFilter(&msgbus.DaemonListenerCertificateUpdated{})
	sub.AddFilter(&msgbus.DaemonListenerUpdated{})
	sub.AddFilter(&msgbus.NodeAlive{}, t.labelLocalhost)

	// Of every node: the last one holding the configuration of a namespace
	// may be a peer, see cfg_namespace.go.
	sub.AddFilter(&msgbus.InstanceConfigDeleted{})
	sub.AddFilter(&msgbus.InstanceConfigDeleting{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigFor{})
	sub.AddFilter(&msgbus.InstanceConfigManagerDone{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigUpdated{})

	// A node leaving the cluster, or going away in it, while a namespace is
	// missing its configuration: see cfg_namespace.go.
	sub.AddFilter(&msgbus.NodeMonitorDeleted{})
	sub.AddFilter(&msgbus.NodeMonitorUpdated{})

	sub.AddFilter(&msgbus.ObjectStatusUpdated{})
	sub.AddFilter(&msgbus.ObjectStatusDeleted{})

	sub.AddFilter(&msgbus.InstanceStatusUpdated{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceStatusDeleted{}, t.labelLocalhost)

	sub.Start()
	return sub
}

func (t *Manager) cfg(started chan<- bool) {
	t.log.Infof("cfg: started")
	defer t.log.Infof("cfg: stopped")
	defer func() {
		t.log.Tracef("cfg: flushing the command bus message queue")
		defer t.log.Tracef("cfg: flushed the command bus message queue")
		ticker := time.NewTicker(t.drainDuration)
		defer ticker.Stop()
		for {
			select {
			case <-t.ctx.Done():
				return
			case <-ticker.C:
				return
			case <-t.cfgCmdC:
			}
		}
	}()
	sub := t.startSubscriptions()
	defer func() {
		if err := sub.Stop(); err != nil {
			t.log.Errorf("cfg: subscription stop: %s", err)
		}
	}()
	if last := cluster.ConfigData.Get(); last != nil {
		msg := &msgbus.ClusterConfigUpdated{Value: *last}
		t.onClusterConfigUpdated(msg)
	}
	started <- true
	settleTimer := time.NewTimer(t.scanSettleTimeout)
	defer settleTimer.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-settleTimer.C:
			t.onScanSettleTimeout()
		case <-t.missingNamespaceConfigsC:
			t.onMissingNamespaceConfigs()
		case i := <-sub.C:
			switch c := i.(type) {
			case *msgbus.ClusterConfigUpdated:
				t.onClusterConfigUpdated(c)
			case *msgbus.ConfigFileUpdated:
				t.onConfigFileUpdated(c)

			case *msgbus.HeartbeatMessageTypeUpdated:
				t.onHeartbeatMessageTypeUpdated(c)

			case *msgbus.DaemonListenerCertificateUpdated:
				t.probeNow(c.Node)
			case *msgbus.DaemonListenerUpdated:
				t.probeNow(c.Node)
			case *msgbus.NodeAlive:
				t.probeNow(c.Node)

			case *msgbus.InstanceConfigDeleted:
				t.onInstanceConfigDeleted(c)
			case *msgbus.InstanceConfigDeleting:
				t.onInstanceConfigDeleting(c)
			case *msgbus.InstanceConfigFor:
				t.onInstanceConfigFor(c)
			case *msgbus.InstanceConfigManagerDone:
				t.onInstanceConfigManagerDone(c)
			case *msgbus.InstanceConfigUpdated:
				t.onInstanceConfigUpdated(c)

			case *msgbus.NodeMonitorDeleted:
				t.restartNamespaceConfigGrace()
			case *msgbus.NodeMonitorUpdated:
				t.onNodeMonitorUpdated(c)

			case *msgbus.ObjectStatusDeleted:
				t.onObjectStatusDeleted(c)
			case *msgbus.ObjectStatusUpdated:
				t.onObjectStatusUpdated(c)

			case *msgbus.InstanceStatusDeleted:
				t.onInstanceStatusDeleted(c)
			case *msgbus.InstanceStatusUpdated:
				t.onInstanceStatusUpdated(c)
			}
		case i := <-t.cfgCmdC:
			switch c := i.(type) {
			case *msgbus.RemoteFileConfig:
				t.onRemoteConfigFetched(c)
			case *fetchFailed:
				t.onFetchFailed(c)
			case *fetchRetry:
				t.onFetchRetry(c)
			case *foreignRecheck:
				t.onForeignRecheck(c)
			case *peerProbe:
				t.onPeerProbe(c)
			case *initialScan:
				t.onInitialScan(c)
			default:
				t.log.Errorf("cfg: unsupported command bus message type: %#v", i)
			}
		case nfo := <-t.objectList.InfoC:
			t.log.Infof("cfg: object list: " + nfo)
		case err := <-t.objectList.ErrC:
			t.log.Infof("cfg: object list error: %s", err)
		case nfo := <-t.nodeList.InfoC:
			t.log.Infof("cfg: node list: " + nfo)
		case err := <-t.nodeList.ErrC:
			t.log.Infof("cfg: node list: error: %s", err)
		}
	}
}

func (t *Manager) onClusterConfigUpdated(c *msgbus.ClusterConfigUpdated) {
	t.clusterConfig = c.Value
	t.nodeList.Add(c.NodesAdded...)
	t.nodeList.Del(c.NodesRemoved...)
	// The fetches parked: the ones from a node gone are forgotten, the
	// ones waiting for a change are fetched again, their nodes evaluated
	// with this configuration, and the peers are probed, the cluster
	// authorities it names possibly changed.
	for _, peer := range c.NodesRemoved {
		t.dropParkedPeer(peer)
	}
	t.replayParkedObjects()
	t.probeAllNow()
	t.drainReplay()
}

func (t *Manager) onInstanceStatusUpdated(c *msgbus.InstanceStatusUpdated) {
	prevWatched, ok := t.watched[c.Path]
	if !ok {
		prevWatched = make(map[string]any)
	}
	watched := make(map[string]any)
	mustWatch := func(rid string) bool {
		if resourceId, err := resourceid.Parse(rid); err != nil {
			return false
		} else if resourceId == nil {
			return false
		} else {
			switch resourceId.DriverGroup() {
			case driver.GroupTask:
			case driver.GroupSync:
			default:
				return false
			}
		}
		return true
	}
	// watch watches the run directory of a resource, making it when it is
	// missing: the first run of the resource would make it otherwise, and
	// that run would go unseen, the directory being watched only from the
	// status update following it.
	watch := func(runDir string) {
		if _, ok := prevWatched[runDir]; ok {
			watched[runDir] = nil
			return
		}
		if err := os.MkdirAll(runDir, 0755); err != nil {
			t.log.Warnf("fs: failed to make the run dir %s: %s", runDir, err)
			return
		}
		if err := t.fsWatcher.Add(runDir); err != nil {
			t.log.Warnf("fs: failed to add dir watch %s: %s", runDir, err)
		} else {
			t.log.Infof("fs: add dir watch %s", runDir)
			watched[runDir] = nil
		}
	}
	publishInitialRunFileUpdatedEvents := func(path naming.Path, node, rid, runDir string) {
		if _, ok := prevWatched[runDir]; ok {
			return
		}
		entries, err := os.ReadDir(runDir)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil {
			t.log.Warnf("fs: failed to list run files in %s: %s", runDir, err)
			return
		}
		for _, entry := range entries {
			filename := filepath.Join(runDir, entry.Name())
			t.PubDebounce(filename, &msgbus.RunFileUpdated{File: filename, Path: path, RID: rid, At: file.ModTime(filename)}, t.labelLocalhost, pubsub.Label{"namespace", path.Namespace}, pubsub.Label{"path", path.String()})
		}
	}
	installs := false
	for rid, _ := range c.Value.Resources {
		installs = installs || mustWatchInstalled(rid)
		if !mustWatch(rid) {
			continue
		}
		runDir := filepath.Join(c.Path.VarDir(), rid, "run")
		publishInitialRunFileUpdatedEvents(c.Path, c.Node, rid, runDir)
		watch(runDir)
	}
	if installs {
		// The records of the installs writing files, the files of a
		// record present before the watch told no one: they were
		// installed by a start, which what reads them follows.
		watch(datarecv.InstalledDir(c.Path))
	}
	for runDir, _ := range prevWatched {
		if _, ok := watched[runDir]; !ok {
			if err := t.fsWatcher.Remove(runDir); errors.Is(err, fsnotify.ErrNonExistentWatch) {
				// The watch went with the directory, removed
				// before.
			} else if err != nil {
				t.log.Warnf("fs: failed to remove dir watch %s (resource deleted): %s", runDir, err)
			} else {
				t.log.Infof("fs: remove dir watch %s (resource deleted)", runDir)
			}
		}
	}
	t.watched[c.Path] = watched
}

// mustWatchInstalled says if the resource rid may install files, a volume or
// a fs, whose records of the installs writing files are to be watched.
func mustWatchInstalled(rid string) bool {
	resourceId, err := resourceid.Parse(rid)
	if err != nil || resourceId == nil {
		return false
	}
	switch resourceId.DriverGroup() {
	case driver.GroupFS, driver.GroupVolume:
		return true
	default:
		return false
	}
}

func (t *Manager) onInstanceStatusDeleted(c *msgbus.InstanceStatusDeleted) {
	if watched, ok := t.watched[c.Path]; ok {
		for runDir, _ := range watched {
			if err := t.fsWatcher.Remove(runDir); errors.Is(err, fsnotify.ErrNonExistentWatch) {
				// The watch went with the directory, removed
				// before.
			} else if err != nil {
				t.log.Warnf("fs: failed to remove dir watch %s (instance deleted): %s", runDir, err)
			} else {
				t.log.Infof("fs: remove dir watch %s (instance deleted)", runDir)
			}
		}
		delete(t.watched, c.Path)
	}
}

func (t *Manager) onObjectStatusUpdated(c *msgbus.ObjectStatusUpdated) {
	t.objectList.Add(c.Path.String())
	t.scanDiscovered(c.Path)
}

func (t *Manager) onObjectStatusDeleted(c *msgbus.ObjectStatusDeleted) {
	t.objectList.Del(c.Path.String())
	t.scanDiscovered(c.Path)
}

func (t *Manager) onConfigFileUpdated(c *msgbus.ConfigFileUpdated) {
	if c.Path.Kind == naming.KindInvalid {
		// may be node.conf
		return
	}
	log := t.objectLogger(c.Path)
	s := c.Path.String()
	mtime := file.ModTime(c.File)
	if mtime.IsZero() {
		log.Infof("cfg: config file %s mtime is zero", c.File)
		t.scanDiscovered(c.Path)
		return
	}
	if _, ok := t.cfgMTime[s]; !ok {
		log.Infof("cfg: config file updated for %s: start icfg", c.Path)
		if err := icfg.Start(t.ctx, c.Path, c.File, t.cfgCmdC); err != nil {
			log.Infof("cfg: can't start icfg for %s: %s", c.Path, err)
			t.scanDiscovered(c.Path)
			return
		} else {
			t.cfgMTime[s] = mtime
			// The config is here: a check of it judged foreign
			// before is obsolete.
			delete(t.foreignPending, c.Path)
		}
	} else {
		log.Tracef("cfg: config file updated already have icfg: %s", c.Path)
	}
}

// onInstanceConfigManagerDone handles situation where icfg is done,
// but have to be started again:
//
//   - when config file is absent,
//     and it has not been deleted during a purge/delete imon orchestration (
//     t.cfgDeleting[p].
//     and it has not been deleted because of out of foreign instance config (
//     t.disableRecover[p]
//     and there is a peer with config for us that is the most recent config
//     where updated is >= t.cfgMTime[s]
//     => recovering config file from this peer:
//     calls t.onInstanceConfigUpdated with a recreated InstanceConfigUpdated
//     event from peer.
//
//   - file exists and is more recent than last t.cfgMTime[s] and t.disableRecover[p]
//     is not set.
//     => start new icfg and set the new t.cfgMTime[s]
//
// Example on delete/create config file:
//
//	1- delete config file
//	2- icfg will end because of deleted file
//	   => it will publish InstanceConfigManagerDone
//	3- config file created => publish ConfigFileUpdated
//	4- discover.cfg onConfigFileUpdated, ignored because icfg not yet done
//	5- discover.cfg onInstanceConfigManagerDone must start new icfg if config
//	   file still present
//
// Example on delete config file:
//
//	1- rm config file
//	2- discover.cfg onInstanceConfigManagerDone, config file exists on peers
//	   it is recovered using t.onInstanceConfigUpdated called with the most
//	   recent InstanceConfigUpdated from peer
func (t *Manager) onInstanceConfigManagerDone(c *msgbus.InstanceConfigManagerDone) {
	filename := c.File
	p := c.Path
	// The object is discovered as its configuration manager is done, but
	// for one recovering the configuration from a peer or starting again
	// on a newer file: its status, or its failure, settles it then.
	settled := true
	defer func() {
		if settled {
			t.scanDiscovered(p)
		}
	}()
	s := p.String()
	log := t.objectLogger(p)

	cleanup := func() {
		delete(t.cfgMTime, s)
		delete(t.cfgDeleting, p)
		delete(t.disableRecover, p)
		// The local instance is gone, whatever removed its
		// configuration: one made again is new, and what it uses is
		// what its first configuration says.
		delete(t.localUses, p)
	}

	if mtime := file.ModTime(filename); mtime.IsZero() {
		if _, ok := t.cfgDeleting[p]; ok {
			log.Infof("cfg: icfg is done, after imon crm deleting config file for %s", p)
		} else if _, ok := t.disableRecover[p]; ok {
			log.Infof("cfg: icfg is done, after removal foreign config file for %s", p)
		} else if waiters, ok := t.retainForeignConfigFor[p]; ok {
			if len(waiters) > 0 {
				log.Infof("cfg: on icfg done, no more local config file, drop peer config waiters %s", waiters)
			} else {
				log.Infof("cfg: on icfg done, no more local config file, no peer config waiters")
			}
		} else {
			if peer, instanceConfig := t.mostRecentPeerConfig(p); instanceConfig != nil {
				log.Infof("cfg: icfg is done, recovering config file for %s from %s", p, peer)
				settled = false
				cleanup()
				t.onInstanceConfigUpdated(&msgbus.InstanceConfigUpdated{
					Path:  p,
					Node:  peer,
					Value: *instanceConfig,
				})
				return
			}
			log.Infof("cfg: icfg is done for %s", p)
		}
		cleanup()
	} else if mtime.After(t.cfgMTime[s]) {
		if _, ok := t.disableRecover[p]; ok {
			log.Infof("cfg: icfg is done, foreign config file exists for %s", p)
			cleanup()
		} else {
			log.Infof("cfg: icfg is done, but recent config file exists for %s: start new icfg", p)
			if err := icfg.Start(t.ctx, p, filename, t.cfgCmdC); err != nil {
				log.Warnf("cfg: start new icfg for %s failed: %s", p, err)
				cleanup()
				return
			} else {
				settled = false
				t.cfgMTime[s] = mtime
				delete(t.foreignPending, p)
			}
		}
	} else {
		log.Infof("cfg: icfg is done for %s but unchanged config file", p)
		cleanup()
	}
}

func (t *Manager) mostRecentPeerConfig(p naming.Path) (peer string, cfg *instance.Config) {
	pathS := p.String()
	for n, peerConfig := range instance.ConfigData.GetByPath(p) {
		if n == t.localhost {
			continue
		}
		if t.inScope(peerConfig) {
			if (cfg == nil || cfg.UpdatedAt.Before(peerConfig.UpdatedAt)) &&
				!t.cfgMTime[pathS].After(peerConfig.UpdatedAt) {
				cfg = peerConfig
				peer = n
			}
		}
	}
	return
}

func (t *Manager) onInstanceConfigUpdated(c *msgbus.InstanceConfigUpdated) {
	t.checkNamespaceConfig(c.Path)
	if c.Node == t.localhost {
		if c.Path == naming.SecCa || c.Path == naming.SecCert {
			// The certificates the node presents and verifies the
			// peers with changed: the peers whose fetches are parked
			// may be served now.
			t.probeAllNow()
		}
		t.onLocalConfigUpdated(c.Path, c.Value)
		return
	}
	t.onRemoteConfigUpdated(c.Path, c.Node, c.Value)
}

func (t *Manager) onRemoteConfigUpdated(p naming.Path, node string, remoteInstanceConfig instance.Config) {
	pathS := p.String()
	log := t.objectLogger(p)
	localUpdated := file.ModTime(p.ConfigFile())

	icfgFor, hasIcfgFor := t.instanceConfigFor[p]

	if waitPeerConfig, ok := t.retainForeignConfigFor[p]; ok {
		if t.inScope(&remoteInstanceConfig) {
			if !hasIcfgFor || remoteInstanceConfig.UpdatedAt.After(icfgFor.UpdatedAt) {
				log.Infof("cfg: config is not anymore foreign peer node %s has %s with scope (%s)", node, p, strings.Join(remoteInstanceConfig.Scope, ","))
				delete(t.retainForeignConfigFor, p)
				delete(t.instanceConfigFor, p)
			}
		} else {
			l := make([]string, 0)
			updates := false
			for _, waiting := range waitPeerConfig {
				if waiting == node {
					updates = true
					continue
				}
				l = append(l, waiting)
			}
			if updates {
				t.retainForeignConfigFor[p] = l
				if len(l) > 0 {
					log.Infof("cfg: retain the foreign config file for %s until remaining peers have retrieved it (%s)",
						p, strings.Join(t.retainForeignConfigFor[p], ","))
				} else {
					log.Infof("cfg: can release the foreign config file for %s: all remaining peers have retrieved it", p)
				}
			}
		}
	}
	// Never drop local cluster config, ignore remote config older that local
	if !p.Equal(naming.Cluster) &&
		(remoteInstanceConfig.UpdatedAt.After(localUpdated) || remoteInstanceConfig.UpdatedAt.Equal(localUpdated)) &&
		!t.inScope(&remoteInstanceConfig) {
		if peer, ok := t.inScopeElsewhere(p, node, remoteInstanceConfig.UpdatedAt); ok {
			// The scope of node is the one of the cluster nodes it
			// knew, as before this node joined: a peer as recent has
			// this node in it. The config is kept, and its fetch.
			log.Infof("cfg: keep %s: node %s has not this node in its scope (%s), node %s has", pathS, node, strings.Join(remoteInstanceConfig.Scope, ","), peer)
			if !file.Exists(p.ConfigFile()) && t.fetcherFrom[pathS] == "" {
				t.scheduleForeignRecheck(p, 0)
			}
			return
		}
		fetching := t.fetcherFrom[pathS] != ""
		t.cancelFetcher(pathS)
		cfgFile := p.ConfigFile()
		removed := false
		if file.Exists(cfgFile) && len(t.retainForeignConfigFor[p]) == 0 {
			log.Infof("cfg: removing foreign config file for %s", pathS)
			t.removeConfigFileAndDisableRecover(p, remoteInstanceConfig.UpdatedAt)
			delete(t.cfgMTime, pathS)
			delete(t.retainForeignConfigFor, p)
			delete(t.instanceConfigFor, p)
			removed = true
		}
		if removed || fetching {
			// Checked again for a while: the peers having this node
			// in the scope may tell it after, and would never tell
			// it again.
			t.scheduleForeignRecheck(p, 0)
		}
		return
	}
	if mtime, ok := t.cfgMTime[pathS]; ok {
		if !remoteInstanceConfig.UpdatedAt.After(mtime) {
			// our version is more recent than remote one
			return
		}
	}
	if !remoteInstanceConfig.UpdatedAt.After(localUpdated) {
		// Not yet started icfg, but file exists
		return
	}
	if remoteFetcherUpdated, ok := t.fetcherUpdated[pathS]; ok {
		// fetcher in progress for s, verify if new fetcher is required
		if remoteInstanceConfig.UpdatedAt.After(remoteFetcherUpdated) {
			log.Infof("cfg: cancel pending remote cfg fetcher, a more recent %s config is available on node %s", pathS, node)
			t.cancelFetcher(pathS)
		} else {
			// let running fetcher does its job
			return
		}
	}
	if _, ok := t.disableRecover[p]; ok && !file.Exists(p.ConfigFile()) {
		// The icfg of the file removed as foreign is not done: the
		// config fetched now would land before its end, and get a
		// second icfg. Fetched once it is, by the check of the
		// foreign config.
		log.Infof("cfg: wait the end of the icfg of the foreign config file removed to fetch %s from %s", pathS, node)
		t.scheduleForeignRecheck(p, 0)
		return
	}
	var needStoppedFlag bool
	if !p.Exists() && remoteInstanceConfig.ActorConfig != nil && daemonStartsOnItsOwn(remoteInstanceConfig.ActorConfig.Orchestrate) && len(remoteInstanceConfig.Scope) > 1 {
		needStoppedFlag = true
	}
	log.Infof("cfg: fetch config from %s@%s", pathS, node)
	t.fetchConfigFromRemote(fetchArgs{path: p, peer: node, updatedAt: remoteInstanceConfig.UpdatedAt, needStoppedFlag: needStoppedFlag, scope: remoteInstanceConfig.Scope})
}

// removeConfigFileAndDisableRecover is called to remove config file on localhost
//
// When t.cfgMTime[pathS] exists, it sets t.cfgMTime[pathS] to updatedAt. This
// prevents onInstanceConfigManagerDone -> recover (icfg is running but will
// die because of config file removal => icfg will publish InstanceConfigManagerDone).
func (t *Manager) removeConfigFileAndDisableRecover(p naming.Path, updatedAt time.Time) {
	cfgFile := p.ConfigFile()
	pathS := p.String()
	log := t.objectLogger(p)
	bckName := fmt.Sprintf("%s.%s.%s_%s.bck", p.Namespace, p.Kind, p.Name, time.Now().Format(time.RFC3339))
	bckCfgFile := path.Join(rawconfig.Paths.Backup, bckName)
	log.Infof("cfg: archive removed file %s to %s", cfgFile, bckCfgFile)
	// Prefer file.Move to avoid syscall.EXDEV errors on os.Rename
	if err := file.Move(cfgFile, bckCfgFile); err != nil {
		log.Tracef("cfg: archive removed file %s: %s", cfgFile, err)
	}
	if _, ok := t.cfgMTime[pathS]; ok {
		// the running icfg will die soon, onInstanceConfigManagerDone will be called
		// and must not try to recover the config.
		t.disableRecover[p] = updatedAt
		log.Tracef("cfg: disable the next onInstanceConfigManagerDone recovering of %s configuration", p)
	}
}

// onHeartbeatMessageTypeUpdated must re-emit pending instanceConfigFor event when the
// HeartbeatMessageTypeUpdated.To is "patch".
// instanceConfigFor are not applied during apply full.
func (t *Manager) onHeartbeatMessageTypeUpdated(c *msgbus.HeartbeatMessageTypeUpdated) {
	if c.To != "patch" {
		return
	}
	t.log.Tracef("cfg: hb message type is now patch, verify if foreign config file event must be re-emmited")
	for p, ev := range t.instanceConfigFor {
		mtime := file.ModTime(p.ConfigFile())
		if !mtime.IsZero() && len(ev.Scope) > 0 {
			t.objectLogger(p).Infof("cfg: re-publish remaining foreign config file %s for peers", p)
			t.publisher.Pub(&msgbus.InstanceConfigFor{
				Path:        p,
				Node:        t.localhost,
				Orchestrate: ev.Orchestrate,
				Scope:       append([]string{}, ev.Scope...),
				UpdatedAt:   ev.UpdatedAt,
			},
				pubsub.Label{"namespace", p.Namespace},
				pubsub.Label{"path", p.String()},
				t.labelLocalhost,
			)
		} else {
			t.objectLogger(p).Tracef("cfg: drop obsolete foreign config file %s event, local config file is absent", ev.Path)
			delete(t.instanceConfigFor, p)
		}
	}
}

func (t *Manager) onInstanceConfigDeleting(c *msgbus.InstanceConfigDeleting) {
	if c.Node != t.localhost {
		return
	}
	t.cfgDeleting[c.Path] = true
	delete(t.localUses, c.Path)
	// A fetch started before is for a configuration the delete is about to
	// remove: installed after it, it would bring the object back.
	t.cancelFetcher(c.Path.String())
}

// isBeingRemoved says the object is being deleted or purged, on this node or
// on the peer a configuration comes from.
//
// A configuration a peer writes meanwhile is not one to install: the node
// leading a purge unprovisions after the others, and what its resources
// unset of the configuration as they unprovision is written while the others
// are deleting theirs. Fetched, it would land after their delete, and bring
// back an object the orchestration that removed it is no longer there to
// remove.
//
// The delete of this node counts once it removed the configuration file: a
// delete that failed leaves the file, and the configurations of the peers
// are the ones to follow again. While the delete runs, the global expect of
// the local monitor says the object is being removed.
func (t *Manager) isBeingRemoved(p naming.Path, peer string) bool {
	if t.cfgDeleting[p] && !file.Exists(p.ConfigFile()) {
		return true
	}
	for _, node := range []string{t.localhost, peer} {
		mon := instance.MonitorData.GetByPathAndNode(p, node)
		if mon == nil {
			continue
		}
		switch mon.GlobalExpect {
		case instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged:
			return true
		}
	}
	return false
}

// onInstanceConfigFor is called on InstanceConfigFor event.
//
// It cancels obsolete fetcher if any.
// A peer's foreign config without this node in its scope is not judged when
// another peer publishes a version as recent with this node in it: the config
// is kept, and its recovery.
// If more recent local exists it returns
// else it calls onInstanceConfigForFromLocalhost or onInstanceConfigForFromPeer
func (t *Manager) onInstanceConfigFor(c *msgbus.InstanceConfigFor) {
	if c.Path.Equal(naming.Cluster) {
		t.log.Warnf("humm InstanceConfigFor for cluster!")
		return
	}

	log := t.objectLogger(c.Path)
	pathS := c.Path.String()

	if fetchingUpdatingAt, ok := t.fetcherUpdated[pathS]; ok {
		if c.UpdatedAt.After(fetchingUpdatingAt) {
			log.Infof("cfg: cancel current fetcher because of more recent config file from %s@%s%s (was fetching from %s)",
				c.Path, c.Node, c.Scope, t.fetcherFrom[pathS])
			t.cancelFetcher(pathS)
		}
	}

	if c.Node != t.localhost && !inList(t.localhost, c.Scope) {
		if peer, ok := t.inScopeElsewhere(c.Path, c.Node, c.UpdatedAt); ok {
			// The scope of the file node holds is the one it
			// evaluated: a peer publishes a config as recent with
			// this node in it. The config is kept, and its icfg
			// keeps recovering it.
			log.Infof("cfg: keep %s: the foreign config file of node %s has not this node in its scope (%s), node %s has", pathS, c.Node, strings.Join(c.Scope, ","), peer)
			if !file.Exists(c.Path.ConfigFile()) && t.fetcherFrom[pathS] == "" {
				// As after the cancel of the fetch of an older
				// version above.
				t.scheduleForeignRecheck(c.Path, 0)
			}
			return
		}
	}

	// The running icfg must not recover the local file when it ends, as the
	// file is foreign: ours, out of its scope, or a peer's not for us, that
	// is removed. A peer's configuration for us is fetched, and a local
	// file removed meanwhile is recovered from it: a stale flag would keep
	// a later removal from being recovered.
	if _, ok := t.cfgMTime[pathS]; ok && (c.Node == t.localhost || !inList(t.localhost, c.Scope)) {
		t.disableRecover[c.Path] = c.UpdatedAt
	}

	if c.Node == t.localhost {
		t.onInstanceConfigForFromLocalhost(c)
	} else {
		t.onInstanceConfigForFromPeer(c)
	}
}

// onInstanceConfigForFromLocalhost is called on InstanceConfigFor event from localhost.
func (t *Manager) onInstanceConfigForFromLocalhost(c *msgbus.InstanceConfigFor) {
	log := t.objectLogger(c.Path)
	cfgFile := c.Path.ConfigFile()
	cfgFileUpdatedAt := file.ModTime(cfgFile)

	if cfgFileUpdatedAt.IsZero() {
		log.Infof("cfg: foreign config file for %s has disappeared", c.Path)
		t.abortRetainForeignConfig(c.Path)
	} else {
		// we have local config file
		if cfgFileUpdatedAt.After(c.UpdatedAt) {
			log.Infof("cfg: ignore obsolete foreign config file %s with scopes %s", c.Path, c.Scope)
			t.abortRetainForeignConfig(c.Path)
		} else if len(c.Scope) == 0 {
			log.Infof("cfg: removing foreign config file %s that has no scopes", c.Path)
			t.removeConfigFileAndDisableRecover(c.Path, c.UpdatedAt)
			t.abortRetainForeignConfig(c.Path)
		} else {
			log.Infof("cfg: retain the foreign config file for %s until peers have retrieved it (%s)", c.Path, strings.Join(c.Scope, ","))
			t.retainForeignConfigFor[c.Path] = c.Scope
			t.instanceConfigFor[c.Path] = c
		}
	}
}

func (t *Manager) onInstanceConfigForFromPeer(c *msgbus.InstanceConfigFor) {
	log := t.objectLogger(c.Path)

	pathS := c.Path.String()

	cfgFile := c.Path.ConfigFile()
	hasLocalConfigFile := file.Exists(cfgFile)
	peerConfigUpdatedAt := c.UpdatedAt
	localFileUpdated := file.ModTime(cfgFile)

	if localFileUpdated.After(peerConfigUpdatedAt) {
		log.Infof("cfg: ignore obsolete foreign config file for %s from %s", c.Path, c.Node)
		t.abortRetainForeignConfig(c.Path)
		return
	}

	if !inList(t.localhost, c.Scope) {
		// peer node has an extra config file that is not for us
		if hasLocalConfigFile {
			log.Infof("cfg: removing foreign config file for %s from %s", c.Path, c.Node)
			t.removeConfigFileAndDisableRecover(c.Path, c.UpdatedAt)
			t.abortRetainForeignConfig(c.Path)
		}
		return
	}

	// peer node has an extra config file for us
	if mtime, ok := t.cfgMTime[pathS]; ok {
		if !peerConfigUpdatedAt.After(mtime) {
			log.Infof("cfg: more recent icfg has been started, ignore foreign config file for %s from %s", c.Path, c.Node)
			return
		}
	}
	if !peerConfigUpdatedAt.After(localFileUpdated) {
		log.Infof("cfg: more recent config file exists, ignore foreign config file for %s from %s", c.Path, c.Node)
		return
	}
	if t.fetcherUpdated[pathS].Equal(peerConfigUpdatedAt) {
		// let running fetcher does its job
		return
	}
	var needStoppedFlag bool
	if daemonStartsOnItsOwn(c.Orchestrate) && len(c.Scope) > 1 {
		needStoppedFlag = true
	}
	log.Infof("cfg: fetch config %s from foreign config file on %s", c.Path, c.Node)
	t.fetchConfigFromRemote(fetchArgs{path: c.Path, peer: c.Node, updatedAt: c.UpdatedAt, needStoppedFlag: needStoppedFlag, scope: c.Scope})
}

func (t *Manager) abortRetainForeignConfig(p naming.Path) {
	if waitingPeers, ok := t.retainForeignConfigFor[p]; ok {
		t.objectLogger(p).Infof("cfg: abort retain foreign config file for %s peers (%s)", p, strings.Join(waitingPeers, ","))
	}
	delete(t.retainForeignConfigFor, p)
	delete(t.instanceConfigFor, p)
}

func (t *Manager) onRemoteConfigFetched(c *msgbus.RemoteFileConfig) {
	log := t.objectLogger(c.Path)

	// handleStoppedFlag flags the instance the fetched configuration creates
	// as stopped on purpose, so the daemon does not start it as soon as the
	// configuration lands. This used to freeze the instance, which said that
	// the operator had asked the daemon to keep its hands off the node, and
	// stayed on long after the reason for it had passed.
	handleStoppedFlag := func(confFile string) error {
		if !c.MarkStopped {
			// The fetcher didn't ask for it
			return nil
		}
		if instance.ConfigData.GetByPathAndNode(c.Path, t.localhost) != nil {
			// We already have a local instance, never flag on fetch
			return nil
		}
		if err := flagfile.Set(c.Path.StoppedFile()); err != nil {
			t.log.Errorf("cfg: can't flag instance stopped before installing %s config fetched from node %s: %s", c.Path, c.Node, err)
			return err
		}
		log.Infof("cfg: flag instance stopped before installing %s config fetched from node %s", c.Path, c.Node)
		return nil
	}

	defer t.drainReplay()
	defer t.endFetcher(c.Path.String(), c.Ctx)
	select {
	case <-c.Ctx.Done():
		c.Err <- nil
	default:
		if t.isBeingRemoved(c.Path, c.Node) {
			log.Infof("cfg: drop the %s config fetched from node %s: the object is being removed", c.Path, c.Node)
			c.Err <- nil
			return
		}
		if tombstone.Data.Kills(c.Path.String(), file.ModTime(c.File)) {
			// A record of its delete heard during the fetch.
			log.Infof("cfg: drop the %s config fetched from node %s: its version was deleted", c.Path, c.Node)
			_ = os.Remove(c.File)
			c.Err <- nil
			return
		}
		confFile := c.Path.ConfigFile()
		if err := handleStoppedFlag(confFile); err != nil {
			c.Err <- err
			return
		}
		// Installed under the lock every writer of the file takes, so a
		// local write checked against the file this replaces does not land
		// over it. The fetch synced the file to stable storage, so a
		// reboot does not find it empty: the loop only renames it. A sync
		// here, on a disk busy with many objects at once, held up the
		// loop, and the start of the config managers of every object with
		// it, up to 80s for 850 objects: a delete ran meanwhile on the
		// nodes whose instance had no manager yet, and was not seen there.
		if err := xconfig.InstallSyncedFile(c.File, confFile); err != nil {
			log.Errorf("cfg: can't install %s config fetched from node %s to %s: %s", c.Path, c.Node, confFile, err)
			c.Err <- err
		} else {
			log.Infof("cfg: install %s config fetched from node %s", c.Path, c.Node)
			// The config is here: a check of it judged foreign
			// before is obsolete, and fetching it again once
			// removed is the work of the recovery, after its icfg.
			delete(t.foreignPending, c.Path)
			t.onFetched(c.Path, c.Node)
			// Said now rather than by the filesystem watcher, which
			// debounces the events of a file for 200ms: the node that wrote
			// the configuration waits for this one to report it installed.
			// The watcher does not say it again: see configannounce.
			configannounce.Written(t.publisher, c.Path)
			// A datastore fetched carries the keys a local volume may
			// install: the node the keys were written on refreshed its own
			// volumes, this one refreshes its.
			t.onDataStoreConfigFetched(c.Path)
		}
		c.Err <- nil
	}
}

func (t *Manager) inScope(cfg *instance.Config) bool {
	return inList(t.localhost, cfg.Scope)
}

func (t *Manager) cancelFetcher(s string) {
	if cancel, ok := t.fetcherCancel[s]; ok {
		peer := t.fetcherFrom[s]
		t.log.Tracef("cfg: cancelFetcher %s@%s", s, peer)
		cancel()
		delete(t.fetcherCancel, s)
		delete(t.fetcherCtx, s)
		delete(t.fetcherNodeCancel[peer], s)
		delete(t.fetcherUpdated, s)
		delete(t.fetcherFrom, s)
	}
}

// endFetcher ends the fetcher of s whose result is the one of ctx.
//
// A result is handled after the fetcher that sent it may have been replaced:
// a more recent configuration cancels the fetcher running and starts another
// one, while the result of the first is already on its way. Ending the
// fetcher of s whatever it is would cancel the one fetching the more recent
// configuration, and the node would keep the older one until the next write.
func (t *Manager) endFetcher(s string, ctx context.Context) {
	if t.fetcherCtx[s] != ctx {
		return
	}
	t.cancelFetcher(s)
}

func (t *Manager) fetchConfigFromRemote(a fetchArgs) {
	p, peer, updatedAt := a.path, a.peer, a.updatedAt
	if peer == "" {
		t.objectLogger(p).Errorf("cfg: fetch config %s from node ''", p)
		return
	}
	s := p.String()
	if t.isBeingRemoved(p, peer) {
		// Checked here, where every path to a fetch goes, so none starts
		// one the delete would race.
		t.objectLogger(p).Infof("cfg: ignore the %s config of node %s: the object is being removed", s, peer)
		return
	}
	if tombstone.Data.Kills(s, updatedAt) {
		// The version a delete or a purge removed, as one a node away
		// then still holds: fetched, it would bring the object back.
		t.objectLogger(p).Infof("cfg: ignore the %s config of node %s: its version %s was deleted", s, peer, updatedAt.Format(time.RFC3339Nano))
		return
	}
	if n, ok := t.fetcherFrom[s]; ok {
		t.objectLogger(p).Errorf("cfg: fetcher already in progress for %s from node %s", s, n)
		return
	}
	ctx, cancel := context.WithCancel(t.ctx)
	t.fetcherCancel[s] = cancel
	t.fetcherCtx[s] = ctx
	t.fetcherFrom[s] = peer
	t.fetcherUpdated[s] = updatedAt
	if _, ok := t.fetcherNodeCancel[peer]; !ok {
		t.fetcherNodeCancel[peer] = make(map[string]context.CancelFunc)
	}
	t.fetcherNodeCancel[peer][s] = cancel

	cli, err := newDaemonClient(peer)
	if err != nil {
		t.objectLogger(p).Errorf("cfg: can't create newDaemonClient to fetch %s from node %s: %s", p, peer, err)
		// Left registered, the fetcher would refuse every later one as
		// already in progress.
		t.cancelFetcher(s)
		return
	}
	go fetch(ctx, cli, a, t.cfgCmdC)
}

func fetch(ctx context.Context, cli *client.T, a fetchArgs, cmdC chan<- any) {
	p, peer := a.path, a.peer
	id := p.String() + "@" + peer
	log := naming.LogWithPath(plog.NewDefaultLogger(), p).
		Attr("pkg", "daemon/discover").
		Attr("id", id).WithPrefix("daemon: discover: cfg: fetch: ")
	if peer == "" {
		log.Errorf("fetch called without peer for %s", p)
		panic("daemon/discover.cfg call fetch without peer")
	}
	// failed tells the manager the fetch ended with no configuration to
	// install, and whether to fetch again. A fetch cancelled is not said:
	// whoever cancelled it ended it.
	failed := func(err error, retry, peerFault bool) {
		select {
		case cmdC <- &fetchFailed{fetchArgs: a, ctx: ctx, err: err, retry: retry, peerFault: peerFault}:
		case <-ctx.Done():
		}
	}
	tmpFilename, updated, err := remoteconfig.FetchObjectConfigFile(cli, p)
	if err != nil {
		log.Warnf("unable to retrieve %s from %s: %s", id, cli.URL(), err)
		time.Sleep(250 * time.Millisecond)
		url := daemonsubsystem.PeerURL(peer)
		if url == cli.URL() {
			failed(err, true, isPeerFault(err))
			return
		} else {
			log.Infof("detected updated %s url: recreate client to fetch %s", peer, id)
			if cli, err = newDaemonClient(peer); err != nil {
				log.Errorf("unable to recreate client: %s", err)
				failed(err, true, true)
				return
			}
			if tmpFilename, updated, err = remoteconfig.FetchObjectConfigFile(cli, p); err != nil {
				log.Infof("unable to retrieve %s from outdated url %s: %s", id, cli.URL(), err)
				failed(err, true, isPeerFault(err))
				return
			}
		}
	}
	defer func() {
		log.Tracef("routine done for instance %s@%s", p, peer)
		_ = os.Remove(tmpFilename)
	}()
	configure, err := object.NewConfigurer(p, object.WithConfigFile(tmpFilename), object.WithVolatile(true))
	if err != nil {
		log.Errorf("can't configure %s: %s", p, err)
		failed(err, true, false)
		return
	}
	nodes, err := configure.Config().Referrer.Nodes()
	if err != nil {
		log.Errorf("can't eval nodes for %s: %s", p, err)
		failed(err, true, false)
		return
	}
	validScope := false
	for _, n := range nodes {
		if n == hostname.Hostname() {
			validScope = true
			break
		}
	}
	if !validScope {
		// Not for this node anymore: nothing to fetch again.
		log.Infof("invalid scope %s", nodes)
		failed(fmt.Errorf("invalid scope %s", nodes), false, false)
		return
	}
	select {
	case <-ctx.Done():
		log.Infof("abort on done context for %s", id)
		return
	default:
		err := make(chan error)
		cmdC <- &msgbus.RemoteFileConfig{
			Path:        p,
			Node:        peer,
			File:        tmpFilename,
			MarkStopped: a.needStoppedFlag,
			UpdatedAt:   updated,
			Ctx:         ctx,
			Err:         err,
		}
		<-err
	}
}

func newDaemonClient(n string) (*client.T, error) {
	return client.New(
		client.WithURL(daemonsubsystem.PeerURL(n)),
		client.WithServerName(n),
		client.WithBearerFunc(daemonauth.CreateNodeToken),
		client.WithCertificate(daemonenv.CertChainFile()),
	)
}

func inList(s string, l []string) bool {
	for _, v := range l {
		if s == v {
			return true
		}
	}
	return false
}

// daemonStartsOnItsOwn says the daemon starts an object with this orchestrate
// value without being asked, which is what makes the stopped flag needed on a
// configuration landing where no instance was.
//
// The ha value starts it on the next decision, the start value on the next
// boot. Only ha was named here, where the object creation names both, so the
// flag the creation of an orchestrate=start object raises was not raised on
// the nodes its configuration reached.
func daemonStartsOnItsOwn(orchestrate string) bool {
	switch orchestrate {
	case "ha", "start":
		return true
	default:
		return false
	}
}
