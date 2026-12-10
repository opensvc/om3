# OpenSVC Agent v3 Changelog

## Migration Prerequisites

* Upgrade to the latest v2.1 before installing v3. The preinst, postinst, prerm, postrm scripts are received patches to make the 2-to-3 transition safer:

    * [2.1-1890] Don't purge /etc/opensvc and /var/lib/opensvc on `apt [auto]remove --purge`

* Create the cluster CA in v2, `system/sec/ca-<clustername>`, on a cluster of more than one node that has none.

    v3 migrates this CA to `system/sec/ca`. With no CA to migrate, each node starting v3 bootstraps a CA of its own: the peers refuse each other's certificate and node token, so the configurations stop replicating while the heartbeats still look healthy. The nodes then agree on one CA through their heartbeats: the one of the earliest node wins, the others fetch it from a node holding it, which the cluster secret authorizes, the heartbeats saying each node's certificate signed with it, until every node has it. A node not agreeing with every cluster node an hour after it bootstrapped its CA says it in `om mon`. Created in v2, the CA is migrated on every node and nothing is exchanged. The creation issues the certificate, valid 365 days by default: v3 does not renew a CA certificate it did not issue, so give it a longer validity.

    ```
    om system/sec/ca-<clustername> create --kw cn=<clustername> --kw o=OpenSVC --kw validity=3650d
    ```

* Define `[pool#default]` with `type = directory` to keep the former default pool.

    The `default` pool a node has with no configuration is a `loop` pool, and `loop`
    is the default of the `type` keyword of a pool: a volume is a file holding a
    filesystem of its size, which bounds what it holds. A directory has no size of
    its own, so a volume could fill the disk of the node whatever a namespace
    claimed. Volumes already provisioned keep what they were made with. A node with
    no loop devices, a container say, needs a pool set for its volumes. The `fs_type`
    of a `loop` pool is `ext4` by default, `xfs` refusing a device under 300m.

* Bound the pools the namespaces claim.

    A pool claim counts the size of the volumes, so a new volume is refused in a
    claimed pool not bounding it: a `directory` pool with no `quota = true`.

* Set `node.oci = docker` on the nodes running both podman and docker whose `oci` resources run on docker.

    The `oci` container and task resources run with the engine `node.oci` names, else podman when the node has it, else docker, as in v2. Earlier v3 releases ignored `node.oci` and preferred docker: on a node with both engines, an `oci` resource started with docker would be looked for in podman, read down, and started again there, its docker container left running.

* Set a explicit unit to every `max_delay` keyword.

    ```
    [sync#1]
    max_delay = 10   # interpreted as 10m in om2, but 10s in om3 => Bad
    max_delay = 10m  # interpreted as 10m in om2 and om3         => Good
    ```

* Set an explicit `kill = parent` to every `app.simple` resource whose processes, started by the start command, must outlive a stop, for example the sessions of a server.

    ```
    [app#1]
    type = simple
    start = /usr/sbin/sessiond
    # no kill        # parent in om2, but tree in om3 => Bad
    kill = parent    # parent in om2 and om3          => Good
    ```

## What's New in v3

OpenSVC v3 is a major evolution, rebuilt in Go for performance, reliability, and maintainability. Beyond the migration considerations, v3 introduces exciting new capabilities:

### Architecture & Performance

* **Complete Go rewrite**: The agent is now written in Go, delivering a compiled, statically-linked binary with improved performance, memory safety, and lower resource footprint compared to the Python v2 agent.

* **Simplified deployment**: Single binary distribution with minimal dependencies.

* **OpenAPI 3 based API**: Modern RESTful API with OpenAPI 3 specification, served over both Unix socket and inet, with bearer token authentication, replacing the custom raw JSON-RPC protocol.

### User Experience

* **New `ox` terminal UI**: A dedicated terminal interface for real-time cluster monitoring and management, complementing the `om` CLI. Open an `ox` session to watch services move around the cluster interactively.

* **Object status board**: `om <path> status`, `ox <path> status`, and the enter key on an object path in the terminal UI show the object cluster-wide: its resources by node in the order the actions run them, grouped by subset, the instance states, what differs from a node to another, as a node-scoped address, and the notes saying what needs attention, the resource logs included.

* **Driver catalog**: `om node drivers`, `ox node drivers` and `GET /api/node/name/{nodename}/drivers` describe each driver: a line saying what it does, its features in a documented vocabulary (`provision`, `unprovision`, `start`, `stop`, `run`, `sync`, `snapshot`, `resize`, `signal`, `abort`, `move`, `encap`), the drivers a virtual one selects among, as `container.oci` selects `container.podman` then `container.docker`, the driver an alias names, and whether the node has what it needs.

* **Render files from the cluster data with `ox template`**: `ox template --in <tpl> --out <file>` renders a Go template from the cluster data and the cfg and sec keys, and writes the file only when its content changes, as a whole, its mode and owner set before its content, `0600` for a new file, a symbolic link refused. The `--reload-command`, the path of an executable run with no argument and no shell, killed with its children past `--reload-timeout`, runs after each write, `OX_TEMPLATE_OUT` naming the file. With `--watch`, the command renders again each time something the template read changes, after a `--delay` quiet period, at most `--max-delay` after the first change: a status refresh changing nothing the template read renders nothing, and a key of a cfg changing that the template does not read costs a fetch and no write.

    The reads are recorded as the template executes, so a read under a condition, in a range, or of a computed path is followed when the data leads the render to it. The cluster data is kept from an events stream replaying the current data first, asking the events of the last render's reads only, the templates rendered once the replay ends: `GET /api/node/name/{nodename}/daemon/event` asked with `replay=true&replay_done=true` writes a `ReplayDone` event after the replayed ones, in the event id sequence, counting toward the limit and carrying the count replayed, which the `OM-Replay-Done: true` response header announces, a proxy forwarding both; with a daemon not announcing it, the end of the replay is a quiet period; the values no event carries, the datastore keys, the keywords as a node evaluates them and the resource informations, are fetched through the api when their checksum changes. A render failing, as on a key removed, keeps the last file, and the command goes on watching, the render recovering once the value is back; after the first renders, a render failing on the api, or a file not written, is tried again 5s later, the first renders failing, as on a typo, a missing object or an api not answering, ending the command, as a supervisor restarting it would have it; a reload failing keeps the new file. A render reading data the events stream does not follow yet, as a template read again on `SIGHUP` with a new range, writes no file: the stream is opened again, and the templates are rendered once it replayed the data. `SIGHUP` reads the templates again, and the `--config` file, and `--debug` logs the events subscribed, the reads changed and the events leading to each render, and the api calls, never the values they return.

    `--config <file>` renders several templates from one process, sharing its events stream and its cluster data, instead of `--in` and `--out`: each template has its file, mode, owner and reload command, all the templates changed are rendered before a file is written, a reload command named by several templates runs once after their files are written, and after the first renders a template failing to render keeps its file while the others are written, the first renders and a render without `--watch` writing no file when one of them fails:

    ```
    vars:
      env: prod
    templates:
      - in: /etc/ox/haproxy.cfg.tpl
        out: /etc/haproxy/haproxy.cfg
        mode: "0644"
        reload_command: /usr/local/bin/haproxy-reload
      - in: /etc/ox/certs.pem.tpl
        out: /etc/haproxy/certs.pem
        reload_command: /usr/local/bin/haproxy-reload
    ```

    The template reads:

    * the cfg and sec keys: `key`, `keyOr`, `keyExists`, `keyNames`. Reading a sec key needs the `secreader` role on its namespace, or the `admin` one, and a sec read with a `--mode` letting others read the file is warned about.
    * the keywords, evaluated: `config "path" "section.option"`, and `configAs` as another node evaluates them.
    * the objects: `objects`, `objectStatus`, `objectExists`, `avail`, an error for an object missing, and `availOr`.
    * the instances, with their monitor, and their resources: `instances`, `instanceStatus`, `resources`, `ips`, with `.ipaddr`, `.dev`, `.netmask`, `.hostname`, `disks`, `apps`, `resinfo`.
    * the nodes and the networks: `nodes`, by name pattern or `label=value`, `nodeLabel`, `networks`.
    * the helpers `contains hasPrefix hasSuffix lower upper trim trimPrefix trimSuffix replace split fields join quote indent nindent default toJSON fromJSON toYAML b64enc b64dec sha256sum reMatch fnMatch sortAlpha`, none reading the environment or running a command.

    A range takes an object selector of path patterns joined by `,`, `+` and `!`, a term naming an object not there selecting none and its negation all, and follows the events of every object of the cluster when it has none. The fields are named as the api names them, in snake case: `.path`, `.node`, `.avail`, `.status`, `.rid`. A path is the full one, `prod/cfg/db`, or relative to `--namespace` in the `.` namespace, `./cfg/db`, `cfg/db` naming one of the root namespace.

    A hosts file of the up ip resources, kept up to date:

    ```
    {{- $cluster := config "cluster" "cluster.name" -}}
    # Managed by ox template. Do not edit.
    {{- range ips }}
    {{- if and .ipaddr (eq .status "up") }}
    {{ printf "%-40s" .ipaddr }} {{ .name }}.{{ .namespace }}.svc.{{ $cluster }} {{ .node }}.{{ .name }}.{{ .namespace }}.svc.{{ $cluster }}
    {{- end }}
    {{- end }}
    ```

    ```
    ox template --in hosts.tpl --out /tmp/hosts --mode 0644 --watch
    ```

    The haproxy backends of the up instances of a service, haproxy reloaded on a change:

    ```
    backend web
        balance roundrobin
    {{- range ips "prod/svc/web" }}
    {{- if eq .status "up" }}
        server {{ .node }}-{{ .rid }} {{ .ipaddr }}:8080 check
    {{- end }}
    {{- end }}
    ```

    ```
    ox template --in haproxy.cfg.tpl --out /etc/haproxy/haproxy.cfg --watch --reload-command /usr/local/bin/haproxy-reload
    ```

    The settings of an application from a cfg and a sec:

    ```
    DB_HOST={{ key "prod/cfg/db" "host" }}
    DB_PORT={{ keyOr "prod/cfg/db" "port" "5432" }}
    DB_USER={{ key "prod/sec/db" "user" }}
    DB_PASSWORD={{ key "prod/sec/db" "password" }}
    {{- range keyNames "prod/cfg/features" "flag_*" }}
    {{ upper . }}={{ key "prod/cfg/features" . }}
    {{- end }}
    ```

    A fallback while a service is not up, or does not exist:

    ```
    backend db
    {{- if eq (availOr "prod/svc/db" "down") "up" }}
        server db1 {{ key "prod/cfg/db" "host" }}:5432 check
    {{- else }}
        server maint 127.0.0.1:8081
    {{- end }}
    ```

    The nodes, as a Prometheus file_sd target list:

    ```
    [
    {{- range $i, $n := nodes }}{{ if $i }},{{ end }}
      {"targets": ["{{ $n.name }}:9100"], "labels": {"rack": "{{ index $n.labels "rack" | default "none" }}"}}
    {{- end }}
    ]
    ```

    The instances of a namespace:

    ```
    {{- range instances "prod/svc/*" }}
    {{ .path }}@{{ .node }}: {{ .avail }} monitor={{ .monitor.state }}
    {{- end }}
    ```

* **Enhanced logging with journald**: All agent logs now integrate with systemd-journald, enabling fast filtering with `journalctl _COMM=om` and adding indexed attributes like `OBJ_PATH` for precise log queries.

### Orchestration & Management

* **Upgrades across a data format level**: the nodes exchange their data over the heartbeats in a format of a level, `data_compat` in the header of every message, 2 since the maps were named in the singular, see the breaking changes. A release changing that format bumps the level, which its notes say, and a node reads the data of the nodes of its level only: during the upgrade of a cluster to such a release, the nodes upgraded and the others ignore each other, keeping the data they last applied of each other, which `is_compat` false in the cluster status says, per node the `data_compat` of its `agent`, read from the header of its messages even when its data is ignored, and `is_ignored` in the `last_messages` of the heartbeat status. Meanwhile:

    * the ha orchestration of an object is paused while a node of its scope is ignored, and an orchestration of it is refused but the abort, the `--local` actions staying possible;
    * a freeze or a thaw of the cluster, a join, a leave and the rotation of the heartbeat secret are refused;
    * an ignored node heard still counts for the quorum, and its drop is delayed by `node.maintenance_grace_period` when it restarts;
    * `om cluster update pkg` upgrades the nodes left all at once as soon as a node runs the new level, to exchange the data again as soon as can be. It is refused on a node hearing a node of a lower level, which ignores the request: run `om node update pkg` on that node. Its `--wait` fails naming a node left at the level before, its upgrade failed, and says the nodes left frozen at the end: a node whose daemon restarts freezes itself when its peers are not back within `node.rejoin_grace_period`, 90s by default, which a node of a new level does as its peers are ignored. Check them, then `om cluster thaw`.

* **A restart whose action fails ends failed**: a restart orchestration whose stop, start or shutdown failed on an instance never ended: `restart --wait` ran into its timeout and the webapp kept it running, until an abort ended it aborted. It now ends `failed`, the error naming the instance, as "start failed on node1". A start that failed leaving the instance up counts as restarted, and a stop that failed leaving it down goes on to the start, as a start and a placement read them. So does a stop that failed leaving stdby up an instance with standby resources, which is its stopped state: a placement does not go on from it, a final sync that failed leaving the instance so. When an instance fails its restart, the instances after it in a rolling restart are left running, as in v2, rather than taken down by the same failure. An abort with nothing to abort, as one asked after such a restart, leaves the instance in its failed state rather than reset it to idle, and does not end failed for it: an abort is no clear.

* **A forced restart starts the instance again**: `restart --force`, the restart of the standby resources too, shut the instance down then started its standby resources only, and ended done with the other resources down, the object down. The instance found up is now shut down then started, as `instance restart --force` does and as v2 did. The instance found stdby up, as the one of a failover object on the node not running it, gets its standby resources restarted, as before.

* **A daemon shutdown shuts down the busy instances too**: `om daemon shutdown`, which the stop of the unit runs when the system stops, asked only the instances idle or in a failed state to shut down. An instance running an action, as one starting or running a task, or in a step of an orchestration, as one waiting for its parents, was neither shut down nor waited for, and the daemon was stopped under it, at once when every instance was so. Every `svc` and `vol` instance not disabled is now shut down and waited for, within the duration of the shutdown: the action running is left to end, then the instance is shut down, and the orchestration in progress is dropped on this node, its requester told it is aborted when this node accepted it. A shutdown can so last longer than before, and fails on its timeout, the instances given back their local expect, when an action does not end in time. It waits for no peer: an orchestration another node is not done with, or accepts meanwhile, does not hold it. `om|ox daemon shutdown --duration` defaults to 4m30s, a little less than the 5m the unit gives its stop: an instance that does not shut down in time fails the shutdown, given back its local expect, rather than have systemd kill the daemon under it. `--duration 0` waits without a limit.

* **A daemon shutdown waits for the local instances of the children only**: an instance whose object has `children` waited, before shutting down, for the children as the cluster sees them: a child named with no node, as `children = ns1/svc/db`, up on another node held the shutdown of this node until its duration failed it, the instances given back their local expect. The shutdown now waits for the instances of the children on this node only, as in v2: a child with no instance here, or named on another node as `db@node2`, is not waited for, nor is a child down and still provisioned when the shutdown drops a purge or an unprovision. The stop, unprovision, purge and delete orchestrations still wait for the children on every node.

* **The action of a command killed ends**: an `om` command running an action on an instance, as `om <path> instance start`, tells the daemon the action runs, and tells its end. Killed before, by an interrupt from the terminal, a session lost or the system out of memory, it told no end: the instance stayed `starting`, or in the state of its action, the orchestrations waited for it, a daemon shutdown until its timeout, until `om <path> clear`. The daemon now watches the process of the command: when it ends without telling the end of its action, the instance goes back to `idle`, with a warning in the daemon log, and its status is refreshed.

* **Tombstones**: A node deleting its instance in a purge or a delete some nodes may not have run writes a tombstone, the version of the config deleted, its modification time, published to every node, so the object does not come back from a node holding that version: no node fetches it, nor serves it to a peer. A node up but not seen running the delete completes it. A node away keeps its instance, flagged stopped, the issue shown in its status: the daemon starts nothing of it on its own, and a start of the object is refused. The operator decides: `om <path> purge` there, an edit or a touch of its config, a newer version, to keep it, or `om <path> instance start` there to run it as it is. A tombstone is removed once every node is up, none holds the version deleted, and each node that may have held it was seen deleting its instance, or a day later. `om cluster tombstone ls`, `ox cluster tombstone ls` and `GET /api/cluster/tombstone` list them.

* **Live migration for KVM**: Full support for live migration of KVM instances with data on `disk.disk` and `disk.drbd` resources using `om <svc> switch --live` and `om <svc> takeover --live` commands.

* **New placement policy**: `last start` policy uses the mtime of `<objvar>/last_start` as the candidate sort key, with more recent starts having higher priority.

* **Improved object labels**: Enhanced support for labeling objects, enabling better organization and selection. Labels help third-party solutions like backup tools, ingress gateways, and monitoring systems identify and handle objects appropriately.

* **Better container management**: New commands for container operations including `om <svc> container list`, `om <svc> container enter <id>`, and `om <svc> container logs <id>`.

* **Task management**: New commands for task operations including `om <svc> task list` and `om <svc> task run <id>`.

* **Event-triggered tasks**: A task's new `on` keyword runs it on events of its node, `ClusterConfigUpdated` when its cluster configuration changed, as its networks or its dns settings, `NetworkPeersUpdated` when the peers of a network changed, `FileInstalled` when an install of a resource of its object wrote files, whatever ran it, paced by `pace` (`@30s backoff @1m`), with the `run_requires` and the frozen policy of its scheduled runs. A task's new `install = <rid>...` installs the files of volumes and filesystems again before its own work, a host task's command then being optional, so files rendered from the networks follow them.

* **Resource group commands**: New per-driver-group command sets for more targeted resource management.

* **Image prefetch**: The nodes of an object not running a `container.docker` or `container.podman` resource get its image ahead of a failover, so a takeover neither waits for the registry nor fails with it.

    The daemon fetches the image the `image` keyword evaluates to on the node, the one its start would run, when the store of the engine does not hold it, and never fetches again one it holds: it is a cache, not a deployment, and does not refresh a moving tag as `latest`. Pin a tag or a digest for the nodes to run the same build. The resources of a node naming the same image, engine and credentials are fetched once.

    The image is copied from another node of the object holding it, and pulled from its registry when none does. The nodes asked are the ones of the `nodes` keyword, the ones where the container is up first, of the architecture of the node, and the image is copied as that node holds it, from engine to engine when its name tells its registry, docker and podman reading the archive of each other. A podman image naming no registry, as `nginx`, is copied from the podman of the other nodes only, then pulled from the registry podman resolves it to: docker reads the same name as an image of the Docker Hub, which may be another one. A cluster with no registry is so served: load the image on a node, start the object there, and its other nodes copy it. The `registry_creds` are not used for a copy. A copy is checked: the image loaded must be found under its name, and with the id the node holding it told when both engines name an image by the same kind of digest, a docker on the containerd image store naming it by its manifest where podman and the other docker stores name it by its config; an image loaded with another id is removed, and the copy counts as failed.

    It is on by default. `node.image_prefetch = false`, in the node or the cluster configuration, turns it off for a node or for all, and the `image_prefetch` keyword of a resource overrides the node, either way. A frozen node or instance is prefetched as another, nothing of the instance being changed. The tasks are not prefetched.

    The prefetch is a best effort, driven by events: a change of the configuration of the object, and an image untagged or removed from the store, as by an `image prune`, after which the missing images are fetched again. A prefetch that failed is tried again after 5 minutes, then less and less often, up to every 4 hours, and at once when the configuration of the object changes, or when the container turns up on another node of the object, which then holds the image. Meanwhile the status of the resource warns, on the nodes where it is down: `image <image> is not on this node and its last prefetch failed (peers: <error>; registry: <error>)`, or `(<error>)` with no node to ask. The store of a `rootless_user` is not watched: its images are fetched on a configuration change, not after a prune.

    The image a start runs is not changed: a start pulls a missing image, and `image_pull_policy = always` still pulls at every start. A start now fails saying the engine does not answer when it does not, as a docker whose daemon is down, instead of trying a pull.

    The instance configs publish the image each resource prefetches, as `pull` in the resource `config`, and two event kinds follow the prefetch: `ContainerImageRemoved`, an image untagged or removed from the store of an engine, and `ImagePrefetchUpdated`, a prefetch failing or failing no more.

    `GET /api/node/name/{nodename}/image/save` sends the archive of an image of a store of an engine of a node, for these copies. It requires the root grant.

    The `registry_creds` of a container or a task, a sec of its namespace holding a docker `config.json` key, are the credentials its pulls log in to the registry with, prefetches included. A node records which credentials a pull of an image was accepted with: an image pulled with the credentials of a sec is used as it is by the resources naming that sec, and pulled again by any other, with its own, before a start or a prefetch uses it, so the registry decides. An image pulled with the credentials of the node, or loaded by hand, is every resource's. An image whose grant file can not be read is no one's: a resource pulls it again, which records the grant anew, and a node does not give it to another. A node copies an image to another only when it is granted there to the credentials of the resource, or to every resource, and the grant comes with the copy, in the `OM-Image-Grant` header of the image save response.

* **Registry objects**: A new `registry` object kind describes an image registry, its `server`, and the credentials the pulls of the containers and the tasks naming it log in with, the `username` keyword and the `password` key, encrypted as the keys of a sec:

    ```
    om ns1/registry/corp create --kw server=registry.example.com:5000 --kw username=puller
    om ns1/registry/corp key add --name password --value "$PASSWORD"
    ```

    A container or a task names it with `registry = ./registry/corp`, or `<namespace>/registry/<name>` for a registry of another namespace whose `share` names its namespace, or `*`. The cluster administrator offers registries to every namespace from the system namespace, `system/registry/mirror` with `share = *`: a registry of the system namespace, and its keys, are written by root alone. A write naming a registry of another namespace that does not share with the one of the object is refused, and the share is read again at each pull. The registry the image of a container or a task of a namespace names is held to the `node.endpoint_rules` for `registry` at each pull, whatever the credentials, and so is the server of a registry of a namespace: `image = 127.0.0.1:5000/app` is refused there by the rules ending the list of the endpoints of a namespace. An image naming no registry, as `nginx`, is resolved by the engine with its configuration, root's, or the one of the rootless user of a podman resource, which only that account writes, and is not held, nor the image of a resource of the system namespace, nor one of the server of a registry of the system namespace the resource names; a reference of a podman transport other than `docker://`, reading files of the node, is refused to the objects of a namespace. A registry on a node, or on loopback, is offered to namespaces by a registry of the system namespace, or opened with a rule. A share gives the right to pull with the registry, never to read its keys, which the administrators and secret readers of its namespace read, as the ones of a sec. The images a registry brings are granted to it, as the ones of `registry_creds` to their sec, and a registry used by an object leaving its unprovision to the sysadmin is kept from a purge, as a datastore is. `registry` and `registry_creds` are not set together, and `registry_creds` is deprecated, still read: `om <path> config migrate` reports each, with the registry object to create.

* **Store objects**: A new `store` object kind describes a backup store, with the keywords of a `store#<name>` section in its DEFAULT section, its keys encrypted as the ones of a sec:

    ```
    om backup/store/remote create --kw type=plakar --kw url=sftp://backup@sftp.example/srv/plakar --kw "passphrase=from . key passphrase" --kw "ssh_private_key=from . key ssh_private_key"
    om backup/store/remote key add --name passphrase --value "$PASSPHRASE"
    ```

    A `sync.store` names it with `store = ./store/remote`, or `<namespace>/store/<name>` for a store object of another namespace whose `share` names its namespace, or `*`. The store objects of a namespace are its administrator's, reached over the network at a `sftp://` url, or `s3://` for a plakar store, held to the `node.endpoint_rules` for `sftp` or `s3`, and their keys read as the object using them. The cluster administrator offers stores to every namespace from the system namespace, `system/store/main` with `share = *`: a store object of the system namespace, and its keys, are written by root alone, its keys read as root, and it may be a directory of each node, as a store of the cluster configuration. A write naming a store object of another namespace that does not share with the one of the object is refused, and each sync reads the share again. `om store list` lists the store objects with the other stores, and a store object used by an object leaving its unprovision to the sysadmin is kept from a purge.

    `om cluster config migrate` makes the `system/store/<name>` object of each `store#<name>` section of the cluster configuration, its keywords in the DEFAULT section and `share = *` added, and deletes the section. The `store` of the sync resources and the `restore_from` naming it bare are kept as written: a name alone in a `store` keyword is the store the cluster offers, the `system/store/<name>` object, or the `store#<name>` section of the cluster configuration while no such object exists, so the name keeps naming the same store across the migration, judged on the share of the object once it exists. A `store#<name>` section of a sec becomes the store object `<namespace>/store/<name>` of the namespace of the sec, its keywords in the DEFAULT section, the share of the sec, and the keys of the sec its keywords read `from . key <key>` copied into it, the references `from <sec> store#<name>` written `./store/<name>`. It waits for every node to run an agent knowing the store kind, which the nodes say in the `config_compat` of their `agent`, 1 from this version: until then, the sections stay where every node reads them, and the status board says the nodes are not compatible. A section making a store object that exists with other keywords, or the same one as another section, is reported and kept.

    `om store list` and `om store snapshot list` take the selector of the store commands, `om store snapshot list -s 'pl*'`: a store of a sec is selected as the store object of its namespace it migrates to, one of the cluster configuration as one of the system namespace. `om store snapshot list|rm` name the store with `-s` alone, `om store snapshot rm -s tar1 --snapshot 7c0e41d2` or `om system/store/tar1 snapshot rm --snapshot 7c0e41d2`, the removal taking the one store the selector names: their `--store`, and its `from <sec> store#<name>` form, are gone. An array is selected the same way, `om array -s freenas` or `om system/array/freenas`: the commands every array has are under `om array`, `push` among them, `om array -s freenas push` reporting nothing for a driver that reports nothing to the collector, and the commands of its driver, which differ from one driver to the other, under `native`, `om array -s freenas native add disk --name d1 --size 1g`. The array named as the first word, `om array freenas add disk`, is gone; `-a`, as the collector queues `om node array add disk -a <array>`, still reaches the commands of the driver, not offered. `om node push array` no longer fails on an array whose driver reports nothing, as freenas or ceph: the array is skipped. The push prints a row per array, its result, pushed, skipped or failed, the sections of its configuration pushed, and why it was skipped or failed, an `ArrayPushList` in the machine formats, `{"kind", "items"}` as every list, `-o json` of `om node push array` no longer wrapping the list in the result of the node, and exits 1 when an array failed. `om array ls` prints in the machine formats what `ox array ls` prints, the `ArrayList` the api answers, where it printed a bare array. An array object has the `pusharray` job of a section, on its `schedule` keyword, run by one node: the first of its `nodes`, in their order, that is up and reaches the collector, the next one when that node is gone, the schedule listings of the other nodes saying `runs on <node>` in their `REASON` column, which says why any job a scheduler leaves unplanned has no next run, which `om system/array/<name> schedule list` shows: an array object no longer loses the push its section was scheduled for, and a section an array object replaces is no longer pushed by the node schedule. The `schedules` of an instance configuration are said for any object having jobs, an array object as an actor. `om node push array` is deprecated by `om array [-s <array>] push`, and hidden: it still runs, and the node schedule of an `array#<name>` section runs `om array -s <name> push`.

