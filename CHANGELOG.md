# Changelog

The changes of each OpenSVC Agent release since 3.0.0, the ones a user or an
operator sees. What 3.0 changes coming from 2.1 is in
[RELEASE-NOTES-3.0.md](RELEASE-NOTES-3.0.md).

Each release lists its changes under Added, Changed, Fixed and Removed, and
says the actions an upgrade needs under **Upgrade**.

## Unreleased

### Changed

* **`listener.dns_port` defaults to 335, no longer 953.** The port the daemon
  serves the cluster zones on to the nameserver of its node stays below 1024,
  so no user of the node can take it while the daemon is down, and leaves the
  range the RPC programs bind privileged ports in at random: rpc.statd, by
  bindresvport, takes one of 512 to 1023 at boot, and the NFS client of the
  kernel one of 665 to 1023. One of them holding 953 left the zones unserved,
  the nameserver of the node answering SERVFAIL for the cluster names. 953 is
  also the port IANA assigns to rndc, the control of BIND; 335 is assigned to
  no service. A node setting `listener.dns_port` keeps its value.

  **Upgrade:** the nameserver of each node keeps transferring the zones from
  953 until the dns service restarts, which reads the port again through the
  `{dnsport}` reference: it serves its copy meanwhile, until the expiry of the
  zones, `cluster.dns_expire`. Restart the dns service of each node after its
  upgrade, `om system/svc/dns restart`, or set `listener.dns_port = 953` to
  keep the former port.

* **The daemon serves the cluster zones only in a cluster with nameservers.**
  With `cluster.dns` empty, as with `listener.dns_port` negative, which a node
  running no nameserver of the cluster sets, no port is bound. The
  `primary_error` of the dns subsystem status says why the zones are not
  served.

* **The zone server drops the udp datagrams of other users unparsed.** A
  datagram of a user other than root and `listener.dns_uid` is dropped as it
  is read, answered nothing, as a tcp connection of such a user is closed as
  it is accepted. A query of a type the zone server does not serve was
  answered REFUSED to any user of the node.

* **The actions of the collector are refused unless allowed.** A node runs the
  service, node and cluster actions the collector queues for it, as root, only
  when `collector.actions = true`, a keyword new in this release. Not set or
  `false`, it takes them and sends the result of each without running it, a
  failure whose error says the node refused it, and logs each refusal as a
  warning. A new installation refuses them until the keyword says otherwise.
  `om cluster config migrate` and `om node config migrate` report a
  configuration naming a collector and not setting `collector.actions`.

  **Upgrade:** an upgraded node keeps running them, as 3.0.0 and 2.1 did with
  no keyword to turn them off. At its first start, the daemon of a node an
  earlier agent ran on, told by a file in `<var>/node` where a new installation
  has none, sets `collector.actions = true` in the cluster configuration when a
  collector is configured, by `collector.url`, `collector.feeder`,
  `collector.server` or their deprecated `node.collector*` forms, for every
  node or for one, and `collector.actions` is set nowhere, and logs it as a
  warning. The decision is made once, written in
  `<var>/node/collector/actions_decided`: the keyword unset later is not set
  again. Set `collector.actions = false` before the upgrade to refuse them.

* **The configuration migration writes the collector section.** `om cluster
  config migrate` and `om node config migrate` move the deprecated
  `node.collector`, `node.collector_feeder`, `node.collector_server`,
  `node.collector_timeout`, `node.collector_ping_interval` and
  `node.collector_status_delay`, and the 2.1 `node.db_min_ping_interval` and
  `node.db_min_update_interval`, to `collector.url`, `collector.feeder`,
  `collector.server`, `collector.timeout`, `collector.ping_interval` and
  `collector.status_delay`, scopes included: they wrote the 2.1 names under the
  deprecated ones, which the validation warns about. A keyword om does not
  read, beside the one it reads, is dropped. They also drop `node.dblogcron`,
  as om reports no action the scheduler starts, `node.db_update_interval` and
  the `patches` section, which om no longer reads.

* **The default of `node.collector_timeout` is 10s,** as the one of
  `collector.timeout`, which om reads when neither is set: the timeout of the
  collector requests is 10s by default, where it was 5s in 2.1.

### Fixed

* **md resync:** each configured leg is resolved on its own, one leg not
  resolved no longer leaving the others out; the array uuid of a 0.90
  superblock, as of an imported array, is read, such a leg having been taken
  for one with no array uuid and never added back; and when mdadm does not
  run, the resync says why and stops, rather than "error -1".

* **Nodes bootstrapping their own ca agree sooner.** A node of a new ca retries
  a failed adoption of the ca of a peer after 1s, then twice the delay up to
  10s: the first retry waited for the second tick of a 10s ticker, 20s, past
  the start of a peer that did not know the certificate of the node yet.

* **An action asked of an object whose instance monitor is not started yet
  waits for it.** After a restart of the daemons with many objects, the
  instance monitor of an object is published once its first status ran: an
  action asked before, as a purge, was answered "object not found". The
  object configured on a node of the cluster, the action now waits for a
  monitor of it, up to 30s, and is answered 503, to ask again, past it; an
  object configured on no node is answered not found, and says so.

* **A status computed just before a stopped, frozen or run file change is no
  longer lost.** The change dated the status the daemon kept, so a status
  computed before it, and posted after, was ignored as outdated, and the
  node showed the former status until the next scheduled one. A provision, an
  unprovision or a purge that followed a configuration change waited that
  long for a status of the new configuration: a purge took 9 minutes. The
  daemon now compares when the statuses were computed, and keeps the changes
  after the computation over what the status posted says. An orchestration
  waiting for a status of the current configuration also asks for one, and
  logs what it waits for.

* **A network filter lifted is lifted.** A `net_rules` changed to let every
  address through, removed, or lifted at a stop, emptied the two lists of the
  slice: systemd compiles empty lists into no program, and left the ones of
  the units running in the slice attached, still filtering as before. The
  slice is now given an allowed list of the loopback ranges alone, which
  filters nothing and replaces the programs in force, and reads as no filter.

* **A network filter changed after a systemd reload is applied.** After a
  `daemon-reload`, systemd 257 (Debian 13, RHEL 10, Ubuntu 26.04) no longer
  passes a change of the lists of a slice on to the units running in it: they
  went on filtering as before, the slice saying otherwise, until they were
  restarted. A package install reloads systemd, and so does the revert of the
  properties of a process group removed. Each unit of the slice is now given
  its own IPAccounting value once the lists are set, which has systemd apply
  them to it.

* **An error answer with no detail is said:** the client printed `error: `
  alone; it says the title of the answer, else the text of its status code.

### Removed

* **Driver bundles.** om no longer loads the Go plugins (`*.so`) of
  `/usr/libexec/opensvc` as driver bundles. A bundle loaded only into an om
  built with the same Go version and the same version of every package it
  shares, so it had to be built again for each release, and supporting them
  made the linker keep and export every symbol of om and ox: `om` is 17 MB
  lighter (89 to 72 MB stripped) and `ox` 13 MB (47 to 34 MB). The `chk*`
  check drivers of `/usr/libexec/opensvc/check` are not concerned.
