package datarecv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

type (
	KeyMeta struct {
		Key        string
		Path       naming.Path
		From       string
		Source     string
		IsTemplate bool
	}

	pather interface {
		Path() naming.Path
	}
)

func ParseKeyMetaRelObj(line string, i any) (KeyMeta, error) {
	o, ok := i.(pather)
	if !ok {
		return KeyMeta{}, fmt.Errorf("%s is not a correct type accessing a datastore key", i)
	}
	return ParseKeyMetaRel(line, o.Path().Namespace)
}

// ParseKeyMetaRelWithFallback parses a key reference in the format "from <path> key <key>"
// and falls back to the legacy format "<path>" with a default key name for backward compatibility.
func ParseKeyMetaRelWithFallback(line, namespace, defaultKey string) (KeyMeta, error) {
	// Try new format first
	km, err := ParseKeyMetaRel(line, namespace)
	if err == nil {
		return km, nil
	}

	// Fall back to legacy format: just the path, using defaultKey
	path, err := naming.ParsePath(line)
	if err != nil {
		return KeyMeta{}, err
	}
	return KeyMeta{
		Path: path,
		From: namespace,
		Key:  defaultKey,
	}, nil
}

func ParseKeyMetaRel(line, namespace string) (KeyMeta, error) {
	var (
		km   KeyMeta
		word string
	)
	km.From = namespace
	if km.From == "" {
		return km, fmt.Errorf("empty key reader namespace")
	}
	words := strings.Fields(line)
	for {
		word, words = Pop(words)
		if word == "" {
			break
		}
		switch word {
		case "from":
			word, words = Pop(words)
			path, err := naming.ParsePathRel(word, namespace)
			if err != nil {
				return km, err
			}
			km.Path = path
		case "key":
			word, words = Pop(words)
			km.Key = word
		case "source":
			word, words = Pop(words)
			km.Source = word
		case "template":
			km.IsTemplate = true
		}
	}
	if km.Key == "" {
		return km, fmt.Errorf("key name not found in key reference")
	}
	if km.Path.IsZero() {
		return km, fmt.Errorf("datastore path not found in key reference")
	}
	return km, nil
}

// ParseKeyMetaRelSelf is ParseKeyMetaRel for a reference in the
// configuration of self: "from ." names self, and a relative path is of the
// namespace of self.
func ParseKeyMetaRelSelf(line string, self naming.Path) (KeyMeta, error) {
	return ParseKeyMetaRel(SelfRef(line, self), self.Namespace)
}

// SelfRef returns the key reference line in the configuration of self, its
// "from ." naming self written as the path of self. A zero self leaves the
// line as it is.
func SelfRef(line string, self naming.Path) string {
	if self.IsZero() {
		return line
	}
	words := strings.Fields(line)
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "from" && words[i+1] == "." {
			words[i+1] = self.String()
		}
	}
	return strings.Join(words, " ")
}

func (t *KeyMeta) RootDecode() ([]byte, error) {
	ds, err := object.NewDataStore(t.Path, object.WithVolatile(true))
	if err != nil {
		return nil, err
	}
	return ds.DecodeKey(t.Key)
}

func (t *KeyMeta) Decode() ([]byte, error) {
	ds, err := object.NewDataStore(t.Path, object.WithVolatile(true))
	if err != nil {
		return nil, err
	}
	if !ds.Allow(t.From) {
		return nil, fmt.Errorf("the %s namespace is not allowed to access %s keys", t.From, t.Path)
	}
	return ds.DecodeKey(t.Key)
}

func (t *KeyMeta) CacheFile() (string, error) {
	ds, err := object.NewDataStore(t.Path, object.WithVolatile(true))
	if !ds.Allow(t.From) {
		return "", fmt.Errorf("the %s namespace is not allowed to access %s keys", t.From, t.Path)
	}
	filename := filepath.Join(rawconfig.Paths.Run, t.Path.FQN(), "key", t.Key)
	dsModTime, err := t.Path.ModTime()
	if err != nil {
		return "", err
	}
	kvInstall := object.KVInstall{
		Required:    true,
		ToPath:      filename,
		FromPattern: t.Key,
		FromStore:   t.Path,
		AccessControl: object.KVInstallAccessControl{
			User:         "root",
			Group:        "root",
			Perm:         defaultSecPerm,
			MakedirUser:  "root",
			MakedirGroup: "root",
			MakedirPerm:  defaultSecDirPerm,
		},
	}
	fileinfo, err := os.Stat(filename)
	if errors.Is(err, os.ErrNotExist) {
		// cache file does not exist... install
		if _, err := ds.InstallKeyTo(kvInstall); err != nil {
			return "", err
		}
		return filename, nil
	} else if err != nil {
		return "", err
	}

	if fileinfo.ModTime() == dsModTime {
		// cache file is up to date... serve as is
		return filename, nil
	}

	// cache file is outdated... reinstall
	if _, err := ds.InstallKeyTo(kvInstall); err != nil {
		return "", err
	}
	return filename, nil
}

func (t *KeyMeta) String() string {
	return fmt.Sprintf("%s:%s:%s", t.Path, t.Key, t.From)
}

// SourceIsRandom says the key is generated, "source random", rather than read
// from a source.
func (t *KeyMeta) SourceIsRandom() bool {
	return t.Source == keywords.SourceRandom
}