* **`om any ls` lists every object**: with no selector, `om any ls` and `ox any ls` list the objects of every kind, as `om <kind> ls` lists every object of its kind, where they listed none. A listing with no selector nor namespace finding no object prints an empty list and exits 0, as on a cluster with no vol; a selector matching no object is still an error.

* **The listings of the kinds the system namespace offers name each object twice**: `om store|array|pool|network|registry|usr ls`, and their `ox` counterparts, show first the name a keyword names it by, in a column of the kind, `STORE`, `ARRAY`, `POOL`, `NETWORK`, `REGISTRY` or `USR`: its name alone for an object of the system namespace, `tar1` for `system/store/tar1`, `<namespace>//<name>` otherwise, `test//tar1` for `test/store/tar1`, and the name of a section of the cluster configuration; then its path, in an `OBJECT` column, empty for a section. The range of a network moves to a `CIDR` column, and `ox network ls` shows its sizes in the units `om network ls` does. The store, pool and network items of the api say their `path`, and a tab output may format an object path as a keyword names it, with `|ref`.

* **Lists of the objects holding keys**: `om sec|cfg|usr ls` show the keys of each object, their size as stored and its share, and `om registry ls` its server and username, in place of an availability these objects do not have. `om vol ls` shows the topology, the pool, the size and what each volume holds, the most an instance measured, which `GET /api/object` serves as the `used` of the volumes. The daemon publishes this summary with the instance configuration, never the names nor the values of the keys, and `GET /api/object` serves it in a block per subject: the `datastore` of each object holding keys, its keys, their size and its share, the `registry` of a registry, its server and username, and the `store` of a store, its type and url.

* **Names alone in the selector of a kind command**: `om vol -s 'tb*' ls` selects the volumes named `tb*` of every namespace, a name alone in the selector of a kind command being a name of the kind, where it selected nothing. `-n/--namespace` names the namespace of those names, `om vol -n tbk -s 'c2*' ls`, and alone selects the objects of the kind of the namespace, `om vol -n tbk ls`. A path, a filter and the `,`, `+` and `!` operators are kept as written. A name alone of a svc stays the svc of the root namespace, as `om <name>` reads it, unless a namespace is named. The logs commands take their number of lines with `--lines`, no longer `-n`, which is the namespace in every command of a kind.

    A name alone of a kind the system namespace offers, an array, a network, a pool, a registry, a store, a switch or a usr, is the object of the system namespace, as a keyword naming one reads it: `om store -s tar1 ls` selects `system/store/tar1` alone, `om usr -s bob` `system/usr/bob`, and `om array -s ceph push` no longer pushes the arrays named `ceph` of the other namespaces. Their commands have no `-n/--namespace`. `<namespace>//<name>` names an object of a namespace with its kind implied, in the selector of every kind command, `om store -s test//tar1 ls`, `om store -s '*//tar1' ls` for the stores `tar1` of every namespace, `om vol -s 'tbk//c2*' ls`, and in the keywords naming a pool, an array, a store, a switch or a registry, `pool = test//rados1`, `.//<name>` for one of the namespace of the object. No path holds a `//`, so the form names nothing else.

* **The master reaches a kvm guest through vsock**:

    With a vsock device on the guest, and `listener.vsock_port` set in it, the
    master reads the status, installs the config and runs the actions of the
    encap instances through the api of the guest daemon, with no network in
    the guest and no key. The context id is read from the running domain, so
    no registry is needed, and a live migration may change it. A guest daemon
    that does not answer is reached through `qga` or `rcmd`, as before. The
    `container.kvm` `vsock_port` keyword sets the port, `1215` by default, and
    `0` turns this off. A provision adds the device to a `virt-install`
    command knowing `--vsock`, on a hypervisor having `/dev/vhost-vsock`. A
    hypervisor with none starts a guest whose synced definition has the
    device without it, and refuses to take one running with it in a live move.

    `om <path> container enter` opens a shell in such a guest the same way,
    with no network and no key, and `rcmd` otherwise. The session is a process
    of its own in the guest, so restarting the agent from it does not end it.

### Configuration & Operations

* **The email of a sec or usr is in the subject of its certificates**: the `email` keyword was left out of the subject of the certificates and of the signing requests, which v2 ended with it. It is now their `emailAddress` attribute, after the `cn`, an IA5String, as v2 and openssl encode it. A leaf takes it at its next certificate. A ca issued without it keeps its subject at its renewal, the issuer name of the certificates it signed, as one with the empty attributes of the subject did: remove its `certificate` key and generate it again for a subject with the email.

* **An optional resource failing does not fail the action again**: in a subset not parallel, the default, an optional resource failing failed the action, the resources after it not run, since v3.0.0-beta15, where a parallel subset ignored the error. Its error is now ignored in both, as in v2, with a warning, and the next resources run, for every action: a `run` of an optional task failing exits 0. A resource linked to an optional one, as an ip in the netns of an optional container, is not optional for that: its failure fails the action, and it is acted on even when the optional resource it is linked to failed, failing on its own when it can not do without it. The end of an action, its timeout or its cancel, met on an optional resource, fails it too.

* **A kvm guest provisions on a virt-install older than 3.0**: the provision passed `--xml`, which virt-install 3.0 added, to start the guest in the process group of its resource, so every provision of a guest with a process group failed on rhel 7, virt-install 1.5.0, and ubuntu 20.04, 2.2.1. Whether the virt-install of a node has the option is now its `drivers.resource.container.kvm.virtinst_xml` capability. Without it, a guest imported from an image or a disk is defined and started by the provision itself, in its process group, from the definition `virt-install --print-xml` prints. A guest installed from a cdrom, a location or the network starts out of its process group, joining it at its next start, as in v2, and its provision is refused when a claim of the namespace, a cap of the object or a `pg_*` keyword of the namespace counts on the guest being capped from its first boot. A guest on an om `network` needs the option, which gives it the taps om filters: its provision is refused without it, rather than failing in virt-install. Run `om node capabilities scan` once virt-install is upgraded.

* **A provision rolled back forgets what it recorded**: a provision failing on a node other than the leader rolls back what its resources made, a logical volume, a loop file, a drbd resource, an md array or a rados image removed, but the record saying the resource provisioned and made by it stayed. The instance then read provisioned, its standby resources were started again on what was not there anymore, `lvchange -ay` failing at each restart, a provision again said "already provisioned" and made nothing, and an unprovision would have removed a volume of the same name made since by something else. The rollback of those steps now removes the provisioned flag and the provision record, the next status asking the driver. The daemon also no longer restarts a resource whose own provisioned state is false, as v2, the instance read provisioned. The undos that only stop what a start of the provision started leave the record: the resource stays provisioned.
* **md resync adds back the legs an assembly left out**: `om <path> instance resync` on an md raid1 resource re-added only the legs the array marks faulty. An assembly leaves out a leg whose superblock is older than the one of the other legs, not even as faulty, as one rebuilt just before a switch: the array ran degraded, and resync failed, "no faulty device found to re-add". Resync now also adds back the devices the `devs` keyword names that are absent from the array, re-added when their superblock allows it, else added as a spare the array rebuilds onto, but only those whose md superblock, of 1.x or 0.90 metadata, carries the uuid of this very array, each resolved on its own, one not resolved leaving the others in: a configured device holding the superblock of another array, or none, is left alone, as it may be the device of someone else, and so is a device in use, which mdadm does not add back.

* **A node added to a volume of a drbd pool joins its resource**: root adds the node to the `nodes` of the volume, `om <vol> set --kw nodes=...`, then provisions the service, or the volume, and the new node joins the drbd resource as v2 did: it takes the least node-id the members do not hold, the minor and the port it allocates, and is added to their configuration, which every member receives and adjusts its resource up to, a primary staying primary. Its metadata, made new with the max-peers of the members, which their configuration now says, resyncs from them. A join is refused when the members have no free peer slot, and for a resource made from a template of the cluster. The members keep their node-ids, the configuration not being made again. A cluster lock, `drbd/<resource>`, serializes the reading of the members and the writing of the configuration, so two nodes joining at once take two ids. A node provisioning as leader a resource a peer has provisioned joins it, rather than making it again over the data of the members, and a node refuses a configuration that drops a member of its resource. Before, a node added to the service alone failed its provision with "volume does not exist", one added to the volume as well was taken as provisioned with nothing done, the volume resource of a service reading provisioned from the claim alone, and the provision of the volume failed on a configuration not naming the node. The volume resource is provisioned on a node when its volume instance is there too, as in v2, and a node the volume has no configuration on says to add it to the nodes of the volume. A metadata check failing says what drbdadm said.

* **The configurations announced by a peer are fetched until they are**: a fetch failing on its peer, a node unreachable, refusing the token of the node or presenting a certificate it refuses, is parked once its retries over 31 seconds are spent, rather than given up, which left the object missing or stale on the node until its configuration changed again. A single fetch probes the peer every minute, and at once when an event says it may serve again: a heartbeat hearing it again, its listener changing, its certificate installed, which the new `DaemonListenerCertificateUpdated` event says to the peers, the cluster authorities or `system/sec/cert` of the node changing. A fetch succeeding from the peer fetches the parked ones again, `node.max_parallel` at a time, from the peer announcing the most recent configuration of each. A fetch failing on the object, a configuration the node can not read or whose nodes it can not evaluate, waits for the next change of the object or of the cluster configuration. A retry is made from another peer announcing the same version when one does. As v2 compared the configurations of every peer at each pass, a node no longer stays behind its peers.

* **Unified configuration update**: The new `update` command with `--set`, `--unset`, and `--delete` flags allows atomic commits for different types of configuration changes.

* **Quiet mode**: New `--quiet` flag for instance actions disables both progress rendering and console logging, useful for scripts and automation.

* **Check a configuration write before making it**: `om|ox <path> create --dry-run` and `om|ox <path> config update --dry-run` have the daemon run every check of the write, the rbac policy for the grants of the requester, the validation, the claims and the holds, and write nothing. The `dry_run` parameter of the `POST` and `PUT` on `/object/path/{namespace}/{kind}/{name}/config/file` and of the `PATCH` on `.../config` does the same through the api. A dry run answers the alerts of its checks, as `om validate config` prints them: every problem the write would be refused for is an error, a keyword the grants do not allow of kind `denied` naming the keyword and the reason, and the warnings of the validation come with them, which a write does not answer. The commands print the alerts, and exit non-zero when one is an error. A write the policy refuses lists every keyword the grants do not allow, with its reason, rather than the first one: one pass shows what a namespace administrator can not deploy of a template.

* **Validate a draft configuration**: `POST /object/path/{namespace}/{kind}/{name}/config/validate` takes a configuration, of an object that exists or not, and answers the alerts a write of it would raise, errors and warnings, writing nothing: the checks of a replace for an object that exists, of a create for one that does not. An editor validates what is typed as it is typed, with the grants of the user. `om|ox <path> config validate --config <file|->` does the same from the command line.

* **A namespace administrator may start the resources of a subset in parallel**: the `parallel` keyword of a `subset#<group>:<name>` section needed the root grant, as every keyword of a driver group the policy said nothing about. It orders the resources of the object, and takes nothing from the node. The other keywords subsets may gain are refused until weighed.

* **Enhanced secret management**: New commands like `om <kvstore> key rename` for better key management in secret stores.

* **A template creates its own secrets**: an install line and an `environment` reference name the source of the key they read, `source <uri>`, and `source random` generates a password:

    ```
    [env]
    oc3_environment = OC3_DB_PASSWORD from ./sec/{name} key db_password source random

    [container#db]
    environment = {env.oc3_environment}
        MARIADB_ROOT_PASSWORD from ./sec/{name} key db_root_password source random
    ```

    The provision of the object on its leader node creates the sec or the cfg in the namespace of the object, and generates the keys missing, once for all the nodes: the provisions of the other nodes wait for them to reach their node, and fail naming the key when they do not. A start, a standby start, a task run, or an install, not finding a key generated fails naming it and its datastore, rather than starting without it or making a password of its own. An `http://` or `https://` source is fetched, and a file source read, at each provision and start not finding the key, the `environment` references like the install lines. A key there is never written again, and an unprovision leaves the keys.

    An object whose resources have nothing to provision, as apps alone, is never provisioned: it takes a `fs.flag` resource to have its keys generated.

    The validation of the configuration refuses a key two keywords seed from two sources, wherever they are written, in a section, in `DEFAULT` or read through a reference, a source on an install line naming its keys by a pattern, `key conf/*`, and `source random` in the datastores of a pattern, `from ./sec/haproxy-*`, a datastore made later never having its key. `environment` and `create_environment` reading a file of the node, `source <path>`, require the root grant, as the install lines do: `denied: container#db.environment=…: a server-local source uri requires the root grant`.

    `om|ox <sec|cfg> key add --from random` generates a key the same way. `--from /dev/urandom` still does, deprecated: it warns to use `--from random`.

    A key seeded from an url is fetched as long as the action seeding it lasts, and holds `node.max_key_size` at most: a body announced or sent larger fails the fetch, rather than being read whole for the key add to refuse it.

* **An install line fetches a file from an url, with no datastore**: a file too large for a key, as the web ui of an application, is fetched straight into the volume:

    ```
    [volume#1]
    install = /web/html/index.html.gz required source https://github.com/opensvc/oc3-frontend/releases/latest/download/index.html.gz
    ```

    The url is an `https://` one, for the root grant too: a line naming no datastore with any other source, an `http://` url, a path or `random`, is refused, and so are a `key`, a `template` and a destination ending with a `/`. Such a line made a directory of the name of the file before, the url ignored. The file is fetched by a start, a provision or an install when it is missing or its url changed, and a start finding the file of the url fetches nothing: a url naming the latest release is fetched again once the file is deleted, or the url changed for the one of a version. The file is written aside and renamed in place, so a fetch failing leaves the file fetched before. A fetch holds the new `node.max_install_size`, `64mb` by default, at most, and `sha256 <hex>` refuses a content of another checksum. The file is marked installed from the url: the volume file listing says so in `installed_from`, with no `installed_key`, and an upload does not replace it, the `409` naming the url to change.

    A file kept is checked at each install against the `sha256` of the line, else the digest of the content written, held by its mark and recorded by the node: a file written over since is fetched again, with a warning.

* **Keyword groups and strategies**: every keyword belongs to a group, a topic a wizard shows it under, and a group may have strategies, the ways to configure it that are not to be set together. The keyword definitions, `GET /api/cluster/config/keywords`, `/api/node/name/{nodename}/config/keywords` and `/api/object/path/{namespace}/{kind}/{name}/config/keywords`, give each keyword its `group`, and list in `groups` the groups of the keywords they return, with their driver, name, text, order and strategies: what each strategy uses, excludes, and the selector values choosing it. `om|ox … config doc` shows the group of each keyword. The keywords every resource has are grouped as availability, monitoring, provisioning, requirements, triggers, reservation (the SCSI persistent reservation of the disks, the lock of a rados disk), tags and subsets, and encapsulation, and the others are in the `other` group until sorted.

    The `ip.host` and `ip.netns` drivers group `name`, `netmask`, `network` and `addr` as their addressing, with two strategies: `static`, an address written in `name`, and `ipam`, an address drawn from the om `network`. The validation of the configuration warns of a section setting both, as `name and network are both set, but name is the static addressing strategy and network the ipam one`. A `netmask` set next to a `network` is not warned of: it overrides the one of the network.

    A group may be required, `required` in the keyword definitions: a section of its driver follows one of its strategies, and the validation refuses one setting none of the keywords they use, as `no addressing strategy is followed: set name (static), or network or addr (ipam)`, a `missing strategy` error. A strategy may require keywords, `requires`, which a section following it sets, in any scope or inherited from `DEFAULT`, as `dev is not set, but the static addressing strategy requires it`, a `missing keyword` error. The addressing of `ip.host` and `ip.netns` is required, and its `static` strategy requires `dev`: an ip naming neither an address nor a network, or a static address naming no device of the node, was accepted by the validation, and its start failed on the device of an empty name, as `mtu: route ip+net: invalid network interface name`. The `ip.netns` start now refuses such a configuration with what its status says, before it sets anything up.

    A keyword set where a condition it depends on does not hold, as its `depends` in the keyword definitions say, is warned of as an `ignored keyword`: `flex_min is set, but it applies only where topology=flex, and topology is failover: it is ignored`. The keywords of a flex service on a failover one, `stonith` on a flex one, a `pg_*` keyword with `create_pg = false`, and the `vlan_tag` and `vlan_mode` of an `ip.netns` whose `mode` is not `ovs`. The condition is judged on the value the configuration reads, inherited from `DEFAULT` and defaulted, as `topology` is `failover` when not set, and not judged on a key with no value, as the `mode` a network chooses when the address starts.

    The container drivers group all their keywords: identity, storage, network, guest (how the agent of the node reaches the system in the container) and timeouts for all of them, image, process, environment, isolation and privileges, and quiesce for `docker`, `podman` and `oci`, creation for `lxc`, virtual machine for `kvm` and `vbox`, and installation for `kvm`. The installation of a `kvm` guest has three strategies, the ones its provision refuses to mix: `image`, a cloud image and its `cloud_init`, `cdrom`, an installer, and `virtinst`, a command saying all of the guest, which excludes every keyword describing it, as `virtinst and vcpus are both set, but the virtinst install strategy uses virtinst and excludes vcpus`. The quiesce of an oci container has two, chosen by the value of `quiesce`: `pause`, which reads none of `quiesce_input`, `quiesce_ready`, `resume_input` and `quiesce_timeout`, and `command`: the validation checks a strategy chosen by a value only where the section has that value, so `quiesce = pause` with a `quiesce_input` warns.

    The task drivers group all their keywords too: scheduling (`schedule`, `on`, `pace`), runs (`confirmation`, `max_parallel`, `log`, `on_error`, `snooze`), status (`check`, `retcodes`), install and timeouts for all of them, certificates for `acme`, process (`command`, `container`, `stop`, `cwd`, `user`, `group`, `umask`), environment and limits for `host`. The `docker`, `podman` and `oci` tasks describe the container a run starts in the groups of the oci containers, the same declarations: identity, image, process, environment, storage, network, isolation and privileges, and guest. The certificates of an `acme` task are required, with two strategies that exclude nothing of each other, as one run renews both: `secs`, the secs named, and `domains`, the domains read from `domains_from` into the secs `domains_to` makes, which requires both keywords. The validation refuses a task naming neither, which its run failed with `no sec to renew`, and one setting `domains_from` or `domains_to` alone, which its run refused. No other task group has strategies: a `host` task running its command in a `container` still runs its `on_error` and `stop` commands on the node, as the `cwd`, `user`, `group` and limits say.

    The other resource drivers group all their keywords as well, none left in the `other` group. The filesystems group their device, mount, creation, size, status, owner and permissions, and install keywords, `fs.directory` its directory and size, `fs.sgcp_nfs` its access, provider api and timeouts. A `volume` groups the volume it asks for and the pool it draws it from, a `share.nfs` its export. The disks group their device, creation, replication, access and timeouts, `disk.crypt` its passphrase and key derivation, and `zpool` `multihost` joins the reservation group. The syncs group their source and target, array, snapshots, transfer, scheduling, status, retention and timeouts. The `app` drivers group their process, status, environment, limits, quiesce and timeouts, which a `host` task shares, and the ip drivers their interface, routing and dns, `ip.cni` its addressing, `ip.sgcp_dnsalias` its dns and provider api. A group of the same concept keeps the same id, name and order across the drivers, as `timeouts`, `status`, `install` or `process`. None of these groups has strategies: the alternatives found are not exclusive, as a `disk.disk` provisioned from a `pool` that records its `disk_id`, or the `devs` and `devs_from` of a `sync.symsnapvx`, which merge.

    The object, node and cluster configurations group their keywords too, and no keyword is left in the `other` group, which a test enforces. The `DEFAULT` section of a service or a volume groups its identity, nodes, topology, placement, orchestration, high availability, scheduling, dependencies, sharing, process group, deployment, actions and timeouts, a volume its volume, a `sec` or `cfg` its subject and certificate, a `usr` its grants, a namespace configuration its rootless containers, claims and process group. The node and cluster configurations group each section by what it says, with the ids of the resources where the concept is the same: identity, endpoint, listener, transport, nodes, credentials, quorum, timing, scheduling, fetch, logging and others. The groups of a section type of these configurations are listed with it as their driver, as `array.hp3par`, whose credentials have two strategies: `ssh`, a `key` and a `username`, and `cli`, a `pwf` when `method = cli`. The validation of the node and cluster configurations now checks the strategies of their typed sections, as `pwf and key are both set, but …` warns.

* **Keyword references**: a keyword whose value names resources of the same object says so in the keyword definitions, `GET /api/cluster/config/keywords`, `/api/node/name/{nodename}/config/keywords` and `/api/object/path/{namespace}/{kind}/{name}/config/keywords`, by its `references`: the driver `groups` of the resources it names, empty for any, and the `shape` of the value, `rid` for one resource id, `rids` for resource ids separated by whitespaces, and `requires` for the `<rid>[(<state>,...)] ...` form of the `*_requires` keywords. A designer offers the sections of the configuration as their values. `om|ox … config doc` shows them, as `references: container rid`. The keyword definitions leave `references` out for a keyword naming no resource.

    The keywords naming resources are the `netns` of `ip.netns`, `ip.cni`, `ip.route` and `ip.rule`, the `netns`, `pidns` and `ipcns` of the `docker`, `podman` and `oci` containers and tasks, the `userns` of a `podman` container or task, the `container` of a `host` task, all a `container`; the `netns` of an `app`, an `ip`, a `container` or an `app`; the six `*_requires` keywords, any resource; the `rids` of a `sync.store` and the `install` of a task, a `fs` or a `volume`; and the `devs_from` of a `sync.symsnapvx`, a `disk`, `fs`, `volume` or `container` listing its sub-devices.

    The validation of the configuration warns of a resource named that no section of the configuration is, as `container#9 names no section of the configuration`, a configuration being possibly written in steps, and refuses a resource of a group the keyword does not take, as `fs#1 is no container resource`. A value written with no `#` is no resource id and is not judged so, as the `userns` modes of podman, `keep-id` or `auto`. A value set in `DEFAULT` is checked for the resources it names, not their group, as resources of different drivers inherit it.

    The `netns` of the `docker`, `podman` and `oci` containers and tasks takes as candidates empty, `none` and `host`, `pidns` empty and `host`, and `ipcns` empty, `none`, `host`, `private` and `shareable`, besides a `container#<n>`: an engine value written as it is, as `container:<name>`, is refused by the validation, the root grant still able to pass it with `run_args`. The example of `utsns` is `host`, as its candidates say.

* **Act on the configuration you just wrote**: A configuration write answers with the timestamp the configuration now carries, in the `OM-Last-Modified` header of the `POST` and `PUT` on `/object/path/{namespace}/{kind}/{name}/config/file`, and every instance action accepts that timestamp as the `config_updated_at` parameter.

    An instance whose configuration is older than the one named answers `409 Conflict`, saying which configuration it holds, rather than running the action on the configuration the write was replacing. A write is acknowledged by the node that received it and reaches the peer nodes a moment later, so a client that writes a configuration and immediately acts on the instances would otherwise race that propagation, silently, on every node but one.

    The parameter is optional: an action asking for no configuration in particular runs on whatever the node holds, as before.

* **Cluster join keeps the collector registration**: `om cluster join` moves the node configuration aside, its `node.uuid` registration id included. The node it joins through now registers it on the oc3 collector with that id, in its own app and cluster, and the joining node stores the new id before its daemon starts, so it is fed to the collector right away. Once its daemon has started and has installed the configurations of the svc and vol objects scoped on it, the joined node also pushes the asset, package, disk, sysreport and checks inventory `om node register` pushes. Past 5 minutes of wait, the checks and disks, which describe these objects, are left to the scheduled pushes. `om cluster enroll --wait` then shows, from the collector state of the node, whether it is registered. A node without a registration id is left unregistered, and a refused one is warned to run `om node register`, which now sends the cluster id too, so the collector places the node in its cluster before its first daemon status.

* **Node compliance, checks and collector tags through the api**: the compliance of a node is served by `/api/node/name/{nodename}/compliance`: `POST .../action/check`, `.../action/fix`, `.../action/fixable` and `.../action/auto` run the modules and answer the run, the actions of each module with their exit code and their log lines; `GET .../env`, `.../module`, `.../moduleset`, `.../moduleset/tree`, `.../ruleset` and `.../ruleset/rules` answer the environment of the modules, the modules installed, the modulesets and rulesets available, the modulesets attached with their modules, and the rules exposed to the node; `POST` and `DELETE` on `.../moduleset/attachment` and `.../ruleset/attachment` attach and detach them. `POST /api/node/name/{nodename}/action/checks` runs the checks of the node, pushes them and answers them, with the error of the push if it failed, and `GET /api/node/name/{nodename}/collector/tag/attachment`, `POST` and `DELETE` on `.../collector/tag/name/{tag}/attachment` show, attach and detach the tags of the node. They are root only, as the other endpoints of a node, and a node answers for a peer named. `om node compliance ... --node`, `om node checks --node`, `om node scsi prkey --node` and `om node capabilities scan --node` now run on the nodes named, where they ran on the local node or failed, and the `ox node compliance`, `ox node checks` and `ox node collector tag attach|detach|show` commands, which did nothing, run through these endpoints. A remote run renders as a local one.

    The compliance of an object is served on its instances, by `/api/node/name/{nodename}/instance/path/{namespace}/{kind}/{name}/compliance`: `POST .../action/check`, `.../action/fix`, `.../action/fixable` and `.../action/auto`, `GET .../env` and `.../ruleset/rules`. A fix, an auto run and a run attaching modulesets ask for the admin role of the namespace, a check and a fixable run for the operator role, the env and the rules for the guest role. `POST .../instance/path/{namespace}/{kind}/{name}/action/key/install` installs again the keys of a sec, cfg or usr in the volumes of the node projecting them, for the operator role, and `GET .../instance/path/{namespace}/{kind}/{name}/device` lists the devices of the resources of an instance, for the guest role. `om|ox <path> compliance auto|check|fix|fixable|env|show ruleset --node`, `om|ox <sec|cfg|usr> key install --node`, `om <path> instance device list --node` and `om <path> <group> info --node` now run on the nodes named, where they failed or answered for the local node, and `ox <path> instance device list`, `ox <path> schedule list --node` and `ox <path> <group> info --node` list the instances of the nodes named, each asked of its node.

    The collector attachments of an object, held by the collector rather than by an instance, are served by `/api/object/path/{namespace}/{kind}/{name}`, which the node receiving the request asks the collector for: `GET .../compliance/module`, `.../compliance/moduleset`, `.../compliance/moduleset/tree` and `.../compliance/ruleset` for the guest role, `POST` and `DELETE` on `.../compliance/moduleset/attachment` and `.../compliance/ruleset/attachment` for the admin role, `GET .../collector/tag/attachment` for the guest role, `POST` and `DELETE` on `.../collector/tag/name/{tag}/attachment` for the admin role. `GET /api/cluster/collector/tag` lists the tags of the collector for a cluster-wide guest, and `POST` creates one for a cluster-wide admin. The `ox <path> compliance attach|detach|list|show moduleset`, `ox <path> collector tag attach|detach|show` and `ox node collector tag list|create` commands, which did nothing, run through them.

### Security

* **The creation environment of a lxc container requires the root grant**: `create_environment`, and the deprecated `create_secrets_environment` and `create_configs_environment`, are the environment of `lxc-create` and of its template, run as root on the node, not the one of the container: a name the loader, a shell or an interpreter reads, as `LD_PRELOAD`, `PATH` or `BASH_ENV`, ran code of the namespace as root. The `lxc` type requires the root grant already, and a section root made stayed editable by the namespace administrator, its creation environment included: a write setting one of these keywords is now refused to a user holding no root grant.

