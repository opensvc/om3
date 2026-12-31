# Changelog

The changes of each OpenSVC Agent release since 3.0.0, the ones a user or an
operator sees. What 3.0 changes coming from 2.1 is in
[RELEASE-NOTES-3.0.md](RELEASE-NOTES-3.0.md).

Each release lists its changes under Added, Changed, Fixed and Removed, and
says the actions an upgrade needs under **Upgrade**.

## 3.0.4

### Added

* **A drbd replica missing writes breaches its recovery point objective.**
  The instance of a node whose drbd replica misses writes of the primary is
  marked `L` in `om mon`, as one whose copy a `sync` resource left too old,
  until a resync brings the writes. A replica whose primary died while
  connected misses nothing and is not marked. The new `max_delay` keyword of
  `disk.drbd`, none by default, is how long a replica may be late before the
  mark, and the one of a `drbd` pool sets it on the volumes it creates. A
  service is marked too when a volume it uses is.

* **A resource is standby when a standby resource is built on it.** The loop,
  the volume group and the logical volume under a drbd no longer need a
  `standby = true` each, which a stop failed for want of, or a replica not
  coming up on a passive node. The resource is named by its id or by a
  reference, as `pvs = disk#1` or `vg = {disk#1.name}`: under a device path,
  set `standby` as before. The value of `standby` in a resource always wins,
  and a shared resource and a volume are left to it. The status of a resource
  says the one it is standby for.
* **The validation of a configuration checks the resources the device keywords
  name.** `pvs = disk#7` with no such resource is warned of, and the web
  interface proposes the resources to name.

* **`DEFAULT.status_timeout` limits every instance status evaluation.**
  It is a new keyword, 5m by default, and 0 disables it. The keyword of
  this name in 3.0.3 is renamed `post_action_status_timeout`: see
  Changed. What the status says at the deadline: see Fixed.

