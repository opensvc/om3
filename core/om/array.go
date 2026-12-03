package om

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/array"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/util/key"
)

var (
	cmdArray = &cobra.Command{
		GroupID: commoncmd.GroupIDSubsystems,
		Use:     "array [NAME] [COMMAND]",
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
rados pools of the namespace.`,
		Example: `  om array freenas add disk --name d1 --size 1g
  om array freenas
  om array list`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArray(cmd, args)
		},

		// The words and options after "array" are the ones of the driver of
		// the array they name, and which driver that is is only known once
		// the array is. They are left untouched here and parsed once, by the
		// command tree of that driver.
		//
		// A global option therefore goes before the "array" word, where the
		// root command parses it.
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
			return runArray(cmd, args)
		},
		DisableFlagParsing: true,
	}
)

func init() {
	commoncmd.CmdWithArg(cmdArray, `NAME     The array to act on: the array object system/array/NAME, or else the section of the cluster configuration, with or without the "array#" prefix.`)
	commoncmd.CmdWithArg(cmdArray, `COMMAND  A command of the driver of that array. "om array NAME" lists them.`)
	root.AddCommand(
		cmdArray,
	)
	cmdNode.AddCommand(
		cmdNodeArray,
	)
	cmdArray.AddGroup(
		commoncmd.NewGroupQuery(),
	)
	cmdArray.AddCommand(
		newCmdArrayList(),
	)
	addKindObjectCommands(cmdArray, "array")
}

// arrayNameFromArgs returns the array a command line names, and the words of
// the action of its driver, empty when nothing names an array.
//
// The array is named as the first word, which is the form to write, or with
// the option the command was born with. Named with the option, the first word
// is the first word of the action, as in the v2 form "array add disk -a
// <array>" the collector queues its actions as, unless it names an array too,
// which is a mistake rather than a precedence question: picking one of the
// two would act on an array the operator did not read on the command line.
// The option stays in the words handed to the driver, whose command tree
// takes it.
func arrayNameFromArgs(args []string, isArray func(string) bool) (string, []string, error) {
	flagName, err := array.NameFromArgs(args)
	if err != nil {
		return "", nil, err
	}
	argName, rest := array.NameFromFirstArg(args)
	switch {
	case argName != "" && flagName != "" && isArray(argName):
		return "", nil, fmt.Errorf("the array is named twice: as an argument and with --%s", array.FlagArray.Name)
	case flagName != "":
		return flagName, args, nil
	case argName != "":
		return argName, rest, nil
	default:
		return "", args, nil
	}
}

func runArray(cmd *cobra.Command, args []string) error {
	o, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return err
	}
	arrayName, args, err := arrayNameFromArgs(args, func(name string) bool { return hasArraySection(o, name) })
	if err != nil {
		return err
	}
	if arrayName == "" {
		// Nothing names the array whose driver would say what the other words
		// mean, so there is nothing to hand them to.
		return cmd.Help()
	}
	// The name as it was typed is the one a help text shows, so what it
	// prints is a command the reader can type back.
	typedName := arrayName
	if drv := o.Array(arrayName); drv != nil && !drv.Path().IsZero() {
		// The array object system/array/<name>, or the one its path
		// names, replaces the section of its name.
		return runArrayDriver(cmd, drv, typedName, args)
	}
	arrayName, err = arraySection(o.MergedConfig().SectionStrings(), arrayName, func(section string) string {
		return o.MergedConfig().GetString(key.T{Section: section, Option: "name"})
	}, object.ArrayObjectsNamed(arrayName).StrSlice())
	if err != nil {
		return err
	}
	if !strings.HasPrefix(arrayName, "array#") {
		// The array object whose name keyword the name is.
		drv := o.Array(arrayName)
		if drv == nil {
			return fmt.Errorf("array %s: the array object %s can not be read", typedName, arrayName)
		}
		return runArrayDriver(cmd, drv, typedName, args)
	}
	arrayType, err := o.MergedConfig().GetStringStrict(key.T{Section: arrayName, Option: "type"})
	if err != nil {
		return err
	}
	drv := array.GetDriver(arrayType)
	if drv == nil {
		return fmt.Errorf("no array driver found matching type %s", arrayType)
	}
	drv.SetName(arrayName)
	drv.SetConfig(o.MergedConfig())
	return runArrayDriver(cmd, drv, typedName, args)
}

// runArrayDriver runs the words of an action of the driver of the array.
func runArrayDriver(cmd *cobra.Command, drv array.Driver, typedName string, args []string) error {
	if actioner, ok := drv.(array.Actioner); ok {
		// The words that reached here are the words a help text has to show,
		// so it names the array the actions are of.
		use := cmd.CommandPath() + " " + typedName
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

// hasArraySection is true when an array object of that name or path, or an
// array section of the node or cluster config of that name, given with or
// without the "array#" prefix, exists.
func hasArraySection(o *object.Node, name string) bool {
	if drv := o.Array(name); drv != nil && !drv.Path().IsZero() {
		return true
	}
	if !strings.HasPrefix(name, "array#") {
		name = "array#" + name
	}
	return o.MergedConfig().HasSectionString(name)
}
