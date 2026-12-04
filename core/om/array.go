package om

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/opensvc/om3/v3/core/array"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	commands "github.com/opensvc/om3/v3/core/omcmd"
	"github.com/opensvc/om3/v3/util/key"
)

var (
	cmdArray = &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "array",
		Short:   "manage storage arrays",
		Long: `An array is a backend storage provider for pools.

An array is an array#<name> section of the cluster configuration, or an
array object of the system namespace, system/array/<name>, its keywords in
the DEFAULT section, which root alone writes, and the keys its keywords name
from . key <key> held in the object, encrypted as the ones of a sec. An array
object replaces a section of the same name. om cluster config migrate
--arrays makes array objects of the sections.

A ceph array may also be an object of another namespace, <namespace>/array/<name>,
which its administrator writes: the nodes reach its monitors at the
addresses the endpoint rules allow for ceph, with its keyring, for the
rados pools of the namespace.

The array to act on is the one -s selects, or the path form names, as
"om system/array/freenas push". The commands of this command are the ones
every array has. The commands of the driver of the array, which differ from
one driver to the other, are under native: "om array -s freenas native"
lists them.`,
		Example: `  om array list
  om array -s freenas native
  om array -s freenas native add disk --name d1 --size 1g
  om system/array/freenas native add disk --name d1 --size 1g
  om array -s freenas push`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArrayCompat(cmd, args)
		},

		// The v2 form, "om array -a <array> add disk ...", reaches here
		// with words this command has no subcommand for: they are left
		// untouched, for the native commands of the array -a names to
		// parse. See runArrayCompat.
		DisableFlagParsing: true,
	}

	// cmdNodeArray is the "om node array" command of v2, which the
	// collector still queues its array actions as: a disk the collector
	// form allocates reaches the array proxy node as "om node array add
	// disk -a <array> ...". It is kept for them, and not offered.
	cmdNodeArray = &cobra.Command{
		Use:    "array",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArrayCompat(cmd, args)
		},
		DisableFlagParsing: true,
	}
)

func init() {
	root.AddCommand(
		cmdArray,
	)
	cmdNode.AddCommand(
		cmdNodeArray,
	)
	cmdArray.AddGroup(
		commoncmd.NewGroupQuery(),
		commoncmd.NewGroupOrchestrated(),
		commoncmd.NewGroupSubsystems(),
	)
	cmdArray.AddCommand(
		newCmdArrayList(),
		newCmdArrayNative(),
		newCmdArrayPush(),
	)
	addKindObjectCommands(cmdArray, "array")
}

// newCmdArrayNative returns the parent of the commands of the driver of the
// array -s selects: they differ from one driver to the other, so they are
// known only once the array is, and its driver parses the words after
// native.
func newCmdArrayNative() *cobra.Command {
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "native",
		Short:   "the commands of the driver of the array",
		Long: `The commands of the driver of the array -s selects, as the freenas driver
adds a disk, maps or resizes one: they differ from one driver to the other.
"om array -s <array> native" lists the ones of its driver.`,
		Example: `  om array -s freenas native
  om array -s freenas native add disk --name d1 --size 1g`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArrayNative(cmd, args)
		},

		// The words and options after "native" are the ones of the
		// driver of the array, and which driver that is is only known
		// once the array is. They are left untouched here, but for the
		// selector, and parsed once, by the command tree of that driver.
		DisableFlagParsing: true,
	}
	return cmd
}

// newCmdArrayPush returns the command pushing the configuration of the arrays
// to the collector, a command every array has: the arrays -s selects, every
// array when it is not set.
func newCmdArrayPush() *cobra.Command {
	var options commands.CmdArrayPush
	cmd := &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "push",
		Short:   "push the array configurations to the collector",
		Long: `Push the configuration of the arrays -s selects to the collector, every
array when it is not set. An array whose driver reports nothing to the
collector, as freenas or ceph, has nothing to push, which is no failure.`,
		Example: `  om array -s freenas push
  om system/array/freenas push
  om array push`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	addFlagsGlobal(flags, &options.OptsGlobal)
	return cmd
}