* **Joining a layer 2 bridge requires the root grant**: an `ip.netns` resource naming a `l2_bridge` network plugs its container into a segment om neither addresses nor filters, where it speaks from any address and can answer for the dhcp server or the router of the segment. A write giving a resource such a network, or moving one to it, on any node, is refused to a user holding no root grant, where the type of the network is known, as the network of an `ip.host` is judged. A section root made stays the namespace administrator's to edit, its network left alone.

* **The DNS zone dump is filtered by namespace**: `om|ox daemon dns dump` and `GET /api/node/name/{nodename}/daemon/dns/dump`, root's only, now answer a user holding the guest, operator or admin role on a namespace, with the records of the cluster and the ones of the objects of the namespaces it reads. Root and the `inspector` role are given every object's records. The addresses of a namespace are told to the users reading it only, as the status of a `net_rules` rule naming another namespace only counts them.

* **A role reading the secrets alone**: the `secreader` role, granted on a namespace as `secreader:<namespace>`, reads the key values of the sec objects of the namespace, by `GET /api/object/path/{namespace}/sec/{name}/data/key` and `.../data`, and grants nothing else of the api: a reader of secrets, as `ox template` rendering a config file on a load balancer, holds it with a `guest` grant, which reads the cluster data and the cfg keys, rather than the `admin` one, which writes every object of the namespace. Writing a sec key still takes `admin`, and the usr keys `root`. The daemon logs each read of sec key values at the debug level, by any role, with the names of the keys and the user, never the values: `serve the keys password of prod/sec/db to lb1`.

* **A namespace role reads the execs and orchestrations of its objects**: `GET /api/node/name/{nodename}/daemon/exec` and `.../daemon/orchestration`, listed and by id, required the root grant, so an operator who asked an action got its exec or orchestration id and a 403 reading it, and `--wait` on an orchestrated action failed. Root reads them all, and a caller granted a role on a namespace, `guest` included, reads the ones of the objects of that namespace, as it reads their events and their log entries. The ones of the node, of no object, stay root's. A record the caller may not read is left out of the lists, is not waited for, and asked by id is answered 410, as an id not known, which does not tell it exists. The `Exec`, `ExecSuccess` and `ExecFailed` events of the node, of no object, as the actions of the node and of its monitor, reached every user of the event stream with their command line: they are root's, as their records and log entries are.

* **Privilege restrictions for the app and host task commands**: `no_new_privileges` and
    `capability_bounding_set`, on the `app.simple`, `app.forking` and `task.host` resources, are applied
    by om exec to every command of the resource. `no_new_privileges = true` sets the no_new_privs flag:
    neither the process nor its children gain privileges by a setuid, setgid or file capability program.
    `capability_bounding_set` lists the capabilities kept, all others dropped from the bounding and
    inheritable sets, or, prefixed with `~`, the ones dropped, as the `CapabilityBoundingSet` of systemd;
    an unknown capability name is refused by the validation. Both are set on Linux only, and refused
    elsewhere rather than ignored.

    ```
    [app#web]
    type = simple
    start = /usr/bin/myapp --listen :80
    no_new_privileges = true
    capability_bounding_set = CAP_NET_BIND_SERVICE
    ```

* **Systemd sandbox for the app and host task commands**: `systemd_properties`, on the `app.simple`,
    `app.forking` and `task.host` resources, runs the start command, or the run command of a task, in a
    transient systemd service unit with these properties, as `systemd-run -p` takes them: the sandbox of
    the command, as `ProtectSystem=strict ReadWritePaths=/srv/data PrivateTmp=yes`. The unit is named after
    the process group of the resource and placed in it, its command is om exec, which still sets the
    user, the limits and the privilege restrictions, and the environment is given to it in a file only root
    reads. The check, info, stop, quiesce and resume commands run in the namespaces of the unit while it
    runs. The unit is ordered before the om daemon and never stopped by a stop job: the stop of the
    resource ends its processes, so a reboot stops the resource with its object, in order. A property
    systemd does not know, or a node not running systemd, fails the start, never running the command
    unsandboxed, and the properties om sets itself are refused. Properties shared by resources are set in
    a key of the `env` section and referenced.

    ```
    [env]
    sandbox = ProtectSystem=strict ProtectHome=yes PrivateTmp=yes PrivateDevices=yes

    [app#web]
    type = simple
    start = /usr/bin/myapp --listen :8080
    user = myapp
    systemd_properties = {env.sandbox} ReadWritePaths=/srv/myapp/data
    ```

* **Network filter for what a resource runs**: `net_rules`, on the `app.simple`,
    `app.forking`, `task.host`, `container.docker`, `container.podman`, `container.oci`, `container.lxc`, `container.kvm` resources and
    the tasks running these containers, restricts the network traffic of the resource, in both directions,
    to what its rules say, one per line: `allow` or `deny`, then `localhost`, `dns`, `any`, `cluster`, `node <nodename>`,
    `network <name>`, `network <name> node <nodename>`, `object <path> [rid <resource id>]`,
    `namespace <name>` or `address <address or range>`, ipv4 and ipv6. The rules are an ordered list, and
    the first one matching a packet decides of it: an exception is written before the rule it is carved
    out of, as `deny network backend node n3` before `allow network backend`. Every list ends with three
    rules nobody writes, `allow localhost`, `allow dns` then `deny any`: what no rule matches is denied,
    a last `allow any` turning the list into one of what is denied, and a written rule matching the
    loopback addresses or the nameservers wins over the implicit ones, as `deny cluster` takes away the
    nameservers of `cluster.dns` unless `allow dns` is written before it. No rule is no filter. The validation warns, without
    refusing the configuration, of a rule that can never match, a rule written before it matching all it
    names, as one added after a last `allow any`, and of a list with no `allow` rule. A value
    written on one line holds several rules, a verb starting each: `allow network backend allow node n2`
    is two rules, `allow network backend node n2` one. An `object` rule is the addresses
    the resources of the object publish in their status, the instances of all the nodes together, so the
    failover of an address changes nothing, `./svc/db` naming an object of the namespace of this one, and
    a `namespace` rule the addresses of every object of the namespace, `.` being the one of this object.
    `dns` is
    the nameservers what is filtered resolves through, and no other: the ones the `/etc/resolv.conf` of
    the node names for an app or a task running a command on the node, a local stub as `127.0.0.53`
    opening none of the servers it forwards to, and the ones om writes in the `/etc/resolv.conf` of a
    container, from the `dns` of its networks, else `cluster.dns`, then its `dns` keyword, or the ones of
    the node for a container om writes no resolver for. The cgroup filter has no ports: an address dedicated to
    the dns, named in the `dns` keyword of a network, is all a filtered container of that network reaches
    for its lookups, where the nameservers of `cluster.dns` are node addresses, opened on every port.
    The rules are resolved at the start of the
    resource to the `IPAddressAllow` and `IPAddressDeny` of the systemd slice of its process group, which
    the kernel enforces on the cgroup, whatever the network namespace: systemd knowing no order, it is
    given the two lists letting through exactly what the ordered rules do, each `allow` rule less what
    the `deny` rules before it name. The daemon then keeps the filter of
    the running resource current, without a restart: it resolves the rules again when an object or a
    namespace they name changes address, starts, stops or is deleted, and when the nodes or the networks
    of the cluster change, sets the slice when the filter differs, and sets the filters again when it
    starts. The filter fails closed: an address of an `allow` rule is taken away when the status of its object says
    it is gone, and kept while that status is not known, as while the daemon of its node restarts; an
    address of a `deny` rule stays denied until its object is deleted; either is forgotten when another object
    publishes the address. An address kept is kept by the rule that resolved to it, at its place in the
    list and on its ports. The delete of an object, its tombstone, takes its addresses away at once, a
    node of the object away or not, and none of the object created again under its path, or restored, since. With the daemon down, a resource starts with its `object` and `namespace`
    rules resolving to nothing, until the daemon is back. A change of the rules themselves, of `net_rules`,
    their order included, is applied by the daemon to the resource as it runs, on its node, within seconds and
    without a restart: rules tightened, loosened or removed, and the ones changed while the daemon was
    down as it starts, the rules being compared, in their order, and not the text of the keyword: the same rules laid
    out another way, on one line or several, set no filter again. It is the one configuration change the daemon applies with no action asked, a
    filter being a security setting. Rules the validation refuses keep the filter in force, with a
    warning. Rules given to a resource running with none are set under a container, and under an app
    started with `systemd_properties`, in a unit of the slice; the command of an app started with
    neither runs in no unit, and its rules apply at its next start, its status warning until then. The
    addresses of the objects are served by `GET /api/network/address`, each object with its id and the
    version of its configuration, and each address with the ones of the object publishing it, which a
    start records with the addresses, to the root and inspector grants. The start command of an app, or the
    run command of a task, runs in a transient systemd service unit of the slice, as with
    `systemd_properties`, and om exec refuses to run it if the filter is not attached. A container is
    filtered in the scope its engine makes with the systemd cgroup driver, and verified once started. A
    resource refuses to start, rather than run unfiltered, on a node without systemd, the unified cgroup
    hierarchy or a kernel attaching BPF programs to the cgroups (the `node.x.net_filter` capability), with
    an engine using the cgroupfs driver, for a rootless container, and for a container whose `run_args`
    hold a `--restart` option, which is a configuration error with `net_rules`: om passes
    no restart policy and restarts the containers itself, the filter set first, where the engine would
    restart one unfiltered. A `--cgroup-parent` or a `--cgroups` option in `run_args` is refused with it
    as well: read after the placement of om, it would have the engine place the container out of the slice
    the filter is set on. The status of the resource down says why its start is refused, the warning ending
    with `a start is refused`, a kvm guest not running being undef with the reason, as on a node not kvm
    capable. The status of the resource running shows
    the filter in force, what each rule resolves to in the order of the rules, the implicit ones included, the addresses of the rules naming another namespace counted and not listed, and
    warns when it is not the one applied, and of the rules the daemon does not apply to what runs: refused,
    given to a command in no unit, or not applied yet. A rule naming a
    network, a node, an object, a resource or a namespace the cluster does not have is a warning of the
    validation, naming the object as resolved, and resolves to nothing. Not filtered: the other commands of an app, `om <path> exec`, the
    vbox containers, a kvm container with no `network`, what no socket of the processes filtered sends or
    receives, as the reply of the kernel to a ping or what a container forwards, and the clients of a port a docker container publishes through its userland proxy,
    which the container sees as the gateway of its bridge. An `address from <datastore> key <key>` rule
    is the addresses and ranges a key of a cfg or a sec holds, one per line, the empty lines and the ones
    starting with `#` skipped: the datastore is one of the namespace of the object, `./cfg/acl`, or one
    of another namespace sharing its keys with it, `infra/cfg/acl` with `share = <namespace>` or
    `share = *`, as the keys a resource installs are read. A rule naming a datastore of another namespace
    that does not share its keys is an error of the validation and resolves to nothing, in an `allow` rule
    and in a `deny` rule alike. The key is read at the start of the resource, and the
    daemon resolves the rules again when the configuration of the datastore changes on its node, as when
    a key is added, changed or removed, and sets the filter under the running resource: a `share` that
    stops naming the namespace of the object takes the addresses of the datastore out of the running
    filters, the daemon warning of it. The addresses of a shared cfg are shown by the status, as the ones
    of a cfg of the namespace. A datastore or a
    key that does not exist resolves to nothing, and a line that is no address is left out, both warned
    of by the validation and the start. The addresses read from a sec are in the filter and not in the
    status of the resource, which counts them, as the ones of another namespace. A `container.kvm` resource takes the keyword too, for the
    guests on om networks, the ones of its `network` keyword: its filter is a nftables table
    of the `netdev` family by interface om makes, `osvc_netwarden_<interface>`, holding a pair of sets by
    rule and two chains reading them in the order of the rules, a line by rule, on the ingress
    hook for what the guest sends and on the egress hook for what is sent to it, loaded before the
    interface is plugged and after the rules of `network_filter`. The daemon keeps it current as the
    filter of a slice, under the running guest and in one nft transaction: the addresses moving replace
    the elements of the sets, and a change of the list of rules replaces the table. The status warns
    when the sets are not the ones applied. It needs `nft` and Linux
    5.16 or later, for the egress hook: a guest with rules refuses to start where one is missing, or with
    no `network`. Arp, the ipv6 neighbour discovery, the dhcp exchange of the guest and the icmp errors
    sent to it pass whatever the rules, and any other frame that is neither ipv4 nor ipv6 is dropped.
    `dns` is there the nameservers of the networks of the guest. On a kvm container, any rule may end
    with `port <port>[-<last>] proto tcp|udp`: the port is the one of what the rule names, matched as
    the destination of what the guest sends and the source of what it receives, with no connection
    followed, the first rule matching deciding there too, a rule on a port matching the packets of that
    port alone. The cgroup filter of the other resources knows no port:
    a rule with one is refused there, by the validation and at the start. The administrator of a namespace sets the keyword, also on the resources whose
    other keywords need the root grant, as an app or a task of the host type, and names in it the
    objects of its namespace and the namespace itself, `./svc/db`, `.`, or a path spelling the namespace.
    A rule naming an object of another namespace, or another namespace, allowing or denying, requires the guest, operator or
    admin grant on that namespace, or the root grant, judged as the rule resolves, references expanded,
    and on what a write adds, a rule moved in the list adding nothing: the rules root wrote stay when the administrator of the namespace edits
    the others. A filter only narrows what the resource reaches: the namespace named keeps its say on
    what reaches its objects with filters of its own. A reference that does not evaluate requires the
    root grant. The keyword is among the ones the administrator of a namespace sets on a kvm
    container, whose other keywords stay weighed one by one, `network_filter` being root's. A rule
    reading its addresses from a datastore of another namespace requires the datastore to share its
    keys with the namespace of the object, and no grant on the namespace of the datastore then, its
    `share` keyword being the consent of who administers it: one not shared is refused whatever is held
    on that namespace, a role on a namespace being no grant to read the keys of its sec, and the
    validation refuses it for root too. A datastore named by a reference that does not evaluate requires
    the root grant. A `container.lxc` resource takes the keyword too, with the cgroup filter and its
    limits, no port: om now starts every lxc container in a transient systemd scope of the slice of its
    process group, `<slice>-lxc.scope`, ordered before the om daemon, lxc making its groups under the one
    of the scope, on the nodes running systemd on the unified cgroup hierarchy, with rules or not, so rules
    given to a running container apply at once. The groups of a lxc container move from
    `<slice>/lxc.payload.<name>` to `<slice>/<slice>-lxc.scope/lxc.payload.<name>` at its next start. A
    container started before the upgrade, in no scope, is given rules at its next start, its status
    warning until then. `dns` is there the nameservers of the node. The filter is no confinement of the
    root of a container who may configure its network, as the one of a lxc container, or of a docker or
    podman container given `NET_ADMIN`.

    ```
    [app#web]
    type = simple
    start = /usr/bin/myapp --listen :8080
    net_rules =
        deny address 192.168.10.5
        allow node n2
        allow network backend
        allow object ./svc/db
        allow address 192.168.10.0/24
    ```

    A service on the `lan` network reaching the objects of its namespace, the nameservers and the world,
    and nothing else of the cluster:

    ```
    net_rules =
        allow namespace .
        allow dns
        deny cluster
        deny network lan
        allow any
    ```

* **SSRF protection for HTTP fetches**:

    The urls a node fetches from a configuration, as the sources of the keys
    and the images of the virtual machines, are held to two ordered lists of
    rules, the first rule matching deciding:

    * `node.source_rules` judges the url a configuration names, once: which
      content the node trusts. By default, only what the opensvc organization
      publishes is allowed, `https://raw.githubusercontent.com/opensvc/*` and
      `https://github.com/opensvc/*/releases/*`.
    * `node.endpoint_rules` judges the address of every connection: where the
      node connects. By default, the loopback, RFC 1918, link-local, shared
      (RFC 6598), TEST-NET, IPv6 ULA and multicast ranges are refused, and any
      other address allowed. A rule may be for some uses only, `for fetch`,
      the downloads, and `for sftp`, `s3`, `iscsi`, `nvmet`, `ceph`,
      `registry`, which the endpoints of the stores, arrays and registries a
      namespace administrator declares are to be held to.

    The rules written are read before the default ones, so they open what
    the defaults refuse, refuse what they allow, and give a hole to what they
    open:

    ```
    [node]
    source_rules =
        allow url https://cloud-images.ubuntu.com/*
    endpoint_rules =
        deny address 10.0.5.10
        allow address 10.0.5.0/24 for fetch
    ```

    A download follows a redirect, at most 5 times and never from https to
    http, and a request carrying data, as the calls of an array api, never.
    The url of a redirect target is not held to the source rules, its
    address is held to the endpoint rules, checked and the connection pinned
    to it: a release download is so trusted by its url,
    `https://github.com/<owner>/<repo>/releases/*`, wherever its storage
    redirects to. A source rule qualified `noredirect`, `allow url
    https://mirror.example.com/* noredirect`, follows no redirect. The api
    of an array of the cluster configuration is root's to name, and is held
    to no rule: its client follows a redirect of a download only, as every
    client. The url a command is given, `om|ox <path> create --config
    <url>` and `om|ox <path> key add|change --from <url>`, is fetched by the
    command itself, with no SSRF policy: whoever runs it could fetch it with
    curl and pass it on the standard input.

    The endpoints a namespace chooses, the server of a registry and the url of
    a store of a namespace, are held to rules ending in another list, which
    refuses the loopback, unspecified, link-local and multicast addresses, the
    cluster nodes and the objects of the other namespaces, and allows the
    objects of the namespace, of the namespaces its `share` names, and any
    address the cluster does not know of, a server of another site or cluster
    in a private range included. The endpoint rules name these addresses with
    the live nouns `cluster`, `namespace <namespace>|.`, `share` and
    `objects`, resolved at each check from the addresses the daemon knows, so
    an object moving is followed. They are resolved only when a check reaches
    a rule naming them, and each resolution is kept on the node: while the
    daemon does not answer, a rule deciding first needs nothing of it, and the
    others use the addresses known from before, a warning saying their age,
    so the syncs and the pulls of a namespace go on. With nothing known from
    before, they refuse. Root confines a namespace with the
    `endpoint_rules` of its configuration, read before `node.endpoint_rules`:
    `allow address 10.20.0.0/24 for sftp deny any`. The registries and the
    stores of the system namespace, root's, are held to no rule.

    `om node config migrate` and `om cluster config migrate` write
    `node.allowed_urls` as source rules and `node.allowed_cidrs` as endpoint
    rules for fetch. The `OSVC_SSRF_ALLOWED_URL`, `OSVC_SSRF_BLOCKED_URL`,
    `OSVC_SSRF_ALLOWED_CIDR`, `OSVC_SSRF_BLOCKED_CIDR` and
    `OSVC_SSRF_ENABLE_REDIRECTS` variables are no longer read: write their
    values as rules, `noredirect` on the source rules for the redirects
    refused.

* **Cluster certificate authority lifecycle**:

    The cluster ca, `system/sec/ca`, is created valid 10 years. The daemon
    speaker renews its certificate with the same key a fifth of its validity
    before it expires, a year at most, and issues `system/sec/cert` again
    from it: the certificates it signed stay valid. Every node installs the
    cluster authorities again when one of them changes, with no restart. A
    node warns when the certificate of `system/sec/cert` expires within 14
    days, or the one of `system/sec/ca` within 90.

    `om cluster ca rotate` replaces the key of the cluster ca, waiting at
    each step for every node, so no node refuses another meanwhile. The
    former ca stays trusted, through the cluster `ca` keyword, until the
    certificates it signed are renewed.

    `system/sec/cert` names the cluster nodes, which the peers verify: a
    write setting its `alt_names` to a value naming neither `{clusternodes}`
    nor every node is refused, and the other names of the cluster, as the
    one of its virtual address, are the ones of a sec of
    `listener.tls_secs`, presented to the clients asking them. The speaker
    renews the certificates those secs generate, self-signed or signed by a
    ca of their own namespace, as it does `system/sec/cert`; the ones a ca
    of another namespace signs, and the acme ones, stay renewed by
    `om <sec> certificate renew`, which asks for an admin of the namespace
    of the ca.

    The listener certificate of a v2 cluster, `system/sec/cert-<cluster>`,
    is kept as it is: its `alt_names` are the names its clients asked, not
    the nodes. A node of v3 makes `system/sec/cert` for the nodes, and
    `om cluster config migrate` lists the v2 sec in `listener.tls_secs`, its
    `ca` set to `system/sec/ca`, so its names get their certificate again,
    the speaker issuing it for them. Earlier v3 releases renamed it
    `system/sec/cert`, whose renewed certificate then named the virtual
    address alone, and the nodes refused each other.

* **User socket**:

    The local accounts of the members of the `listener.ux_owner_group`
    group, `opensvc` by default, reach the api through
    `/run/opensvc-ux/http.sock` with no credential, the daemon reading who
    they are from the connection: they get the grants of the
    `[uxgroup#<group>]` sections naming their groups, and of the `usr`
    object whose `uxuser` names their login or uid. `ox` uses it when run
    by a user other than root with no context. A sidecar container the
    socket is bind mounted into gets the `uxgrant` of its resource, told by
    its cgroup. Root is not root on this socket. Prefer it to `sudo om`
    rules, which are root grants whatever arguments they allow.

* **Node to node authentication**:

    A node calls the api of its peers with a token it signs with the key
    of the cluster ca, valid 5 seconds, instead of the cluster secret. The
    token is signed once the connection to the peer is up, after the tcp
    connect and the tls handshake, so a peer slow to reach, as when its
    network comes back, does not receive a token already expired.

    The 401 answers of the api carry a `WWW-Authenticate: Bearer`
    challenge, as RFC 6750 describes it, with `error="invalid_token"` for a
    bearer token refused, and an `error_description` saying when the token
    is expired.

### Network & Storage

* **The daemon is the primary of the cluster zones for the nameserver of its node**: it answers the SOA queries and the zone transfers, AXFR, an IXFR answered with the whole zone, of the cluster zone and of the reverse zones of the cluster networks on `listener.dns_addr` and `listener.dns_port`, `127.0.0.1` and `335` by default, in a cluster whose `cluster.dns` names a nameserver, no port bound otherwise nor with `listener.dns_port` negative, the reason in the `primary_error` of the dns subsystem status, leaving the port 53 to the nameserver of the node, to root and to the user of the new `listener.dns_uid` alone, `64953` by default, which the daemon asks the kernel by sock_diag, the socket tables read where it can not, and the new `{dnsuid}` reference gives the templates, as `{dnsaddr}`, `{dnsport}` and `{dnsnotifyport}` give `listener.dns_addr`, `listener.dns_port` and `listener.dns_notify_port`, refuses any other query, and answers nothing to any other user and any client not on the node, a tcp connection closed as it is accepted, a udp datagram dropped as it is read, before it is parsed, a udp client refused remembered a second, so a user flooding the port costs the daemon little; it handles 32 queries and holds 32 connections at once, drops the queries past them, and a transfer aborted by its client ends at once, and notifies the nameserver, on the addresses of `cluster.dns` the node holds and `listener.dns_notify_port`, at each change of a zone: the Unbound of the DNS template v4 keeps answering from its copy while the daemon is down. The serial of a zone never goes back, its values reserved on disk by blocks and never behind the time in seconds, compared as RFC 1982 says, and the daemon asks the nameserver of its node the serial of each zone each time it binds its port, giving every zone a serial past the one it holds: a nameserver keeps a copy of a serial higher than the primary answers as up to date, so a file of the serials lost, or a zone another program served on the port while the daemon was down, left it stale. The zones are served once complete, every query refused until then: once the objects of the configuration files of the node are all discovered, every instance of the node posted its status since the daemon started, and every peer published as much, or was given `node.rejoin_grace_period`, which the new `refreshed_at` and `completed_at` of the dns subsystem status say. A port the daemon can not bind fails nothing: the daemon goes on, the error in the `primary_error` of the status, and binds it again every 10s. A port any user of the node may bind, `net.ipv4.ip_unprivileged_port_start` at or below it, is said in `primary_error` too, as the daemon serves the zones: whoever binds the port while the daemon is down serves the nameserver of the node, which the root grant alone allows otherwise.

* **`wait_dns` waits for the address on the nameserver of the node, and containers ask it first**: an ip resource with `wait_dns` posts the instance status, for the daemons to publish its record, then queries each nameserver for the address itself, A or AAAA, the name absolute: it used to end the wait on any lookup error, an NXDOMAIN included, and could not see a record the start had not posted yet. A nameserver answering without the address is waited for, one not answering left aside, as a resolver does. The nameservers the node runs, the addresses of `cluster.dns` an interface of the host holds, come first in the `resolv.conf` of the containers, within the ones a resolver reads however many `cluster.dns` lists: once they answer the address, the peers get 5s to answer it too, and a peer still without it, as one whose daemon is down, is warned about rather than failing the start. With no nameserver on the node, every nameserver answering is to answer the address, as before.

* **The names of an instance outlive a restart of the daemon of its node**: the cluster nameservers keep publishing the records of an instance whose status leaves the cluster data while its node is away, its daemon stopping in maintenance, restarting or upgrading, as the apps and containers of the instance go on running: they used to drop them a second after `om daemon stop`. The records end when the node reports the instance again, when the cluster forgets the node, once all its heartbeats are stale, and past `node.maintenance_grace_period` more for a node in maintenance, the cluster then holding its instances lost, when another node serves the failover object, when another object takes one of their addresses, when the node, back, no longer holds the object, deletes it, or has not reported it within `node.rejoin_grace_period`, or when it leaves the cluster. They outlive a restart of the daemon of a peer too: each daemon saves the records it publishes in `<var>/dns/records.json`, and a daemon starting publishes those of the instances of its peers until their nodes report them, or, for a node not heard from since it started, past the longest timeout of its receiving heartbeats and `node.maintenance_grace_period`, as a running daemon forgets a peer down. Its zones are complete past `node.rejoin_grace_period` only when the file held the instances of the peers it has not heard from, else past that delay too, so a daemon restarting while a peer is down does not drop the names of the running containers of the peer. A file older than `cluster.dns_expire` is not read.

* **The cluster zone can be a domain of the site**: `cluster.dns_zone`, as `prod1.dc1.example.com`, is the apex under which the cluster nameservers publish the objects, the names on the nodes, the nameservers and the SOA, the containers search, and the ip resources wait for with `wait_dns`; the cluster name when unset, as before. A zone under a domain the site owns lets its nameservers delegate or forward it to the cluster nameservers. The `{dnszone}` reference gives it to a template, while `{fqdn}` and `{domain}` keep the cluster name: they name paths and devices, as loop images and crypt devices, which a change of zone must not rename. An fqdn of a multi-label zone parses, and a malformed one is refused instead of being read wrong.

* **The SOA of the cluster zones fits secondaries and holds a negative answer 5s**: it names the first nameserver, `ns1.<clustername>.`, and the mailbox `cluster.dns_contact` says, the hostmaster of the zone by default, instead of `dns.<clustername>.` and the malformed `contact\@opensvc.com.`. It asks a refresh of 60s and a retry of 5s, expires after `cluster.dns_expire`, 1h by default, instead of 5 days, and its negative TTL is 5s, instead of the 60s its own TTL allowed: a name looked up before its record existed, as an object started after a client asked, resolves 5s later. The SRV records of the `expose` keyword weigh 10 for every instance, instead of the score of its node as last sampled, so that the records of an instance are the same on every node.