* **`sync.lv` replicates a thin logical volume.** It takes a thin snapshot of
  the volume and sends the peers the blocks changed since the last one they
  received, as `sync.zfs` and `sync.btrfs` do of a dataset and a subvolume. A
  peer receives a copy apart, and its volume is replaced once the copy is
  complete: a sync cut before leaves the former copy usable. A failover and a
  failback stay incremental, and a switch sends the last writes before the
  destination starts. A volume group shared by the nodes needs no copy, and is
  refused. The nodes need the `thin_delta` and `thin_dump`
  commands of the thin provisioning tools, and the volume exists on the peers, as
  a `disk.lv` with a `thin_pool` makes it. The `sync.dds` of v2, for the thick
  volumes, has no replacement.

      [sync#1]
      type = lv
      src = {disk#1.vg}/{disk#1.name}
      target = nodes

* **A namespace has a configuration from its first object on.** The creation of
  the first object of a namespace creates it, empty, before the object, so
  `om <namespace>/ config update` and `om <namespace>/ cap` work with no prior
  `om <namespace>/ create`. A creation with `--wait` holds until the nodes have
  both. The namespaces that have objects and no configuration, as the ones of a
  former release or of files installed by hand, are given one once every node
  of the cluster is up. So is one whose configuration is deleted with objects
  left, which resets its limits. The configuration stays when the last object
  goes: `om <namespace>/ delete` removes it.
* **`om <namespace>/ cap` sets the process group caps of a namespace**, and
  applies them on every node, as `cap` does of a service. It needs the
  `squatter` grant.
* **`om nscfg ls` and `om <namespace>/ status` say what the namespaces hold.**
  The list has the objects of each namespace, and what they hold of the pools,
  the networks, the cpu and the memory, with the limits the namespace claims,
  and the number of objects running processes with no cpu or memory cap.
  The status details each pool and network, and lists the objects running
  processes with no cpu or memory cap, which the use does not count. The api
  answers it in the `namespace` block of the object data, to whoever reads the
  namespace.
* **A namespace configuration is in warning when its limits are not held.** Its
  overall status, `n/a` otherwise, is `warn` when the namespace holds more than a
  limit it claims, or runs objects with no cap on a cpu or memory it claims a
  limit of. `om nscfg ls` and `om nscfg mon` show it, and `om <namespace>/ status`
  says why.

### Changed

* **The listings color the states and the errors.** As `om mon` does: the good
  states in green, the warnings in yellow, the failures and the errors in red.
  The new `|status` and `|error` column formats do it in any `-o tab=`, as
  `-o tab=OBJECT:meta.object,AVAIL:data.avail|status`. There is no color in a
  pipe, nor with `--color no`.
* **The first object of a namespace needs the `squatter` grant, or `root`.** An
  administrator, of all the namespaces included, could create objects in a
  namespace nobody had set the limits of. The creation is now refused with a
  403, by a `--dry-run` and a validation too, when the namespace has no
  configuration and no object. The `squatter` grant is needed with the `admin`
  one of the namespace. An administrator still creates objects in the
  namespaces that exist.

  **Upgrade:** create the namespaces ahead for the users and the tools that
  deploy in new ones with an `admin` grant alone, with `om <namespace>/ create`,
  or give them the `squatter` grant too.
  A script creating the configuration of a namespace after its first object now
  fails, as it exists: create it before, or set it with
  `om <namespace>/ config update`.
* **A drbd is standby by default.** Without `standby = true`, a stop took the
  replica down and the node missed the writes made since. Set
  `standby = false`, on a node with `standby@<nodename>`, to keep one down.
* **The api names all its fields in lower_snake case.** The keywords
  (`/api/*/config/keywords`) say `default_text`, `default_option`,
  `replaced_by`, `redact_secret`, `stop_to_change`, `grant_doc`,
  `grant_always` and `provisioning_required`, their strategies
  `requires_unless`, and the drivers `alias_of` and `provision_grant`, in
  place of the same names in camelCase. The api version is 6.0.0.
* **The devices of a loop and of a disk have the same name at every boot.** A
  `disk.loop` exposes `/dev/opensvc/<object id>/<rid>.0`, a link it makes at its
  start and removes at its stop, in place of the `/dev/loopN` it leads to, and a
  `disk.disk` its `/dev/disk/by-id` link in place of `/dev/dm-N`. A `disk.md`
  makes again the link v2 gave its arrays, `<var>/dev/<rid>.0`. The start of a
  loop fails when an object of the same id, as a configuration file copied by
  hand makes, has the link: give one of them another `id`.
* **A drbd does not start on another device than its `disk`.** Its resource file
  may name another one, as a `/dev/loopN` the kernel gave to another file since,
  and drbd attached it if it held metadata.

  **Upgrade:** when a start fails for it, set the disk the error names in the
  `on <node>` section of the resource file, on every node.
* **A resource says up or down, standby or not, and an instance on standby says
  `standby`.** `stdby up` and `stdby down` are no more:
    * a standby resource is `up` or `down` as the others, its `standby` flag
      saying the rest;
    * a resource is `standby` in a passive role, as a drbd secondary, alone
      for now;
    * an instance, and a group of its resources, is `standby` with its
      standby resources up and the others down, and `down` with all of them
      down. `om mon` still shows in red, `x`, an instance down with a standby
      resource down.
* **A started instance with a drbd secondary is warn, and the daemon restarts the
  drbd**, which promotes it. It read `up`, as a secondary and a primary both
  said `stdby up`. The daemon leaves it alone while a peer has it primary, as
  in a live move, and while the instance has nothing running but its standby
  resources, as during a stop.
* **An instance down with a drbd primary is warn.** It read `stdby up`, as the
  ones with a secondary, which drbd refuses to promote meanwhile. A primary
  counts as a resource up that is not standby: an instance of nothing else is
  `up` with it. A start asked of a failover object goes to the instance having
  the primary, and a stop makes it secondary. The daemon does not start by
  itself a failover object in `warn`, as before.

  **Upgrade:** the data format level of the nodes goes to 3. During the upgrade
  of a cluster, the nodes upgraded and the others ignore each other: the ha
  orchestration of the objects they share is paused, and their orchestrations
  are refused. Upgrade all the nodes in one go, as `om cluster update pkg` does,
  the collector and the web interface first: a collector before this change
  refuses the new status. A script, a monitoring probe or an event filter
  reading `stdby up` or `stdby down` reads `standby` and `down` for an instance,
  and `up` and `down`, with the `standby` field, for a resource. In a
  `*_requires` keyword, `stdby up` still means a standby resource up, or a
  drbd secondary, and `stdby down` one down.

* **`DEFAULT.status_timeout` is renamed `post_action_status_timeout`.** The
  name read as the limit of every instance status evaluation, which the
  keyword never was: it limits only the status evaluation that closes an
  action, as a start or a stop, after its success or after its rollback.
  Its default stays 1m. `status_timeout` is now a new keyword, which
  limits every status evaluation: see Added.

  **Upgrade:** a configuration that set `status_timeout` to limit the
  evaluation that closes an action sets `post_action_status_timeout`
  instead. `status_timeout` now limits every status evaluation, the ones
  that the daemon and the scheduler run included: a small value set for
  the old meaning now cuts every status evaluation that takes longer.

* **The volume groups and the logical volumes a provision makes are not activated
  at boot.** lvm activated them by itself on every node seeing their disks, with
  no `auto_activation_volume_list` in `lvm.conf`. On a passive node, the boot of
  the instance deactivated the volume of a `disk.lv` a few seconds later, but
  left active a volume of the group with no resource: om read the volume group
  down, as not tagged. The provision now sets `--setautoactivation n` on them, on
  the nodes with the new `node.x.lvm2.autoactivation` capability, lvm 2.03.12 and
  later. Say `--setautoactivation y` in the `options` and `create_options`
  keywords to keep the activation at boot. The volumes left by the delete of an
  object are not activated at boot either. The volume groups and the logical
  volumes made before are not changed: run `vgchange --setautoactivation n <vg>`
  on the ones the node does not need at boot.
* **`sync.symsrdfs` becomes `disk.symsrdfs`.** A SRDF failover makes the disks
  of the service writable, as the ones of `disk.hp3par` and `disk.xp8` do. The
  three start before the other disks whatever their name and subset, with the
  `parallel` and process group settings of their subset, and stop after them: the SRDF failover ran after the filesystems, on volumes still
  write protected, and the two others in the order of the names. The status of
  the resource is `n/a`, with a warning when the pairs are not synchronized: up
  on both nodes, it said nothing of the active one. The former name still works,
  with the same start order.

  **Upgrade:** a requirement on the resource, as `start_requires = sync#1(up)`,
  is never met any more: remove it before the upgrade, the start order makes it
  useless. `om <path> config migrate` renames the resources, `sync#1` to
  `disk#1` or to a free name, and the references to them, once all the nodes are
  upgraded, and adds `n/a` to the requirements left. Then change the commands run
  with `--rid sync#1`, the triggers it lists included, and run
  `om <path> instance update` on the active node, for the peers to receive the
  device group. That update needs a resource telling the active node, as a
  filesystem: add a `fs.flag` to an object which has none.

### Fixed

* **The size of a volume being resized does not depend on the node read first.**
  While the nodes say different sizes of a volume, the pool listings showed the
  size of any, and the limits a namespace claims on its pools were checked with
  it. The largest said of each pool the volume takes storage of is now used.
* **`om <selector> enable` enables every service of the selection.** It stopped
  at the first object that is not a service, as a namespace, and left the
  services after it disabled with no error.
* **`ox <selector> enable` and `disable` change the services of the selection
  only.** They took a `cfg`, a `sec` or a volume selected for the service of the
  same name in the namespace, and changed it.
* **`om mon`, `om cluster status` and `om daemon status` honor `--selector`.**
  They showed all the objects whatever it was, with `--watch` too. A script
  setting it now gets the objects it names only.
* **The resync of a `disk.md` mirror copies the writes a lost leg missed.** In an
  array with no write-intent bitmap, `om <path> instance resync` took a faulty
  leg back in sync at once, without the writes made since it failed. The array
  read as clean, and gave old data when it read that leg. The leg is now removed
  then added back, which copies the whole leg. With `bitmap = internal` only the
  missed writes are copied. Another node could also refuse to assemble the leg.
  A leg holding the superblock of another array is refused, where it was
  overwritten, with or without a `uuid`. With no `uuid`, an absent leg of the array
  is added back too.

  **Upgrade:** the legs of a mirror resynced by a former release, 2.1 included,
  may differ. `echo check > /sys/block/<md>/md/sync_action`, then
  `/sys/block/<md>/md/mismatch_cnt` once done, counts the sectors that do. Do not
  ask a `repair`, which may copy the old data over the good. Make the leg the
  resync took back a spare instead, the om logs name it:
  `mdadm <md> --fail <leg> --remove <leg>`, then `mdadm <md> --add-spare <leg>`.

* **The update of a SRDF resource reaches the peers.** It failed on the map of
  the volume identifiers, which it opened read-only, so the peers never imported
  the device group of the active node, and a device added to the group was not
  failed over. The `schedule` keyword of the resource runs that update, as v2
  did, and was ignored. A peer replaces the group it has, and imports it back
  when the new one is refused, and logs a warning when `symid` is not written as
  symcli does, which imports nothing.
* **The start of a SRDF resource sets its disks read-write.** It looked for the
  multipath devices by the identifier of the devices in place of their path, and
  found none, and skipped the disks listed by their paths, as `/dev/sdb`. A
  filesystem was then mounted read-only, with a warning only. This start, and the
  one of `disk.xp8`, no longer need the `multipath` command for a disk with no
  multipath, nor `sg_turs`.
* **A `disk.symsrdfs`, `disk.hp3par` or `disk.xp8` set `standby` no longer fails
  over at the start of the standby resources**, as at the boot of a passive node,
  which took the disks from the active one.
* **A requirement takes the `n/a` state**, as `start_requires = disk#1(n/a)`,
  which was read as a requirement on a resource named `n/a`.
* **A requirement on a resource with a hyphen in its name is read.**
  `start_requires = fs#data-1(up)` required `fs#data` and a resource named `1`.
* **A resource with a configuration error stays in its `subset`.** It was at
  random in its set or in the one of the resources with no subset, and an action
  could run twice on it, when its configuration was good by then.
* **The status of a SRDF resource says the state of the pairs**, which was
  empty, and its label no longer swaps the array and the device group.
* **A hard affinity reads an instance up with standby resources as up**, and a
  hard anti affinity one on standby as not running, whether the status is read
  from the cache or evaluated by the start.

* **A resource provisioned on a running instance with standby resources stays
  started**, as on any running instance: the provision took the instance for
  a stopped one, and stopped the resource it had just provisioned.

* **A switch no longer loses the writes a drbd replica did not receive.**
  drbd reads the disk of a secondary `UpToDate` when the replication link is
  cut, while the primary keeps writing, and promotes it. A switch to that
  node succeeded, without the writes made since, and left a split brain. It
  now waits, before it stops the source, for the resync, as it does for a disk
  not up to date.
* **Nor does a start, of a node the replication link is cut from.** It waits for
  the resync too, and fails if the node having the writes, alive, does not
  connect: the start of the daemon after the application failed on that node
  lost them. Repair the link, or start with `om <path> instance start --force`
  without them. A node lost blocks nothing: its writes are lost. The start
  fails too, unless forced, when the replica was late when last seen and the
  daemon is stopped, or the node having the writes does not say, as with its
  drbd down, and with a daemon that does not answer.

* **Nor does the live move of a guest.** It moved to a replica cut from the one
  the guest was writing, and went on there without the last writes. It now waits
  for the resync before it touches the destination, and fails, the guest left
  running, when the replication link stays cut or in a split brain, or when a
  `drbdadm verify` found blocks that differ there: disconnect then connect the
  peer to resync it.

* **A guest on a drbd no longer opens the drbd of another object.** Each node
  gives a drbd resource the `/dev/drbdN` it has free, and the provision wrote
  the one of its node in the definition of the guest, which the nodes share: on
  another node, after a switch or a live move, the guest opened whatever drbd
  had this number there. A `disk.drbd` now exposes `/dev/drbd/by-res/<res>/0`,
  the same on every node.
  **Upgrade:** the start corrects the definition of a guest already defined, and
  the configuration of a `container.lxc` naming a `/dev/drbdN` as its root
  filesystem or in a `lxc.mount.entry`. The start fails when the `/dev/drbdN`
  left there is not a drbd of the object, which has one it does not use, or is
  one of its drbd on a node and another one on another node: name the drbd to use
  by its `/dev/drbd/by-res` path. A guest running since before the upgrade is not
  moved live to a node where its number is another drbd: stop and start it
  first.

* **The `fs.bind` and `fs.none` drivers are no longer reported unusable.**
  `config validate` warned of an "unusable driver on this node" for every
  bind mount, which mounted fine, and did not check the other keywords of its
  section. `node drivers` listed both drivers as not available. The agent
  looked for them in the filesystems of the kernel, where a bind mount, an
  option of `mount`, is not.

* **The volumes of a `loop` pool, and of a `drbd` pool on files, validate
  without a warning.** These pools set a `name` keyword on the `disk.loop`
  resource of their volumes, which has none. Remove it from the volumes
  already created, `disk#0.name` for a `loop` pool and `disk#1.name` for a
  `drbd` one, to end the warning.

* **A drbd on a resource of the service is no longer provisioned on the device
  of another node.** `disk = disk#1` wrote the device of the node provisioning
  first for every node. A node where the resource has another one, as another
  `/dev/loopN`, created its metadata there, or adopted the metadata found there,
  and wiped it when the provision was undone. Each node now names its own device
  in the resource file, and sends it to its peers. With a `template`, the
  provision fails instead.

* **A new drbd no longer breaks the drbd configuration of the nodes.** The peers
  of an unprovisioned instance keep its section in the resource file, and the
  node gave its minor and its port to the next resource: the peers then had two
  resources using them on this node, and drbdadm refused all their drbd
  resources. A node now takes none its peers have in their files, and one sent
  a file drbdadm refuses keeps the file it had, the provision failing.
  **Upgrade:** a node whose drbd configuration is refused already takes no new
  resource. Run `drbdadm dump-xml` on each node, and remove by hand the section,
  or the file, of the resource no longer provisioned that the error names.

* **A volume group with an lvm system id fails over.** With `system_id_source`
  set in `lvm.conf`, lvm gives a new volume group the id of the node creating
  it, and hides it from the others: a `disk.vg` never started on another node,
  and its unprovision by one said done, the volumes left on the disks. The start
  now takes the group, its id becoming the one of the node, and the node it is
  taken from can not activate it any more. So does the unprovision of a
  resource with `shared = true`, unless a node still tags the group. A node
  with no system id can not take a group having one: its status warns of it,
  and its start is refused. Set `system_id_source = "uname"` on all the nodes of
  the cluster. This protects the data from an activation by mistake, not from a
  node still writing: that is what `scsireserv = true` does.

* **The unprovision wipes a logical volume `volume_list` filters.** With
  `volume_list` in `lvm.conf` accepting the volume groups tagged with the node
  only, lvm did not activate the volume of a stopped instance, and said nothing.
  The volume was removed unwiped, and the next one made on its extents could
  find its filesystem or its drbd metadata. So was a thin snapshot, which lvm
  makes with the activation skip flag.

* **The volume groups and the logical volumes work with lvm before 2.02.158.**
  Their state was read from a json report, which these versions, as the one of
  Ubuntu 16.04, do not make: every status and action of a `disk.vg` or of a
  `disk.lv` failed. It is now read from a text report on a node without the new
  `node.x.lvm2.json` capability, and the options an older lvm does not know are
  left out. A lvm before 2.02.118 has no system ids: its volume groups work as
  before.

* **A volume group starts on a node with a lvm devices file and no
  `vgimportdevices` command.** The start failed on the missing command.

* **The unprovision leaves a volume group in use on another node.** Run as leader
  on a node not running the instance, as `om <path> instance unprovision --leader`
  does, it removed a shared `disk.vg` or `disk.lv` whose volume group was tagged
  with another node of the object. It is now refused. After the crash of the node
  that has its tag on the group, start the instance on another node, then stop it,
  before the unprovision or the purge.

* **The unprovision removes a volume group the lvm devices file of the node does
  not list.** On a node that never started it, a shared `disk.vg` or `disk.lv`
  was said already unprovisioned, and stayed on its disks.

* **The provision of a drbd no longer fails with the clocks of the nodes a few
  seconds apart.** The node provisioning read the end of the allocation of its
  peers, 5 seconds, on its own clock.
* **`om node register` waits for the collector to know the cluster of the
  node.** On a new cluster, the nodes registering right after the first one
  failed to push their disks, on a 409: the collector takes them for members
  once the first reports them, seconds later. The asset, package, disk and
  sysreport pushes are now sent again for a minute when the collector asks
  to, with a `Retry-After` header. After that, the registration ends with a
  warning, and the scheduled pushes send the disks and the checks. With a
  collector not sending this header yet, the registration fails as before.

* **A status command that never returns no longer keeps the status lock
  forever.** A resource status command that waited on a container engine
  that does not respond, as a docker command on a frozen engine, kept
  the status lock of the instance, and every later status evaluation
  waited for it. The new `status_timeout` keyword (5m by default, 0
  disables it) now limits every status evaluation, counted from the
  moment the status lock is taken, or from its start for the evaluation
  that a provision runs before it acts, under the lock of the action. At
  the deadline, the status commands that honour it are killed, and the
  status is written: a resource read before the deadline keeps its
  status, the others are `undef` with an error that names the deadline,
  and the instance avail and overall status are `warn`. The
  `instance status -m` evaluation does not read again a resource not
  monitored whose status was not read: it reads the monitored resources,
  and the instance stays `warn` until the next `instance status -r`. The
  daemon does no resource orchestration on a resource whose status is
  `undef`: it does not restart it and does not reset its restart count,
  and the retry that a restart planned and then dropped took is given
  back. It does not start a failover object whose status is `warn` on
  another node. A start or a stop whose closing status evaluation
  reaches its deadline fails, also on part of the instance, as the
  restart of a resource by the daemon, with a message that names the
  deadline, and so does a provision whose status evaluation before it
  acts reaches its deadline. A status command that ignores the deadline
  still blocks.

* **An action on a parallel subset no longer waits forever when a
  resource fails to be configured.** The action waited for its timeout,
  and never ended when it had none. The resource is now skipped with a
  warning, as in a serial subset.

* **The stop of a switch with a final sync no longer fails on the status
  timeout.** The `post_action_status_timeout` of the status evaluation
  that closes a stop started before the final sync of the data to the
  destination. A final sync longer than `post_action_status_timeout` (1m
  by default) left no time to the evaluation: no status was written, and
  the stop failed with "context deadline exceeded". The timeout now starts
  after the final sync.

* **A status evaluation past its deadline no longer records a resource
  not provisioned.** A resource with no provisioned flag yet asks its
  driver for its provisioned state, and the status records the answer.
  At the status deadline, the command of the driver was killed, and some
  drivers answered false with no error: the flag recorded the resource
  not provisioned for good. The daemon then no longer started the
  instance on the node, as "the instance provisioned state is false",
  until a `provision --state-only`. A status found up with an ended
  context could also set the flag true. A provisioned flag is now
  neither written nor changed once the context of the status or of the
  action has ended.

* **A switch sends the last writes of a `sync.btrfs`.** It never did, and the
  destination started without the writes made since the last update: the log
  asked for a standby resource, which changed nothing. The subvolume is now sent
  once the source is stopped, as `sync.zfs` does. When the send fails, as to a
  peer waiting for a full copy, the switch fails and the source is started back.

* **`sync.btrfs` keeps the run a peer received but could not install.** The
  source did not record it, as when the destination was mounted, and deleted
  it at the next sync if the peer was then unreachable. The two had no run in
  common any more, and the peer needed a full copy asked by an administrator.
  A failed install now also counts for `max_lag_age`, and a full copy received
  but not installed lets the next update send the changes only.

* **`sync.btrfs` forgets nothing of its peers on a failed snapshot.** Snapshots
  taken but not confirmed stayed, and the next sync took them for ones received
  from another node. They are deleted. A node also no longer says a peer waits
  for a full copy when another node was the source since.

* **A standby `disk.vg` leaves the logical volumes of the service to their own
  `disk.lv`.** Its start activated them all, on every node, so the instance of a
  passive node was `warn` after a boot. It activates the ones no `disk.lv` of the
  service names, and the rollback of a failed start deactivates these only. Its
  status no longer warns of the others, nor of the volumes flagged to be skipped at
  activation, as the snapshots `sync.lv` keeps.

* **The stop of an `ip.route` no longer fails when its container is stopped.** After
  a crash of the container, or of its node, the stop, the unprovision and the purge
  of the service failed with `failed to Statfs "": no such file or directory`.

* **The minimal setup of a driver in `config doc` can be used as printed.** The
  command did not name the section of the keywords, and used a deprecated
  action. Some required keywords had no value.

* **A SRDF failover that fails no longer lets the start go on.** On a node of
  `nodes` whose array is cut from the writable one, the start of a
  `sync.symsrdfs` ignored the failure of its `symrdf failover`, and went on
  with the volumes still write protected. The start now fails there, as it
  does on a node of `drpnodes`.

## 3.0.3

### Added

* **`ox tui` shuts instances down, and lowers their stopped flag.** With
  instances selected, `:do shutdown` stops them with their standby
  resources, which `:do stop` leaves up, and takes `--force`, `--master` and
  `--slaves`. The daemon starts the standby resources back, whatever their
  `restart`, which it reads as 2 at least, unless the instance or its node is
  frozen. `:do unstop` lowers the flags a stop raised, on the instance and on
  its resources, and leaves the start to the daemon. With resources
  selected, it lowers their flags only, for the daemon to restart them. They
  are what `ox <path> instance shutdown` and `ox <path> instance unstop`,
  with `--rid` for resources, do.

### Changed

* **`om <path> key list` lists the keys as `ox` does.** It prints a row per
  key, `OBJECT NODE NAME SIZE`, and its machine formats a `DataKeyList` of
  `{object, node, name, size}` items. It asks the daemon, which knows the
  objects of the other nodes, and reads the configuration files of the node
  itself only with the daemon down.

  **Upgrade:** `om <path> key list` printed the bare key names, and in the
  machine formats an entry per object, `{nodename, path, data}`, `data`
  being the names. A script reading either reads the `name` of the items
  instead, as `om <path> key list -o tab=name` prints them.

* **`om <path> config validate` lists the alerts as `ox` does.** It prints
  `LEVEL PATH NODE DRIVER KEY KIND COMMENT`, the node being the one that
  validated, and its machine formats a `ConfigAlertList` of `{level, path,
  node, driver, key, kind, comment}` items, for the objects of the node and
  the ones of the other nodes alike, with or without the daemon.

  **Upgrade:** `om <path> config validate` printed no `NODE` column, and
  its machine formats a bare list of alerts, whose `key` and `driver` were
  objects. A script reading them reads the `items` of the list instead,
  whose `key` and `driver` are texts, as `env.foo` and `fs.ext4`.

* **The errors the daemon answers to the key and configuration commands
  read as the local ones.** They print "<path>: <what is wrong>", with the
  node when the request was for one, and no longer the status code and the
  name of the operation that failed, as "[404] DecodeKey:". A key that does
  not exist is "<path>: key <name> does not exist" for `om` and `ox`, read
  in a file or through the daemon. `ox <path> config validate` of an object
  no node knows fails with "<path>: object not found" and the exit code 2,
  as the other commands do, where it said "no instance of <path> on *".

* **The node actions print a table, as the object and instance actions do.**
  `node drain` and `node abort` print `NODE ORCHESTRATION_ID STATUS`, the
  status being `accepted`, `queued` or `error: <what is wrong>`. `node
  freeze`, `node unfreeze` and `node dequeue` with `--node` print `NODE
  SESSION_ID EXEC_ID`, and take `--wait`, `--time`, `--follow` and
  `--watch`: `--wait` waits for the end of the execs and `--follow` prints
  their logs in place of the ids, as on `om <path> instance freeze --node`.
  `node clear` prints `NODE STATUS`, the status being `cleared` or `error:
  <what is wrong>`. `-o json`, `-o flat`, `-o tab=` and `--sort` apply, for
  `om` and `ox` alike: the rows are `{nodename, orchestration_id, status}`,
  `{nodename, path, data: {session_id, exec_id}}` and `{nodename, status}`.
  An error reads "<node>: <what is wrong>" and no longer shows the problem
  the daemon answered as a structure, and a node selector matching no node
  fails with "no node matching <selector>", where the command did not
  return. `om node freeze`, `unfreeze` and `dequeue` with no `--node` still
  act on the node they run on and print what they printed: `--wait` and
  `--follow` change nothing there, the action being done when the command
  returns, and `--watch` starts the monitor once the action succeeded.

  **Upgrade:** `node drain` and `node abort` printed "<node>: <orchestration
  id>", `om node freeze --node`, `om node unfreeze --node` and `node dequeue
  --node` "node <node>: action started with session_id=<id>", `node clear`
  "node <node>: action cleared", and `ox node freeze` the answer of the
  daemon as it was, whatever the `--output`. A script reading these lines
  reads the machine formats instead, as `om node drain --node <node> -o
  tab=orchestration_id` and `om node freeze --node <node> -o
  tab=data.session_id`. With `--watch`, `node drain` and `node abort` start
  the monitor once the action is submitted, or waited for with `--wait`, as
  the object actions do.

* **`om` and `ox` are built with Go 1.27.5.** The patch releases of Go since
  1.26.0, and an update of `golang.org/x/net`, fix known vulnerabilities of
  the code the api, its clients and the TLS certificates go through. The
  images of a release are no longer published with a vulnerability `om` or
  `ox` can call and a later version fixes.

* **The triggers of the `DEFAULT` section run once around the action of the
  instance, as in 2.1.** `pre_stop`, `blocking_pre_stop`, `post_stop` and
  `blocking_post_stop`, and the ones of `start`, `provision`, `unprovision`
  and `run`, set in the `DEFAULT` section of a svc or a vol, are the triggers
  of the object: the pre ones run before the first resource, the post ones
  after the last, once, whatever the resources the action selects, the
  blocking one first as around a resource. A shutdown runs the stop ones.
  The resources no longer inherit them: each resource setting none of its
  own ran the `DEFAULT` one, so a `DEFAULT.pre_stop` ran once per resource,
  and nothing ran around the action. A `blocking_pre_*` that fails stops
  the action before any resource. A `blocking_post_*` that fails fails it,
  a start or a provision being rolled back as on the error of a resource.
  The others warn. The steps of another action run none: a rollback, the
  stop ending a provision off the placement leader, the start and the stop
  a provision and an unprovision do of the resources. They are keywords,
  which `om <path> config doc --kw DEFAULT.pre_stop` documents, need the
  root grant as the ones of a resource, and run with the environment of the
  action and an empty `OPENSVC_RID`.

  **Upgrade:** a service relying on the inheritance, a trigger set in
  `DEFAULT` for every resource to run, sets it in the section of each
  resource instead. A trigger left in `DEFAULT` runs once per action, on a
  start or a stop of some resources too, as the restart of a resource by
  the daemon, and on every run of a task. Its blocking variants now fail
  the action as a whole.

* **A service with a negative `priority` starts whatever `node.max_parallel`
  says.** The daemon runs its actions at once, and does not count them. On a
  node booting with no cluster nameserver answering, the starts waiting for
  their dns record, with `wait_dns`, could hold every slot, the service
  running the nameservers queued behind them: they ended `start failed`, and
  nothing started them again. The priority only orders the actions waiting,
  so a smaller one was no help once the slots were taken. 0 and above order
  the actions as before.

  **Upgrade:** set `priority = -1` on the service running the cluster
  nameservers. Setting a negative priority through the api, or unsetting one,
  requires the root grant, where the prioritizer one was enough.

### Fixed

* **A logical volume of several segments is no longer reported down.** A
  volume extended while the extents following it are taken, or on another
  physical volume, has more than one segment. Its `disk.lv` resource was
  reported `down` though active, a stop left it active, an unprovision left
  it in the volume group, and a resize left it as it was, with no error, all
  finding that it does not exist. The devices it is on were not found either.

* **The key and configuration commands of `om` work on an object held by
  other nodes only.** On a node with no instance of the object, a `cfg` or
  a `sec` whose `nodes` names other nodes, `om <path> key list`, `key
  decode`, `key add`, `key change`, `key remove`, `key rename`, `key edit`,
  `config mtime` and `config validate` failed with "local expand object
  selection: object not found", for an object `om <path> config show` and
  `ox` did find, where 2.1 relayed `keys`, `decode` and `validate config`
  to a node holding the object. A selection of several objects, as `om
  'ns/cfg/*' key list`, silently left such objects out. These commands now
  reach the object through the daemon: a read is answered and a write is
  done by a node holding it, and `config validate` lists the alerts of
  these nodes. An object with an instance on the node is still read and
  written in its file, with or without the daemon. `om <path> key install`
  with no `--node` stays an install on the node it runs on: with no
  instance there, it says so, and `--node` names the nodes to install on.

* **A command for the instance of this node says when the object has none
  here.** A command acting on the files of the node, as `om <path> config
  update --local`, given an object the cluster knows with no instance on the
  node, fails with "<path>: no instance on this node" and the exit code 3.
  An object no node knows fails with "<path>: object not found" and the
  exit code 2. Both said "local expand object selection: object not found",
  naming no object.

* **A drbd resource is taken down without a forced detach of its disk.**
  The shutdown, the unprovision and the undo of a provision that failed
  took a drbd resource down with a forced detach, which aborts the I/O in
  flight on the device. A backing device completing that I/O later, as a
  ZFS zvol does, made the kernel panic on purpose ("potential random
  memory corruption caused by delayed completion of aborted local
  request"): a probe of udev on a device just brought up, or any read on
  the device, was enough. They now run a plain `drbdadm down`, as the stop
  does, which waits for the I/O in flight. A down the kernel refuses
  because a process holds the device open is tried again for 10 seconds,
  then fails with the kernel message, which names the processes. A failed
  unprovision keeps the metadata and the configuration of the resource,
  for a next attempt once the device is released.

* **A parent `n/a` no longer holds its children.** A child waits for its
  parents before its start or its provision, and went on only for a parent
  `up`. A parent whose avail is `n/a`, as one whose only resource is tagged
  `noaction`, a cluster vip on the node address of a single-node cluster,
  held its children for ever: "wait parents because ... avail status is
  n/a", the provision or the start never ending. A parent `n/a` now counts
  as started, as in 2.1.

* **The installed keys of a volume of a drbd pool are checked.** A `volume`
  resource checks the keys it installs at each status: the mode and the
  owner of the volume root, the stores and keys missing. Since 3.0.0 these
  checks ran only on a volume whose status was exactly up or warn, and a
  volume with standby resources, as the drbd devices of a volume of a drbd
  pool, is "standby up with up" once mounted, which reads as up. The checks
  never ran on such a volume, and the same service warned on a 1-node
  cluster and not on a 2-node one. They now run on it, and so does the
  install of the keys, which the same test could skip.

* **A configuration write no longer brings back an object deleted while
  the command ran.** A command writing the configuration of an object
  loads it, works, and writes the whole file: `om <path> key add <key>
  --from <url>` fetches its value in between. A delete of the object
  landing meanwhile removed the file, and the write created it again, with
  the id of the object deleted. Written within 200 ms of the removal, the
  object came back on that node alone: its instance monitor stayed
  `deleted`, logging "have been deleted, we should die soon", the other
  nodes refused its configuration, and a new delete was refused,
  "orchestration ... already in progress", until an `om <path> delete
  --local` on the node. Written later, the object came back on every node.
  The local writes, `key add`, `key change`, `key remove`, `config update`,
  `config edit` and the others, now fail when the configuration file they
  loaded is gone, "the configuration was deleted while the command ran",
  and create nothing; `config edit` keeps its changes in its edit copy, and
  says where. A write over a configuration another command changed lands
  as before, and so does the first write of a new object. The delete
  removes the configuration file under the lock its writers take.

* **The key writes of the api are refused over a configuration removed or
  written meanwhile.** `PATCH /api/object/path/{namespace}/{kind}/{name}/data`
  and the `POST`, `PUT` and `DELETE` of
  `/api/object/path/{namespace}/{kind}/{name}/data/key` wrote the whole
  configuration they had loaded: an object deleted while the value was
  received came back, and a write landing meanwhile was lost. They now
  answer 409, as the writes of the configuration do, and 404 when the
  configuration is gone already. The `POST`, `PUT` and `DELETE` of a key of
  an object no node holds answer 404, where they answered a 200 status with
  an empty body, and a `DELETE` served by a peer answers its 204.

* **An instance whose configuration file comes back after its delete is
  deleted again.** A file written back by anything that had read it before
  the delete, as a copy or a client of an older version, left the instance
  monitor waiting for an end that did not come, and its delete
  orchestration running for good. The monitor now deletes the instance a
  second time, as 2.1 did, and the orchestration ends. A file back after
  the second delete ends the orchestration failed, the instance `delete
  failed`.

* **A delete that fails ends its orchestration.** The instance monitor of an
  instance whose delete failed logged "orchestrateDeleted has no solution
  from state delete failed", and kept the global expect and the
  orchestration id: the orchestration stayed running, and every later
  request was refused, "orchestration ... already in progress". The
  orchestration now ends failed, the instance left `delete failed`, as a
  purge ends on a `purge failed` and as 2.1 aborted the delete.

* **A configuration write of an object being deleted or purged is
  refused.** Between the request of a delete or a purge and the removal of
  the configuration, a write was accepted, then lost with the object. The
  api now answers 409, "<path> is being deleted" or "is being purged", to
  the writes of the configuration and of the keys of such an object, as
  they land. The local commands, `config update`, `config edit`, `key
  add`, `key change`, `key remove` and the others, ask the daemon of the
  node, when it runs, before they write, and fail with the same message;
  `config edit` asks as it starts too, before the editor runs. The
  commands the daemon runs are not asked, nor are the actions recording
  what they did, as a provision its sizes. With no daemon the write is
  made, as before.

* **An instance delete that does not remove the configuration file
  fails.** `instance delete` logged the error of the removal, as the one
  of a file made immutable, and exited 0. The daemon took the instance for
  deleted, found the file, deleted again, and ended the orchestration with
  the reason of a file written back, which it was not. The action now
  fails with the error of the removal, and the orchestration ends failed
  on the `delete failed` of the instance. The logs, the var directory and
  a pending edit copy are still removed at best, with a warning.

* **A service comes back after a node drain and unfreeze.** The instance
  monitor was not told of the shutdown a `node drain` runs, and kept the
  instance expected started while down. Once the node was unfrozen, it
  restarted the resources with `restart` one by one, before the start of the
  instance: one needing a resource with no `restart`, as a container the
  filesystem it mounts, failed, and the instance stayed `start failed` until
  an `om <path> instance clear`, and one needing nothing ran alone, the rest
  of the instance down. A resource with `monitor = true` and no `restart`
  had its `monitor_action` run at once, a `reboot` or a `crash` included.
  The drain now tells the instance monitor, as a shutdown asked by a user
  does, and the daemon starts the whole instance after the unfreeze, as 2.1
  did.

* **`ox tui` says when an action is refused.** A `:do` action the daemon
  refused, or that did not reach it, showed nothing, a resize excepted: the
  errors bar now says what is wrong, as the command line does, with how many
  requests failed when several objects, instances or nodes are selected.

* **A standby resource of a started instance is restarted with the others.**
  The daemon restarted a resource with `standby = true` by a `startstandby`
  apart from the `start` of the others, in no sure order. Down together, a
  container could be restarted before the standby filesystem it mounts, use
  its retries on it, and stay down, or have its `monitor_action` run. A
  standby drbd was left secondary too, where a start promotes it. On an
  instance the daemon expects started, one `start` now restarts them all, in
  the start order, as 2.1 did. On the other instances, the standby resources
  are still restarted alone, by a `startstandby`.

* **A service stopped is not started back by a restart left waiting.** A
  resource waiting for its `restart_delay` when its service was stopped was
  started at the end of the delay, as a container with
  `restart_delay = 10s` ten seconds after an `om <path> stop`. The daemon now
  drops the restarts waiting when it no longer expects the instance started.

* **A freeze no longer ends the restarts of a resource.** An instance or a
  node frozen while a resource waited for its `restart_delay` had the restart
  cancelled, and the resource was not restarted after the unfreeze, nor its
  `monitor_action` run, until something else started it. The restart is now
  planned again after the unfreeze, with the retries it had left.

* **The unprovision of a zpool no longer fails on "pool is busy".** On the
  nodes other than the leader, the unprovision exported the pool, imported
  it again, then destroyed it. The import makes the devices of the zvols the
  pool still holds, which udev opens for a moment, and a destroy in that
  moment was refused, leaving the instance `unprovision failed`. The pool is
  no longer exported before its destroy, and a destroy refused because the
  pool is busy is tried again, 10 times at a 1 second interval, as the
  destroy of a zvol is. A pool the unprovision does not destroy, recorded
  not provisioned or with `unprovision = false`, is exported on every node,
  the leader included.

* **A node action on several nodes loses no result.** `node freeze`,
  `unfreeze`, `clear` and `dequeue` given several nodes with `--node`
  counted twice a node that refused the action, so they could return before
  the last nodes answered, print nothing for them and lose their errors.
  Every node selected is asked and has its row, a node that refused has its
  error, and the command exits non-zero when any did.

* **A status running beside a provision no longer leaves a resource not
  provisioned.** A status finding no provisioned state recorded for a
  resource asks its driver, and records the answer. A provision of the
  resource ending meanwhile recorded it provisioned, and the status wrote
  its older answer over it. The filesystem of a volume of a drbd pool showed
  it, on the node drbd was still copying the data to: found not formatted,
  it stayed not provisioned there, and the volume mixed, until an `om <path>
  instance provision --state-only --rid <rid>`. A state recorded meanwhile
  is now kept.

* **A `--wait` with `--node` no longer waits for a node it can not watch.**
  A command waiting for the actions it submits to nodes reads the events of
  each. When the event stream of one did not open, the command said nothing
  and waited for the end of the action there all the same: until `--time`, 5
  minutes by default, or for ever with `--time 0`. It now fails saying it
  can not wait for the node, asks it the action all the same, and waits for
  the others.

* **An action with `--watch` no longer ends on a panic when there is nothing
  to watch.** With the daemon down, or its event stream not opening, the
  action was done, then the monitor `--watch` starts read a stream that was
  not there, and the command printed a stack trace. It now prints the error.

* **`--time` bounds the start of a `--follow` too.** The logs `--follow`
  streams were requested with no time limit, so a daemon accepting the
  request and not answering held the command for ever, whatever `--time`,
  for the node, object and instance actions alike. The same goes for the
  selection of the nodes `--node` names, for the actions submitted to nodes.

* **A shutdown of an instance runs the stop triggers of its resources.**
  `pre_stop`, `blocking_pre_stop`, `post_stop` and `blocking_post_stop` ran
  on a stop and not on a shutdown, as the ones of a node reboot, a `node
  drain`, a `daemon shutdown` and an `instance shutdown`, with nothing said
  in the logs. They run on both, as in 2.1.

  **Upgrade:** a `blocking_pre_stop` or a `blocking_post_stop` that fails
  now fails the shutdown of the instance, as it fails its stop. Check that
  these commands do not depend on what a node going down no longer has.

* **An action with `--watch` that nobody took does not start the monitor.**
  Refused by every node or object, or with a selector matching none, with
  `--ignore-not-found` too, it started the monitor all the same, which
  cleared the screen the refusals were said on, and never ended. The command
  ends as without `--watch`. It starts the monitor only when a node or an
  object took the action, the refusals of the others said first, for the
  node, object and instance actions alike.

## 3.0.2

### Changed

* **The webapp is served only when `listener.ui` is true.** The listener
  answers 404, as when the webapp is not installed, to the webapp, `/ui`, to
  `/`, which no longer redirects to it, and to the api documentation,
  `/api/docs`, unless `listener.ui` is true, whether the opensvc-webapp package
  is installed or not; the api is served. It defaults to false, takes effect
  with no daemon restart, and `listener.ui@<node>` sets it for one node.
  **Upgrade:** 3.0.0 and 3.0.1 served the webapp as soon as the package was
  installed, and 2.1 by default: set `listener.ui = true` in the cluster
  configuration to keep it. A 2.1 cluster setting `listener.ui = false` kept
  the line, a keyword 3.0.0 and 3.0.1 did not know: it is honoured again.

* **A command that times out in a process group of its own gets SIGTERM
  first.** The group of a host task run, of an app start, stop, quiesce or
  resume, of a trigger or of a plakar store command gets SIGTERM when its
  action or its timeout ends it, and SIGKILL 10 seconds later if a process
  of it still runs, as a container gets from `docker stop`. It got SIGKILL
  at once: a program holding a lock, as a backup or a maintenance, had no
  time to release it, and the next run could fail on it. The command
  returns once its group ended, or was killed at the end of the grace.
  A process the command left in its group, holding its output, is ended
  with it too: a timeout or a cancel coming while that output is read, after
  the command exited, ends the group. The start command of a forking app is
  the exception: see **Fixed**.

### Fixed

* **The start of a forking app leaves the processes of its start command
  running, whatever they hold.** A start script putting its daemon in the
  background with no redirection of its outputs and no `setsid`, as
  `/usr/bin/sleep 1000 &`, had its start wait 5 seconds for the output
  the daemon holds, and a timeout or the end of the action coming in that
  time stopped the daemon and failed the start as timed out. The start now
  returns as the script exits, with its exit code, the lines it wrote
  logged, and nothing stops the processes it left. A script still running
  at the end of its timeout is stopped with what it started, and the start
  fails as timed out, as before. The start command runs with SIGPIPE
  ignored, as a systemd service does: a process it left, writing later to
  the outputs it inherited, has its write fail, where the signal ended it.

* **A command that exited before its timeout is not reported as timed
  out.** A host task command, an app start, stop or check command, a
  trigger or a plakar store command that exited by itself, its output
  still held by a process it left out of its process group, or read
  after the deadline, was reported as timed out when the deadline passed
  meanwhile: the task run was recorded with the exit code 137 and
  failed, the app action failed, and nothing was stopped. Such a command
  now ends with its own exit code. A command its timeout ends is
  reported as before, and a host task run recorded with 137.

* **`--wait` returns once the node asked has seen the orchestration end
  too.** An action asked of a node with no instance of the object is handed
  to a node with one, and `--wait` asked that node only: it said a purge
  over from its own data, while the node asked still knew the instance of
  its peer for a heartbeat, and refused `om <path> create` run next as the
  create of an object existing. The wait now asks the node asked too, once
  the node that accepted the orchestration said how it went.

* **The `{node.<keyword>}` references of an object read the cluster
  configuration too.** They read the node configuration alone: a `node.env`
  set for the whole cluster in the cluster configuration was `TST` in an
  object referencing `{node.env}`, and a label or an env variable set there
  was empty. They now read the node configuration merged over the cluster
  one, as the node does and as 2.1 did. A private node keyword, as
  `node.prkey`, is still read in the node configuration alone.

* **A docker or podman task counts the containers its runs left running in
  its `max_parallel`.** A run that timed out and could not stop its
  container, or a run that was killed, left a container running that no
  later run counted when `max_parallel` is over 1: the task ran
  `max_parallel` times beside it. Such a container now counts as a run: a
  run that would exceed `max_parallel` is refused with an error naming it,
  and the status of the task warns of it. The `stop` of the task stops it.

* **A task run ends at the timeout of its task, and stops what it ran.**
  The `run` action had the deadline of the object, `DEFAULT.timeout`, 1h by
  default: the run of a task with a longer `timeout` or `run_timeout` was
  ended at 1h, and a task whose command ended after that deadline failed with
  `context deadline exceeded` although its command exited 0. The `run` action
  has no deadline of its own now, as the sync actions and as in 2.1: each
  task applies its own, and a task with none runs until its command exits.
  A run that times out no longer leaves what it ran running, untracked: the
  container of a docker or podman task is stopped, and the run recorded with
  the exit code 137, where it was recorded with 0 when its own timeout ended
  it; the command of a host task runs in a process group of its own, ended
  as a whole, where its children ran on, and its run is recorded with 137
  too, and fails, whatever the command exits with on its SIGTERM. The start, stop, quiesce and resume
  commands of the app resources end with their action the same way, where
  they ran on after it, and an action whose command ended after its deadline
  failed.

  **Upgrade:** a task whose run took longer than its `timeout` was stopped
  by nothing, its run reported failed at 1h: it is now stopped at its
  `timeout`. Set the `timeout` of such a task to the longest run it has.

* **The cluster configuration takes `node.oci` and `switch#<name>.schedule`.**
  The nodes read both in their configuration merged over the cluster one, as
  a default a node overrides in its own, but `om cluster config validate`
  warned about them as unknown keywords, `om cluster config doc` did not
  know them, and a wrong `node.oci` value set in the cluster configuration,
  as `dokcer`, was taken with no error and ignored by the nodes. The 2.1 to
  3 migration writes `switch#<name>.schedule` in the cluster configuration
  too. `node.cpu_cores`, the core count the asset push sends, was in no
  keyword store: the node configuration validation warned about it and
  `om node config eval --kw node.cpu_cores` failed.

## 3.0.1

### Added

* **`/metrics/pg` takes `collect[]` and `exclude[]` query parameters.** A
  scrape picks the collectors whose series it gets, as for the node
  exporter: `cpu`, `cpu_stat`, `io`, `memory`, `memory_stat`, `tasks`.
  The series of all the collectors are served by default, as before;
  `cgroup_exists` and `collected_at_seconds` are always served. Asking for
  both parameters, or for a collector not known, is refused with a 400.
  `cpu_stat` and `memory_stat` are most of the series: a scrape wanting
  the usage only leaves them out. `GET
  /api/node/name/{nodename}/metrics/pg` takes the same parameters.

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
  warning. `om cluster config migrate` and `om node config migrate` report a
  configuration naming a collector, by `collector.url`, `collector.feeder`,
  `collector.server` or their deprecated `node.collector*` forms, and not
  setting `collector.actions`.

  **Upgrade:** set `collector.actions = true` in the cluster configuration to
  keep running them on every node, as 3.0.0 and 2.1 did.

* **The configuration migration writes the collector section.** `om cluster
  config migrate` and `om node config migrate` move the deprecated
  `node.collector`, `node.collector_feeder`, `node.collector_server`,
  `node.collector_timeout`, `node.collector_ping_interval` and
  `node.collector_status_delay`, and the 2.1 `node.db_min_ping_interval` and
  `node.db_min_update_interval`, to `collector.url`, `collector.feeder`,
  `collector.server`, `collector.timeout`, `collector.ping_interval` and
  `collector.status_delay`: they wrote the 2.1 names under the deprecated ones,
  which the validation warns about. A keyword om does not read is dropped: one
  beside the one it reads, and one set for a node, as none of these keywords is
  scopable. `om node config migrate` reads the node configuration with the
  cluster one, as om merges them: a keyword the collector section of the
  cluster configuration shadows is dropped, not moved where it would override
  it. Migrate the node configurations setting `node.collector*` keywords before
  the cluster one, which can not see them. Both commands also drop
  `node.dblogcron`, as om reports no action the scheduler starts,
  `node.db_update_interval` and the `patches` section, which om no longer
  reads.

* **The default of `node.collector_timeout` is 10s,** as the one of
  `collector.timeout`, which om reads when neither is set: the timeout of the
  collector requests is 10s by default, where it was 5s in 2.1.

### Fixed

* **The collector receives the drp nodes of the svc and vol objects.** The
  object configuration posted to the collector sets `drpnodes`, the nodes of
  `DEFAULT.drpnodes` in their order, and `drpnode`, the first of them, as 2.1
  did; om sent them empty. The instance configuration says `drpnodes` too, in
  the api 5.0.1, and the posted properties are named `drpnode` and `drpnodes`,
  no longer `drp_node` and `drp_nodes`, as the feeder api of the collector
  declares them. The drp nodes a label selects come sorted, the same at every
  evaluation, as the scope of such a selector does. A configuration is posted
  again when its scope or its drp nodes change, as a label or the nodes of the
  cluster change them, not only when its file does: the first feed after the
  upgrade posts every configuration again.

* **The configuration migration writes the 2.1 `drpnode` in `drpnodes`.** om
  does not read `DEFAULT.drpnode`: its node was no longer a drp node. `om
  <path> config migrate` writes it first in `drpnodes`, moved there when
  `drpnodes` lists it already, and drops it: the collector receives the first
  of the `drpnodes` as the `drpnode`, as 2.1 sent it. A `drpnode` set for a
  node is reported and kept.

* **The configuration files sent to the collector hide their secrets.** The
  sysreport sent the configuration files of the agent as they are, but for a
  hexadecimal `cluster.secret`, replaced by its md5: `node.uuid`, which the
  node authenticates to the collector with, the secrets of the `store`
  sections, and the keys of the data section of a sec, a usr or another
  datastore, encrypted with the cluster secret, reached the collector. They are
  now hidden as `config show --redact-secrets` hides them, `cluster.secret`
  included, written `********`, and a file whose secrets can not be hidden,
  unparsable, is not sent. The first sysreport after the upgrade sends each of
  these files again, hidden: the copies the collector received before, and any
  history it keeps of them, are its own to purge. The configurations of the
  services and the volumes the daemon sends are hidden the same way: their
  keywords name the secs holding their secrets, so none is declared secret
  today, and the values of `[env]` and `environment` are sent as written.

* **The multicast heartbeat receiver no longer grows its memory with each
  message.** It assembled the fragments by source address and port, and
  the sender uses a new socket, so a new port, for each message: an entry
  was kept for each message received, about 70 MB a day for each daemon.
  The fragments are now assembled by source address, and an entry is
  removed once its messages are whole. A message that lost a fragment is
  dropped after the heartbeat timeout, and the bound of the messages of a
  source drops the one fed least recently, never the one a fragment
  continues. A fragment whose index or total is out of range is refused
  before it changes the messages being assembled, and the warnings about
  the datagrams received are rate limited. After a read error, the
  receiver no longer handles a datagram it did not read.

* **A heartbeat frame with a missing or short iv no longer stops the
  daemon.** The iv of a frame was handed to the AES CBC decrypter with no
  length check, which panics on another length than the block size, and
  no receiver recovers: a frame as `{}`, which a multicast receiver
  decrypts before it knows the sender, stopped the daemon. Such a frame is
  now refused as any frame that does not decrypt.

* **An instance action on a node without the configuration of the object
  is refused, not accepted and failed in silence.** An action asked of
  every node of an object right after its creation, as
  `om <path> instance provision --node '*'`, reached the peers before they
  fetched the configuration: the action was answered accepted, then the
  command it ran found no object, and the caller was told nothing. A node
  now holds the action, 10 seconds at most, when a peer's configuration of
  the object names it, the configuration being on its way, and refuses it
  with a 404 when none does, as v2 answered "not found". `om` and `ox`
  show the reason.

* **A command on a vol or a sec a provision made no longer says "object
  not found".** The provision of a volume resource making its vol, and of
  a disk.crypt resource making the sec of its passphrase, write the
  configuration file in the action process, and the daemon learns of it
  from its file watcher, a moment after the provision is done. A command
  on the new object run meanwhile, as `om <vol> config eval` right after
  `om <svc> provision --wait`, selects it through the daemon and was told
  it does not exist. The provision now ends once the daemon lists the
  object, 10 seconds at most after the write, and goes on without waiting
  when the daemon does not run.

* **A provision no longer fails on a node for the volume the leader just
  made.** The leader of a provision makes the vol of a volume resource, and
  its daemon publishes the vol configuration once the provision is done.
  The other nodes provisioned as soon as the leader was, and one the
  configuration had not reached yet failed with "volume ... has no
  configuration on node". They now wait for it, a minute at most, before
  provisioning.

* **`om daemon exec logs` shows the start and the end of an exec, and why it
  failed.** The lines the daemon logs of a command it runs, for an api
  request, a monitor, the scheduler or a node action, carried the exec id of
  the daemon, not the one of the command: the logs of an exec showed only
  what the command logged itself, nothing for a command failing before it
  logs, as a node register the collector refuses. They now carry the exec
  id of the command. The reason a command run for an api request or a node
  action says it failed, on its stderr, which nothing kept, is said with its
  end, in the logs and in the `ExecFailed` event, as the monitors and the
  scheduler already did.

* **A hook no longer runs its command when an audit starts or stops**
  (`om daemon audit`), with an `EVENT` of a kind it did not ask for: the
  audit events it listens to for its own log are not events of the hook.

* **A slow or stuck subscriber of the daemon bus no longer stalls the
  daemon.** The bus handed each message over to its subscribers in turn, and
  waited for room in the queue of one that fell behind: every component of
  the daemon then waited, and the daemon panicked when a queue looked full
  twice, 10 seconds apart, a slow subscriber killed as a stuck one. The
  messages a subscriber has not taken now wait in its subscription, in their
  order, and the bus goes on. A subscriber taking no message for 5 minutes,
  or 500000 messages waiting in all, still restart the daemon. The lag of a
  subscription is warned of from its queue size, now a warning threshold,
  then at each doubling, and its end too, with `SubscriptionQueueThreshold`;
  metrics `opensvc_pubsub_pending`, `opensvc_pubsub_subscription_pending` and
  `opensvc_pubsub_subscription_stalled_seconds` replace
  `opensvc_pubsub_subscription_queue_full_total`. An events stream whose
  client does not read its events in time is ended, for the client to
  reconnect, where it went on silently without them, and a hook listens
  again.

* **A systemd slow to take a network filter no longer holds the daemon.**
  The daemon set the `net_rules` filters of the running resources in the
  loop that follows the cluster events, and systemd is given up to 2
  minutes per filter: a few slow sets in a row left the events unread for
  minutes, which the bus now takes as a stuck subscriber, ending the daemon
  past 5 minutes. The filters are set apart, one at a time and in order,
  and a resource resolved again meanwhile is set again once its filter is.
  A stopping daemon no longer waits for systemd to answer. A filter of
  changed rules that could not be set now has the former one set again by
  the next resolution, as the slice may hold the one asked.

* **An events stream whose client stops reading ends within 10 seconds.**
  Each write of the stream must be taken by the client within 10 seconds,
  or the stream ends: its handler waited for the TCP timeout of the
  connection, minutes, holding the stream after the bus had stopped its
  subscription.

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
