# Errors

## Do not use github.com/go/pkg/errors

Use the standard "errors" and "fmt" packages instead, that supports error
wrapping since go 1.13.

The `%w` wildcard in `fmt.Errorf` format triggers the error wrapping.

## Position of %w in fmt.Errorf format

1/ %w at head

   Add detail to a generic error.
   Example:

	fmt.Errorf("%w: %s namespace does not exist", os.ErrExist, ns)

2/ %w at tail
   Hint about the codepath leading to the error, and the context of the error.
   Example:

	fmt.Errorf("Creating %s: %w", objectPath, err) 

## Do not capitalize error strings

https://google.github.io/styleguide/go/decisions.html#error-strings

## Do not capitalize cobra command Short description string

And do not terminate with a dot.

## Do not capitalize pflag description string

And do not terminate with a dot.

# Commands

## Name a command that shows things after what it renders

`list`, aliased `ls`, when the answer is a row per thing: a flat table whose
columns are selectable, that `-o json`, `-o tab` and `-o flat` reshape, and
that a script reads. Most of the tree is this.

`status` when the answer is a composed view of one subject, whose layout
carries meaning that rows cannot: the resource tree of `om <object> instance
status`, the node-column board of `om ccfg status`. Reformatting one of those
as a table would lose information.

The test is mechanical: a command whose renderer is a `tab=` column spec is a
listing, whatever its subject. `om daemon hb status`, `om daemon relay status`
and `om node relay status` were listings wearing the other name, and are
`list` now.

## Keep the name a renamed command answered to

Give the new name to the command, and build the old one from it with `Use`
overridden, the aliases cleared and `Hidden: true`. It stays out of the help
and out of the completion, and the scripts that type it keep working.

## ox asks the daemon, om reads the node

`om` runs on a cluster node. It reads `node.conf` and `cluster.conf`, it
registers the drivers, and it acts on what is in front of it.

`ox` does not. It drives a cluster through the api of its daemon, from a host
that may be a workstation with nothing of OpenSVC on it but the binary and a
context. So an ox command must not suppose it runs on a node:

- It must not open a configuration file, and must not reach for one through
  `object.NewNode()`, `object.NewCluster()` or anything else that loads one.
  On a workstation there is no file to open; on a node there is one, which is
  worse, because the command then works where it is written and nowhere else.
- It must not expect a driver to be registered. `core/driverdb` is linked by
  om and not by ox, so `array.GetDriver()` and its like answer nothing in ox,
  whatever the configuration says.
- It gets what it needs from the api, and the om command it emulates is the
  one that reads the files. `ox array list` calls `GET /array`, where `om
  array list` parses the two configuration files.

A command that can only be served by reading the node is not an ox command.
There is no `ox array <name> <command>` for that reason: the driver of an
array runs where it is invoked, reaches the array over its own management
network, and reads its credentials from the configuration of a node. None of
the three is true of the host ox runs on.

Reaching for `core/object` in an ox command set is the sign to check. Its
types and its pure functions are fine, `object.Digest` naming a shape and
`object.PKCS` converting bytes; loading a configuration of the local host is
not.

# Rendering

## Do not use color.Set

`color.Set` is the imperative form of the fatih/color api: it writes the escape
sequence to the package output, which is the process stdout, as a side effect,
and returns the color to render with. A function composing a string therefore
leaves a bare, never reset sequence on the terminal ahead of whatever it
returns, and the first line rendered afterwards inherits it. That is how a
section holding a comment came out italic in `om <obj> config show`.

Use `color.New`. It builds the same color and writes nothing, and its `Fprint`,
`Sprint` and `SprintFunc` open and close the sequence around the text they
render.

## Paint where the output is

An escape sequence belongs to the code writing to the terminal, not to the type
carrying the value. A daemon type is published, read back by api clients and by
the tui, which paints cells of its own: it hands the state over, and the
renderer draws the icon standing for it.


# Drivers

## Name a package of shared driver code so it cannot be read as a driver

Every package directly under `drivers/` is named after the driver it
implements: `<group><name>`, as in `arrayhp3par` or `resipnetns`. A package
holding code several drivers share is placed and named by how far it is
shared:

- Code common to every driver of one group is named after the group alone, as
  `resip` is, which `resipcni`, `resiphost` and `resipnetns` all read. It stays
  in `drivers/`.
- A driver a family embeds is suffixed `base`, as `rescontainerocibase` is,
  which the docker and podman container and task drivers embed. It stays in
  `drivers/` too: it is a driver, and the drivers of its family are named after
  it.
- Code common to drivers of different groups goes in `drivers/shared/`, named
  after what it talks to and nothing else: `drivers/shared/hp3par` serves an
  array driver and a disk driver.

The point of the subdirectory is that a reader scanning `drivers/` sees
drivers. `drivers/hp3par` sitting between `arrayhp3par` and `resdiskhp3par`
reads as a driver of a group nobody declared, and `drivers/hp3parhelper` only
avoids that by spending a word of every call site on saying what the directory
should have said. Under `drivers/shared/`, the package is free to be named
`hp3par`, and `hp3par.ParseCSV` reads better than `hp3parhelper.ParseCSV` did.