* **Networks are objects of the system namespace, shared with the namespaces**: a network is a `network#<name>` section of the cluster configuration, or a network object `system/network/<name>`, its keywords, the ones of a section, in the DEFAULT section, `om system/network/backend config edit`. Root alone writes a network object, which lives in the system namespace alone, and its `share` keyword names the namespaces whose objects may join it, by the `network` keyword of an ip, a drbd disk or a container.kvm resource, or `*` for all of them: by default, a network object is the system namespace's. A network of the cluster configuration stays every namespace's. A write naming a network object that does not share with the namespace of the object is refused, the network evaluated on every node of the object, and an address drawn from it reads the share again. A network object replaces a section of the same name, the networks keeping the order of the sections of the cluster configuration, then the other objects by name; the subnets distributed to the nodes are committed into the network object. The nodes set up a network again when its object changes, and a network object used by an object leaving its unprovision to the sysadmin is kept from a purge. `om cluster config migrate --networks` makes the `system/network/<name>` object of each `network#<name>` section, `share = *` added, and deletes the section; without `--networks`, it lists the sections it keeps. It waits for every node to say the configuration level 2 in the `config_compat` of its `agent`, the agent knowing the network kind.

* **A namespace owns its ceph cluster, as a ceph array and rados pools of its own**: an array or a pool object may be an object of a namespace other than system when its driver says its arrays or pools are namespaced, a property of the code and not a capability the nodes probe: the new `ceph` array and the `rados` pool alone for now, the other types staying root's, in `system/`. A ceph array, `ns1/array/ceph1`, says `mon_host`, `client_id` and `keyring`, a key of the array `from . key keyring`; om resolves the monitors, holds an array of a namespace to the endpoint rules `for ceph`, and hands the addresses, the client and the keyring to `rbd` and `ceph` with `--conf /dev/null`, the configuration of the node saying nothing. The osds are reached at the addresses the monitors give, which om does not see. A rados pool takes an `array`, `./array/<name>` or `system/array/<name>` whose `share` admits the namespace, and writes it in the `array` keyword of the rados disks of its volumes; a rados pool of a namespace needs one. Pool and array objects take a `share` keyword: a volume of a namespace takes a pool of its namespace first, then a pool of the system namespace whose share admits it, or a `pool#<name>` section, which serves every namespace; `om cluster config migrate --pools` writes `share = *`. A pool of a namespace is named by its path, `pool = ./pool/fast`, also in the claims. The filesystems of a pool of a namespace are mounted `nosuid,nodev`, and its `mkfs_opt` and `mnt_opt` are root's. The administrator of the namespace writes the type, `share`, `nodes` and the ceph keywords of its arrays and pools; the arrays and the pools of the system namespace, and the keys of its arrays, are root's. A disk on a ceph array is not mapped on the destination of a live move before it, the command over ssh reaching the cluster of the node.

* **The key commands act on the registries, the stores and the arrays**: `om` and `ox` `key add`, `change`, `remove` and `rename`, and `ox` `key list` and `decode`, skipped the registry and store objects, a selector naming one doing nothing; they act on every object holding keys.

* **Switches are objects of the system namespace**: a SAN switch is a `switch#<name>` section of the node or cluster configuration, or a switch object `system/switch/<name>`, its keywords, the ones of a section, in the DEFAULT section, which root alone writes. A switch object replaces a section of the same name, and holds the keys its `password` and `key` keywords name `from . key <key>`, encrypted as the keys of a sec: the brocade `key` also takes a key reference, where it took the path of a file of the node alone, so the push logs in from any node of the object.

    `om switch list`, `om switch [-s <name>] push` and the commands of the objects, the key commands included, in `om`, the listing printing the `SwitchList` the api answers in the machine formats, and the push a `SwitchPushList`, a row per switch, as `om node push switch` does; the listing and the object commands in `ox`, from a new `GET /api/switch`. `om node push switch` is deprecated by `om switch push`, hidden and kept. The push of a switch object is its job, on its `schedule` keyword, which one node runs: the first of its `nodes` that is up and reaches the collector, as for an array object. The push of a section, which each node reading it ran with `om node push switch`, runs `om switch -s <name> push`.

    `om cluster config migrate --switches` makes the objects of the sections of the cluster configuration and deletes them. `om node config migrate --switches` makes the ones of the sections of a node configuration, with `nodes = <node>`, or adds the node to the nodes of the object of that name another node's section made with the same keywords, a section saying other keywords being kept. Both wait for every node to say the configuration level 3, the agent knowing the switch kind.

* **Arrays and pools are objects of the system namespace**: an array is an `array#<name>` section of the cluster configuration, or an array object `system/array/<name>`, and a pool a `pool#<name>` section or a pool object `system/pool/<name>`, their keywords, the ones of a section, in the DEFAULT section, `om system/pool/fast config edit`. An array object holds the keys its keywords name `from . key <key>`, encrypted as the keys of a sec, `om system/array/san1 key add --name password --value ...`; a pool object holds no key. Root alone writes them, and but for a ceph array and its rados pools, see below, they live in the system namespace alone: the nodes set up the disks of a pool and of its array as root. An object replaces a section of the same name, the arrays and the pools keeping the order of the sections of the cluster configuration, then the other objects by name; a pool object named `shm` or `default` replaces the implicit pool. A name alone names the object, or else the section: the `array` keyword of a pool or of an hp3par disk, the `-a` of `om array` and `om node array`, and the `pool` keyword of a volume, which also takes the path `system/pool/<name>`, counted as the same pool by the claims. `om array list` shows the path of an array object. An array the `name` keyword names, as v2 named them, is found among the objects too: the collector queues its array actions as `array add disk -a <name>`, naming a symmetrix by its serial and a pure or an xtremio array by the name it answers to on its api, which a section migrated to an object keeps as its `name` keyword; two arrays of that name are refused. A pool object a vol takes its storage from is one of the uses of the vol. So is the array object a disk names, as the ceph array a vol of a rados pool maps its image with, one of another namespace only when its share admits the namespace of the vol: its purge or its delete is refused while a vol with unprovision=false uses it, unless forced with `--force`, the vol then failing to map its disk until the array is made again. `om cluster config migrate --arrays` and `--pools` make the objects of the sections and delete them, the keywords naming a key of a sec kept as written; without the flags, it lists the sections it keeps. They wait for every node to say the configuration level 2, the agent knowing the network, array and pool kinds.

* **Modern firewall management**: Configuration now uses nftables exclusively, with better support for large subnets including IPv6 via the new `mask_per_node` keyword.

* **Improved mount monitoring**: New daemon manager (`mntmon`) for monitoring mount events and refreshing instance status when mounts change.

* **Network event handling**: New daemon network monitor (`netmon`) relays netlink events to pubsub, enabling faster response to network changes.

* **Floating addresses from a cluster network**: The new `lan` network type is a range of a segment the nodes share, whose addresses om hands out to the cluster rather than to a node. An `ip.host` resource naming such a network and no address draws one, the same on every node: a failover service takes it along to the node it moves to, and the address other resources hold anywhere in the cluster is never drawn twice.

* **The event kinds documented**: `om|ox daemon events doc` lists the event kinds of the daemon, each with a summary, and `daemon events doc <NAME> ...` says for each named when it is published, by what, and what it means, with the keys of its data and their types, as an event of the stream carries them.

* **What the network setup made on each node**: each node records what the last setup of each network made on it: its device, the host device of a `lan`, the part of the network the node hands out, the ports a `l2_bridge` enslaved, how it reaches each other node, by a named tunnel of its mode, a route or a vxlan, from which address to which, and what failed, the failure of one peer no longer stopping the setup of the others. The nodes publish it in the cluster data, with the `NodeNetworkStatusUpdated` and `NodeNetworkStatusDeleted` events, and `GET /api/network/node` serves it, for the root and the new `inspector` grants. The cluster status and the events leave it out for the other roles: a guest reads the objects, not the addresses the nodes reach each other at. `om|ox network node list` lists a row per network and node, and `om|ox network peer list` a row per network, node and peer, a `NetworkPeerList` in the machine formats: each node says its own side, as a tunnel `auto` decides on what the node alone knows.

* **The `inspector` role**: reads how the networks are set up on the nodes, and nothing else of the api: `GET /api/network`, `GET /api/network/ip` and `GET /api/network/node`, root only until now. Pair it with `guest` to read the objects too, with the network setup status in the cluster status and the events, as the web app needs.

    ```
    om system/usr/netops create --kw grant="inspector guest"
    ```

* **The node data events filtered for the guests**: the `NodeDataUpdated` events of the event stream carry the instances of the node, and gave a guest of a namespace the configuration, status and monitor of the instances of every namespace. A subscriber now gets the instances of its namespaces only, as the cluster status does, unless it holds a role on every namespace, and the network setup status of the node only with the `root` or `inspector` grant.

* **Layer 2 bridges**: The new `l2_bridge` network type is a bridge with no address on every node, which om neither addresses nor routes, for the guests and containers of the nodes to share a segment a gateway guest serves. Alone on its node, or meshed with the bridges of the other nodes, two ways the keywords of the `mesh` group choose: `ports` enslaves the devices of each node on a lan the nodes share, or with `vlan` the vlan interfaces om creates on them; `vxlan_vni` enslaves a vxlan device sending to every other node, which needs no multicast of their network, its udp port received from the nodes only. The bridge options are keywords: `mtu`, `stp`, `hairpin`, `mcast_snooping`, `ageing_time` and `mac`. A bridge om creates gets a stable address derived from the names of the network and of the node, and no ipv6 link local address. A port holding an address, or enslaved elsewhere, is refused; a port missing is enslaved once its link comes up. The teardown releases and deletes only what om enslaved or created, and deletes a bridge it created once no device it did not enslave, as the tap of a guest, is left on it. An existing bridge named in `dev` is adopted as it is.

* **Containers on a layer 2 bridge**: an `ip.netns` resource naming a `l2_bridge` network joins its segment: a veth pair, one end up in the network namespace of the container, the other a port of the bridge of the network, which says the `dev` and the `bridge` mode. With no `name`, it stops there: the interface holds no address, for the container to ask one of a dhcp server of the segment, and om sets no route, sends no announce and serves no DNS record; the status is up when the interface is in the namespace and its peer a port of the bridge, and says the bridge missing when the network is not set up on the node; `expose` and `gateway`, which need an address, are refused. With a `name` and a `netmask`, the interface holds that static address, and no route but the default route through the `gateway` the configuration names, the network knowing no router. The node has no address on the segment: the ping a start is aborted by, sent from the node, is replaced by an arp probe of the segment from the namespace, the end of the pair on the node has ipv6 disabled, and `publish` is refused. The interface gets a stable, locally administered hardware address derived from the ids of the object and of the resource, the same at every start and on every node, one per instance of a flex object, unless `macaddr` sets one. The validation no longer asks the `dev` of an `ip.netns` naming an address and a network, nor warns of the two being set. The strategies of the keyword groups the api serves carry `requiresUnless`, the keywords standing for the required ones, here `network` for `dev`, which the webapp designer honours.

* **New install keyword**: For fs and volume resources, the new `install` keyword enables deployment of complex file trees on start, with support for sec keys, cfg keys, local files or remote URIs, file/directory nesting, and user/group/permission setup. A file it installs takes the mode its line sets, else the `perm` keyword of the resource, else `0600` for a sec key and `0644` for a cfg key, as the `secrets` and `configs` keywords read `perm`. A `template` line renders its key on each node at each install, with the `[env]` section as data and functions reading the node's references, other datastore keys and network peers, the networks and their peers named as the api names them, in snake case (`{{range tunnels}}{{.nodename}} {{.remote}}{{end}}`), and a change of a key it read installs the file again, as a change of the template does. A host task's new `container` keyword runs its command in a container resource, whatever its runtime, so a container reads again the files an install changed.

* **Namespace claims on cluster resources**: A namespace can be capped on what it takes of a resource its peers share, declared in its configuration as a `claim` section:

    ```
    [claim#1]
    type = pool
    name = tank
    limit = 250m

    [claim#2]
    type = network
    name = backend2
    limit = 10
    ```

    A pool claim counts the size each volume of the namespace was created or resized with, and an allocation or a resize taking the namespace over its limit is refused. A network claim counts the addresses the namespace holds cluster-wide, and an allocation taking it over its limit is refused, while an address already held is never re-claimed, so an object at the limit still restarts.

    A namespace declaring no claim on a resource is not capped on it, and the limit is read from the namespace configuration on the node doing the allocation, so the common case asks nothing of the daemon.

* **Thin logical volumes**: A `disk.lv` resource naming a `thin_pool` of its volume group is provisioned as a thin volume of that pool, its `size` being the size it is seen with. A thin volume is snapshotted in its pool, with no size of its own, so a `sync.store` resource copies a filesystem on it from a snapshot taken under the quiesce. The resource warns when the data or the metadata of its pool is 80% used, a full pool failing the writes of all its volumes. A `vg` pool naming a `thin_pool` makes its volumes thin volumes of it, has the `snap` capability, and reports the usage of the thin pool. The thin pool is made by the sysadmin, as the volume group is:

    ```
    lvcreate --type thin-pool -L 100g -n pool1 data

    [pool#thin]
    type = vg
    name = data
    thin_pool = pool1
    ```

* **Share pool**: The `share` pool of v2 is ported: the volumes are directories of a `path` every node mounts from the same server, as a nfs export, `<path>/<name>` for a volume shared by the nodes and `<path>/<name>.<nodename>` for the others, and loop files there for the block volumes. It has every access mode, `rox` and `rwx` included, and the `shared` capability. It bounds no volume, so it has no `quota` capability, and a namespace claiming it is refused the volumes it asks of it, as of any pool not bounding them. The type was offered, and its keyword documented, with no driver: a `pool#<name>.type = share` section was ignored.

* **Plakar store**: A `store#<name>` section of `type = plakar` keeps the runs of the `sync.store` resources in a Kloset store, deduplicated, compressed and encrypted, driven through the plakar binary of the node, which the capabilities scan finds in the `PATH`:

    ```
    [store#lab]
    type = plakar
    url = /srv/plakar
    passphrase = from system/sec/backup key passphrase
    ```

    The `url` is an absolute path or the `fs://` url of one, a directory of the node, or the `<scheme>://` url of a location plakar reaches by itself: a plakar server, `http://` or `https://`, with plakar alone, the plakar package of the scheme, installed by the operator with `plakar pkg add` as root, for the others: the stores use the data directory plakar installs the packages in for root. A relative path is refused. A directory is the same for every node, on storage none of them holds, as an nfs mount: the runs kept on the disk of one node are lost with it, and the node taking an object over finds none of them. The stats of a store tell the space the runs of a directory take and the space left in its filesystem, measured without plakar. A `plakar` store declared in a sec is never a directory of the node. A namespace administrator declares one at a `sftp://` or `s3://` url, the locations reached with the credentials of the store only, its passphrase and its credentials written `from . key <key>`, keys of the sec declaring the store: another scheme, `https://` included, or a key of another datastore, requires the root grant, a secret written in the section being refused by the driver whoever writes it. The key being read as the object using the store, a reference to another datastore would have a store shared with other namespaces read their keys for them. The same holds for the `ssh_private_key` of a `tar` store.

    A `sftp://`, `s3://` or `https://` store never reaches its location with what the node holds for root, its credentials being keys of a sec, read as the object using the store as the passphrase is:

    ```
    [store#offsite]
    type = plakar
    url = sftp://backup@backup.example.com/data/plakar
    passphrase = from system/sec/backup key passphrase
    ssh_private_key = from system/sec/backup key ssh_private_key
    host_key = ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBc1nVQ6Ck8M6zKQ1dHoRcgYzBH9Cf2rBG7aJ1LGq2xp
    ```

    The plakar of the node is of the 1.1 releases, from 1.1.8, `>= 1.1.8` and `< 1.2.0`, the release candidates of a later 1.1 release included: the driver reads what plakar prints for people, as its listings, recorded with 1.1.8, and 1.2 changes its command line and the tags of a listing. The driver reads the version in the `plakar version` it runs before its first call, and refuses another release, older or newer, or a version it cannot read, with the version found and the ones supported, `unsupported plakar version v1.2.0: the driver supports plakar >= 1.1.8 and < 1.2.0`, before the store is called, where a listing not read failed later with `unexpected line`.

    A `sftp://` store requires `ssh_private_key` and `host_key`, as a `tar` store does, `host_key` being a value or `from <datastore> key <key>`. The sftp package of plakar runs the ssh of the node: the driver has it run with the key and the known hosts of the store only, files of its private directory, with no configuration file, no agent, no other identity and no other known hosts, so the keys, the agent, the `~/.ssh/config` and the known hosts of root are neither used nor trusted, and a server presenting another key is refused. A `s3://` store requires `access_key` and `secret_key`, the package otherwise asking the credentials of the node, as the role of its instance. Its `region`, a value of the section a namespace administrator may set, is the one its requests are signed for, the `region` option of the s3 package: unset, the package finds one by itself, the one the server tells for the bucket or `us-east-1`, which some S3-compatible servers refuse. A `region` on a url of another scheme is refused. A s3 store is reached with TLS, as the s3 package does by default, its `use_tls` option: `disable_tls = true`, false by default, has the package given `use_tls` false, for a S3-compatible server serving plain http. Only root sets it, a namespace administrator may not, and it is refused on a url of another scheme. The driver never falls back to plain http by itself: when plakar fails its TLS handshake on an endpoint answering in plain http, `http: server gave HTTP response to HTTPS client` or `tls: first record does not look like a TLS handshake`, its error is followed by the hint, `the endpoint answers in plain http: set disable_tls = true for a store meant to be reached without TLS (root only)`. The `tls_insecure_no_verify` option of the package, accepting any certificate, is never given. A `https://` store may send the `token` a `plakar server -token` requires, and verify its server with the certificate authorities of `ca`, a PEM key of a cfg or a sec, instead of the ones of the system. A store missing the credentials of its scheme, or holding a credential keyword of another scheme, is refused before plakar is called. A store with another scheme has no credential keyword, plakar reaching it with what its url and the node hold. The key, the known hosts and the certificates are files of the private directory of the store, readable by root only, written again when stale and removed with their keyword, or with the store refused, the secret key and the token are in the configuration the driver writes there for plakar: none is on a command line, in the environment nor in a log.

    The store is created by the first run written into it, never by a listing, a status, a check, a restore or a deletion, which find no run in a directory missing or empty: a node where the shared directory is not mounted creates no store in the mount point to answer a status. The store is never inside a head it backs up, which is refused before the store is created.

    A `sftp://` or `s3://` store is created by its first run too, the write of a head or of a stream, never by the marker completing a run: only when plakar answers that the location is reached, with the credentials of the store, and holds no repository, exiting 66 on `file does not exist` from the sftp package, `bucket does not exist` or `error reading object: The specified key does not exist.` from the s3 package, which makes the bucket when missing. Every other failure, a server not reached, a timeout, a login, a host key or a permission refused, fails the run and creates nothing, and so does a read, which fails with what plakar says. The store of another scheme is created by hand with `plakar create`, a plakar server, `http://` or `https://`, included: it serves a repository that exists, and `plakar create` at one writes nothing. A location found empty gets a new store, as a directory does: a server whose storage is not mounted, or a url mistyped, shows as a store holding none of the earlier runs.

    Each `plakar create` draws the key of its store, so two creates of one location would leave the runs written under the key of the CONFIG replaced unreadable. The creation is serialized on the node by a lock in the private directory of the store, the store being looked for again once the lock is held: the first runs of two objects create one store, a directory or a remote location. Between nodes, a create finding the location taken meanwhile, `directory ... is not empty` or `bucket already initialized`, is no failure: the store of the other node is used as it is, once its CONFIG is there, and never written over. The directory and sftp packages make one repository of two creates racing. The s3 package looks for a CONFIG then puts its own, so the id of the repository of a remote store is read after the create, with `plakar info`, and again after the write: another id fails that write, `the repository <id> was replaced by <id>`, the next run writing into the store that stayed. A CONFIG replaced after the write leaves runs under the key lost, from which plakar can not rebuild its state: every call of the store then fails, `plakar exited 0 without running the command: integrity check failed`, until the location is cleared. The write creating a remote store runs plakar 6 times, 5 seconds in all, where it runs once, in a second, on a store that exists: the backup of a head finds the store missing by itself, at no cost for the ones that follow, and a stream, read once, is preceded by a `plakar info` when no call of the command or action found the store, as for an object with no head.

    plakar reads the passphrase from `om <sec> key decode -- <key>`, the `passphrase_cmd` of the configuration the driver writes for it: never from a file, a command line nor the environment. Each plakar call derives the key of the store again, a second of work, so the listings of one command or action are read once: the restore of a run of two heads with its configuration and keys runs plakar 5 times, where a listing per member made it 9.

    The retention deletes the snapshots of a run with `plakar rm`, then runs `plakar maintenance`, which frees their space in two passes: the packs no snapshot uses are marked, and removed by a maintenance run 7 days later or more. A maintenance finding the store locked by another plakar, as the backup of another object, is skipped and logged, `maintenance skipped: repository busy`, the next deletion running it again.

* **Light key derivation for the encrypted disks om keys**: A `disk.crypt` resource whose passphrase om generates, `manage_passphrase = true` as by default, formats its volume with `--pbkdf pbkdf2 --iter-time 100`. The default LUKS2 derivation, argon2, takes up to a gigabyte of memory and several threads for seconds at each provision and each start, which stalled a small node long enough for its daemon to miss the systemd watchdog, and makes a random 256-character passphrase no harder to guess. A passphrase the user supplies, `manage_passphrase = false`, keeps the derivation cryptsetup chooses. The new provisioning keywords `pbkdf` (`pbkdf2`, `argon2i` or `argon2id`), `pbkdf_memory` (a count of KiB or a size), `pbkdf_parallel` and `iter_time` (milliseconds) set the derivation of both, `pbkdf_memory` and `pbkdf_parallel` being refused with `pbkdf = pbkdf2`. The volumes formatted already keep their derivation, which the open reads from their header.

## Breaking Changes

### Data format level 2 and api 5.0.0: the maps named in the singular

* **A map of the data the daemon publishes is named in the singular**, as `cluster.node.<node>.instance.<path>` already was: read with its key, the path says what it points at. A field mirroring a configuration keyword keeps its name: `labels`, and the `parents` and `children` lists of the instance config. The Go names are kept. The nodes exchange part of these maps over the heartbeats: their data format level goes to 2, and the api to 5.0.0. Renamed:

    * `resources` to `resource` in the instance config, monitor and status, `subsets` to `subset` in the instance config, `parents` and `children` to `parent` and `child` in the instance monitor, the status of each parent or child by path;
    * `claims` to `claim` in the instance config and the compute claim request, `charges` to `charge` in the instance config of a vol and a pool volume, `holds` to `hold` in a resource config and status;
    * `arbitrators` to `arbitrator` in the node status, `peers` to `peer` in a heartbeat stream status, `events` to `event` in a heartbeat message, `ux_groups` to `ux_group` in the cluster config;
    * `instances` to `instance` in an object of `GET /api/object`, `resources` to `resource` in a network address;
    * `gens` to `gen` in a `NodeStatusGenUpdates` event, `installed_gens` to `installed_gen` in a `HeartbeatMessageTypeUpdated` event, `rows` to `row` in the report of `om node push stats`.

    The readers of these keys, the web interface, the collector, the `ox template` templates, the `--filter` of the event commands, the scripts reading `-o json` or `-o yaml`, read the new names: `.instance_status.resources."fs#1".avail` is now `.instance_status.resource."fs#1".avail`. The `instances` of `om <path> print status` are a list: they keep their name.

    The files a node keeps are read under both names, a save writing the new ones: the client contexts of `~/.config/opensvc/contexts`, the sync states of the `sync.zfs` and `sync.btrfs` resources, the endpoint owners. An instance status cached at level 1 is evaluated again.

* **What the agent of a node is moves to `cluster.node.<node>.agent`**: `version`, `api`, `config_compat` and `data_compat`. The node status loses `agent`, now `agent.version`, `api_version`, now `agent.api`, and `compat`, now `agent.config_compat`, the level of the configurations the agent reads, which `om cluster config migrate` waits for; `data_compat` is the data format level. The header of every heartbeat message says the agent of its sender, which a node reads whatever the level of the sender: the agent of a node whose data is ignored is known too, a `NodeAgentUpdated` event telling it changed, and `GET /api/node` serves it in `data.agent`. The header keeps `data_compat` where every agent reads it, and loses `compat`. `.cluster.node.node1.status.agent` is now `.cluster.node.node1.agent.version`; the `agent` of an `ox template` node item stays the version.

### Cluster and Node Configuration

* **`listener.dns_port` defaults to 335, no longer 953**:
    The port the daemon serves the cluster zones on to the nameserver of the
    node stays below 1024, so no user of the node can take it while the
    daemon is down, and leaves the range the RPC programs bind privileged
    ports in at random: rpc.statd at boot, by bindresvport, takes one of 512
    to 1023, and the NFS client of the kernel one of 665 to 1023. One of them
    holding 953 left the zones unserved until it let the port go, the
    nameserver of the node answering SERVFAIL for the cluster names, the
    `primary_error` of the dns subsystem status saying the port is in use.
    953 is also the port IANA assigns to rndc, the control of BIND. 335 is a
    port IANA assigns to no service.

    A node that sets `listener.dns_port` keeps its value. On a node
    upgraded from an earlier v3, the daemon serves the zones on 335 as it
    restarts, and the nameserver of the node goes on transferring them from
    953 until the dns service restarts, which reads the port again through
    the `{dnsport}` reference: it serves its copy meanwhile, until the
    expiry of the zones, `cluster.dns_expire`. Restart the dns service of
    each node after its upgrade, `om system/svc/dns restart`, or set
    `listener.dns_port = 953` to keep the former port.

* **The pdns backend socket is removed, and the DNS template v3 with it**:
    The daemon no longer serves the cluster zones on the unix socket
    `<var>/dns/pdns.sock`, the remote backend of the pdns authoritative
    server of the DNS template v3: the nameserver of each node, the Unbound
    of the DNS template v4, transfers the zones from the daemon, on
    `listener.dns_addr` and `listener.dns_port`. Deploy the v4 generation of
    the dns template before upgrading: a v3 nameserver no longer reads any
    name.

    The `{dnsuxsock}`, `{dnsuxsockd}` and `{dns_janitor_major}` references,
    which the v3 template used, are removed: a configuration naming them
    keeps them as written, unresolved, as a v3 dns service still deployed,
    whose image reference no longer names an image. Purge such a service. `listener.dns_sock_uid` and
    `listener.dns_sock_gid` are deprecated and ignored, and leave the
    cluster configuration of the api. A socket left by a former version is
    removed as the daemon starts.

* **hp3par `method = proxy` removed:**
    The proxy method of v2, a node of the zone of the array serving the
    commands of the nodes of a dmz, is not ported. The validation refuses it,
    saying what replaces it: the `ssh` method, its `manager` a bastion of the
    zone of the array whose authorized key forces a command passing on to the
    array the remote copy commands it allows. The hp3par dmz howto of the book
    shows the key line and the command. The ssh client of the `ssh` method
    never prompts and gives up a `manager` it can not reach in 10 seconds,
    `-o BatchMode=yes -o ConnectTimeout=10`, so a failover fails rather than
    hangs.

* **Hook**
    The event is no longer passed via stdin.
    The om3 daemon feeds the event as a json-formatted EVENT environment variable instead.
    The events name and payload structure changed too.
    See `om node events --help` for the list of event names.

* **Time format change:**
    OpenSVC now uses RFC3339 time format for all internal and exposed data, replacing the Unix timestamps.

