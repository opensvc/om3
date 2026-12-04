package zfs

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/command"
)

var (
	// vdevGroupRegexp matches the lines of a pool configuration naming a
	// group of vdevs, and not a device: a mirror, a raidz or a draid, a
	// replacing or a spare in progress, and the classes of devices.
	vdevGroupRegexp = regexp.MustCompile(`^(mirror|raidz[0-3]?|draid[0-3]?[^ ]*|replacing|spare)(-[0-9]+)?$|^(logs|cache|spares|special|dedup)$`)

	// vdevDirs are the directories zpool import finds devices in, by the
	// name it lists them with, in the order it searches them.
	vdevDirs = []string{"/dev/disk/by-vdev", "/dev/disk/by-id", "/dev/disk/by-path", "/dev/mapper", "/dev"}

	// vdevExists is os.Stat, replaced by the tests.
	vdevExists = func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}
)

// ImportableVDevPaths returns the paths of the devices of the pool, not
// imported on this node, as zpool import scanning the devices finds them: a
// node that never imported the pool knows its devices this way alone.
func (t *Pool) ImportableVDevPaths(ctx context.Context) ([]string, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("zpool"),
		command.WithVarArgs("import"),
		command.WithBufferedStdout(),
		command.WithLogger(t.Log),
		command.WithCommandLogLevel(zerolog.DebugLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.DebugLevel),
	)
	// zpool import exits 1 when it finds no pool to import, which is an
	// answer: no device of this pool.
	b, _ := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	names, err := parseImportable(b, t.Name)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		p, err := resolveVDev(name)
		if err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, nil
}

// parseImportable returns the names of the devices of the pool name in the
// output of zpool import, none when the output lists no such pool. Two
// importable pools of that name are an error: which is the one to reserve
// is not known.
func parseImportable(b []byte, name string) ([]string, error) {
	var (
		names    []string
		found    int
		inPool   bool
		inConfig bool
	)
	scanner := bufio.NewScanner(bytes.NewReader(b))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if v, ok := strings.CutPrefix(line, "pool:"); ok {
			inPool = strings.TrimSpace(v) == name
			inConfig = false
			if inPool {
				found++
			}
			continue
		}
		if !inPool {
			continue
		}
		if strings.HasPrefix(line, "config:") {
			inConfig = true
			continue
		}
		if !inConfig || line == "" {
			continue
		}
		words := strings.Fields(line)
		switch {
		case words[0] == name:
			// The root of the tree.
		case vdevGroupRegexp.MatchString(words[0]):
		default:
			names = append(names, words[0])
		}
	}
	if found > 1 {
		return nil, fmt.Errorf("zpool import lists %d importable pools named %s: import the one to use by its id", found, name)
	}
	return names, nil
}

// resolveVDev returns the path of the device zpool import lists by name: a
// path as it is, a name in the first directory holding it, of the ones zpool
// import searches.
func resolveVDev(name string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}
	if strings.Contains(name, "/") || name == "." || name == ".." {
		return "", fmt.Errorf("device %q of the importable pool: not a device name", name)
	}
	for _, dir := range vdevDirs {
		p := filepath.Join(dir, name)
		if vdevExists(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("device %q of the importable pool: found in none of %s", name, strings.Join(vdevDirs, ", "))
}