// runArrayNative runs the words of a command of the driver of the array the
// selector of the command line selects.
func runArrayNative(cmd *cobra.Command, args []string) error {
	selector, args, err := selectorFromArgs(args)
	if err != nil {
		return err
	}
	name, err := array.NameFromArgs(args)
	if err != nil {
		return err
	}
	switch {
	case selector != "" && name != "":
		return fmt.Errorf("the array is named twice: with -s and with --%s", array.FlagArray.Name)
	case name != "":
		return runArrayNamed(cmd, name, args)
	case selector == "" && commoncmd.SelectorNamespace == "":
		if len(args) == 0 || isHelpArgs(args) {
			return cmd.Help()
		}
		return fmt.Errorf("select the array with -s, as om array -s freenas native")
	}
	o, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return err
	}
	// An array of a namespace too, as "om array -s ns1/array/ceph native".
	item, err := oneArray(o.ListAllArrays(), selector)
	if err != nil {
		return err
	}
	ref := item.Path
	if ref == "" {
		ref = item.Name
	}
	drv, err := resolveArrayDriver(o, ref)
	if err != nil {
		return err
	}
	return runArrayDriver(cmd, drv, selector, args)
}

// runArrayCompat runs the v2 forms, "om array -a <array> add disk ..." and
// "om node array add disk -a <array> ...", which the collector queues its
// array actions as: the native commands of the array -a names. They are kept
// for them and not offered. A command line naming no array with -a is a
// command of om array it has none of, as a native command written without
// native, or the help.
func runArrayCompat(cmd *cobra.Command, args []string) error {
	name, err := array.NameFromArgs(args)
	if err != nil {
		return err
	}
	if name != "" {
		return runArrayNamed(cmd, name, args)
	}
	if _, rest, err := selectorFromArgs(args); err == nil {
		if word := firstWord(rest); word != "" {
			return fmt.Errorf("unknown command %q for %q: the commands of the driver of an array are under native, as om array -s <array> native %s", word, cmd.CommandPath(), word)
		}
	}
	return cmd.Help()
}

// runArrayNamed runs the native command of the array named, as -a names it:
// the array object of that name or path, or else the section of the cluster
// configuration, with or without the "array#" prefix, or the array whose
// name keyword it is. The -a option stays in the words handed to the driver,
// whose command tree takes it.
func runArrayNamed(cmd *cobra.Command, name string, args []string) error {
	o, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return err
	}
	drv, err := resolveArrayDriver(o, name)
	if err != nil {
		return err
	}
	return runArrayDriver(cmd, drv, name, args)
}

// resolveArrayDriver returns the driver of the array named: the array object
// of that name or path, which replaces the section of its name, or else the
// section of the cluster configuration, with or without the "array#" prefix,
// or the array section or object whose name keyword it is.
func resolveArrayDriver(o *object.Node, name string) (array.Driver, error) {
	if drv := o.Array(name); drv != nil && !drv.Path().IsZero() {
		return drv, nil
	}
	if p, err := naming.ParsePath(name); err == nil && strings.Contains(name, naming.Separator) {
		if p.Kind != naming.KindArray || p.Namespace != naming.NsSys {
			return nil, fmt.Errorf("no array object %s", name)
		}
		name = p.Name
	}
	ref, err := arraySection(o.MergedConfig().SectionStrings(), name, func(section string) string {
		return o.MergedConfig().GetString(key.T{Section: section, Option: "name"})
	}, object.ArrayObjectsNamed(name).StrSlice())
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(ref, "array#") {
		// The array object whose name keyword the name is.
		drv := o.Array(ref)
		if drv == nil {
			return nil, fmt.Errorf("array %s: the array object %s can not be read", name, ref)
		}
		return drv, nil
	}
	arrayType, err := o.MergedConfig().GetStringStrict(key.T{Section: ref, Option: "type"})
	if err != nil {
		return nil, err
	}
	drv := array.GetDriver(arrayType)
	if drv == nil {
		return nil, fmt.Errorf("no array driver found matching type %s", arrayType)
	}
	drv.SetName(ref)
	drv.SetConfig(o.MergedConfig())
	return drv, nil
}

