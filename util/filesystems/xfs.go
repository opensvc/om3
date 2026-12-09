package filesystems

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/command"
)

type (
	XFS struct{ T }
)

func init() {
	registerFS(NewXFS())
}

func NewXFS() *XFS {
	t := XFS{
		T{fsType: "xfs"},
	}
	return &t
}

func (t XFS) IsFormated(ctx context.Context, s string) (bool, error) {
	if _, err := exec.LookPath("xfs_admin"); err != nil {
		return false, errors.New("xfs_admin not found")
	}
	cmd := exec.CommandContext(ctx, "xfs_admin", "-l", s)
	cmd.Start()
	cmd.Wait()
	exitCode := cmd.ProcessState.ExitCode()
	switch exitCode {
	case 0: // All good
		return true, nil
	default:
		return false, nil
	}
}

func (t XFS) MKFS(ctx context.Context, devpath string, args []string) error {
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		return fmt.Errorf("mkfs.xfs not found")
	}
	var reason string
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("mkfs.xfs"),
		command.WithArgs(append(args, "-f", "-q", devpath)),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithOnStderrLine(func(s string) {
			if reason == "" {
				reason = s
			}
			t.log.Errorf("%s", s)
		}),
	)
	if err := cmd.Run(); err != nil {
		if reason != "" {
			// mkfs.xfs says why on its first line, then its usage.
			return fmt.Errorf("%w: %s", err, reason)
		}
		return err
	}
	return nil
}

// CheckSize implements SizeChecker: mkfs.xfs makes the filesystem it is
// asked with -N on a sparse file of size bytes, which takes no room, and
// says why it can not, on its first line, as "Filesystem must be larger
// than 300MB.".
func (t XFS) CheckSize(ctx context.Context, size int64, args []string) (string, error) {
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		return "", fmt.Errorf("mkfs.xfs not found")
	}
	f, err := os.CreateTemp("", "om-mkfs-check-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = f.Truncate(size)
	_ = f.Close()
	if err != nil {
		return "", err
	}
	var reason string
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("mkfs.xfs"),
		command.WithArgs(append(append([]string{}, args...), "-N", "-f", "-q", f.Name())),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.DebugLevel),
		command.WithStdoutLogLevel(zerolog.DebugLevel),
		command.WithOnStderrLine(func(s string) {
			if reason == "" {
				reason = s
			}
		}),
		command.WithIgnoredExitCodes(0, 1),
	)
	if err := cmd.Run(); err != nil {
		return "", err
	}
	if cmd.ExitCode() == 0 {
		return "", nil
	}
	if reason == "" {
		reason = "mkfs.xfs refuses it"
	}
	return reason, nil
}

func (t XFS) IsCapable() bool {
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		return false
	}
	return true
}

// Grow takes the filesystem up to the size of the device it sits on.
// xfs_growfs works on the mount point, and only while it is mounted.
func (t XFS) Grow(ctx context.Context, dev, mountPoint string) error {
	if mountPoint == "" {
		return fmt.Errorf("xfs grows only while it is mounted")
	}
	cmd := command.New(
		command.WithName("xfs_growfs"),
		command.WithVarArgs(mountPoint),
		command.WithContext(ctx),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	return cmd.Run()
}