* **Sysreport:**
    `om node sysreport` reports to the oc3 feeder, `POST /api/node/sysreport`, and no longer to the jsonrpc `send_sysreport` method of the old collector: an om3 node is fed to oc3.
    `om node sysreport --force` sends a full report, which the collector replaces what it holds of the node with, rather than a list of deletions computed from the jsonrpc `sysreport_lstree` of the old collector.
    A report is a full one until the collector accepts one: the first report of a node after the upgrade sends every tracked file once, and a report the collector refused has the next one full, since the local cache records the files as reported when it collects them.

* **Collector keywords:**
    The oc3 collector settings move to a `[collector]` section, usually set in `cluster.conf`, and lose their `collector_` prefix:

    | Deprecated               | Replaced by               |
    |--------------------------|---------------------------|
    | `node.collector`         | `collector.url`           |
    | `node.collector_feeder`  | `collector.feeder`        |
    | `node.collector_server`  | `collector.server`        |
    | `node.collector_ping_interval`, `node.db_min_ping_interval`   | `collector.ping_interval` |
    | `node.collector_status_delay`, `node.db_min_update_interval`  | `collector.status_delay`  |
    | `node.collector_timeout` | `collector.timeout`       |

    A `[node]` keyword is still read where the `[collector]` section does not set its replacement, and the configuration validation warns about it.

    ```
    [collector]
    url = https://collector.opensvc.com
    ```

* **The former collector is no longer fed:**
    om feeds and reads an oc3 collector only, set by `collector.url`, or `collector.feeder` and `collector.server`. The jsonrpc and rest calls to the former collector are dropped, the last ones with them: `om node register` with or without `--user` on a node with no oc3 collector, which now fails saying what to set.
    `node.dbopensvc` and `node.dbcompliance` are ignored, and `om node config migrate` drops them. `node.dbinsecure` still disables the certificate verification of the calls to oc3, for a test collector.
    The `{collector_api}` reference names the api of the oc3 server, `<collector.server>/api`.

* **The compliance objects are no longer shipped with om:**
    The `compobj` binary and the compliance modules it installed in `share/opensvc/compliance` are gone from the om packages. The compliance modules come from the archive of the collector, which `om node compliance update` installs in the same place.

* **SAN switches:**
    A switch is inventoried by `om switch [-s <name>] push`, and on the `schedule` of its `switch#<name>` section or of its switch object, with the `pushswitch` scheduler action: the v2 `om node pushbrocade` command and the `[brocade] schedule` keyword are gone.
    The `telnet` method of a brocade switch is refused, as telnet sends the password in clear: set `method = ssh`, with a `key` or a `password` secret.
    The switch key is trusted on the first connection and recorded in the root known hosts, where v2 connected with `StrictHostKeyChecking=no`: a switch presenting another key later is refused.
    The report goes to the oc3 switch feed.

* **`cluster.name` default value:**
    In v2.1, the default cluster name was `default`.
    In v3, if `cluster.name` is undefined at startup, it will be automatically replaced with a randomly generated human-readable value.

* **`cluster.name` scope:**
    This keyword is no longer scopable.

  * **`system/sec/hb` added:**
    In v2.1 `cluster.secret` keyword defines both sec and heartbeat encrypting key.
    In v3 The `system/sec/hb` secret store holds the encryption keys for heartbeat messages.
    
    The `system/sec/hb` secret store holds the following keys:
          
        |---------------|-------------------------------------------|
        | Key           | Description                               |
        |---------------|-------------------------------------------|
        | `secret`      | Active secret to encrypt heartbeat msg    |
        | `version`     | Version of the `secret`                   |
        | `alt_secret`  | Alternate secret to decrypt heartbeat msg |
        | `alt_version` | Version of the alternate secreat          |
        |---------------|-------------------------------------------|

* **`node.min_avail_mem` and `node.min_avail_swap` read as in v2:**
    They take a percentage, `10` or `10%`, or a size, `512m` or `2Gi`, which is read as the whole percentage of the memory or swap of the node it amounts to, and as 50% of the memory at most, as v2 did. A number with no unit is a percentage, where v2 read it as a count of bytes. `min_avail_mem_pct` and `min_avail_swap_pct` are read as them.
    A node without swap, or whose memory om can not read, is no longer held overloaded by them.

* **`node.default_mon_format` removed:**
    It should be a user-level setting, not a node-level config.

* **`listener.openid_well_known` removed:**
    Now the **`listener.openid_issuer`** has replaced `listener.openid_well_known`. Previously, `listener.openid_well_known` was used to specify the .well-known/openid-configuration endpoint. Now, `listener.openid_issuer` defines the base URL from which the OpenID configuration is derived.
    The value is used to define the auth strategy `jwt-openid` (to verify token against the `jwks_uri` and `issuer`).
    The strategy will pickup `grants` from the claim `entitlements`.
    It is available from `GET /api/auth/info`:
        
      GET /api/auth/info
      {
        "methods": [ "openid" ],
        "openid": {
          "authority": "https://auth.example.com/realms/myrealm/",
          "client_id": "clientxxx"
        }
      }

* **`listener.openid_client_id` added:**
   The value is used to define the auth strategy `jwt-openid` (to verify token against the `aud`).
   The value is served threw the GET /api/auth/info.

* **`reboot` section removed:**
    * `reboot.schedule`
    
    * `reboot.pre`
    
    * `reboot.once`
    
    * `reboot.blocking_pre`

* **`rotate_root_pw` section removed:**
    * `rotate_root_pw.schedule`
    
* **`stats_collection` section removed:**
    * `stats_collection.schedule`
    
    * `stats.schedule`
    
    * `stats.disable`
    
* **`dequeue_actions` section removed:**
    * `dequeue_actions.schedule`

### Object Configuration

* **A line of blanks after a key ends its value, as in v2:** a line of
    spaces or tabs following `start_timeout = 1m` was read as a continuation,
    and the value as `1m` followed by a newline and blanks, a duration the
    keyword refuses: the keyword fell back to its default, then the create
    and the validation refused the configuration. The lines of blanks after
    the last line of text of a value are left out of it, as v2 (python
    configparser) did; the ones between two lines of a continued value stay.

* **A '#' or ';' in a value is part of it, as in v2:** the configuration
    files of the objects, the node and the cluster have no inline comments.
    A ` #` or ` ;` cut the value in v3 until now, quoted or not, so a
    command as `sh -c 'echo 1 ; echo 2'` ran `sh -c 'echo 1`, a value
    written by v2 on python 3 read shortened, and a password `ab #cd` read
    `ab`. A comment is a line of its own. `om <path> config validate` warns
    of a value holding a `#` after a blank and out of quotes, which read as
    a comment before.

* **A value its keyword refuses fails the resource:** a value the
    converter of a keyword refuses, as `vcpus = abc` or a command with a
    quote left open, was traced and the keyword left to its default, so a
    container ran with no command, as `sh` for busybox. The resource now
    has a configuration error, its actions failing, and the validation of
    the configuration says it as an evaluation error, refusing the write.
    A keyword left empty still takes its default.

* **A container hostname and an ip `dns_name_suffix` are plain labels:**
    The `hostname` of the containers and of the oci tasks, and the
    `dns_name_suffix` of the `ip.netns` and `ip.cni` resources, take
    letters, digits, hyphens and underscores, in labels separated by dots,
    of 63 characters at most each: a value of another form is refused by
    the validation of the configuration. The cluster nameservers publish
    them in the names of the addresses, which a space or a semicolon let
    carry another record, published under any name of the cluster zone. A
    name of the address not made of plain labels, as one from a container
    name or a configuration written before, publishes no record, the
    daemon saying so once in its log.

* **Keywords renamed** (with backward compatibility)

    * `resinfo_schedule` => `info_schedule`
        The old name is still accepted as an alias, so existing
        configurations keep working. The schedule entry it drives is now
        named `info` instead of `push_resinfo`, and its last run is recorded
        in `<objvar>/last_info`. An upgraded object therefore has no last run
        for the new name and refreshes its resource info once, shortly after
        the upgrade.

* **Keywords deprecated** (still accepted, the validation warns of them):

    * `configs`, `secrets`, `directories` and `signal` of the fs and volume
        resources, replaced by `install`, which installs the keys of the
        datastores, makes the directories and sends the signals with one
        line per item.

    * `promote_rw` of the disk and container resources, which no disk or
        container driver reads. The fs resources still read theirs.

    * `alias` of `ip.netns`, which the driver does not read. The one of
        `ip.host` stays.

    * `gateway` of `ip.host`, a provisioning parameter of the solaris zones
        of v2, which the driver does not read.

* **Keywords removed:**
    * `svc_flex_cpu_low_threshold`
    
    * `svc_flex_cpu_high_threshold`

    * `constraints`
        Replaced by host label selectors in `nodes`.
        Example:
        ```
        [DEFAULT]
        nodes = az=fr1 az=us1
        ```
        
    * `always_on=<nodes>`
        Replaced by `standby=true`.
        This keyword was already marked deprecated in v2.1.

* **Resource ids are letters, digits, `_`, `-` and `.`**

    The index of a resource section, after the `#`, names the directory of
    the resource in the var directory of its object, and the files its
    driver makes there and on the peers. A section named with another
    character, as `fs#a/b` or `app#a b`, is no resource: `config validate`
    reports it as an invalid section name, and a configuration write naming
    one is refused. Rename such a section before upgrading.

* **Driver Group Names Removed:**

    Drop support for driver-group names:**

	* `drbd`
	   Replaced by `disk#foo.type=drbd`
       
	* `vdisk`
	   Dropped, and so is the `disk.vdisk` driver: see Drivers removed.
       
	* `vmdg`
	   Dropped, and so is the `disk.ldom` driver it named: see Drivers removed.
       
	* `pool`
	   Replaced by `disk#foo.type=zpool`
       
	* `zpool`
	   Replaced by `disk#foo.type=zpool`
       
	* `loop`
	   Replaced by `disk#foo.type=loop`
       
	* `md`
	   Replaced by `disk#foo.type=md`
       
	* `zvol`
	   Replaced by `disk#foo.type=zvol`
       
	* `lv`
	   Replaced by `disk#foo.type=lv`
       
	* `raw`
	   Replaced by `disk#foo.type=raw`
       
	* `vxdg`
	   Dropped, and so is the `disk.vxdg` driver: see Drivers removed.
       
	* `vxvol`
	   Dropped, and so is the `disk.vxvol` driver: see Drivers removed.

    For example, a `[md#1]` section needs reformatting as:
    ```
    [disk#1]
    type = md
    ```
      
    These driver group names were already deprecated in v2.1.

* **A configuration holding what another object holds is refused**

    A configuration written, by a create, a deploy, a clone, an edit or an
    update, is refused when one of its resources would hold what a resource
    of another object holds on the same node: a mount point, a block device,
    a volume group or logical volume, a zpool, an md array, a container name,
    an ip address, a directory, a volume. A resource `shared = true` holds
    its values on every node of the cluster, a resource `shared = false` on
    the nodes they evaluate to them on. The resources up also say the devices
    they were found holding.
    v2 accepted it, and the provision of the clone took what the source held.

    Root writes it all the same with `--force`. The api answers 409, titled
    "Held by another object".

    A disabled object holds nothing: stopping and disabling an object frees
    its holds for an object restored under another name, or in place of a
    receiver of its replicated data. Enabling it is refused while another
    holds them.

    A resource tagged `noaction` on a node holds nothing there, the object
    never starting nor stopping it: a noaction ip naming an address the node
    or another object configures is written, as v2 did. Removing the tag, or
    scoping it away from a node, is a write adding the holds, refused while
    another object holds them. `standby = true` alone still holds, a standby
    resource being started on every node. Adding the tag to a resource up on
    a node is refused while it holds a value there no other object holds,
    as disabling it is: stop it before, or force the write as root.

    A volume is used by one object, unless every object using it says
    `exclusive = false` on its volume resource. v2 let any object use a
    volume another used: the objects sharing a volume since v2 keep it, and
    a new one is refused until they all say so.

* **A provision checks every node first**

    Before any node provisions an object, every node checks that nothing on
    it holds what the provision would take: a filesystem mounted on a mount
    point, a device in use or holding a signature, a volume group, a zpool or
    an md array of the name, a container of the name, a kvm domain or an lxc
    container of the name when the provision would create one, an address
    that answers. A conflict ends the
    orchestration as a provision failure, with nothing provisioned. v2
    adopted what it found, and formatted a device not recognized.

    `--adopt` takes over what the provision finds, and `--restore` on a
    create or a deploy implies it. What a provision made is recorded, and not
    checked again: an object provisioned before this version may be refused
    a new provision for what it holds itself, and `--adopt` once records it.

    A shared resource a peer instance of the object records, the leader
    having made it, as on a node added to the `nodes` of a provisioned
    object, is the resource itself: the check of that node leaves out the
    volume group, the logical volume, the zpool, the zvol, the md array, the
    crypt header, the loop file or the filesystem signature of its name, and
    keeps the mount point busy and the device mounted or held. The
    `provisioned` status of a resource says `recorded`. A peer state the node
    can not read vouches for nothing. Which volume group the peer recorded is
    not compared, its uuid nor the wwid of its physical volumes: a foreign
    one of the same name on the storage of the new node passes.

* **Create and deploy go through the api**

    `om <path> create` and `om <path> deploy` send the configuration to the
    daemon, which checks it as any configuration it writes, rather than
    writing the file themselves, unless the daemon is not running. The api
    resets the recorded keywords of a configuration it creates an object
    from, an id, a `disk_id`, a drawn address, an md uuid, whoever sends it,
    unless `restore=true`. `disk_id` is now recorded, so a clone of an object
    holding a pool disk gets a disk of its own.

* **A change a resource up would leak by is refused**

    A change of a keyword saying what a resource holds on a node once
    started, as the `mnt` or `dev` of a fs, the address, `dev`, `netns` or
    `network` of an ip, the `name` of a volume group or a container, a change
    of the type of a resource, its disable, or the removal of its section, is
    refused while the resource is up on a node, by root too. v2 accepted it, and the
    stop of the resource then acted on the new value, leaving the former
    mount, address or device on the node.

    Stop the resource first. Root writes the change all the same with
    `--force`, as to recover from a resource that cannot be stopped. The
    keywords concerned say `stop first` in `om <path> config doc`.

* **Security: a keyword inherited from `DEFAULT` is judged as the keyword of the section inheriting it**

    The keyword policy now judges a keyword written in `DEFAULT` as the
    keyword of every resource section inheriting it, on its evaluated value
    before and after the write. A namespace administrator could write
    `privileged`, `volume_mounts`, `devices`, `run_args`, `netns`, or the
    keywords of a driver, in `DEFAULT`, and have the containers, tasks,
    filesystems, ips, shares and syncs of the object inherit values the
    policy refuses in their own section. Such writes are refused, as is
    adding a section that inherits a root-only value, or removing a section
    keyword that shadowed one. The refusal names both keywords, as
    `denied: container#1.volume_mounts=/etc:/hostetc:ro, inherited from DEFAULT.volume_mounts: host path mounts in container require the root grant`.

    A keyword written in `DEFAULT` that no section inherits is let in, and
    judged when a section comes to inherit it. The keywords a set of
    identical containers share, as `image`, `rm`, `restart`, `environment`
    or a `volume_mounts` of a volume, are written once in `DEFAULT` as
    before.

* **The type of a resource no longer inherits from `DEFAULT.type`**

    A section runs the driver its own `type` names, or the default driver of
    its group, as in v2. `type` written in `DEFAULT` chose the driver of every
    section naming none, a way around the rule on the driver a section runs.

* **A key of a datastore of another namespace is never seeded**

    A datastore sharing its keys with a namespace, `share = <namespace>`,
    lets the objects of that namespace read them. An install line naming a
    `source` seeded the key missing of such a datastore, a write the share
    did not grant. The seeding is refused, whatever the source, and the
    validation of the configuration refuses an install line or an
    `environment` reference naming a source for a key of a datastore of
    another namespace. Seed the key from an object of the namespace of the
    datastore, or add it there with `key add`.

* **`source /dev/urandom` is a path, and refused**

    An install line `source /dev/urandom` read the device as a file, and
    never ended. A source is read when it is a regular file only, and the
    error says to write `source random`, the generator, instead.
    `key add --from /dev/urandom` keeps generating a password, deprecated in
    favor of `--from random`.

* **A trigger is evaluated as it runs, and not run with a reference not available**

    The command of a trigger, as `post_provision`, is evaluated when the
    trigger runs, so a post trigger reads what the action made: the
    `{volume#1.mnt}` of the volume it provisioned. It used to be evaluated
    before the action, and ran with the mount point empty. A reference that
    evaluates only at run time, `{volume#<n>.mnt}`, `{<rid>.exposed_devs}`,
    `{<rid>.capacity}`, `{<rid>.free}` or `{dnsnodes}`, and is not available,
    empty or failing, stops the trigger: a blocking trigger fails its action,
    a non-blocking one is not run, with a warning. A `blocking_pre_provision`
    naming the mount point of the volume it provisions now fails the
    provision, where it ran with an empty path.

### Commands

* **A purge, a delete or an unprovision leaving the instance of a node away needs `--force`:**
    `om <path> purge`, `delete` and `unprovision`, and their `ox` and api counterparts, are refused when a node
    down, in maintenance or unknown last published its instance up or provisioned, provisioned only for an
    unprovision, naming that node. The orchestration does not wait for a node away: a purge or a delete can not
    release its instance, maybe the only copy of the data, and an unprovision may release resources it still uses.
    `--force` goes on without it; a purge or a delete then leaves a tombstone, its instance kept stopped on its
    return, see `om cluster tombstone ls`. The `--force` of `purge` and `unprovision`, hidden before and allowing the dangerous
    operations of a `--local` action, is shown and keeps that meaning too.

    ```
    om svc1 purge          # refused: n3 away with an instance up or provisioned
    om svc1 purge --force  # purged on the nodes up, n3 kept stopped on its return
    ```

* **A create of another object under a name a node may still hold is refused without `--force`:**
    `om <path> create`, `ox` and the api refuse a name purged or deleted while a node publishes the version of
    the config deleted, or a node away may hold it, naming them: purge it there, or retry once the node is back.
    A restore of the same object, its id kept, is not refused. `--force` creates it anyway: a node holding the deleted
    version then takes the new config, newer, over its instance.

* **Configuration updates and queries use the daemon api by default:**
    `om set`, `om unset`, `om get`, `om eval` now need `--local` to operate on the local configurations without api calls.

* `om xx status`
    The silent command whose exit code was the instance status now shows the status of the object cluster-wide: a
    board of the resources by node, with the instance states above it and the notes saying what needs attention
    below it, or the dataset with `-o json`. With `--refresh`, every node evaluates again the status of its instances
    first, and the board waits for them.

    The exit code no longer carries a status, with or without `--refresh` or `--monitor`: it is 0 when the command
    shows the status, whatever the status, and non-zero only when the command fails. A script testing the
    availability of an object reads it from the output instead:

    ```
    om svc1 status --refresh -o tab=object.avail
    ```

* **The actions of a disabled instance exit 7:**
    `start`, `stop`, `provision` and `unprovision` of an instance whose object has `DEFAULT.disable=true` do
    nothing, as before, and exit 7 where v2 exited 0: a script tells an action not done because the instance is
    disabled from a success and from a failure. The daemon takes the code as the end of a stop and of an
    unprovision, so a disabled object is purged. The `unprovision` of a disabled instance whose resources are
    provisioned fails: deleted, the object would leave its storage on the node. Enable it to unprovision it.

* `om node register` deprecates `--user` and `--password`. The collector credentials now reach the command as
  `--credential`, naming a file holding the `<username>:<password>` of a collector user, and the
  `OSVC_COLLECTOR_CREDENTIAL` environment variable is read when the option is not set. A password passed as a flag
  value is readable by any user through the process table, and stays in the shell history.

    The two options are still accepted, so the commands written against the previous release keep working, but they
    are hidden from the help. A `--credential` wins over them.

    ```
    om node register --user me --password s3cret   # deprecated, still accepted
    om node register --credential /etc/opensvc/collector.cred
    ```

* **`om node updatepkg`**, now `om node update pkg`, the historical name kept as a hidden alias as the collector
  queues it, upgrades the `opensvc-server`, `opensvc-client` and `opensvc-webapp` packages installed: with the package
  manager (apt-get, dnf, yum or zypper) from its configured repositories when they offer them, else downloading the
  latest version of each from the opensvc package repository. `node.repopkg` now names a repository laid out as
  https://packages.opensvc.com, the default, and `node.branch` a branch of it, `prod` by default; `node.repo` is no
  longer used to update the packages.

* **`om cluster update pkg`** upgrades the opensvc packages of all the cluster nodes, one node at a time. The nodes
  are asked by an orchestration, as `om cluster freeze` asks them, which `--wait` waits for the end of and
  `om cluster abort` stops. Each node runs `om node update pkg` in turn, in the order of `cluster.nodes`, once every
  node of the cluster is live and idle: the upgrade of `opensvc-server` restarts the daemon, and the next node waits
  for the one before it to be back. The upgrade is given up when it fails on a node, and refused while a node of the
  cluster is not live. A node upgrading is in the `upgrade` node monitor state, which the peers treat as a
  maintenance: its data is kept while its daemon restarts, so the services it runs are not taken over.

* `--format` is no longer supported with `print status`. The `om svc1 print config --format json | om svc2 create`
  pattern can be replaced by `om svc1 config show | om svc2 create --config=-`

* **Removed:**
    * `om node reboot`

    * `om node rotate root password`

    * `om node pushstats`

	* `node scan capabilities`
        Replaced by `node capabilities scan`
        
	* `node print capabilities`
        Replaced by `node capabilities list`
        
    * `om node abort`
        Replaced by `om cluster abort` to abort the pending cluster action orchestration.

    * `om xx push resinfo`
        Replaced by `om xx instance info --refresh`, which refreshes the
        instance resource info cache. Feeding the collector is no longer the
        pushing node's job: the collector speaker reports the refreshed
        key-values on its own schedule.

* **Moved** (with backward compatibility)
    * `om daemon status` => `om cluster status`
    * `om xx edit` => `om xx config edit`
    * `om xx set` => `om xx config update --set`
    * `om xx unset` => `om xx config update --unset`
    * `om xx delete --section` => `om xx config update --delete`
    * `om xx eval` => `om xx config eval`
    * `om xx get` => `om xx config get`
    * `om xx update` => `om xx config update`
    * `om xx validate` => `om xx config validate`
    * `om xx print config` => `om xx config show`
    * `om xx print config mtime` => `om xx config mtime`
    * `om xx print schedule` => `om xx instance schedule`
    * `om xx print status` => `om xx instance status`
    * `om xx print devs` => `om xx instance device`
    * `om xx print resinfo` => `om xx instance info`
    * `om xx clear --local` => `om xx instance clear`
    * `om xx delete --local` => `om xx instance delete`
    * `om xx provision --local` => `om xx instance provision`
    * `om xx prstart --local` => `om xx instance prstart`
    * `om xx prstop --local` => `om xx instance prstop`
    * `om xx restart --local` => `om xx instance restart`
    * `om xx run --local` => `om xx instance run`
    * `om xx shutdown --local` => `om xx instance shutdown`
    * `om xx start --local` => `om xx instance start`
    * `om xx startstandby --local` => `om xx instance startstandby`
    * `om xx stop --local` => `om xx instance stop`
    * `om xx freeze --local` => `om xx instance freeze`
    * `om xx unfreeze --local` => `om xx instance unfreeze`
    * `om xx unprovision --local` => `om xx instance unprovision`

* **Flags Added:**

    * `om <selector> instance <action> -q|--quiet`
        Don't print the logs on the console.

* **Flags Removed:**

    * `om get --eval`
        Replaced by `om <selector> config eval`

    * `om <selector> config set|unset --param ... --value`
        Replaced by `--kw`, which was also supported in v2.

    * `om <selector> instance delete --unprovision`
        Replaced by the `om <selector> instance unprovision` and `om <selector> instance delete` sequence or by `om <selector> purge`.

    * `om <selector> instance delete --rid <name>`
        Replaced by `om <selector> config unset --section <name>`.
        
    * `om <selector> <action> --dry-run`

    * `om <selector> create|update --resource <json>`
        Replaced by `-kw`.

* **Duration flags now require a unit:**
    ```
	--waitlock=60  ->  --waitlock=1m
	--time=10      ->  --time=10s
    ```
    
* **Instance state strings in `instance status`**:
    Change the instance-level errors and warnings (to no-whitespace words):
    ```
	part provisioned  ->  mix-provisioned
	not provisioned   ->  not-provisioned
	node frozen       ->  node-frozen
	daemon down       ->  unknown
    ```

* **`om <selector> config show`:**

    * Only one node config can be shown at a time
    * Only one object config can be shown at a time
    * The config can not longer be rendered as map[section]map[option]string, only text output is supported
    * These commands not longer support --impersonate and --eval. Use `config get` for those.

* **`om <path> create`:**
    * Simplify the flags
        ```
        --config           ->  --from
        --template         ->  --from
        ```

	* Support the following template selector syntaxes:
        ```
        --from 111
        --from template://111
        --from "template://my tmpl 111"
        ```

    * Drop the "--from <multi-source selector>" feature. Only single-source selector is allowed by om3.

*  **`om node get|eval`:**
    In previous releases, `om node get --kw node.env` returned the keyword's raw string value from `cluster.conf` if it is not defined in `node.conf`:

    ```
	node.conf cluster.conf om node get om node eval om cluster get om cluster eval 
	--------- ------------ ----------- ------------ -------------- ---------------
	fr        kr           fr          fr           kr             kr              
	fr        -            fr          fr           -              -               
	-         kr           kr          kr           kr             kr              
	-         -            -           -            -              -               
    ```


    In this release, this command returns the empty string. The `eval` command is unchanged though (it still falls back to `cluster.conf`):

    ```
	node.conf cluster.conf om node get om node eval om cluster get om cluster eval 
	--------- ------------ ----------- ------------ -------------- ---------------
	fr        kr           fr          fr           kr             kr              
	fr        -            fr          fr           -              -               
	-         kr           -           kr           kr             kr              
	-         -            -           -            -              -               
    ```

* **`om <selector> run` and `om <selector> sync *`:**
    Propagate the task run and sync errors to a non-zero exitcode.
    
    The `task` and `sync` resources are now `optional=false` by default, but their status is not aggregated in the instance availability status whatever the `optional` value. Errors in the run produce a non-zero exitcode if optional=false, zero if optional=true.

* **`om <selector> run --env a=1`:**
    The previous release treated `1` as an override value of the `env.a=0` configuration key, which prevented access to the original `env.a` value.
    Now `om` just propagate the `a=1` in the task command execution environment, so task commands using references like `{env.a}`, expecting the evaluation is `1` if `--env a=1` else `0`, must change to `${a:-{env.a}}`.

* **`om <kvstore> key change`:**
    This action is no longer failing if the key does not exist. The key is added instead.

* **A key write succeeds when a service installing it fails:**
    A key added, changed or seeded refreshes the services installing from its datastore. A refresh failing in one
    of them made the write fail, though the key was written, and kept the services after it from being refreshed.
    Every service is refreshed now, and the write succeeds, each failure warned of with the service and the resource
    it failed in. `om <kvstore> key install` still fails with them: installing is what it is asked to do.

    The api answers of `PATCH /api/object/path/{namespace}/{kind}/{name}/data` and of the `POST` and `PUT` on
    `.../data/key` are `200` with a `Committed` body, `{"is_changed": ..., "warnings": [...]}`, instead of
    `204 No Content`.