// oneArray returns the one array of items the selector selects, with the
// -n/--namespace of the command: none selected, or more than one, is an
// error naming them. A name alone is the array of the system namespace of
// that name, as in the keywords naming an array, when there is one: an
// array of another namespace of the same name is named by its path.
func oneArray(items []object.ArrayItem, selector string) (object.ArrayItem, error) {
	l, err := commoncmd.SelectOfKind(items, naming.KindArray, commands.ArrayItemPath, selector)
	if err != nil {
		return object.ArrayItem{}, err
	}
	if len(l) > 1 && commoncmd.SelectorNamespace == "" && !strings.ContainsAny(selector, naming.Separator+"*?[,+!") {
		system := naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: selector}
		for _, item := range l {
			if commands.ArrayItemPath(item) == system {
				return item, nil
			}
		}
	}
	switch len(l) {
	case 1:
		return l[0], nil
	case 0:
		return object.ArrayItem{}, fmt.Errorf("no array selected by %q", selector)
	default:
		names := make([]string, len(l))
		for i, item := range l {
			names[i] = commands.ArrayItemPath(item).String()
		}
		return object.ArrayItem{}, fmt.Errorf("%d arrays selected by %q, select one: %s", len(l), selector, strings.Join(names, ", "))
	}
}

// selectorFromArgs returns the selector -s or --selector gives in args, which
// the native command, its options parsed by the driver of the array, does not
// parse, and args without it.
func selectorFromArgs(args []string) (string, []string, error) {
	rest := make([]string, 0, len(args))
	var selector string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			rest = append(rest, args[i:]...)
			return selector, rest, nil
		case arg == "-s" || arg == "--selector":
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("%s needs a value", arg)
			}
			if selector != "" {
				return "", nil, fmt.Errorf("the array is selected twice")
			}
			selector = args[i+1]
			i++
		case strings.HasPrefix(arg, "--selector="):
			if selector != "" {
				return "", nil, fmt.Errorf("the array is selected twice")
			}
			selector = strings.TrimPrefix(arg, "--selector=")
		case strings.HasPrefix(arg, "-s="):
			if selector != "" {
				return "", nil, fmt.Errorf("the array is selected twice")
			}
			selector = strings.TrimPrefix(arg, "-s=")
		default:
			rest = append(rest, arg)
		}
	}
	return selector, rest, nil
}

// firstWord returns the first word of args that is no option, nor the value
// of one, as pflag reads them: empty when there is none.
func firstWord(args []string) string {
	flags := pflag.NewFlagSet("array", pflag.ContinueOnError)
	flags.ParseErrorsWhitelist.UnknownFlags = true
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	flags.BoolP("help", "h", false, "")
	if err := flags.Parse(args); err != nil {
		return ""
	}
	if l := flags.Args(); len(l) > 0 {
		return l[0]
	}
	return ""
}

// isHelpArgs says the words ask for the help and nothing else.
func isHelpArgs(args []string) bool {
	for _, arg := range args {
		if arg != "-h" && arg != "--help" {
			return false
		}
	}
	return true
}

// runArrayDriver runs the words of an action of the driver of the array.
func runArrayDriver(cmd *cobra.Command, drv array.Driver, typedName string, args []string) error {
	if actioner, ok := drv.(array.Actioner); ok {
		// The words a help text has to show are the ones to type, so it
		// names the array the actions are of the way to write it.
		use := cmd.Root().Name() + " array -s " + typedName + " native"
		return array.RunActionsAs(cmd.Context(), use, actioner.Actions(), args, os.Stdout)
	}

	// A driver that has not declared its actions yet still builds and parses
	// a command tree of its own.
	return drv.Run(args)
}

// arraySection returns the array name designates, no array object having
// that name: the section array#<name>, or else the array section or the
// array object of the system namespace whose name keyword is name, as v2
// resolved it for the sections, objectsNamed being the paths of those
// objects. A symmetrix array is named after its serial number this way, the
// serial the remote half of an SRDF pair is reported with, and the collector
// names the array to act on with, as it names a pure or an xtremio array
// after the name it answers to on its api. A section migrated to an object
// keeps its name keyword, and the collector the name.
//
// It returns the section, or the path of the object. Two arrays having that
// name is an error rather than a pick of the first, which would act on an
// array the operator did not mean.
func arraySection(sections []string, name string, nameOf func(section string) string, objectsNamed []string) (string, error) {
	ref := name
	if !strings.HasPrefix(ref, "array#") {
		ref = "array#" + ref
	}
	if slices.Contains(sections, ref) {
		return ref, nil
	}
	matches := make([]string, 0)
	for _, section := range sections {
		if !strings.HasPrefix(section, "array#") {
			continue
		}
		if nameOf(section) == name {
			matches = append(matches, section)
		}
	}
	matches = append(matches, objectsNamed...)
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no array object %s, no section %s, nor array section or array object with name=%s", naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: strings.TrimPrefix(name, "array#")}, ref, name)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("array %s is ambiguous: %s all have name=%s", name, strings.Join(matches, ", "), name)
	}
}
