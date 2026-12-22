package file

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func editEnv(t *testing.T, content string) (src string) {
	t.Helper()
	src = filepath.Join(t.TempDir(), "o.conf")
	require.NoError(t, os.WriteFile(src, []byte(content), 0644))
	return src
}

func validNoBad(dst string) error {
	b, err := os.ReadFile(dst)
	if err != nil {
		return err
	}
	if string(b) == "bad\n" {
		return errors.New("bad")
	}
	return nil
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(b)
}

// An editor given with its arguments edits the copy, which is installed.
func TestEditWithAnEditorAndItsArguments(t *testing.T) {
	src := editEnv(t, "sleep 1000\n")
	t.Setenv("EDITOR", "sed -i s/1000/1001/")
	require.NoError(t, Edit(src, EditModeNormal, validNoBad))
	assert.Equal(t, "sleep 1001\n", read(t, src))
	assert.False(t, Exists(EditCopy(src)))
}

// An editor failing with the copy unchanged leaves no copy, so the next edit
// is not refused as pending.
func TestEditByAFailingEditorLeavesNoCopy(t *testing.T) {
	src := editEnv(t, "a\n")
	t.Setenv("EDITOR", "/bin/false")
	require.Error(t, Edit(src, EditModeNormal, validNoBad))
	assert.False(t, Exists(EditCopy(src)))
	t.Setenv("EDITOR", "/bin/true")
	require.NoError(t, Edit(src, EditModeNormal, validNoBad))
}

// A copy identical to the installed file holds nothing to recover: it is not
// an edit pending.
func TestEditOfACopyIdenticalToTheInstalledFileIsNotPending(t *testing.T) {
	src := editEnv(t, "a\n")
	require.NoError(t, Copy(src, EditCopy(src)))
	t.Setenv("EDITOR", "sed -i s/a/b/")
	require.NoError(t, Edit(src, EditModeNormal, validNoBad))
	assert.Equal(t, "b\n", read(t, src))
}

// Changes an editor made before failing are kept for a --recover, and a
// normal edit is refused while they are.
func TestEditByAFailingEditorKeepsItsChangesForARecover(t *testing.T) {
	src := editEnv(t, "a\n")
	t.Setenv("EDITOR", "sh -c 'echo c >\"$0\"; exit 1'")
	err := Edit(src, EditModeNormal, validNoBad)
	require.ErrorContains(t, err, "--recover")
	assert.Equal(t, "c\n", read(t, EditCopy(src)))
	t.Setenv("EDITOR", "/bin/true")
	require.ErrorIs(t, Edit(src, EditModeNormal, validNoBad), ErrEditPending)
	require.NoError(t, Edit(src, EditModeRecover, validNoBad))
	assert.Equal(t, "c\n", read(t, src))
	assert.False(t, Exists(EditCopy(src)))
}

// A recover whose editor changes nothing judges the copy against the
// installed file: an invalid copy is refused again and kept, rather than
// dropped as unchanged.
func TestARecoverChangingNothingKeepsAnInvalidCopy(t *testing.T) {
	src := editEnv(t, "a\n")
	require.NoError(t, os.WriteFile(EditCopy(src), []byte("bad\n"), 0644))
	t.Setenv("EDITOR", "/bin/true")
	require.ErrorIs(t, Edit(src, EditModeRecover, validNoBad), ErrEditValidate)
	assert.Equal(t, "bad\n", read(t, EditCopy(src)))
	assert.Equal(t, "a\n", read(t, src))
}

// An edit copy that is a link, as one to the installed file, is refused: it
// would be edited in place of a copy, and judged unchanged with no
// validation.
func TestEditRefusesACopyThatIsALink(t *testing.T) {
	src := editEnv(t, "a\n")
	require.NoError(t, os.Symlink(src, EditCopy(src)))
	t.Setenv("EDITOR", "sed -i s/a/bad/")
	err := Edit(src, EditModeNormal, validNoBad)
	require.ErrorContains(t, err, "not a regular file")
	assert.Equal(t, "a\n", read(t, src))
}

// A file removed while it was edited was removed on purpose, as the
// configuration of an object deleted meanwhile: the edit does not create it
// again, and keeps its changes.
func TestEditOfAFileRemovedMeanwhileDoesNotCreateIt(t *testing.T) {
	src := editEnv(t, "a\n")
	t.Setenv("EDITOR", "sh -c 'echo b >\"$1\" && rm -f \""+src+"\"' sh")
	err := Edit(src, EditModeNormal, validNoBad)
	require.ErrorIs(t, err, ErrEditSourceRemoved)
	assert.Contains(t, err.Error(), EditCopy(src))
	assert.False(t, Exists(src), "the file removed is created again")
	assert.Equal(t, "b\n", read(t, EditCopy(src)), "the changes are kept")
}

// The validated copy is installed by the function given, whose error keeps
// the changes.
func TestEditInstall(t *testing.T) {
	src := editEnv(t, "a\n")
	t.Setenv("EDITOR", "sh -c 'echo b >\"$1\"' sh")
	refused := errors.New("refused")
	err := EditInstall(src, EditModeNormal, validNoBad, func(dst, src string) error { return refused })
	require.ErrorIs(t, err, refused)
	assert.Equal(t, "a\n", read(t, src))
	assert.Equal(t, "b\n", read(t, EditCopy(src)), "the changes are kept")

	var got [2]string
	require.NoError(t, EditInstall(src, EditModeRecover, validNoBad, func(dst, src string) error {
		got = [2]string{dst, src}
		return Copy(dst, src)
	}))
	assert.Equal(t, [2]string{EditCopy(src), src}, got)
	assert.Equal(t, "b\n", read(t, src))
	assert.False(t, Exists(EditCopy(src)))
}