* **A key of an absent datastore is a 404:**
    `GET /api/object/path/{namespace}/{kind}/{name}/data/key` and `.../data`, for a cfg or sec no node has an
    instance of, answered `200` with an empty body: a client read an empty value instead of learning the datastore
    is absent. They now answer `404`, as the key listing does. A peer answering a key of empty content is passed
    through with its content type, where it was skipped.

    `ox <path> key decode` and `ox <path> key list` fail with exit code 2 for a selector selecting no object, as
    `om` does, where they printed nothing and succeeded. `--ignore-not-found` silences it.

* **A key is seeded by the install of its resource only:**
    A `source` of an `install` line seeds the key when the resource installs, at its start, provision or task run.
    The refresh the write of another key runs installs what the datastore holds and seeds nothing: a write fetched
    the sources of the lines of every service installing from the datastore, and an install seeding two keys
    reported the failure of the second as the one of the first.

* **`om <selector> instance freeze|unfreeze`:**
    If none of --slave, --slaves or --master is specified, act on both encap and host instances. The v2 agent only acted on the host instance.
    This aligns freeze|unfreeze with all other actions encap behaviour.

* **`om node freeze`:**
    This command is now local only.
    Use `om cluster freeze` for the orchestrated freeze of all nodes.
    Same applies to `om node unfreeze` and its hidden alias `om node thaw`.

* **`om node logs`:**
    Now display only local logs.
    A new `om cluster logs` command displays all cluster nodes logs.

* **`om <selector> config unset`:**
    Now accepts `--section <name>` to remove a cluster, node or object configuration section.

* **Array disk commands (`om array -s <name> native ...`, and `om node array ... -a <name>` as the collector queues them):**
    The commands the collector disk forms queue on an array proxy behave as in v2, with these differences, all made to
    refuse what v2 did to the wrong disk or reported done when it was not:

    * A `--size` unit is a power of 1024 whatever it is written as: `10g`, `10gb` and `10GiB` are all 10 GiB. v2 read
      `gib` as a power of 1000. A size can not be negative: a volume is shrunk by giving its new size.
    * A resize to a size below the current one is refused unless `--truncate` is given (the symmetrix `--force` is an
      alias), as the arrays shrink a volume by dropping its end. A resize to the current size changes nothing.
    * A mapping that can not be made is an error before anything is created, rather than a volume created and left
      unexported. A failure after the volume is created names it and leaves it in place: nothing is deleted on a
      failure.
    * freenas: an existing zvol or extent is refused rather than reused, `del` refuses a dataset that is not a zvol,
      and a disk name no extent or zvol has is an error rather than a success.
    * hds: a device number the driver can not read is refused rather than sent to the array, and a wwid resolves only
      to a volume of the array named, by its ldkc, cu and ldev, where v2 read the last 4 digits of any wwid.
    * symmetrix: `del disk` refuses the R2 of a SRDF pair, which the collector deletes after its R1, as the result of
      deleting an R2 named its R1 for the collector to delete next.
    * xtremio: a volume name made of digits only is refused, as the array reads it as a volume index, and the
      `password` keyword is a secret reference, as for the other arrays.

* **`om monitor`:**
    Instance availability icons changes:
    ```
	standby down: s => x
	standby up:   S => o
    ```
 
* **`om|ox node compliance check|fix|fixable|auto` and `om|ox <path> compliance check|fix|fixable|auto` exit with the compliance of the node:**
    The exit code of a run is the one of a compliance module, for the run as a whole: 1 when a module is not
    compliant, or failed, 2 when every module is not applicable to the node, 0 otherwise. A module is judged by its
    last check, the one a fix ends with. v2 exited 0 after a check whatever its result. With `--node`, or several
    objects, the exit code is the one of all the runs. The scheduled `compliance_auto` job accepts 2, and a node
    not compliant after it is a failed job.

* **`om|ox <namespace>/nscfg/namespace instance ... --node` runs on the nodes selected:**
    A namespace configuration is on every node of the cluster, so `--node`
    selects cluster nodes for every instance action of one: `instance pg
    update`, `instance pg reset`, `instance boot`, `instance clear` and
    `instance delete`. `--node '*'` runs the action on every node, as to
    apply a changed `pg_*` cap of the namespace to all of them, and a node
    the cluster does not know is an error. The action ran on no node,
    printed `no instance of <namespace>/ on <node>` and exited 0.

### API access to secrets

* **The cluster configuration is read by root only:**
    `GET /api/cluster/config`, and the configuration file of the cluster through
    `/api/object/path/root/ccfg/cluster/config/file` and
    `/api/node/name/{nodename}/instance/path/root/ccfg/cluster/config/file`,
    now need the `root` grant, or the `join` grant of a joining node. They
    were open to a guest of the `root` namespace, and the cluster configuration
    holds `cluster.secret`, the key every sec and usr value is encrypted with.

* **Secrets are redacted for the readers not allowed to see them:**
    The configuration of an object read by a user who is neither an
    administrator of its namespace nor root, through the keyword or the file
    endpoints, shows `********` in place of the values of the keywords
    declared secret and of the keys of a sec or usr object, raw and evaluated.
    The `redact-secrets` parameter still redacts for any reader.

* **A user is given only the grants its writer holds:**
    Writing the `grant` keyword of a usr object refuses the grants the writer
    does not hold, as v2 did, and changing the `cn` a user authenticates by
    with its certificate needs the `root` grant. Writing a key of a usr object,
    its password or its certificate, needs holding every grant of that user,
    which v2 did not ask. An administrator of the `system` namespace manages
    the users up to its own grants, and can no longer make itself root by
    creating a root user or resetting the password of one.

* **The keys of a usr object are read by root only:**
    `GET /api/object/path/system/usr/{name}/data/key` needed the guest role,
    and answered the password and the certificate private key of the user,
    which authenticate as that user.

* **Service accounts are users of the system namespace a volume installs:**
    A volume installs the keys of a user whose `share` names the namespace of
    its object, `install = /certs/ from system/usr/<name> key *`, and the
    deprecated `secrets = usr/<name>/*:/certs/` names `system/usr/<name>`
    where it named a user of the namespace of the object, which the daemon,
    authenticating the users of the system namespace alone, refused. The
    `share` of a user defaults to the system namespace and is set by root
    alone, as root alone reads the keys it hands out. The files of a user's
    keys are installed with the mode of a sec key, `0600`, where they took
    `0644`.

### Metrics and profiling

* **`/debug/pprof` needs the root grant:**
    The profiling routes of the listener were served with no authentication,
    the command line and the stacks of the daemon included. They now need the
    `root` grant. A local root user can use `lsnr/profile.sock` with no
    credential. Any route not declared public now needs authentication.

* **`/metrics` needs a credential:**
    `/metrics` was served with no authentication, and the detail pages,
    `/metrics/<subsystem>`, to root alone. They all now need the new
    `scraper` role, or `root`. A prometheus scraping with no credential is
    answered `401`: give it a user with the `scraper` grant, or set
    `listener.public_metrics = true` to serve `/metrics` with no
    authentication as before. The detail pages stay protected either way.

    ```
    om system/usr/prometheus create --kw grant=scraper
    om system/usr/prometheus key add --name password --value <password>
    ```

    ```yaml
    scrape_configs:
      - job_name: opensvc
        scheme: https
        tls_config:
          ca_file: /etc/prometheus/opensvc-ca.pem
        basic_auth:
          username: prometheus
          password_file: /etc/prometheus/opensvc.password
        static_configs:
          - targets: ['n1:1215', 'n2:1215']
    ```

* **`/metrics/pg` and the `opensvc_pg_*` series on cgroup v1:**
    The metrics of the process groups are read in the unified cgroup
    hierarchy only. A node of the v1 hierarchy, as rhel7, rhel8 and sles15,
    or a hybrid one, is not supported: it reports no `opensvc_pg_*` series
    on `/metrics` and `/metrics/pg`, where it reported `opensvc_pg_cgroups 0`
    and `opensvc_pg_cgroup_exists 0` for groups that existed and were
    capped. The caps are applied on these nodes all the same.

    The `opensvc_pg_cgroup_cpu_shares` series, the `cpu.shares` of cgroup
    v1, is removed with the reading of the v1 files, which no node reached:
    `opensvc_pg_cgroup_cpu_weight` is the weight on the unified hierarchy.

### Core

* **Driver bundles are no longer loaded**: om loaded the Go plugins (`*.so`) of `/usr/libexec/opensvc` as driver bundles, registering the drivers their `Factory` symbol dumped. A Go plugin loads only into an om built with the same Go version and the same version of every package it shares, so a bundle had to be built again for each om release, and supporting them made the linker keep and export every symbol of om and ox: without it, `om` is 17 MB lighter (89 to 72 MB stripped) and `ox` 13 MB (47 to 34 MB). The drivers are the ones built in om; the `chk*` check drivers of `/usr/libexec/opensvc/check` are not concerned.

* **An instance the monitor action switch stopped is `evicted`**: v2 and v3 left it `start failed`, though no start failed. The stop of `monitor_action = switch`, for a monitored resource found down, now ends on the new instance monitor state `evicted`, whose `state_reason` says the resource and its status, as `stopped by the monitor action switch: fs#1 down`. The orchestrations, the placement and the sessions treat it as `start failed`: the node is no candidate to start or lead the object until the instance is cleared, or set idle once the object is up on another node, and `om <path> print status` shows it as an error. A tool matching `start failed` to find an eviction matches `evicted` now.

    During a rolling upgrade, an agent before this one decodes `evicted` as `unknown`, and keeps the evicted node among its candidates: if it ranks that node first, it does not start the object, and the failover waits until it is upgraded or the instance cleared. No node starts the object twice: the evicting node runs this version, and leaves itself out.

* **A start with scsireserv finding no device to reserve fails**: v3 started the resource unprotected, the reservation of an empty list of devices succeeding, as on a node whose lvm 2.03 hints never listed the volume group of a `disk.vg`. The start of a resource with `scsireserv = true`, its provision as leader and `om <path> instance prstart` now fail with `scsireserv: no device to reserve found on this node`. Before the listing, a `disk.vg` with `scsireserv` rescans the physical volumes, `pvscan --cache`, as v2 did, and a `disk.zpool` neither imported nor with its devices cached lists them from `zpool import`, the scan of the importable pools, refusing two importable pools of its name. A resource reserves only the scsi and multipath disks among its devices: v3 reserved every device the driver listed, so a `fs` with `scsireserv`, as set in `DEFAULT`, failed its start and its stop on the logical volume of a `disk.vg`, on `none` for a `tmpfs`, or on the share of a network filesystem. Such a device, a loop device or a partition is now left out, the resource making it reserving its disks, and a resource left with no disk reserves nothing and starts, saying so in its log and its status.

* **Object Names policy change:**
    Deny names and namespaces longer than 63 character.

* **Object selector policy:**
    Stop matching `DEFAULT.foo` with the `om foo: ls`.
    Match only objects with `foo` as a section basename (eg. `[foo#bar]`).

* **New cgroup layout:**

    Previous layout:
    <cgroupmnt>/opensvc.slice/<name>.slice/<rid>.slice
    <cgroupmnt>/opensvc.slice/<name>.slice/<resourcesetname>/<rid>.slice

    New layout:
    <cgroupmnt>/opensvc.slice/<kind>.<name>.slice/<rid>.slice
    <cgroupmnt>/opensvc.slice/<kind>.<name>.slice/subset.<name>/<rid>.slice

    The previous layout allowed conflicts between different object types (eg. `vol` and `svc`), and conflicts between resourceset names and rid.

* **The caps of a process group on cgroup v1 are given to systemd too:**
    On a node of the cgroup v1 hierarchy, as rhel7, rhel8 and sles15, or of
    a hybrid one, om wrote the `pg_*` caps in the files of the group only. A
    container started in the group activates its systemd slice, which
    systemd then wrote again from its own properties: a `pg_mem_limit`, a
    `pg_cpu_quota`, a `pg_cpu_shares`, a `pg_pids_max` or a
    `pg_blkio_weight` was lifted as the container started, and stayed
    lifted after a `systemctl daemon-reload`, the container running
    uncapped while om reported its caps applied. om now also sets them as
    the runtime properties of the slice, `MemoryLimit`, `CPUQuota`,
    `CPUShares`, `TasksMax` and `BlockIOWeight`, as it does with the
    properties of the unified hierarchy, so the start of a container and a
    daemon-reload no longer drop them. A cap set to `default`, and `pg
    reset`, unset the properties as they lift the files, and the stop of
    the object has systemd forget them with its groups, and stops their
    slices, waiting for systemd to have stopped them. A restart keeps the
    groups and their properties, its start setting the caps again: a cap
    whose keyword was removed stays until a stop, or until it is set to
    `default`. The systemd 219 of rhel7 takes the properties of a loaded unit
    only: om starts the slice of a capped group there, as the engine
    starting a container in it does. om gives systemd the properties before
    it makes the groups: systemd realizing a slice removes its group from
    the hierarchies its properties do not need, when it holds no process
    there.

    `pg_cpus`, `pg_mems`, `pg_vmem_limit`, `pg_mem_swappiness` and
    `pg_mem_oom_control` have no systemd property on these nodes: they stay
    in the files alone, which systemd does not write there. systemd still
    removes a group holding neither a process nor a group from a hierarchy
    it manages, when it realizes its slice, or a slice above, with other
    controllers: a `pg_mem_swappiness` or a `pg_mem_oom_control` of a group
    with no `pg_mem_limit`, written while the group is empty, is lost with
    it, until the next apply of the group writes it again. `pg_cpus` and
    `pg_mems` are of the cpuset hierarchy, which systemd does not manage.
    The apply of a group now fails when systemd refuses its caps or can not
    be reached.

* **The `raw` jsonrpc protocol socket is dropped.**
    For example, this v2.1 API call is no longer supported:
    ```
    echo '{"action": "daemon_status"}' | socat - /var/lib/opensvc/lsnr/lsnr.sock
    ```
    
    To keep using a root Unix Socket in v3, you can switch to:
    ```
    curl -o- -X GET -H "Content-Type: application/json" --unix-socket /var/lib/opensvc/lsnr/http.sock http://localhost/daemon/status
    ```

* **Change the quotation mark in the `flat` renderer keys**
    
    Use double quotes instead of quotes, as the strings in the value part already use double quotes.
    Not mixing single and double quotes helps formatting the --filter for `om node events`.

* **Asset `os_vendor` and `os_release` of the openSUSE editions identified as `opensuse-<edition>`:**
    The other distributions report the `os_*` asset values v2 reports, as the collector filtersets match them. v2 did
    not know the `opensuse-leap` and `opensuse-tumbleweed` identifiers of Leap 15 and later and of Tumbleweed: it
    reported the name of the edition as the vendor, and an `Unknown` release on Tumbleweed. v3 reports them as:

    | os-release `ID`       | v2                               | v3                            |
    |-----------------------|----------------------------------|-------------------------------|
    | `opensuse-leap`       | `openSUSE Leap`, `15.6`          | `SuSE`, `Leap 15.6`           |
    | `opensuse-tumbleweed` | `openSUSE Tumbleweed`, `Unknown` | `SuSE`, `Tumbleweed 20241001` |

    The Tumbleweed release carries its snapshot, the `VERSION_ID` of its os-release.

### Drivers removed

These drivers of v2.1 have no v3 counterpart:

* app: `winservice`
* container: `amazon`, `esx`, `hpvm`, `jail`, `ldom`, `lxd`, `openstack`, `ovm`, `srp`, `vcloud`, `vz`, `xen`, `zone`
* disk: `advfs`, `amazon`, `gandi`, `gce`, `hpvm`, `ldom`, `pool`, `vdisk`, `veritas`, `vxdg`, `vxvol`
* fs: `docker`
* ip: `amazon`, `crossbow`, `gce`, `rule`
* sync: `dds`, `docker`, `evasnap`, `hp3par`, `hp3parsnap`, `ibmdssnap`, `necismsnap`, `netapp`, `nexenta`, `oci`, `radosclone`, `radossnap`, `s3`, `symclone`, `symsnap`
* the `certificate`, `expose`, `hashpolicy`, `route` and `vhost` sections, which
  described the routes of an object to the envoy ingress gateway of v2.
* the node configuration array: `centera`, `dorado`, `emcvnx`, `eva`, `ibmds`, `ibmsvc`, `netapp`, `nexenta`, `vioserver`, and their keywords
* the node configuration pool: `dorado`, and its `hypermetrodomain` keyword

A section of one of them in an upgraded configuration is not a resource: the
object runs without it, and no action touches it. The configuration validation
warns about it, and the instance status lists it as an optional resource with
the warning `the <driver> driver is not supported by this agent`, which makes
the overall status of the instance warn. The availability status is not
changed, so no monitor action is triggered by a resource that never runs.

A pool or array section of one of them in an upgraded node or cluster
configuration is ignored, and the validation warns about it.

A write setting the `type` of a section to a driver this agent does not know,
as `om cluster config update --set pool#x.type=bogus`, is refused, where it was
accepted with a warning and the section ignored, missing from `om pool ls`. A
type the keyword offers is accepted, as one of a driver of another operating
system, and a section already holding an unknown type leaves the configuration
writable.

### Driver: container

These changes apply to the `container.docker`, `container.podman` and
`container.oci` drivers, and to the `task.docker` and `task.podman` drivers,
which share the same executor.

* **The secret environment variables of a container or a task are given in an env file:**
    The variables an `environment` entry reads from a sec, and the
    `secrets_environment` ones, were set in the environment of the docker
    or podman command, which passed them on with `-e <name>`: a name chosen
    by a namespace administrator, as `DOCKER_HOST`, `CONTAINERS_CONF` or
    `LD_PRELOAD`, was read by the engine command, or the loader, as root.
    They are now written in an env file of the run alone, readable by the
    account the engine runs as, named with `--env-file` and removed after
    the run, so they are in no command line and no environment of the
    engine. An env file holds a value per line: a secret value holding a line
    break, as a pem key, is refused, the error saying so. Install such a key
    as a file of a volume, with the `install` keyword, and give the
    container the path of the file.

* **Changed behaviour, the resolver of a container:**
    om writes the `/etc/resolv.conf` of the container and bind mounts it, in
    every network mode, instead of asking the container engine for one.

    The engine refuses the dns options in the network modes an object sharing
    a namespace uses, `--net none` and `--net container:...`, and writes no
    resolv.conf of its own for them, so a container of the pause model was
    left with no resolver at all. A file works in every network mode, and is
    the only way to reach a container that has no engine-managed network.

    `--dns`, `--dns-opt`, `--dns-option` and `--dns-search` are dropped from
    `run_args`: they would be a second resolver configuration, in a place that
    no longer decides anything.

* **New keyword, `dns`:**
    The nameservers to write in the container resolv.conf after those of the
    cluster, for a container that also has to resolve names the cluster
    nameservers do not serve.

    The order is not a preference: a resolver tries the nameservers in turn
    and moves on only when one does not answer, and a name it is told does not
    exist is an answer. A nameserver that does not serve the cluster zone,
    asked first, would end the search for every object name.

    A resolver reads the first 3 nameservers of the file, so a cluster already
    naming 3 in `cluster.dns` leaves this keyword no room. The extra
    nameservers past that count are not written, and the start logs which.

* **Changed rbac, `dns` and `dns_search`:**
    Both decide what the names in a container resolve to, now that om writes
    the resolver rather than the engine, so both require the root grant to set
    through the api.

* **Changed rbac, what of the node a container reaches:**
    As in v2, a user holding no root grant may not set, on a container or a
    task, `privileged` to a true value, `devices`, or a `volume_mounts`
    source that is a path of the node. Tasks were not held to the host path
    mounts rule before.

    The namespaces a container or a task joins, `netns`, `pidns`, `ipcns`,
    `utsns` and `userns`, are for a user holding no root grant the engine's
    private ones, empty or `none`, or the ones of a container of the object,
    `container#<n>`, as the `netns` of an ip resource. Any other value goes
    to the engine as it is, and needs the root grant: `host`, a container of
    another object, `container:<name>`, a namespace of the node by its path,
    `ns:/proc/1/ns/net` with podman, and the podman `userns` modes, as
    `auto` or `keep-id`. Only `netns = host` was refused before, and the
    other namespace keywords were open.

* **Changed behaviour, `container enter`:**
    The shell runs through the exec of the engine, `docker exec` or
    `podman exec`, as in v2, with the capabilities, the seccomp and
    security profiles and the cgroup of the container, and no more.

    It ran through `nsenter`, as the agent: in the namespaces of the
    container, with every capability of the node, none of its profiles,
    out of its cgroup. A namespace admin, who may open a console, had a
    root shell of the node, the container of `netns = host` in the network
    of the node, any other able to mount the disks of the node.

    A shell confined as the container is counts in its `pids_max` and its
    memory, and the engine refuses it in a paused container. The root of
    the node debugging a container past its limits runs `nsenter` itself.

    A console session hung up ends the shell and what it started in the
    container, which the exec of an engine leaves running when its client
    ends: they carry an `OSVC_ENTER_SESSION` environment variable naming
    the session.

* **New keywords, `limit_*`:**
    The `limit_cpu`, `limit_core`, `limit_data`, `limit_fsize`,
    `limit_memlock`, `limit_nofile`, `limit_nproc`, `limit_rss`,
    `limit_stack`, `limit_vmem` and `limit_as` keywords of the `app` and
    `task.host` resources are keywords of the docker, podman and oci
    containers and tasks too: the ulimits of the processes of the container,
    passed to the engine as `--ulimit <name>=<value>:<value>`, the soft and
    the hard limit set to the value. `limit_vmem` and `limit_as` are both
    the `as` ulimit, the larger kept when both are set.

    A keyword overrides the default ulimit of the engine, as the
    `nofile` of 1073741816 a container inherits from a containerd with
    `LimitNOFILE=infinity`, and the `--ulimit` of the same name in
    `run_args`, which is dropped. The limits no keyword sets are left to
    `run_args` and to the engine.

* **New rbac, the `limit_*` keywords of a container or a task:**
    The administrator of a namespace sets them without the root grant
    `run_args`, and so its `--ulimit`, requires, whatever the value.
    `limit_core` and `limit_memlock` are the exception, and require the
    root grant.

* **New keywords, `cap_add` and `cap_drop`:**
    The Linux capabilities added to and taken from those the engine gives a
    docker, podman or oci container or task, passed as `--cap-add` and
    `--cap-drop`: names in any case, with or without the `CAP_` prefix, or
    `ALL`, a name of no capability refused by the validation.
    `cap_drop = ALL` with `cap_add` gives the same capabilities under docker
    and podman, whose default sets differ, 14 and 11.

    They add to the same options of `run_args`, which keep working: a drop
    written there is not lifted by a keyword. A capability both added and
    dropped, which docker resolves by the add and podman refuses, and either
    keyword on a `privileged` container, which the engines give every
    capability, are refused as the container starts.

* **New rbac, the capabilities of a container or a task:**
    `cap_add` requires the root grant, whatever its value, as `run_args`
    and its `--cap-add` do. The administrator of a namespace sets `cap_drop`
    and adds to it; taking a capability out of it, by a set, an unset, a
    node scope, a reference or `DEFAULT`, requires the root grant: a drop
    root wrote, as on a container in the network of the node, is a
    confinement the namespace may not lift.

* **Changed behaviour, the anonymous volumes of a removed container:**
    A container removed by om, at the stop of a `rm = true` container, at
    every run of a task, before a start finding a leftover, and at
    unprovision, is removed with its anonymous volumes, `container rm -v`:
    those the engine creates for a `VOLUME` of the image no `volume_mounts`
    entry covers. The named volumes and the bind mounts are kept.

    They were left in the store of the engine, one more at each stop and at
    each run of a task. The volumes already left there are not removed by
    om: `docker volume prune` removes the anonymous volumes no container
    uses, and the named ones too before docker 23, as `podman volume prune`
    does.

### Driver: container.docker

    * `stop_timeout`
    Updated the default value for the stop_timeout keyword from 120 seconds to 
    10 seconds to align with the default behavior of Docker and Podman.

### Driver: container.podman

    * `stop_timeout`
    Updated the default value for the stop_timeout keyword from 120 seconds to 
    10 seconds to align with the default behavior of Docker and Podman.

* **Changed behaviour, the network of a container with no `netns`:**
    A container with no `netns` keyword, and no network named in its `run_args`,
    runs with `--net none`, as the `container.docker` driver does: a private
    network namespace, with no podman network. v2 ran it on the first network
    podman offered.

    An om network ip plugged in its namespace kept the default route of the
    podman network, which the replies took, so the other nodes got no answer.
    A container with om network ips on an engine network is not supported.

    The ports `run_args` publishes need an engine network, which podman
    discards them without: name it in `run_args`, as
    `run_args = --network podman -p 2222:22`. `expose` publishes nothing, it
    makes SRV records.

* **Changed behaviour, the ports a process not root listens on:**
    A container with its own netns, the private one of a container with no
    `netns` or the one of an engine network named in `run_args`, runs with
    `--sysctl net.ipv4.ip_unprivileged_port_start=0`, as docker sets it: a
    process not root, as a haproxy run as user 99, listens on ports under
    1024 in it. podman left the kernel default, 1024. The netns of the node
    or of another container is not set, nor a setting of the `sysctl`
    keyword or of `run_args` overridden, nor a kernel older than 4.11, which
    has no such sysctl.

### Driver: container.oci

    * `stop_timeout`
    Updated the default value for the stop_timeout keyword from 120 seconds to 
    10 seconds to align with the default behavior of Docker and Podman.

### Driver: container.kvm

* **Changed behaviour, a guest its memory cap can not hold no longer starts:**
    A guest needs its memory and 384 MiB, what qemu takes on top. A
    `pg_mem_limit` below that, on its resource, its subset or its object,
    was refused at provision and reported in the status of the guest down,
    `memory cap 512mi: the guest needs 640mi`, but the start went on, and the
    guest ran under a cap that kills it the day it touches its memory. The
    start is now refused with the error of the status, the start of a
    failover and of a restart included: raise the cap, or lower the memory
    of the guest.

    The `pg_mem_limit` of the namespace configuration, and the one of the
    root namespace, bound each guest the same way, at provision, in the
    status and at start: they are the `memory.max` of slices holding the
    guest. Each guest is held against them alone, not the guests of the
    namespace together.

    A node that can not cap a guest, with no systemd or a libvirt without
    partitions, refuses the start of a guest counted on to be capped, as it
    refused its provision.

* **Changed behaviour, a guest out of its process group:**
    om asks libvirt to place a guest in the process group of its resource,
    so the `pg_*` caps of the resource, of its object and of its namespace
    hold it, and libvirt asks systemd. The start now reads the group qemu
    runs in, from the unified cgroup hierarchy, or from the `name=systemd`
    one on a node of the v1 hierarchy, which has no unified one. Out of the
    one asked, the start fails and is rolled back when
    a cap of the groups holding the resource, a cpu or memory claim of the
    namespace, or a `pg_*` keyword of the configuration of the namespace,
    counts on the placement, and the status of the guest warns when none
    does. Only a guest whose definition holds the partition om writes, one
    under `/opensvc`, is so checked: om writes it at the start, and with
    `virt-install` at the provision. A guest defined and started by hand,
    with no such partition, runs where libvirt places it, as in
    `machine.slice`: its status does not warn, and nothing fails for its
    placement.