The split also says something a reader can rely on: `core/driverdb` blank
imports every package of `drivers/` to register it, and never imports one from
`drivers/shared/`, because nothing there registers a driver.

## Name a package of test doubles after the package it fakes

A package holding the fakes for `foo` is named `footest`, as the standard
library names `httptest` and `iotest`. It sits next to `foo`.

# Events

## Document every event kind in the help of the event filter

A new event kind of the daemon bus, registered in `daemon/msgbus/messages.go`,
is listed in its group of `core/commoncmd/text/node-events/flag/filter`, the
help `daemon events` and `node events` show for `--filter`, in the same change.
Its struct comment says when it is published.

An operator writing a filter reads that list to know what to filter on: a kind
missing from it does not exist for them. `TestTheEventFilterHelpListsEveryKind`
compares the list with `msgbus.Kinds()` both ways, so a kind left out, or a
name listed that is no kind, fails the build. A kind registered but never
published, as `Exit`, is the one exception, named in the test.

## Give every event kind its text

A new event kind comes with its text, `daemon/msgbus/text/kind/<Kind>`, in the
same change: a first line saying what happened, then when it is published, by
what, and what a reader of the stream does with it. `daemon events doc` lists
the kinds by that first line, and shows the text of the ones named, with the
keys of their data read from the struct.

`TestEveryKindHasAText` compares the texts with `msgbus.Kinds()` both ways: a
kind with no text, or a text of no kind, fails the build.

# Statuses

## Answer an instance of standby resources only with a fs.flag

An instance with nothing up but standby resources is `standby`, on every node:
nothing in it tells the active one, but a drbd primary, which counts as up. So
it is never up, high availability does not count it as started, and its syncs
have no source. An object made of a logical volume, a drbd on it and an app is
such an one for the syncs only: they read neither the drbd nor the app, and the
logical volume is standby for the drbd.

This is decided, not a gap to close. The answer is in the configuration: a
`fs.flag` resource, which is not standby, holds a flag file on the node the
object runs on. Before changing what the statuses, the monitor or the syncs
read of the standby resources for such an object, see that a `fs.flag` does not
already settle it, and say so to the user where the case shows, as
`instance.IsReplicationSource` does.

# Data and api

## Name a map in the singular

A field holding a map is named in the singular, after one of its values:
`cluster.node.<node>.instance.<path>.status`, `node.pool.<pool>`,
`instance.<path>.monitor.resource.<rid>`. Read with its key, the path says
what it points at: the instance of a path on a node, not the instances of a
node. A field holding an array may be plural, as `scope` or `last_messages`
are lists.

The exceptions:

- A field mirroring a configuration keyword keeps the name of the keyword,
  plural or not, as `labels` does the `[labels]` section, and `parents` and
  `children` the keywords of the same names. A field holding what a keyword
  names elsewhere keeps that name too: the `labels` of an event are the same
  name and value pairs as the labels of a node or an object.
- A format taken from another tool keeps its names: the data of the
  compliance modules come from the collector, the result of an action on a
  disk of an array is the one v2 returned, which the collector stores.
- A name whose plural is not one: the `node_stats` of a store maps a node to
  its stats, as `stats` holds the stats of the store.

The same goes for the api paths: the segment an identifier follows is
singular, as in `/api/node/name/{nodename}` and
`/api/object/path/{namespace}/{kind}/{name}`. A path answering a list, with no
identifier after it, may be plural, as `/config/keywords` or `/sync/snapshots`.

The fields of the data the nodes exchange over the heartbeats are the public
format of the daemon: the web interface, the collector, the `ox template`
templates and the scripts of the users read them too, the collector without
an error on a key missing, as it reads the keys by name. Renaming one is a
change of the data format level of the nodes, see below, and of the major
version of the api, `info.version` in `daemon/api/api.yaml`: the readers
are made to read both names a release before.

## Bump node.DataCompat for a data format the nodes would misread

`node.DataCompat`, in `core/node/status.go`, is the level of the format of the
data the nodes exchange over the heartbeats: the node data of a full message,
and the events of a patch. Every message says it in its header, `data_compat`,
an agent before it saying none, which is level 1. It is not `node.Compat`,
which says what configurations the agent reads, for `om cluster config
migrate`.

Bump it in the change that makes a node misread the data of a node of the
level before, or the reverse: a key renamed or removed, a type changed, a value
meaning something else. A key added that an agent before ignores, read as
absent by the new agent, needs no bump.

Do not read both formats. A node reads the data of its own level only: the
body of a message of another level is not decoded, its sender is ignored, the
data applied of it kept as it was, and the new agent carries no code for the
format before. What an ignored peer runs is not known while the nodes run two
levels, so the daemon keeps them safe meanwhile: the ha orchestration of the
objects an ignored peer is in the scope of is paused, the node and object
orchestrations are refused but the abort and the upgrade, an ignored peer
heard still counts for the quorum, and `om cluster update pkg` upgrades the
nodes left all at once. The nodes exchange their data again once they all run
the new level. Say the bump in the CHANGELOG, as a cluster upgraded to it runs
in this reduced way for the time of the upgrade.
