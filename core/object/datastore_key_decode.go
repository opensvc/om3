package object

import (
	"fmt"
)

// keyNotExistError is the ErrKeyNotExist of a key, which it names.
type keyNotExistError struct {
	name string
}

func (t keyNotExistError) Error() string {
	return "key " + t.name + " does not exist"
}

func (t keyNotExistError) Is(target error) bool {
	return target == ErrKeyNotExist
}

// decode returns a keyword value
func (t *dataStore) decode(keyname string) ([]byte, error) {
	var (
		s   string
		err error
	)
	if keyname == "" {
		return []byte{}, ErrKeyEmpty
	}
	if !t.HasKey(keyname) {
		return []byte{}, keyNotExistError{name: keyname}
	}
	k := keyFromName(keyname)
	if s, err = t.config.GetStrict(k); err != nil {
		return []byte{}, err
	}
	return t.encodeDecoder.Decode(s)
}

// DecodeKey returns the decoded bytes of the key value
func (t *dataStore) DecodeKey(keyname string) ([]byte, error) {
	return t.decode(keyname)
}

// DecodeKeys returns the decoded bytes of the key value
func (t *dataStore) DecodeKeys(keynames ...string) ([][]byte, error) {
	var l [][]byte
	for _, keyname := range keynames {
		if b, err := t.decode(keyname); err != nil {
			return nil, fmt.Errorf("decode key %s: %w", keyname, err)
		} else {
			l = append(l, b)
		}
	}
	return l, nil
}