* **Changed behaviour, a guest on a node that can not place it:**
    A node with no systemd, or without the
    `drivers.resource.container.kvm.partitions` capability, runs a guest in
    the partition of libvirt, out of the process groups. A guest is refused
    there, at provision and at start, when a `pg_*` keyword of the
    configuration of its namespace is set, as it was for a cap of its own
    groups or a claim of its namespace: the slice of the namespace would
    not hold it. The `pg_*` keywords of the root namespace configuration
    refuse a guest of the root namespace only, whose namespace it is: for
    the others they cap the whole tree of the agent, and a guest out of it
    is still under the limits of the node.

    The start removes from the definition of the guest the partition
    written by a node that can place it, or by this one before an upgrade:
    libvirt kept asking for a placement nothing checked there. A partition
    out of `/opensvc`, set by a sysadmin, is kept.

* **Changed capability, `drivers.resource.container.kvm.partitions` on systemd 249:**
    The capability is not granted on a node running systemd 249, as ubuntu
    22.04: this release places the machine of a guest in the slice asked
    for it or in `machine.slice`, out of every cap, on and off. A guest is
    not placed in its process group there, and one a cap or a claim counts
    on being capped is refused at provision and at start, the error
    naming the systemd release, where it ran uncapped one start out of
    two. A guest nothing caps runs as before.

* **`drivers.resource.container.kvm.partitions` on cgroup v1:**
    The capability is granted on a node of the cgroup v1 hierarchy, or of
    a hybrid one, as on a node of the unified one, and a guest is placed in
    the process group of its resource there. The machine of a guest
    activates the slices of its resource, of its object and of its
    namespace, which systemd then writes from their properties: the caps
    hold through the start of the guest and a `systemctl daemon-reload`
    now that om gives them to systemd too on these nodes, see the caps of a
    process group on cgroup v1 in Core, as checked with a guest on rhel8.
    `pg_vmem_limit`, `pg_cpus` and `pg_mems` have no systemd property there
    and stay in the files of the group, which systemd does not write on
    this hierarchy. The start reads the group qemu runs in there too, from
    the hierarchy of systemd, see a guest out of its process group.

### Driver: disk.lvm

* **Removed feature:**

    The `disk.lvm` driver no longer automatically converts regular files into loopback devices for use as physical volumes (pvs). The pvs parameter must now explicitly reference actual block devices.
    `exposed_devs` can be used as replacement.

    Example:

        [disk#0]
        type = loop
        file = /files/disk0.img
        ...
        [disk#1]
        type = lvm
        vgname = vg1
        # pvs = {disk#0.file}            <- ⛔️: pvs evaluation is not a block device
        pvs = {disk#0.exposed_devs[0]}   <- ✅: pvs evaluation is /dev/loop... block device

* Drop support for `metad` era pvscan. Always use `--cache`.

### Driver: ip

* **Removed keywords:**
    * `provisioner`
    * `dns_update`
   
* **Removed feature:**
    The interface macvtap mode is dropped from the `ip.host` driver (ie the `dev=eth0@foo` syntax).

* **Changed default:**
    The `alias` keyword default value is now `true`, activating the ip stacking behaviour.
    Setting `dev=eth0:0` still forces the address labelling mode.

* **An address with no netmask is not started:** an `ip.host` with no
    `netmask` takes the one of the first address of its family on the
    interface, `eth0` for a `dev` of `eth0:1`, as v2. With none, the start
    is refused, where the release candidates added the address in /0, as
    for every labelled `dev`. A `netmask` is a prefix length of the family
    of the address, or a contiguous dotted ipv4 mask: another value is
    refused by the validation of the configuration, or, too long for the
    address, by the start.

    The start records the address it added, with its prefix length, and
    the stop removes that one, a netmask changed since included. The status
    warns of an address up with another prefix length than its netmask
    says, which a restart fixes. An address on the interface with another
    prefix length than the resource added is not removed by the stop, which
    fails saying so: one added in /0 by a release candidate is removed by
    hand, `ip addr del <ip>/0 dev <dev>`.

* **`ip.host` draws its address from an om network:**
    The `network` keyword names the om network the address is drawn from when `name` is not set, as it does on
    `ip.netns`. The address is drawn at the first start and written to the new `addr` keyword, which every node then
    uses, so a failover service keeps its address on a node it moves to after the others crashed. It is kept until the
    resource is unprovisioned, a stop keeping it. `dev`
    and `netmask` are taken from the network when not set, so `dev` is no longer required. The keyword used to hold
    the address of the network in dotted notation, which nothing read: such a value is reported and ignored.

* **`ip.host` IPv6 addresses are added with `nodad` and announced:**
    An IPv6 address is usable as soon as it is added, rather than tentative for the second the duplicate address
    detection takes, which failed the services binding it at start: the start already checks nothing answers it. It
    is announced by an unsolicited neighbor advertisement, as an IPv4 address is by a gratuitous arp, so the neighbors
    of an address moved to another node send to it there at once. v2 announced neither.

* **`ip.cni` addresses are announced at start:**
    The start sends, in the network namespace of the container and over the card the CNI ADD named, 3 gratuitous arp
    a second apart for each IPv4 address the plugin set, and 3 unsolicited neighbor advertisements for each IPv6 one,
    as `ip.netns` does for its IPv4 address. A restart reusing the address puts it on a new card with a new mac, which
    the node and the peers on the bridge learn at once, rather than send to the mac of the removed card for the 30 to
    60 seconds their neighbor entry lives. A failed announce fails the start.

* **Changed default DNS search list:**
    The fqdn of the object is no longer the first domain a container searches a
    shortname in. The default list is now the domain of the object and each of
    its parents: `<namespace>.<kind>.<clustername> <kind>.<clustername>
    <clustername>`.

    In v2 the fqdn was first, which let a container reach a container of the
    same object by its hostname alone. The record is still published as
    `<hostname>.<objectfqdn>`, so a configuration relying on the shortname must
    now name that fqdn in the `dns_search` keyword of the container.

    Containers of an instance are expected to share a netns and to reach each
    other over 127.0.0.1, which needs no name. One ip resource carries one
    hostname, the one of the container its `netns` keyword points at, so a
    shared netns has one name for the whole instance rather than one per
    container.

    The `dns_name_suffix` keyword of the ip drivers is kept, and is how an
    object with more than one address names them apart: the suffix is appended
    to the hostname the record is published under, so a second address of the
    same container answers to `<hostname><suffix>.<objectfqdn>`.

* **Changed keyword, `ip.netns.network`:**
    It names the om network the address is drawn from, as it does on `ip.cni`.
    An object attaches to a cluster network with one line:

    ```
    [ip#0]
    type = netns
    netns = container#0
    network = default
    ```

    The `dev`, `netmask` and `gateway` of the resource are read from that
    network when the configuration does not set them, and an empty `name` has
    the address allocated from it. An explicit value still wins, so a
    configuration setting them keeps working unchanged. `dev` is no longer a
    required keyword: a network names it.

    The keyword used to hold the address of the network, in dotted notation,
    which set the destination of the route `del_net_route` removes. That
    destination is the connected route the kernel adds along with the address,
    which is the address masked, and the keyword could name no other: the
    prefix length has always come from `netmask`. It is derived now. A value
    still in that form is reported as obsolete and ignored, and a value that is
    neither an address nor the name of a network is refused, naming the
    networks that exist.

* **Address allocation:**
    om allocates the addresses of its `bridge` and `routed_bridge` networks
    itself, rather than leaving them to the `host-local` cni plugin. A resource
    draws the same address every time it starts, from a hash of the object and
    the rid, so an object is not renumbered by a restart and the name it is
    published under keeps resolving to the same place. `host-local` allocates
    the first free address instead, which moves as the neighbours of an object
    come and go.

* **Collector DNS zone:**
    This feature of the collector, used by the ip driver for one of its provisioning methods, is deprecated.

* **The ip.netns driver mode no longer can be set by tags**
    The `mode` keyword must be used for mode setting.

### Pools

* **Changed behaviour, a pool is refused a volume its filesystem can not be made on:**
    The provision of a volume of a size its filesystem refuses, as an `xfs`
    of 64m where the xfsprogs of the node, 5.19 and later, ask 300MB, made
    the volume and failed on its mkfs, saying the usage of mkfs.xfs. The
    pool lookup of the provision asks mkfs.xfs, with `-N` on a sparse file
    of the size and the `mkfs_opt` of the pool, whether it makes the
    filesystem, and refuses the pool, before anything is made, with what
    mkfs.xfs says: "[drbd] xfs refuses a filesystem of 64mi on this node:
    Filesystem must be larger than 300MB.". A pool the lookup picks is one
    whose filesystem can be made. The other filesystems are not asked. A
    mkfs.xfs failing also says its first line in the error of the provision.

### Pool: drbd

* **Changed behaviour, the filesystem of a volume of a `drbd` pool is shared:**
    The pool gives the volume a filesystem with `shared = true`, and its
    zpool for a `zfs` one, whatever the `shared` keyword of the volume
    says: the drbd device is one filesystem the nodes replicate, formatted
    by the leader alone. A volume with no `shared = true`, as a
    `volume#1.pool = drbd` on a service of several nodes, got
    `fs#1.shared = false`, and its provision failed on the second node, on a
    mkfs of the drbd secondary. The `shared` keyword of the volume still
    decides who may claim it.

* **Changed behaviour, a volume not shared of several nodes is refused a `drbd` pool:**
    A volume of a `drbd` pool is the one drbd device the nodes replicate,
    which can not be an instance per node: a volume with no
    `shared = true` of an object of several nodes, as a
    `volume#1.pool = drbd` on a service of several nodes, got through the
    pool lookup, and its provision failed on the second node, which made
    its instance primary too ("Multiple primaries not allowed by config").
    The lookup now refuses it, before anything is made: "[drbd] makes
    shared volumes only: set shared=true on the volume of an object of
    several nodes", and a pool picked by the lookup is not a `drbd` one
    for such a volume. A volume of one node still takes it. The other pools
    with the `shared` capability, as the array ones, still serve a volume
    not shared, wasting what they share. A pool driver says its volumes
    are shared only by the `SharedOnly() bool` method of the
    `pool.SharedOnlyer` interface. When the volume names its pool, the
    lookup no longer lists the other pools as not matching the name.

### Driver: fs

* **Removed keywords:**
    * `size`
        Configure a disk.lv resource
        
    * `vg`
        Configure a disk.lv resource

* **`mnt` is an absolute path:**
    A relative mount point is refused by the configuration validation. It resolved against the working directory of whichever process ran the action, and the status never saw it mounted.

* **The unprovision wipes the signatures of the device:**
    v2 left the filesystem signature on the device, and v3 refuses to provision a filesystem on a device holding one (provision preflight), so a provision, unprovision and provision round trip needed `--adopt`. The unprovision of a filesystem now runs `wipefs --all --backup` on its device, when a provision of the resource made it on the node, on a block device not shared, and not as a btrfs subvolume, which shares its device. A device missing or shared is skipped with a log.

    The signatures wiped are kept in `/var/lib/opensvc/backup/wipefs/<namespace>/<kind>/<name>/<rid>/`, which a purge leaves, and the log names each file with the `dd` command restoring it. The next provision of the resource removes them.

    The group provision commands, as `om <path> fs provision`, take `--adopt`, as `instance provision` does.

### Driver: sync

* **Removed actions:**
    * `om foo sync drp`
    Replaced by `om foo sync update --target drpnodes`.

    * `om foo sync nodes`
    Replaced by `om foo sync update --target nodes`.

    * `om foo sync all`
    Replaced by `om foo sync update`.

* **`sync full` and `sync update`:**
    Now both accept a `--target nodes|drpnodes|node_selector_expr` flag.
    The peers selected are the ones the `target` keyword of the resource
    reaches, and a node selector expression selecting none of them is an
    error.

* **Changed Keyword:**
  * `max_delay` (a.k.a. `sync_max_delay`) default unit is changed from minutes to seconds, so all duration keywords use the same default unit. Set a explicit unit before migration.

* **A sync is sent from the node whose reference resources are up:**
    As in v2, the resources an object holds its data on or is reached by,
    every resource but the app, sync and task ones, must be up in aggregate on
    the node sending, and an object with none of them is not synced. `--force`
    sends from a node where they are warn. A standby node no longer sends its
    copy over the one of the active node when the object has no such
    resource.

* **`max_delay` defaults to the schedule:**
    Unset, a copy is stale once the first scheduled sync due after the last
    one is half a schedule period late, instead of the fixed 27 hours of v2.

* **The `update` and `full` actions are gated by `update_requires`:**
    v2 had a `<action>_requires` keyword per sync action. The one of the
    update, `sync_update_requires`, is renamed `update_requires`, and gates
    the `full` action too: a full copy is allowed where an update is.
    `sync_update_requires`, `sync_nodes_requires` and `sync_drp_requires` are
    read as aliases, the actions they gated being `update` now. A scheduled
    update is not scheduled while `update_requires` is not met.

* **The `sync_update` and `sync_full` actions are named `update` and `full`:**
    As `om <path> instance update` and `om <path> instance full` name them.
    The logs, the scheduled job list and the `OPENSVC_ACTION` environment
    variable of the triggers read `update` and `full`. Triggers testing
    `OPENSVC_ACTION` for `sync_update` or `sync_full` need updating.

* **A stop or a switch waits for the syncs running on the instance:**
    Stopped under a sync, the instance would hand the peers a copy the sync
    was writing. An orchestrated stop or switch now waits, in the new `wait
    syncs` monitor state, for the syncs running on the instance to end, for
    `wait_syncs_timeout` at most, 10 minutes by default. Past it, the stop
    fails and the instance keeps running, its monitoring on. No scheduled
    sync starts while an orchestration is in progress on the object.
    `--interrupt-syncs` on `stop`, `switch` and `instance stop`, or
    `interrupt_syncs` in the api, ends the syncs instead of waiting for them.
    A local `instance stop` finding a sync holding the object lock says so,
    and waits for it `wait_syncs_timeout`, or the lock timeout if longer, or
    the `--waitlock` given.

* **A shutdown, as the one of a drained node, interrupts the syncs:**
    It does not wait for the syncs running on the instance, and does not leave
    them sending to a peer that takes over: it ends them, the processes they
    started included, before stopping the resources. No scheduled sync starts
    on a node being drained.

* **New `log` keyword:**
    `log = true` logs the scheduled updates of the resource, as a run asked
    by a user is. It defaults to false.

### Driver: sync.rsync

* **`snap = true` copies a snapshot of the filesystem holding `src`:**
    v2 snapshotted the logical volume of the filesystem resource holding `src`, on Linux. The filesystem is now the
    one mounted deepest under `src`, whether a resource of the service mounts it or not, and it is snapshotted as a
    logical volume, thick or thin, as a btrfs subvolume, or as a zfs dataset. v2 copied `src` itself when it could not
    snapshot it; the update now fails. A filesystem mounted below `src` fails the update too, unless the rsync options
    keep the copy on one filesystem, as the default `-x` does: the snapshot does not hold it, and `--delete` would
    remove its copy on the peers. The snapshots are removed when the update ends, and the ones an interrupted update
    left are removed by the next, the status warning of them meanwhile.

* **The snapshots of the sync resources of an action are taken at one moment:**
    as v2 did, a sync update or full takes the snapshots of all its sync resources before the first transfer, so
    the copies of data spread over filesystems are of one point in time, whatever the drivers copying them: the
    snapshots a `sync.rsync` setting `snap` copies from, removed after the last transfer, the ones a `sync.zfs` or a
    `sync.btrfs` sends, kept as the base of its next update, and the ones a `sync.zfssnap` or a `sync.btrfssnap`
    keeps, which a `sync.zfs` of the same action then sends. A `sync.store` backup still takes its own. They
    are taken under a quiesce of the resources of the object that quiesce, as an app or a container setting `quiesce`,
    resumed as soon as the snapshots are taken, which v2 left to the `presnap_trigger` and `postsnap_trigger`
    commands. A snapshot failing fails the action before any transfer, unless its resource is optional. A thick
    volume holds the writes of its snapshot for the whole action rather than for its own transfer.
    The snapshot of a `sync.zfs` or a `sync.btrfs` no transfer sent, the action having failed before, is removed.
    `delay_snap = true` has a `sync.rsync`, `sync.zfs` or `sync.btrfs` resource take its snapshot just before its
    own transfer, as each did so far: the `delay_snap` tag v2 read on these becomes this keyword in the
    configuration migration. On a `sync.zfssnap` or a `sync.btrfssnap`, `delay_snap = true` has the snapshots taken
    in its own update, with no quiesce, as for hourly snapshots whose apps are not to be paused at each.

* **The scheduled updates of an object due at once run in one exec:**
    the update jobs of the sync resources of an object due in the same tick run as one `instance update --rid a,b`,
    each recording its own last run and last success, and held together when one of them is held, rather than one exec each, which met on the lock of the object,
    the later failing when the earlier lasted longer than the 30 seconds it waits for the lock. The snapshots of the
    syncs run together are taken at one moment. `validate config` warns of a sync copying a snapshot, a `sync.rsync`
    setting `snap`, a `sync.zfs` or a `sync.btrfs`, `delay_snap` not set, whose schedule differs from the one of the
    first, as their snapshots are taken in separate runs, and a run of a part of them names the ones it leaves out.
    A `sync.zfssnap` or a `sync.btrfssnap` keeps a schedule of its own, and is not warned of.

### Driver: sync.zfs

* **Each peer is synced from its own base snapshot:**
    The source no longer rotates the `<rid>.sent` and `<rid>.tosend` snapshots
    shared by all the peers. Each run takes a
    `<rid>.<YYYYmmddTHHMMSS.ffffffZ>` snapshot, for example
    `sync.1.20260928T154211.402318Z`, and sends each peer the
    changes since the newest snapshot the peer holds in common with the
    source, found by guid. A peer that missed runs catches up at the next
    one, and a peer failing no longer stops the others. The snapshots of an
    upgraded agent are used as the base of its peers, then destroyed once no
    peer needs them. Scripts reading the old snapshot names need updating.

* **New keywords `max_lag_age` and `max_lag_size`:**
    The source keeps the base snapshot of a lagging peer. Once the peer lags
    for longer than `max_lag_age` (default `24h`), or the snapshots kept for
    it hold more than `max_lag_size` (a size, or a percentage of the free
    space of the pool, default `20%`), the source destroys its base and stops
    sending to it. The resource status then warns with the command that syncs
    it again, `om <path> instance full --rid <rid> --target <peer>`. A peer
    holding snapshots with none in common with the source is also left
    alone rather than overwritten. A peer holding no snapshot of the
    resource is still sent a full copy without asking.

### Driver: sync.btrfs

* **Each peer is synced from its own base run, and a failover is synced incrementally both ways:**
    The source no longer rotates the `last`, `next` and `temp` snapshots shared by all the peers. Each run takes
    read-only snapshots in a run directory of its own, `<root of the filesystem>/.osync/<path>/<rid>/<YYYYmmddTHHMMSS.ffffffZ>/`,
    and sends each peer the changes since the newest run the peer holds in common with the source, the snapshots being
    matched by uuid and received uuid. So after a failover, the new source sends the old one its writes incrementally,
    and so does the failback: v2 sent a full copy whenever the source changed. A peer that missed runs catches up at
    the next one, and a peer failing no longer stops the others. The snapshots of an upgraded agent are not used: the
    first sync after the upgrade sends each peer a full copy, then deletes them.

* **A peer running the service is not replaced:**
    The destination subvolume of a peer is replaced by the run it receives, staged and then swapped in. A peer with its
    destination subvolume mounted is refused, as it runs the service.

* **New keyword `max_lag_age`:**
    The source keeps the base run of a lagging peer. Once the peer lags for longer than `max_lag_age` (default `24h`),
    the source deletes it and stops sending to it. The resource status then warns with the command that syncs it again,
    `om <path> instance full --rid <rid> --target <peer>`. A peer holding runs with none in common with the source is
    also left alone rather than overwritten, where v2 sent it a full copy. A peer holding no run of the resource is
    still sent a full copy without asking.

* **The root of the filesystem is mounted for the time of a sync only:**
    v2 mounted the root of the filesystem on `<var>/btrfs/<label>` and left it mounted, which kept the device busy for
    the stop of the service. A sync mounts it on a mount point of its own and unmounts it when it ends.

### Driver: sync.btrfssnap

* **The snapshots are taken where the subvolume is mounted:**
    A subvolume not mounted on the node, as on a node the service does not run on, is not snapshotted, and the
    resource status is `n/a` there. The snapshots are named as in v2, `<subvol>/.snap/<UTC datetime>Z[,<name>]`.

### Driver: fs.btrfs

* **New keywords `subvol` and `label`:**
    The subvolume to mount and the label of the filesystem have keywords of their own, which the sync resources
    reference rather than repeat: `src = {fs#1.label}:{fs#1.subvol}`. The subvolume is created when the resource is
    provisioned, as in v2. A `subvol=` option of `mnt_opt` is still read when the `subvol` keyword is not set; one naming
    another subvolume than the keyword, or a `subvolid=` option, is refused, and so is a `-L` option of `mkfs_opt` naming
    another label than the `label` keyword.

* **The label is not chosen by the provision:**
    v2 labeled the filesystem `<name>.<rid>` when it formatted it, and set the `dev` keyword to `LABEL=<label>`. The
    filesystem is now labeled with the `label` keyword, or a `-L` option of `mkfs_opt`, and the provision does not change
    the configuration.

### Driver: share.nfs

* **The `path` keyword takes the forms of the other paths of a service:**
    `<vol name>/<path>` in a vol of the namespace, and `volume#1:/<path>` or `fs#1:/<path>` under the mount point of a
    resource of the service, besides a path of the node. A path in a volume never leads above its mount point. A share
    is stopped even when its volume is no longer available, on the path it was exported from.

* **A namespace administrator may export a volume:**
    The `share` sections needed the root grant. A user holding none may now export the mount point of a volume, written
    `<vol name>` or `volume#<n>:/`, with the export options that keep the clients to it: `rw`, `ro`, `sync`, `async`,
    `wdelay`, `no_wdelay`, `subtree_check`, `no_subtree_check`, `secure`, `hide`, `root_squash`, `all_squash`,
    `no_all_squash`, `sec`, and `anonuid` and `anongid` other than 0. A directory in a volume is refused, as the
    namespace can turn it into a link out of the volume, and so are the other options, as `no_root_squash`, `fsid`,
    `crossmnt` or `nohide`.

* **A path exported to other clients only is down:**
    v2 reported a path exported to none of the clients of `opts` as `warn` when it was exported to another client. Such
    an export is not the resource's, and a stop leaves it in place, so the resource is `down`. A path exported to a
    client of `opts` with missing options, or not exported by the kernel, is `warn`.

### Driver: fs.directory

* **The `path` keyword takes the forms of the other paths of a service:**
    `<vol name>/<path>` in a vol of the namespace, and `volume#1:/<path>` under the mount point of a volume resource of
    the service, besides a path of the node, as a directory with a quota of its own in a volume shared by containers. A
    path in a volume never leads above its mount point. A path in another resource, as `fs#2:/<path>`, is refused, as
    a directory is itself a resource paths are written in.

### Driver: disk.crypt, disk.md, disk.raw, disk.vg, fs

* **A device can be the name of a vol of the namespace, or the id of a resource:**
    The `dev` of `disk.crypt`, the `devs` of `disk.md`, and the sources of the `devs` of `disk.raw` take the name of a
    vol, which stands for the device the vol exposes, as the `dev` of `fs` and the `pvs` of `disk.vg` did:
    `dev = data` encrypts the block volume a pool served. All five also take the id of a resource of the service,
    as `disk#1`, which stands for the devices it exposes, rather than a `{disk#1.exposed_devs[0]}` reference. A keyword
    naming one device needs a resource exposing one, and a resource can not name itself, directly or through others.
    The device of a vol that is not available, or of a resource not started, is not there: the resource is `down`, and
    its unprovision leaves the storage to the unprovision of the vol or the resource below.

### Driver: app

* **`environment`**
    Now keeps the variable names unchanged and accepts mixedCase.
    ```
    With:
      environment = Foo=one bar=2 Z=u
      
    Foo=one     was previously changed to FOO=one
    bar=2       was previously changed to BAR=2
    Zoo=u       was previously changed to ZOO=u
    ```

* **Removed environment variables:**
    The following variables are no longer added to process environment during actions:
	* `OPENSVC_SVCNAME`
	* `OPENSVC_SVC_ID`

* **Changed environment variables:**
    * `OPENSVC_ID`
      In 2.1, `OPENSVC_ID` was set to the object name (for example `foo` in `test/svc/foo`).
      In v3 , `OPENSVC_ID` is set to the `DEFAULT.id` value.
  
* **`kill` defaults to `tree`:**
    The default behaviour is now to kill all processes with the matching `OPENSVC_ID` and `OPENSVC_RID` variables in their environment, and the status is up while one runs.

    In 2.1 the default was `parent`, and both modes tried to identify the processes matching the start command in the process command line, and having the matching env vars, but this guess is not accurate enough as processes can change their cmdline via PRCTL or via execv.

    With `kill = parent`, the stop terminates, and the status looks for, the process the start command launched, which the start records by its pid. The processes it started are left running.

    An app relying on the 2.1 default to leave the processes it started running, for example a server starting a process per session, sets `kill = parent`.

* **Status**
    The instance container resources are no longer considered when evaluating if the instance is sufficiently started to execute the app checker. Services that have only a container resource as witness can add a `fs.flag`.

### Driver: task

* **`log` defaults to false:**
    In v2, the outputs of a task run were logged by default. They are logged
    with `log = true` only, which logs the scheduled runs of the task too.
    `om <path> config migrate` sets `log = true` on the tasks setting no
    `log` and reading none from the `DEFAULT` section, so a v2 task keeps
    its outputs logged: a task meant to run quiet sets `log = false`.

* **A container task logs its run output as a host task does:**
    With `log = true`, the stdout lines of the container are logged at info
    level and its stderr lines at warn level, at every run, read from the
    logs of the container after it exits. They were logged on the runs
    creating the container only, whatever `log` said.

* **A container task runs a container per run with `max_parallel` above 1:**
    As in v2, each run has a container of its own, named `<name>.<exec id>`,
    the `name` keyword or the default container name suffixed by the exec id
    of the run, which `om daemon exec list` shows. The container is removed at
    the end of its run, whatever its exit code, and such a task needs
    `rm = true`: a run of a task setting `max_parallel` above 1 with `rm`
    false, its default, is refused. A run finding the container of the task
    running, another run or one left behind, fails rather than counting as a
    run that succeeded.

### Object: sec

* **Removed actions:**
    * `om sec fullpem`
        The `fullpem` key is added to the sec by the `certificate create` action, in addition to `certificate`, `private_key` and `certificate_chain`.

### Logging

* **No more private log files:**
    The agent logs to journald instead. So the log entries attributes are indexed and can be used to filter logs very fast. Use `journalctl _COMM=om3` to extract all OpenSVC logs. Add OBJ_PATH=foo/svc/svc1 to filter only logs relevant to an object.

* **Log entries key changes:**
    * The `sc` log entries attribute is replaced with `origin=daemon/scheduler`.

    * The `origin=daemon` log entries attribute is replaced with `origin=daemon/monitor`.

* **Action logs reported to the collector:**
    The actions started by the daemon scheduler, as the scheduled task runs and sync updates, are no longer reported to the collector, and the `node.dblogcron` keyword is not supported.

* **Scheduled runs are logged on demand:**
    The jobs the daemon scheduler starts are not logged in the journal, unless
    the daemon runs with `--debug` or `--trace`, or the job asks it: the
    compliance runs, of the objects and of the node, always do, and the task
    runs and the sync updates do when their `log` keyword is true. A job not
    logged leaves its status, its exit code and the exec events.

### Heartbeat: relay

The v3 agent needs to address a v3 relay.

The v3 relay must have a user with the `heartbeat` grant that the client will need to use.
```
om system/usr/relayuser create --kw grant=heartbeat
om system/usr/relayuser key add --name password --value $PASSWORD
```

On the cluster nodes, store the relay password in a secret:
```
om system/sec/relay-v3 create
om system/sec/relay-v3 key add --name password --value $PASSWORD
```

And the heartbeat configuration:
```
[hb#1]
type = relay
relay = relay-v2
secret = 3aaf0dae606212349b7123eb8cc7e89b
```

Becomes:
```
[hb#1]
type = relay
relay = relay1-v3
username = relayuser
password = system/sec/relay-v3
```

Where the password is the value of the `þassword` key in `system/sec/relay-v3`.

### Arbitrator

* The new keyword `uri` replaces `name`.

* When the uri scheme is http or https, the vote checker is based on a GET request, else it is based on a TCP connect.
  When the port is not specified in a TCP connect uri, the 1215 port is implied.

  Examples:

      uri = https://arbitrator.opensvc.com/check
      uri = arbitrator1.opensvc.com:1215
      uri = arbitrator1.opensvc.com               # implicitly port 1215

* The new keyword `insecure` disables the server certificate validation when the uri scheme is https, the default is false.

* The `name* keyword is deprecated. Aliased to `uri` to ease transition.

* The `timeout` keyword is removed to avoid users setting a value greater than the ready period,
  which would let the service double start before the end of the vote.
  The internal timeout value is now set to a third of the ready period.

* The `secret` keyword is now ignored.

### Orchestration

* A purge unprovisions the instances whatever their provisioned state, as v2 did.

    A purge used to delete an instance read as not provisioned straight away. The provisioned state of an instance aggregates the resources having one, and a resource with none, as the container of an oci resource, may hold what only its unprovision releases: the container was left on the node, and a new object of the same name refused to provision.

    The unprovision of a resource recorded not provisioned stops it and skips its unprovisioner, as in v2: `om <path> instance unprovision` no longer runs the unprovisioner of such a resource, the record saying there is nothing it made to remove.

* An object leaving its unprovision to the sysadmin, `unprovision = false`, keeps what it uses from a purge and a delete.

    `unprovision = false` protected the object alone: a namespace purge, as `om 'ns/**' purge`, refused the service but deleted the cfg and the sec it installs keys from, and left half purged the vol its volume resource is, the service left broken, its volume naming stores that no longer exist.

    A purge or a delete of a cfg, a sec or a vol is now refused upfront, with a 409 naming the object using it and the nodes, while an object using it evaluates `unprovision = false` on a node where its instance is provisioned. Each node publishes, with the instance configuration, the objects the instance uses as it evaluates the configuration, so `unprovision@node` protects on the nodes it is set for: the datastores of the `install` lines, a pattern as `./sec/web-*` matching, of the `environment` references and of the deprecated `configs`, `secrets` and `*_environment` keywords, and the vol of each volume resource not disabled. A namespace-wide purge purges the other objects and reports each refusal. An instance freed by hand and declared so with `om <path> instance unprovision --state-only` protects nothing any more.

    The refusal holds whoever asks, a namespace admin included, who could purge or delete any object of the namespace before: the object protecting a datastore may live in another namespace the datastore is shared with, and the refusal names it.

    The unprovision or the purge of a vol a child instance holds, provisioned on its node with `unprovision = false`, no longer waits for that child, which no orchestration would unprovision: it ends `unprovision failed` or `purge failed`, the orchestration error saying the child and the way out. It used to wait until the client gave up, `om <vol> unprovision --wait` after 5 minutes.

* A start asked of a frozen object no longer unfreezes it.

    In v2 and in earlier v3, `om <path> start` on a frozen instance removed the freeze and then started. The object ended up started and unfrozen, so a freeze an operator had set was discarded to serve the request.

    It now starts the instance and leaves the freeze as it was found. Freezing means the daemon may not act by itself, which it still does not: a frozen instance is never started by the HA orchestration, and a frozen node is passed over when choosing where to start. What changes is only the start a user asked for, which is honoured rather than used as a reason to thaw.

    Scripts that relied on `start` to clear a freeze must now ask for it: `om <path> unfreeze && om <path> start`. Note also that `om <path> start --wait` no longer waits for the object to be unfrozen, only for it to be up.

* Freezing and unfreezing are now purely operator decisions. No orchestration sets or clears the frozen flag.

    A stop used to freeze every instance of the object, which is how it kept the HA orchestration from starting it back. Creating an object froze it, a configuration fetched from a peer arrived frozen, and a provision unfroze. An operator could no longer tell their own freeze from one of those, and, since a start no longer thaws, an object that had been stopped and started again ran on with its failover and its resource restart silently disabled.

    All of them now use a flag of their own: the instance is flagged **stopped on purpose**, which the daemon reads as "do not start this on my own initiative", and nothing else. `om <path> print status` shows it as `stopped`, `om mon` as a `=`, and the instance status carries it as `stopped_at`. It is a flag file in the instance var directory, like the frozen flag, so it survives a daemon restart and a reboot.

    The flag is raised by `om <path> stop`, by `om <path> instance stop`, and when an object is created or its configuration lands on a node that had no instance of it. It is lowered by a start, a restart, a switch or a provision the user asks for — on every instance of the object, so the ones that stay down are still failover candidates — and by the instance being seen up again.

    What does not change: `monitor_action = freezestop` still freezes, which is its point, and a node shutdown still freezes the node.

    On upgrade, instances frozen by an older version's stop or create stay frozen, and nothing lifts those freezes any more. Run `om <selector> print status` to find them, and `om <path> unfreeze` on the ones you did not freeze yourself.

* A provision off the placement leader leaves the instance as it found it.

    A provision without `--leader` and without `--disable-rollback` ends by stopping what it started, so the leader is the one to start the object. v2 rolled back the starts of the provision; earlier v3 stopped the whole selection, as a stop asked by the user would: the instance was flagged stopped on purpose, a resource provisioned with `--rid` was flagged stopped (`X`), and a resource provisioned with `--rid` on a running instance was stopped there.

    The stop ending a provision is now a step of it, and flags nothing. It stops only the resources the provision found down, and nothing at all on an instance that was running before it, judged on the resources provisioned already, so a resource added to a running instance is provisioned and left started.

* A node coming back from down adopts only a freeze of the cluster or of an object.

    In v2 and in earlier v3, a daemon joining the cluster froze the node when any peer node had been frozen while it was down, and froze an ha instance when any peer instance had. A node frozen alone for its maintenance froze its peers as they rebooted, and a freeze the daemon took on its own, at the end of a rejoin grace period, spread from node to node through their restarts. A daemon restart also published the node as frozen since its start until it had read its frozen flag, so the daemons restarting with it, as `om daemon restart --node='*'` does, froze on a freeze nobody asked for.

    A node now adopts a freeze of the whole cluster, `om cluster freeze`, and an instance a freeze of the whole object, `om <path> freeze`, that a peer took while the node was down. A node or an instance frozen alone, with `om node freeze` or `om <path> instance freeze`, by a drain, at boot, or by the daemon on its own, stays the only one frozen, and so does a freeze adopted. The node and instance statuses say which a freeze is in `frozen_scope`: `cluster` or `node`, `object` or `instance`.

    On upgrade, the flags of the freezes taken before say nothing of their scope, and read as freezes of the node or the instance alone: a node down across the upgrade does not adopt them.

* An orchestration says how it went, and is waited on by its id.

    `ObjectOrchestrationEnd` and `NodeOrchestrationEnd` carry `failed` and `error`, and the orchestration table records them: an orchestration ends when every node is done with it, whether it did what was asked or gave up, so the end was not a verdict and every client had to read the states back and judge for itself. Any node answers, the one that accepted the orchestration from what it published and the others from the state each instance monitor drops the orchestration id with.

    A request the monitor refuses no longer takes the id its requester was handed. Whether the id was taken on used to be decided by whether anything had changed the monitor in the same pass, which is not the same thing: a start asked right after a create, refused because the peer monitors were not known yet, left the monitor naming an orchestration that never ran, with no global expect to reach and so nothing to end it, and every later request on that object was refused as "already in progress" until an `om <path> abort` cleared it.

    A node request that changes nothing, which is what an abort with nothing to abort is, is now refused with its reason rather than accepted silently: the id its requester was handed named an orchestration nobody would ever hear of, and a client waiting on it waited for the whole of its patience. The object monitor already answered this way.

    `om daemon orchestration wait <id>`, `om daemon session wait <id>` and `om daemon exec wait <id>` wait for one to end and report how it went, exiting non-zero when it failed. The daemon holds the request until then — the `wait` query parameter of `GetDaemonOrchestration`, `GetDaemonExec` and `GetDaemonExecs` — and answers 408 when the wait expires with the work still running. One request is held for an hour at most, and a longer wait is that request asked again: what is waited for outlives it, so asking again resumes the wait rather than restarting it. A wait command asked for a duration that is not positive is refused. An orchestration is answered by any node, so a client that reached the cluster through a floating address follows one wherever the address now points.

    `om <path> <action> --wait` and the node actions that wait (`om cluster freeze|unfreeze --wait`, `om node drain|abort --wait`) now wait this way instead of watching the event stream, the object actions for the event that ends the orchestration and the node ones for a node monitor state to go by. An end event missed is missed for good, which is what made a slow or reconnecting client wait for something that had already happened; the orchestration outlives the request in the daemon, which answers late askers with the same verdict. The per-action assertions the wait used to make on the object status are gone with it: they were a second description of what the daemon already knows, and they went stale twice, waiting for a freeze a stop no longer sets and for a thaw a provision no longer does.

* `orchestrate = start` starts the object when its node comes up.

    The value was documented but never implemented: the daemon only ever started an object on its own when `orchestrate = ha`, so an `orchestrate = start` object stayed down after a reboot, whatever it was running before.

    It now starts the object on the first daemon start that follows a node boot, and moves it nowhere afterwards. A failover object is started if it does not already run elsewhere and the local node is the natural placement leader. A flex object is started if fewer than `flex_target` instances are up and the local node is one of the `flex_target` first natural placement leaders. Outside of that boot, nothing: an instance that goes down is not restarted, and `flex_target` is not chased.

    The natural placement leader is asked, and not the leader among the instances that could start now, which is what the ha orchestration asks: handing the object to a peer because this node cannot take it is a failover, which is the half of `ha` that `orchestrate = start` does not want. A frozen node, a frozen instance and an instance flagged stopped on purpose are all left alone, so a stop asked before a reboot outlives it.

* Flex
  * A `flex_target` value under `flex_min` is forced to `flex_min`. A warning is logged.
  * A `flex_target` value above `flex_max` is forced to `flex_max`. A warning is logged.
  * The `flex_target` value default is the value of `flex_min`.
  * The `flex_min` value default is `1`.

## Enhancements

### Core
    
* The `set` and `unset` commands are complemented by `update --set ... --unset ... --delete`. This new command allow to have a single commit for different kind of changes. The set and unset commands are now hidden so users don't get tempted to use them anymore.
    
* New placement policy `last start`. Use the mtime of `<objvar>/last_start` as the candidate sort key. More recent has higher priority.

* Add --quiet to disable both the progress renderer and the console logging

* New fields in print schedule json format: node, path

* The `monitor_action` now accepts a secondary action, allowing the very useful `freezestop reboot` configuration.

* The `om node update ssh keys --node=...` command is deprecated in favor of `o[mx] cluster ssh trust` (configure the trust mesh on all cluster nodes) and `o[mx] node ssh trust` (trust the node's peers)

* New `o[mx] cluster enroll --node <addr> --token <path>` command, moving a node from its cluster to another one
  without a shell on that node.

    The command is run against a node of the target cluster, and posts to the new `POST /cluster/enroll` endpoint. 
    The token is an access token with the join role, created on the node to enroll: its `ca` claim is the trust anchor for that node certificate, and it authenticates the order the target cluster then posts back to it, which forks a `om cluster join` in the background. Only a token carrying the join role holds that claim, so a root token is not enough and no certificate chain is added to a root-only token.

    The node to enroll must be a single node cluster. Enrolling a node that still has peers is refused with a 
    409: nothing in the join flow tells them to drop it from their `cluster.nodes`, so they would keep it forever.

    The `--join-addr` gives the location the enrolled node must use to reach the target cluster, for a node that cannot
    resolve the target nodenames. It is refused when the cluster certificate is not valid for that host, so a mismatch
    is reported by the command instead of failing later inside the join running on the enrolled node. It defaults to a 
    name the certificate is valid for.

    Use `--wait` to block until the enrolled node heartbeat beats in the target cluster, which is what proves the
    join completed. Without it, the command returns as soon as the node has accepted the order.
    Beware, the node is drained: a single node cluster has nowhere to relocate its instances, so they are stopped, stay
    down, and removed from config.

* New `o[mx] cluster evict --node <node>` command, removing a node from the cluster without a shell on that node.

    The command is run against a node that stays, and posts to the new `POST /cluster/evict` endpoint. That node
    orders the node to evict to leave, through the new `POST /node/name/{nodename}/daemon/action/leave` endpoint,
    which forks a `om cluster leave` in the background.

    The node to evict must be drained, and is refused with a 409 when it is not: nothing in the leave flow stops what
    it still runs, so its instances would stay up on a node the cluster no longer knows about, free to start a second
    time elsewhere. Drain it first with `om node drain --node <node> --wait`.

    Evicting the node the command is posted to is refused: it would have to order itself to leave, and a leave needs a
    peer to be removed by. Post to one of its peers instead.

    The `--credential` names a file holding the `<username>:<password>` of a user to create on the evicted node once
    it is alone. That node ends up with a cluster secret of its own, so no user, token or certificate of the cluster
    it left reaches its api anymore: without this, the api is only reachable from a root shell on that node, through
    the unix socket. The user is created in the `system` namespace, with the `root` grant.

    Use `--wait` to block until the cluster nodes are updated. Beware, that only says the cluster dropped the node:
    the daemon restart and the user creation happen afterwards, on a node this cluster no longer observes.

* `ox context login` logs in at the openid issuer the cluster trusts, when it trusts one: in the browser of the machine, the issuer redirecting to `http://127.0.0.1:<port>/callback`, which the issuer must allow for the client the cluster names, or with a device code from a browser anywhere, when the machine has no browser or with `--device`. `--auth password` logs in with the password of the context user, as before. A context logging in at the openid issuer needs no user: `ox context add` takes no `--user` then, and the connection selector of the terminal ui offers it.

    The openid tokens are shared by the contexts whose clusters trust the same issuer and client: a context logging in, or used before any login, where a valid refresh token is cached needs no challenge. They are kept in the keyring of the session, else in a file encrypted with a key derived from a signature of an ed25519 or rsa key of the ssh-agent, else in a file only the user reads. `--cache keyring|agent|file` chooses, and `ox context list` shows the store and the issuer of each context.

* The `om cluster leave` command accepts `--credential <path>`, naming a file holding the `<username>:<password>` of a
   user to create once the daemon has restarted alone, for the reason `o[mx] cluster evict` does. The
   `OSVC_CREDENTIAL` environment variable is read when the option is not set. Without either, no user is created and
   the node api stays reachable from a root shell only.

* New `o[mx] cluster register` command, registering every cluster node on the collector in one call.

    The collector mints a registration id for a nodename, so a node cannot register on behalf of another: the command
    posts to the new `POST /node/name/{nodename}/action/register` endpoint of each node, and each node registers
    itself and stores its own id in its `node.uuid` keyword. A node already registered is registered again, with a
    new id.

    Each node registers in the background, so the command reports the order being taken, not the registration being
    done: a registration sends the initial asset, package and disk inventories, which takes longer than a request
    should be held open for. Follow it with the `ExecSuccess` and `ExecFailed` events carrying the answered exec id.

    The `--credential` names a file holding the `<username>:<password>` of a collector user, and the
    `OSVC_COLLECTOR_CREDENTIAL` environment variable is read when the option is not set, so the password never
    appears in the process table. Without either, each node registers with the id it already holds, as
    `om node register` without a user does. Use `--app` to name the app to register the nodes in.

    Beware, the credential is forwarded to every cluster node, which is what lets each one register itself.

* `o[mx] node register --node <selector>` registers the selected nodes, through the new register endpoint. The
    option was already offered, but no command behind it: it failed with `RemoteFunc is nil`.

* New `POST /cluster/register` endpoint, registering every node of the cluster of the requested api node on the
    collector. It forks a `om cluster register` in the background, so the HTTP response is sent when the command has
    been forked, not when the nodes are registered. Its optional `credential` parameter is handed to that command
    through its environment, never on its command line.

* The `om cluster join` command accepts `--addr` to reach the `--node` at an explicit location, for a node that cannot
   resolve the target nodename. Its `--token` names a file holding the token, and the `OSVC_JOIN_TOKEN` environment
   variable is read when the option is not set, so the token never appears in the process table.

### Daemon

* The daemon process name is changed from `/usr/bin/python3 -m opensvc.daemon` to `om daemon run`. Monitoring checks may need to adapt.

* A node reads the heartbeat messages of a node running a later version.

    A monitor state, an expected state, a status or a placement value a
    node has no name for is read as `unknown`, or `undef`, instead of failing
    the whole message, and a node whose message decrypts is counted alive
    whether or not it decodes, with a warning saying its data is not applied.
    A node used to find a peer running a later version dead as soon as the
    peer published a value it did not know, and the split action or a
    failover followed.

    An orchestration a node does not know is left to the nodes that do: the
    node does not adopt it, and reads as done to them.

    This holds from this release on, for the upgrades to later ones. To
    upgrade a cluster node by node, freeze it first (`om cluster freeze`),
    upgrade every node, and thaw it (`om cluster unfreeze`) once all run the
    same version.

* Add a 60 seconds timeout to `pre_monitor_action`. The 2.1 daemon waits forever for this callout to terminate.

* A switch or a takeover starts the destination with the resource files of the source.

    The resource files, as the definition of a kvm domain or the configuration of a lxc container, were fetched from an instance up only. A file changed shortly before a move is listed first by the status the source refreshes at the end of its stop, when no instance is up any more, and the destination started without it: "definition not found", start failed.

    The source stays the authority for its files while the orchestration that stopped it lasts. The destination waits, in the new `wait files` monitor state, to hold the files the source lists in the version it lists, compared by checksum, and starts once they are fetched. Past one minute, its start fails, the log naming the files and the source.

* Earlier local object instance orchestration after node boot

    In 2.1 local object instance orchestration waits for all local object instances boot action done
    
    Now object instance <foo@localhost> orchestration only waits for <foo@localhost> boot action completed. Each instance has a last boot id.

* The daemon now resets the local_expect=started instance monitor state when a sysadmin stops a resource, preventing automatic resource restarts.

    In version 2.1, a partially stopped instance caused by executing om foo stop --rid xx could inadvertently be restarted by the resource monitoring subsystem.

* The instance resource info is reported to the collector by the collector speaker, like the instance status already was.

    Every node used to post the resource info of its own instances straight to the collector. The refreshing node now only signals its peers, and the speaker fetches the key-values and reports them on its own throttled schedule, so a cluster talks to the collector through a single node and coalesces what it sends.

* The instance actions are reported to the oc3 collector, with their log lines.

    The begin and the end of an instance action are sent to the oc3 feeder `/api/instance/action`, the end with the log lines of the action, info level and above, read from the journal of the node it ran on by `EXEC_ID` and `OBJ_PATH`. As the resource info, they go through the collector speaker: the node running the action keeps the begin and the end in `<var>/node/collector/action_pending/`, and announces them to the speaker until it acknowledges them, so no report is lost to a daemon down during the action, to a speaker change, or to a collector down. A report not acknowledged within 24 hours is dropped.

    A restart, or a provision and the stop ending it, report once. The actions started by the daemon scheduler, and the actions of volatile or disabled objects, are not reported. `node.dblog = false` disables the reports.

    The speaker names the node an action ran on, and the node of an instance resource info, as `nodename`: an oc3 feeder api 3.0.5 or later is required to file them under that node rather than under the speaker.

    The new `collector.action_batch` (default `100`) and `collector.action_log_timeout` (default `10s`) keywords tune the sends, and `collector.timeout` bounds each of them.

* A collector down no longer floods the daemon log.

    Each feed of the collector speaker, the daemon status, the resource info, the instance config and the action logs, logs its failing sends at debug level, and warns once, then at an interval doubling from 10s up to 1 hour, with the count of items pending. A feed sending again tells the collector accepts it again.

    The resource info, instance config and action log sends stop at the first failure, keeping their queue for the next tick, so a collector down costs one send per feed and tick instead of one per queued item. A 4xx response refuses an item for good: it is dropped with a warning instead of being sent again.

* New prometheus metrics of the collector speaker, on `/metrics`:

    * `opensvc_collector_requests_total{feed,code}`: the collector calls, by feed (`daemon_ping`, `daemon_status`, `daemon_change`, `resource_info`, `object_config`, `instance_action`) and status code, `error` for a call without response. Each call carries one item, so its rate is the push rate.
    * `opensvc_collector_pending{feed}`: the items the speaker holds for the collector, what piles up while it is down or not configured yet. Zero on the other nodes.
    * `opensvc_collector_action_pending_files`: on every node, the local instance actions whose begin or end the collector did not acknowledge yet. Summed over the cluster, the action backlog, speaker or not.

    ```
    # push rate accepted by the collector, and backlog
    sum by (feed) (rate(opensvc_collector_requests_total{code="202"}[5m]))
    sum by (feed) (opensvc_collector_pending)
    ```

* The multicast and unicast heartbeats run on IPv6.

    An IPv6 multicast group, as `ff02::1:4141`, did not resolve, and an IPv6 unicast address was dialed, listened on and allowed as `addr:port`, which only an IPv4 address can be written as: the heartbeat never started, or refused all its peers. The addresses are now written `[addr]:port`, and a peer address written in any of its forms, as `FD01:0:0:0::12`, is allowed.

    An IPv6 multicast group is joined on the interface `intf` names, which it requires on every node of the heartbeat: a cluster configuration setting one without, or naming a zone in the group (`ff02::1:4141%eth0`), is refused. An IPv6 link-local unicast address, as `fe80::12%eth0`, is not supported and is refused too.

    A heartbeat whose configuration its driver refuses is listed by `om daemon hb list` as failed, with the error as an alert of its streams, and is tried again every 30 seconds. It was not listed at all.

* A heartbeat stream failing its start is listed failed with the error as an alert, and a stream stopped by `om daemon hb stop` is listed stopped while its section stays: both stayed listed after their section was deleted, until the daemon restarted.

* Two unicast heartbeats listening on the same port of an address both listen on, on a node of both, are refused by the cluster configuration check, as `hb#1` and `hb#u5` both on the default port 10000.

    The rx of the second could not bind, and its tx was seen beating, its frames received by the rx of the first: `om daemon hb list` showed a heartbeat half healthy while the cluster had one network path less. Give the second another `port`, or another `addr` on each node. A cluster configuration already holding such a pair refuses the next writes until it is fixed.

* A disk heartbeat beats on a disk that held something else before it was signed.

    `om daemon hb sign` wrote the header page only: the metadata area kept what the disk held, as a filesystem, and the nodes took any page not starting with a zero as a slot held, claiming slots past the end of the disk, every write failing, with no alert. The sign now zeroes the metadata area, `max_slots` pages of 4 KiB, of a disk with no heartbeat header, and refuses one holding another signature, as a filesystem or a lvm physical volume, unless `--force`: the `force` parameter of `POST /api/node/name/{nodename}/daemon/hb/name/{name}/action/sign`, which answers 409. A disk with a heartbeat header keeps its slots, and the ones of the other clusters sharing it. `om daemon hb wipe` zeroes the metadata area with the header, so a sign after it starts from free slots. A disk smaller than the metadata area and 1 MiB per node, plus 1 MiB, is refused by the sign, and fails the start of the streams.

    The streams use the slots whose data fits on the disk only, read at each claim, and take a page naming no node, as what a filesystem left, as free. A transmitter failing to write, or to claim a slot, is listed failed with the error as an alert, and its peers not beating at once; it was listed running with no alert, the error logged at each interval. The slot a stream writes or reads is listed once claimed or read: it stayed the one of the start, `slot 0` or `[?]`.

    A `dev` of `/dev/dm-<n>` is refused, as in v2, its number changing across reboots, and a `/dev/sd<x>` one is warned of: both checks were inverted, and accepted any path.

### sec

* Add "o[mx] key rename --name old --to new" commands

### svc

* Support kvm live migration with data on `disk.disk` and `disk.drbd`. The commands to trigger a live migration are

    om svc1 switch --live
    om svc1 takeover --live

### Driver
#### disk.sgcp_nfs_cg, fs.sgcp_nfs, ip.sgcp_dnsalias

* New `OSVC_SGCP_CACHE` environment variable to override the sgcp api cache policy.

    By default, the api results are served from a local cache to:

    * the status evaluations run by the daemon scheduler, so the scheduler does not load the provider api.
    * the status evaluations run by an action with a resource selection that neither includes the sgcp resource
      nor requires it via a `<action>_requires` keyword of a selected resource, like `om foo app start`, as the
      action does not depend on it. An action with `--to` is not a resource selection.

    Every other action, an operator status, an action on or requiring the sgcp resource, or the status evaluation
    of the sgcp resource object by an action on another object (e.g. the hard affinity checks of a start) first of
    all, reads the api again.
    The variable overrides this default whatever the action:

    * `1`: serve the cached values, e.g. for tests or repeated manual status checks.
    * `0`: never serve the cached values, the daemon scheduler included, e.g. to debug a stale status.

    Any other value keeps the default policy, with a warning in the resource status.

    A cached value is only served while younger than the `cache.ttl_seconds` value from the sgcp configuration
    file, and a zero ttl disables the cache, whatever `OSVC_SGCP_CACHE` says.

    Set it in `/etc/default/opensvc` or `/etc/sysconfig/opensvc` for the daemon, or in the environment of a single
    command.

## Upgrade from b2.1

### Activation on boot

* systemctl enable --now opensvc-server

### Cluster Config

* Need to set explicitly the `cluster.name` because the v3 daemon will generate a random cluster name if none is set:

    ```
    # Ensure cluster.name is defined before upgrade to v3
    om cluster set --kw cluster.name=$(om cluster eval --kw cluster.name)
    ```

* Rename the stonith sections `cmd` option to `command`. Backward compatibility is implemented.

* `om cluster config migrate` and `om node config migrate` write the cluster and node configurations in the shape om3 reads them in: the keywords under a former name, `ips_per_node`, `listener.openid_well_known`, the `brocade` schedule, and the removal of what om3 no longer reads. `--dry-run` prints the changes first, and the help lists the rules.

### DNS

* Reinstall system/svc/dns if installed. Make sure the recursor and server configuration in system/cfg/dns are reapplied (allow-from is often customized).

### Network

* Flush iptables rules created by om2. om3 now configures the firewall using nft only.

* The nft rules moved to the `osvc` table, one per address family. They used to
  go in `nat` and `filter`, where the base chain om adds sits on a hook and a
  priority the standard chain of those tables already uses, which makes them
  unrepresentable to the iptables compatibility layer: `iptables -t nat -S`
  answered ``table `nat' is incompatible, use 'nft' tool``, and every firewall
  driver reaching the ruleset through iptables went blind on them. netavark is
  one of those, so no podman container of a podman-built network could start on
  a node `om net setup` had run on.

  A setup deletes the chains left in `nat` and `filter` by an earlier om, so a
  node converts itself the first time it runs one.

* Change `ips_per_node` to `mask_per_node`. The former was inadequate for large subnets (ipv6). For example, `ips_per_node=18446744073709551616` is easier expressed as `mask_per_node=64`. Backward compatibility is maintained for this release.


