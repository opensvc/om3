package xconfig

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-collections/collections/set"
	"github.com/google/uuid"
	"github.com/iancoleman/orderedmap"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/util/arithmetic"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/ini"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/stringslice"
	"github.com/opensvc/om3/v3/util/xstrings"
)

type (
	// T exposes methods to read and write configurations.
	T struct {
		ConfigFilePath string
		Path           naming.Path
		Referrer       Referrer

		// nodeReferrer returns the referrer of the node configuration,
		// for the {node.*} references. It is a function, so the node
		// configuration is loaded by the first reference to it, not
		// by every load of an object configuration.
		nodeReferrer func() (Referrer, error)
		file         *ini.File
		postCommit   func() error
		changed      bool

		// base, when set, is the file the next write must land over.
		base *Base

		// writeGuard, when set, is run before the file is written, and
		// refuses the write with its error, see SetWriteGuard.
		writeGuard func() error

		// fileExisted says the configuration was loaded from its file,
		// or written to it since: a write never creates the file again
		// once it is gone, see SetFileExisted.
		fileExisted bool
	}

	// Referrer is the interface implemented by node and object to
	// provide a reference resolver using their private attributes.
	Referrer interface {
		KeywordLookup(key.T, string) *keywords.Keyword
		IsVolatile() bool
		Config() *T
		ConfigData() any

		// for reference private to the referrer. ex: path for an object
		Dereference(string) (string, error)

		// for scoping
		Nodes() ([]string, error)
		DRPNodes() ([]string, error)
	}

	// resourceSectioner is a referrer whose configuration sections are
	// resources, as an object with resources is, and the node is not.
	resourceSectioner interface {
		HasResourceSections() bool
	}

	encapNodeser interface {
		// for scoping
		EncapNodes() ([]string, error)
	}

	dereferenceTrace struct {
		m map[string]any

		// judge, set by a strict evaluation, refuses a reference it
		// can not act on.
		judge RefJudge

		// deferred, set by a deferring evaluation, names the references
		// not to resolve now.
		deferred RefDeferrer

		// unresolved is set by the evaluation leaving in the value a
		// reference it knows and can not resolve now, as the capacity
		// of a resource not built or not provisioned yet, directly or
		// through the keywords the value references. It is shared by
		// the clones of the trace, for the caller to read.
		unresolved *bool
	}

	// RefJudge judges a reference a strict evaluation resolved: ref is the
	// reference, without its braces, modifier or index, and val and err
	// what it evaluated to. It returns the reason the evaluation must fail,
	// or nil to go on with val, or err.
	RefJudge func(ref, val string, err error) error

	// RefDeferrer says whether a reference is not to be resolved by a
	// deferring evaluation: ref is the reference, without its braces,
	// modifier or index. It is asked before the reference is resolved, so
	// a reference costly to resolve, as one measuring a resource, costs
	// nothing.
	RefDeferrer func(ref string) bool

	ErrPostponedRef struct {
		Ref string
		RID string
	}
)

var (
	RegexpOperation = regexp.MustCompile(`(\$\(\(.+\)\))`)
	RegexpIndex     = regexp.MustCompile(`.+\[(?P<Index>[0-9]+)\]`)

	ErrExist                      = errors.New("configuration does not exist")
	ErrInfiniteDeferenceRecursion = errors.New("infinite dereference recursion")
	ErrNoKeyword                  = errors.New("keyword does not exist")
	ErrType                       = errors.New("type error")
	ErrUnknownReference           = errors.New("unknown reference")

	// ErrNoValue is the error of a keyword evaluated to an empty value its
	// converter refuses, as an integer unset with no default: the caller
	// keeps its zero value.
	ErrNoValue = errors.New("no value")

	// ErrRefusedValue is the error of a value its keyword's converter
	// refuses, as vcpus=abc, or a command with a quote left open: the
	// value written is not one the keyword takes.
	ErrRefusedValue = errors.New("refused value")

	// ErrRefNotAvailable is the error of a strict evaluation naming a
	// reference its RefJudge refused.
	ErrRefNotAvailable = errors.New("reference not available")

	// ErrRefDeferred is the error of a deferring evaluation naming a
	// reference its RefDeferrer defers. It wraps ErrRefNotAvailable, so an
	// inherited keyword does not fall back to the value it inherits.
	ErrRefDeferred = errors.New("reference evaluation deferred")

	DriverGroups = set.New("ip", "volume", "disk", "fs", "share", "container", "app", "sync", "task")
)

func (t ErrPostponedRef) Error() string {
	return fmt.Sprintf("ref %s evaluation postponed: resource %s is not configured", t.Ref, t.RID)
}

func NewErrPostponedRef(ref string, rid string) ErrPostponedRef {
	return ErrPostponedRef{
		Ref: ref,
		RID: rid,
	}
}

func (t T) Reload() error {
	return t.file.Reload()
}

func (t T) Changed() bool {
	return t.changed
}

// Keys returns the key names available in a section
func (t *T) Keys(section string) []string {
	data := make([]string, 0)
	s, err := t.file.GetSection(section)
	if err != nil {
		return data
	}
	for _, k := range s.Keys() {
		data = append(data, k.Name())
	}
	return data
}

// lookupKey returns the key of the file, nil when it does not exist.
//
// A read never changes the file. The ini file makes a section, and a key, on
// the first access to one it does not have, and the next commit writes what
// was made: every object whose resources read a node keyword, as the default
// of prkey does, had an empty [node] section written in its configuration by
// the first unrelated write, a resize recording the size it reached.
func (t *T) lookupKey(k key.T) *ini.Key {
	s, err := t.file.GetSection(k.Section)
	if err != nil {
		return nil
	}
	fk, err := s.GetKey(k.Option)
	if err != nil {
		return nil
	}
	return fk
}

func (t *T) RegisterPostCommit(fn func() error) {
	t.postCommit = fn
}

// keysLike returns the slice of key.T if
// * k=app#1.type and option app#1.type exists (same as HasKey)
// -or-
// * k=app.type and option app#1.type exists
// -or-
// * k=app and section app#1 exists
func (t *T) keysLike(k key.T) []key.T {
	if k.Option == "" {
		if strings.Contains(k.Section, "#") {
			if t.HasSectionString(k.Section) {
				return []key.T{k}
			}
		}
		prefix := k.Section + "#"
		l := make([]key.T, 0)
		for _, s := range t.SectionStrings() {
			if strings.HasPrefix(s, prefix) {
				l = append(l, key.T{Section: s})
			}
		}
		return l
	}
	prefix := k.Section + "#"
	l := make([]key.T, 0)
	for _, s := range t.SectionStrings() {
		if s != k.Section && !strings.HasPrefix(s, prefix) {
			continue
		}
		if t.HasKey(key.T{Section: s, Option: k.Option}) {
			l = append(l, key.T{Section: s, Option: k.Option})
		}
	}
	return l
}

func (t *T) HasKeyMatchingOp(kop keyop.T) bool {
	compString := func(v1, v2 string, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return v1 == v2
		case op.Is(keyop.NotEqual):
			return v1 != v2
		case op.Is(keyop.Greater):
			return v1 > v2
		case op.Is(keyop.Lesser):
			return v1 < v2
		case op.Is(keyop.GreaterOrEqual):
			return v1 >= v2
		case op.Is(keyop.LesserOrEqual):
			return v1 <= v2
		}
		return false
	}
	compStringSlice := func(v1, v2 []string, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return stringslice.Equal(v1, v2)
		case op.Is(keyop.NotEqual):
			return !stringslice.Equal(v1, v2)
		}
		return false
	}
	compFloat64 := func(v1, v2 float64, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return v1 == v2
		case op.Is(keyop.NotEqual):
			return v1 != v2
		case op.Is(keyop.Greater):
			return v1 > v2
		case op.Is(keyop.Lesser):
			return v1 < v2
		case op.Is(keyop.GreaterOrEqual):
			return v1 >= v2
		case op.Is(keyop.LesserOrEqual):
			return v1 <= v2
		}
		return false
	}
	compBool := func(v1, v2 bool, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return v1 == v2
		case op.Is(keyop.NotEqual):
			return v1 != v2
		}
		return false
	}
	compInt := func(v1, v2 int, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return v1 == v2
		case op.Is(keyop.NotEqual):
			return v1 != v2
		case op.Is(keyop.Greater):
			return v1 > v2
		case op.Is(keyop.Lesser):
			return v1 < v2
		case op.Is(keyop.GreaterOrEqual):
			return v1 >= v2
		case op.Is(keyop.LesserOrEqual):
			return v1 <= v2
		}
		return false
	}
	compInt64 := func(v1, v2 int64, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return v1 == v2
		case op.Is(keyop.NotEqual):
			return v1 != v2
		case op.Is(keyop.Greater):
			return v1 > v2
		case op.Is(keyop.Lesser):
			return v1 < v2
		case op.Is(keyop.GreaterOrEqual):
			return v1 >= v2
		case op.Is(keyop.LesserOrEqual):
			return v1 <= v2
		}
		return false
	}
	compInt64Ptr := func(v1, v2 *int64, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return *v1 == *v2
		case op.Is(keyop.NotEqual):
			return *v1 != *v2
		case op.Is(keyop.Greater):
			return *v1 > *v2
		case op.Is(keyop.Lesser):
			return *v1 < *v2
		case op.Is(keyop.GreaterOrEqual):
			return *v1 >= *v2
		case op.Is(keyop.LesserOrEqual):
			return *v1 <= *v2
		}
		return false
	}
	compDurationPtr := func(v1, v2 *time.Duration, op keyop.Op) bool {
		switch {
		case op.Is(keyop.Equal):
			return *v1 == *v2
		case op.Is(keyop.NotEqual):
			return *v1 != *v2
		case op.Is(keyop.Greater):
			return *v1 > *v2
		case op.Is(keyop.Lesser):
			return *v1 < *v2
		case op.Is(keyop.GreaterOrEqual):
			return *v1 >= *v2
		case op.Is(keyop.LesserOrEqual):
			return *v1 <= *v2
		}
		return false
	}
	comp := func(v1, v2 interface{}, op keyop.Op) bool {
		switch i := v1.(type) {
		case string:
			return compString(i, v2.(string), op)
		case []string:
			return compStringSlice(i, v2.([]string), op)
		case float64:
			return compFloat64(i, v2.(float64), op)
		case bool:
			return compBool(i, v2.(bool), op)
		case int:
			return compInt(i, v2.(int), op)
		case int64:
			return compInt64(i, v2.(int64), op)
		case *int64:
			return compInt64Ptr(i, v2.(*int64), op)
		case *time.Duration:
			return compDurationPtr(i, v2.(*time.Duration), op)
		default:
			return false
		}
	}

	for _, k := range t.keysLike(kop.Key) {
		if kop.Op.Is(keyop.Exist) {
			return true
		}
		v := t.Get(k)
		sectionType := t.SectionType(k)
		kw, err := getKeyword(k, sectionType, t.Referrer)
		if err != nil {
			iv := v
			it := kop.Value
			if comp(iv, it, kop.Op) {
				return true
			}
		}
		var converter converters.Converter
		if kw != nil {
			converter = kw.Converter
		}
		if converter == nil {
			iv := v
			it := kop.Value
			if comp(iv, it, kop.Op) {
				return true
			}
		} else {
			iv, err := converter.Convert(v)
			if err != nil {
				continue
			}
			it, err := converter.Convert(kop.Value)
			if err != nil {
				continue
			}
			if comp(iv, it, kop.Op) {
				return true
			}
		}
	}
	return false
}

// HasKey returns true if the k exists
func (t *T) HasKey(k key.T) bool {
	if t == nil {
		return false
	}
	s, err := t.file.GetSection(k.Section)
	if err != nil {
		return false
	}
	return s.HasKey(k.Option)
}

func (t *T) Get(k key.T) string {
	if fk := t.lookupKey(k); fk != nil {
		return fk.Value()
	}
	return ""
}

func (t *T) GetStrict(k key.T) (string, error) {
	if t.HasKey(k) {
		if fk := t.lookupKey(k); fk != nil {
			return fk.Value(), nil
		}
	}
	return "", fmt.Errorf("%w: key '%s' not found (unscopable kw)", ErrExist, k)
}

func (t *T) GetStringAs(k key.T, impersonate string) string {
	val, _ := t.GetStringStrictAs(k, impersonate)
	return val
}

func (t *T) GetString(k key.T) string {
	val, _ := t.GetStringStrict(k)
	return val
}

func (t *T) GetStringStrictAs(k key.T, impersonate string) (string, error) {
	if v, err := t.EvalAs(k, impersonate); err != nil {
		return "", err
	} else {
		return EvaluatedString(v), nil
	}
}

func (t *T) GetStringStrict(k key.T) (string, error) {
	if v, err := t.Eval(k); err != nil {
		return "", err
	} else {
		return EvaluatedString(v), nil
	}
}

// EvaluatedString renders an evaluated keyword value the way the
// configuration spells it.
//
// Evaluating a keyword returns what its converter makes of it, and that is
// not always a string: a size is an *int64, a duration a *time.Duration, a
// list a []string. Asking for such a keyword as a string used to assert it
// was one, so declaring a converter on a keyword any of the many GetString
// callers happens to read took the process down with it.
//
// A list joins on spaces, which is how a configuration writes one: fmt prints
// it inside brackets, and a value spelled "[a b]" matches neither a list of
// allowed values nor a shape a rule refuses. A pointer is followed, fmt
// printing the address rather than what a converter put behind it.
func EvaluatedString(v any) string {
	switch o := v.(type) {
	case nil:
		return ""
	case string:
		return o
	case []string:
		return strings.Join(o, " ")
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ""
		}
		return fmt.Sprint(rv.Elem().Interface())
	}
	return fmt.Sprint(v)
}

func (t *T) GetStrings(k key.T) []string {
	val, _ := t.GetStringsStrict(k)
	return val
}

func (t *T) GetStringsStrict(k key.T) ([]string, error) {
	if v, err := t.Eval(k); err != nil {
		return []string{}, err
	} else if l, ok := v.([]string); ok {
		return l, nil
	} else {
		// A keyword holding a list and declaring no converter evaluates to
		// the string the configuration holds, which is the list as it is
		// written.
		return strings.Fields(EvaluatedString(v)), nil
	}
}

func (t *T) GetSet(k key.T) *set.Set {
	val, _ := t.GetSetStrict(k)
	return val
}

func (t *T) GetSetStrict(k key.T) (*set.Set, error) {
	v, err := t.Eval(k)
	if err != nil {
		return set.New(), err
	}
	switch i := v.(type) {
	case nil:
		return set.New(), nil
	case *set.Set:
		if i == nil {
			return set.New(), nil
		}
		return i, nil
	}
	// A keyword holding a set and declaring no converter evaluates to the
	// string the configuration holds.
	s := set.New()
	for _, element := range strings.Fields(EvaluatedString(v)) {
		s.Insert(element)
	}
	return s, nil
}

func (t *T) GetBool(k key.T) bool {
	val, _ := t.GetBoolStrict(k)
	return val
}

func (t *T) GetBoolStrict(k key.T) (bool, error) {
	if v, err := t.Eval(k); err != nil {
		return false, err
	} else if i, ok := v.(bool); !ok {
		return false, fmt.Errorf("%w: expected int, got %v", ErrType, v)
	} else {
		return i, nil
	}
}

func (t *T) GetDuration(k key.T) *time.Duration {
	val, _ := t.GetDurationStrict(k)
	return val
}

func (t *T) GetDurationStrict(k key.T) (*time.Duration, error) {
	if v, err := t.Eval(k); err != nil {
		return nil, err
	} else if i, ok := v.(*time.Duration); !ok {
		return nil, fmt.Errorf("%w: expected *time.Duration, got %v", ErrType, v)
	} else {
		return i, nil
	}
}

// GetInt returns the evaluated integer value associated with a key k.
// On errors returns 0.
func (t *T) GetInt(k key.T) int {
	val, _ := t.GetIntStrict(k)
	return val
}

// GetIntStrict returns the evaluated integer value associated with a key k.
// On errors returns 0 and an appropriate error.
func (t *T) GetIntStrict(k key.T) (int, error) {
	if v, err := t.Eval(k); err != nil {
		return 0, err
	} else if i, ok := v.(int); !ok {
		return 0, fmt.Errorf("%w: expected int, got %v", ErrType, v)
	} else {
		return i, nil
	}
}

func (t *T) GetSize(k key.T) *int64 {
	val, _ := t.GetSizeStrict(k)
	return val
}

func (t *T) GetSizeStrict(k key.T) (*int64, error) {
	if v, err := t.Eval(k); err != nil {
		var i int64
		return &i, err
	} else {
		return evaluatedSize(v)
	}
}

// evaluatedSize reads a size from an evaluated keyword value.
//
// A keyword declaring the size converter evaluates to the size itself. A
// keyword spelling a size and declaring no converter evaluates to the string
// the configuration holds, and the loop, lv and rados disks all spell their
// size that way. Asserting the first shape took the process down on the
// second, which is one driver keyword away from every caller.
//
// So the value is read the way the configuration spells it, which is what the
// converter would have made of it had the keyword named one.
func evaluatedSize(v any) (*int64, error) {
	switch i := v.(type) {
	case nil:
		return nil, nil
	case *int64:
		return i, nil
	case int64:
		return &i, nil
	}
	s := EvaluatedString(v)
	if s == "" {
		return nil, nil
	}
	size, err := converters.Size.Convert(s)
	if err != nil {
		return nil, fmt.Errorf("%w: expected a size, got %v", ErrType, v)
	}
	i, ok := size.(*int64)
	if !ok {
		return nil, fmt.Errorf("%w: expected a size, got %v", ErrType, v)
	}
	return i, nil
}

// PrepareUnset unsets keywords from config without committing changes.
func (t *T) PrepareUnset(ks ...key.T) error {
	ks, err := t.expandKeywords(ks...)
	if err != nil {
		return err
	}
	for _, k := range ks {
		if !t.HasKey(k) {
			continue
		}
		t.file.Section(k.Section).DeleteKey(k.Option)
		t.changed = true
	}
	return nil
}

func (t *T) expandKeywords(ks ...key.T) (key.L, error) {
	var l key.L
	for _, k := range ks {
		if !DriverGroups.Has(k.Section) {
			l = append(l, k)
			continue
		}
		prefix := k.Section + "#"
		for _, section := range t.file.SectionStrings() {
			if !strings.HasPrefix(section, prefix) {
				continue
			}
			l = append(l, key.T{
				Section: section,
				Option:  k.Option,
			})
		}
	}
	return l, nil
}

// Unset deletes keys and commits.
// UnsetRecorded drops the keywords that name what this configuration was made
// with, which a configuration copied to make another thing must not carry:
// the id the object was created with, the uuid of an md array it holds.
//
// They are written again, for the copy, when the copy makes what they name.
func (t *T) UnsetRecorded() {
	if t.Referrer == nil {
		return
	}
	for _, section := range t.SectionStrings() {
		for _, option := range t.Keys(section) {
			k := key.New(section, option)
			kw := t.Referrer.KeywordLookup(k, t.SectionType(k))
			if kw == nil || !kw.Recorded {
				continue
			}
			t.Unset(k)
		}
	}
}

func (t *T) Unset(ks ...key.T) error {
	if err := t.PrepareUnset(ks...); err != nil {
		return err
	}
	return t.Commit()
}

func (t *T) Set(ops ...keyop.T) error {
	if err := t.PrepareSet(ops...); err != nil {
		return err
	}
	return t.Commit()
}

func (t *T) prepareSetKey(op keyop.T) error {
	if !DriverGroups.Has(op.Key.Section) {
		return t.set(op)
	}
	return t.DriverGroupSet(op)
}

func (t *T) DriverGroupSet(op keyop.T) error {
	prefix := op.Key.Section + "#"
	for _, section := range t.file.SectionStrings() {
		if !strings.HasPrefix(section, prefix) {
			continue
		}
		op.Key.Section = section
		if err := t.set(op); err != nil {
			return err
		}
	}
	return nil
}

func (t *T) set(op keyop.T) error {
	if err := t.checkTypeSet(op); err != nil {
		return err
	}
	setSet := func(op keyop.T) error {
		current := t.file.Section(op.Key.Section).Key(op.Key.Option)
		if current == nil {
			return fmt.Errorf("invalid key in %s", op)
		}
		if current.Value() == op.Value {
			return nil
		}
		current.SetValue(op.Value)
		t.changed = true
		return nil
	}
	setAppend := func(op keyop.T) error {
		current := t.file.Section(op.Key.Section).Key(op.Key.Option)
		if current == nil {
			return fmt.Errorf("invalid key in %s", op)
		}
		target := ""
		if current.Value() == "" {
			target = op.Value
		} else {
			target = fmt.Sprintf("%s %s", current.Value(), op.Value)
		}
		current.SetValue(target)
		t.changed = true
		return nil
	}
	setMerge := func(op keyop.T) error {
		current := t.file.Section(op.Key.Section).Key(op.Key.Option)
		if current == nil {
			return fmt.Errorf("invalid key in %s", op)
		}
		currentFields := strings.Fields(current.Value())
		currentSet := set.New()
		for _, e := range currentFields {
			currentSet.Insert(e)
		}
		if currentSet.Has(op.Value) {
			return nil
		}
		return setAppend(op)
	}

	setRemove := func(op keyop.T) error {
		current := t.file.Section(op.Key.Section).Key(op.Key.Option)
		if current == nil {
			return fmt.Errorf("invalid key in %s", op)
		}
		currentFields := strings.Fields(current.Value())
		target := []string{}
		removed := 0
		for _, e := range currentFields {
			if e == op.Value {
				removed++
				continue
			}
			target = append(target, e)
		}
		if removed == 0 {
			return nil
		}
		current.SetValue(strings.Join(target, " "))
		t.changed = true
		return nil
	}

	setToggle := func(op keyop.T) error {
		current := t.file.Section(op.Key.Section).Key(op.Key.Option)
		if current == nil {
			return fmt.Errorf("invalid key in %s", op)
		}
		currentFields := strings.Fields(current.Value())
		hasValue := false
		for _, e := range currentFields {
			if e == op.Value {
				hasValue = true
				break
			}
		}
		if hasValue {
			return setRemove(op)
		}
		return setMerge(op)
	}

	setInsert := func(op keyop.T) error {
		current := t.file.Section(op.Key.Section).Key(op.Key.Option)
		if current == nil {
			return fmt.Errorf("invalid key in %s", op)
		}
		currentFields := strings.Fields(current.Value())
		target := []string{}
		target = append(target, currentFields[:op.Index]...)
		target = append(target, op.Value)
		target = append(target, currentFields[op.Index:]...)
		t.file.Section(op.Key.Section).Key(op.Key.Option).SetValue(strings.Join(target, " "))
		t.changed = true
		return nil
	}

	switch op.Op {
	case keyop.Set:
		return setSet(op)
	case keyop.Append:
		return setAppend(op)
	case keyop.Remove:
		return setRemove(op)
	case keyop.Merge:
		return setMerge(op)
	case keyop.Toggle:
		return setToggle(op)
	case keyop.Insert:
		return setInsert(op)
	}
	return fmt.Errorf("unsupported operator: %d setting key %s", op.Op, op.Key)
}

func (t *T) tempConfigFile() (*os.File, error) {
	dir := filepath.Dir(t.ConfigFilePath)
	pattern := "." + filepath.Base(t.ConfigFilePath) + ".*"
	f, err := os.CreateTemp(dir, pattern)
	if err == nil {
		return f, err
	} else if os.IsNotExist(err) {
		if err := os.MkdirAll(dir, os.ModePerm); err != nil {
			return nil, err
		}
		return os.CreateTemp(dir, pattern)
	} else {
		return nil, err
	}
}

func (t *T) writeReferrerConfigData() error {
	tmp, err := t.tempConfigFile()
	if err != nil {
		return err
	}
	switch i := t.Referrer.ConfigData().(type) {
	case []byte:
		if _, err := tmp.Write(i); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return err
		}
	case string:
		if file.IsFilePath(i) {
			if err := file.CopyTo(i, tmp); err != nil {
				tmp.Close()
				os.Remove(tmp.Name())
				return err
			}
		}
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if err := install(tmp.Name(), t.ConfigFilePath, t.writeBase()); err != nil {
		return err
	}
	t.base = nil
	t.fileExisted = true
	return nil
}

func (t *T) Dump() ([]byte, error) {
	var buf bytes.Buffer
	_, err := t.file.WriteTo(&buf)
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (t *T) write() (err error) {
	f, err := t.tempConfigFile()
	if err != nil {
		return err
	}
	fName := f.Name()
	defer os.Remove(fName)

	if _, err = t.file.WriteTo(f); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	// The base holds for this write alone: a write refused keeps it, so
	// asking the same write again is refused again.
	if err := install(fName, t.ConfigFilePath, t.writeBase()); err != nil {
		return err
	}
	t.base = nil
	t.changed = false
	t.fileExisted = true
	return nil
}

// writeBase is the base the next write lands over: the one set, or for a
// configuration loaded from its file, the file still there.
func (t *T) writeBase() *Base {
	if t.base == nil && t.fileExisted {
		return keptBase()
	}
	return t.base
}

// SetFileExisted says whether the configuration was loaded from its file. A
// write of one that was is refused with ErrConfigDeleted once the file is
// gone, as an object deleted while the command worked: it would create the
// object again. A configuration loaded from no file, as the one of an
// object being created, is written as before.
func (t *T) SetFileExisted(v bool) {
	t.fileExisted = v
}

// SetWriteGuard has fn run before each write of the configuration file,
// once the configuration is validated: its error refuses the write. A write
// given a base is not asked: who gave the base judges it as it lands.
func (t *T) SetWriteGuard(fn func() error) {
	t.writeGuard = fn
}

// FileExisted says whether the configuration was loaded from its file, or
// written to it since.
func (t *T) FileExisted() bool {
	return t != nil && t.fileExisted
}

func (t *T) Eval(k key.T) (interface{}, error) {
	return t.EvalAs(k, "")
}

// EvalAs returns a key value,
//   - contextualized for a node (by default the local node, customized by the
//     impersonate option)
//   - dereferenced
//   - evaluated
func (t *T) EvalAs(k key.T, impersonate string) (interface{}, error) {
	if t == nil {
		return nil, errors.New("unreadable config")
	}
	kw, err := t.getKeyword(k)
	if err != nil {
		return nil, err
	}
	return t.EvalKeywordAs(k, kw, impersonate)
}

// EvaluatedText writes a value EvalAs answered for the key the way a
// configuration writes it: a duration as 2m, a size as 5g, a list as its
// words. The converter of the keyword writes it, so a value computed by an
// arithmetic, which is a count of bytes before it is converted, reads as a
// size too.
func (t *T) EvaluatedText(k key.T, v any) string {
	kw, err := t.getKeyword(k)
	if err != nil {
		return converters.Format(nil, v)
	}
	return converters.Format(kw.Converter, v)
}

// Evaluated is a value EvalAs answered, with its text: printed, it is the
// text a person reads, and in json the value a program reads.
type Evaluated struct {
	Value any
	Text  string
}

// NewEvaluated returns the value EvalAs answered for the key, with its text.
func (t *T) NewEvaluated(k key.T, v any) Evaluated {
	return Evaluated{Value: v, Text: t.EvaluatedText(k, v)}
}

func (t Evaluated) String() string {
	return t.Text
}

// Render is the text as a command prints it, on a line of its own, and
// nothing for a value that is not set.
func (t Evaluated) Render() string {
	if t.Text == "" {
		return ""
	}
	return t.Text + "\n"
}

func (t Evaluated) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.Value)
}

func (t *T) getKeyword(k key.T) (*keywords.Keyword, error) {
	switch k.Section {
	case "env":
		// forge a Keyword to satisfy the descoping algo requirements
		return &keywords.Keyword{
			Section:  k.Section,
			Option:   k.Option,
			Scopable: true,
			Inherit:  keywords.InheritLeaf,
		}, nil
	case "data", "labels":
		return &keywords.Keyword{
			Section:  k.Section,
			Option:   k.Option,
			Scopable: false,
			Inherit:  keywords.InheritLeaf,
		}, nil
	default:
		sectionType := t.SectionType(k)
		kw, err := getKeyword(k, sectionType, t.Referrer)
		if err != nil {
			return nil, err
		}
		return kw, err
	}
}

func (t *T) EvalNoConv(k key.T) (string, error) {
	return t.evalAsNoConv(k, "", newDereferenceTrace())
}

// EvalNoConvAs is EvalNoConv as the node given evaluates it.
func (t *T) EvalNoConvAs(k key.T, impersonate string) (string, error) {
	return t.evalAsNoConv(k, impersonate, newDereferenceTrace())
}

func (t *T) evalAsCount(k key.T, impersonate string, trace *dereferenceTrace) (string, error) {
	kw, err := t.getKeyword(k)
	if err != nil {
		return "", err
	}
	v, err := t.evalStringAs(k, kw, impersonate, false, trace)
	if err != nil {
		return "", err
	}
	i, err := t.convert(v, kw)
	if err != nil {
		return "", err
	}
	switch l := i.(type) {
	case []string:
		return fmt.Sprint(len(l)), nil
	default:
		return fmt.Sprint(len(strings.Fields(v))), nil
	}
}

func (t *T) evalAsNoConv(k key.T, impersonate string, trace *dereferenceTrace) (string, error) {
	kw, err := t.getKeyword(k)
	if err != nil {
		return "", err
	}
	return t.evalStringAs(k, kw, impersonate, false, trace)
}

func (t *T) SectionType(k key.T) string {
	if k.Option == "type" {
		return ""
	}
	return t.GetString(key.New(k.Section, "type"))
}

// EvalStrictAs returns the value of the key k as EvalAs does, and fails with
// ErrRefNotAvailable where judge refuses a reference the value names, rather
// than leave the reference, or what it evaluated to, in the value: a command
// is not run with a path left empty.
func (t *T) EvalStrictAs(k key.T, impersonate string, judge RefJudge) (interface{}, error) {
	if t == nil {
		return nil, errors.New("unreadable config")
	}
	kw, err := t.getKeyword(k)
	if err != nil {
		return nil, err
	}
	trace := newDereferenceTrace()
	trace.judge = judge
	v, err := t.evalStringAs(k, kw, impersonate, false, trace)
	if err != nil {
		return nil, err
	}
	return t.convertEvaluated(v, kw, trace)
}

func (t *T) EvalKeywordAs(k key.T, kw *keywords.Keyword, impersonate string) (interface{}, error) {
	trace := newDereferenceTrace()
	v, err := t.evalStringAs(k, kw, impersonate, false, trace)
	if err != nil {
		return nil, err
	}
	return t.convertEvaluated(v, kw, trace)
}

// EvalDeferring returns the value of the key k as EvalKeywordDeferringAs
// does, with the keyword the referrer declares for it.
func (t *T) EvalDeferring(k key.T, deferred RefDeferrer) (any, error) {
	if t == nil {
		return nil, errors.New("unreadable config")
	}
	kw, err := t.getKeyword(k)
	if err != nil {
		return nil, err
	}
	return t.EvalKeywordDeferringAs(k, kw, "", deferred)
}

// EvalKeywordDeferringAs returns the value of the key k as EvalKeywordAs
// does, and fails with ErrRefDeferred, before resolving it, when the value
// names a reference deferred says is not to be resolved now, directly or
// through the keywords it references.
func (t *T) EvalKeywordDeferringAs(k key.T, kw *keywords.Keyword, impersonate string, deferred RefDeferrer) (interface{}, error) {
	trace := newDereferenceTrace()
	trace.deferred = deferred
	v, err := t.evalStringAs(k, kw, impersonate, false, trace)
	if err != nil {
		return nil, err
	}
	return t.convertEvaluated(v, kw, trace)
}

func getKeyword(k key.T, sectionType string, referrer Referrer) (*keywords.Keyword, error) {
	var kw *keywords.Keyword
	if referrer == nil {
		return kw, fmt.Errorf("%w: no referrer: %s", ErrNoKeyword, k.QuotedFullString())
	}
	kw = referrer.KeywordLookup(k, sectionType)
	if kw == nil {
		return kw, fmt.Errorf("%w: %s", ErrNoKeyword, k.QuotedFullString())
	}
	return kw, nil
}

func (t *T) evalStringAs(k key.T, kw *keywords.Keyword, impersonate string, count bool, trace *dereferenceTrace) (string, error) {
	v, postponed, err := t.evalReferencesAs(k, kw, impersonate, count, trace)
	if err != nil {
		return v, err
	}
	if postponed {
		// Something the value names is not built yet, so the arithmetic over
		// it is not computed yet either. The value is answered as it was
		// before there was any arithmetic: the reference standing in for
		// itself, which is what lets a configuration validate before anything
		// is provisioned.
		return v, nil
	}
	return evalArithmetic(v, kw)
}

// evalArithmetic computes the arithmetic a keyword holds, for the keywords a
// number is asked of.
//
// It is not computed everywhere, because "$(...)" is also how a shell
// substitutes a command, and om keywords hold shell commands: a trigger, the
// start of an app, the command of a task. A keyword converted to a number is
// none of those, and is the only place a sum means anything.
func evalArithmetic(v string, kw *keywords.Keyword) (string, error) {
	if !strings.Contains(v, arithmetic.Open) {
		return v, nil
	}
	switch {
	case kw.Arithmetic:
		// Said by a keyword that holds a number and converts to none.
	case kw.Converter == converters.Size,
		kw.Converter == converters.Int,
		kw.Converter == converters.Int64,
		kw.Converter == converters.Float64:
		// A keyword converted to a number holds one.
	default:
		return v, nil
	}
	s, err := arithmetic.Eval(v)
	if err != nil {
		return "", fmt.Errorf("%s: %w", key.New(kw.Section, kw.Option), err)
	}
	return s, nil
}

func (t *T) evalReferencesAs(k key.T, kw *keywords.Keyword, impersonate string, count bool, trace *dereferenceTrace) (string, bool, error) {
	var (
		v         string
		postponed bool
		err       error
	)
	switch kw.Inherit {
	case keywords.InheritLeaf2Head:
		if v, postponed, err = t.evalDescopeStringAs(k, kw, impersonate, count, trace); err == nil {
			return v, postponed, nil
		} else if errors.Is(err, ErrRefNotAvailable) {
			return "", false, err
		}
		firstKey := kw.DefaultKey()
		if v, postponed, err = t.evalDescopeStringAs(firstKey, kw, impersonate, count, trace); err == nil {
			return v, postponed, nil
		}
	case keywords.InheritHead2Leaf:
		firstKey := kw.DefaultKey()
		if v, postponed, err = t.evalDescopeStringAs(firstKey, kw, impersonate, count, trace); err == nil {
			return v, postponed, nil
		} else if errors.Is(err, ErrRefNotAvailable) {
			return "", false, err
		}
		if v, postponed, err = t.evalDescopeStringAs(k, kw, impersonate, count, trace); err == nil {
			return v, postponed, nil
		}
	case keywords.InheritLeaf:
		if v, postponed, err = t.evalDescopeStringAs(k, kw, impersonate, count, trace); err == nil {
			return v, postponed, nil
		}
	case keywords.InheritHead:
		firstKey := kw.DefaultKey()
		if v, postponed, err = t.evalDescopeStringAs(firstKey, kw, impersonate, count, trace); err == nil {
			return v, postponed, nil
		}
	default:
		return "", false, fmt.Errorf("unsupported keyword inherit value: %s.%s: %d", kw.Section, kw.Option, kw.Inherit)
	}
	switch {
	case errors.Is(err, ErrExist):
		switch kw.Required {
		case true:
			return "", false, err
		case false:
			v, err := t.replaceReferences(kw.Default, k.Section, impersonate, count, trace)
			if isPostponedRef(err) {
				return v, true, nil
			}
			return v, false, err
		}
	case err != nil:
		return "", false, err
	}
	return v, false, nil
}

// evalDescopeStringAs reads a keyword and resolves the references it holds.
//
// The bool answers whether a reference named something not built yet. Its own
// text stands in for it, which is how a configuration validates before
// anything is provisioned, and what tells a caller not to read the value as a
// number: the number is not known until the thing exists.
func (t *T) evalDescopeStringAs(k key.T, kw *keywords.Keyword, impersonate string, count bool, trace *dereferenceTrace) (string, bool, error) {
	v, err := t.mayDescope(k, kw, impersonate)
	if err != nil {
		return "", false, err
	}
	v, err = t.replaceReferences(v, k.Section, impersonate, count, trace)
	if isPostponedRef(err) {
		return v, true, nil
	}
	return v, false, err
}

// isPostponedRef says an error is only a reference to something not built
// yet, and nothing else.
func isPostponedRef(err error) bool {
	if err == nil {
		return false
	}
	var postponed ErrPostponedRef
	if !errors.As(err, &postponed) {
		return false
	}
	for _, e := range errorsOf(err) {
		var p ErrPostponedRef
		if !errors.As(e, &p) {
			return false
		}
	}
	return true
}

// errorsOf unwraps a joined error into the errors it was joined from, and
// answers the error itself when it joins none.
func errorsOf(err error) []error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return joined.Unwrap()
	}
	return []error{err}
}

func (t *T) convert(v string, kw *keywords.Keyword) (any, error) {
	if kw.Converter == nil {
		return v, nil
	}
	i, err := kw.Converter.Convert(v)
	switch {
	case err == nil:
		return i, nil
	case v == "":
		return nil, fmt.Errorf("%w: %w", ErrNoValue, err)
	default:
		return nil, refusedValueError{err}
	}
}

// convertEvaluated converts the value v the evaluation traced by trace
// returned. A value its converter refuses while it holds a reference not
// resolved yet is not a refused value: the converter read the reference as
// written, as {disk#1.capacity} for a size, not what it resolves to once the
// resource it names is provisioned. The error is the one of the converter,
// for the caller to leave the keyword unset until then.
func (t *T) convertEvaluated(v string, kw *keywords.Keyword, trace *dereferenceTrace) (any, error) {
	i, err := t.convert(v, kw)
	if errors.Is(err, ErrRefusedValue) && *trace.unresolved {
		return nil, errors.Unwrap(err)
	}
	return i, err
}

// refusedValueError is the error of a converter refusing a value, said as
// the converter says it, and matching ErrRefusedValue.
type refusedValueError struct {
	error
}

func (t refusedValueError) Unwrap() error { return t.error }

func (t refusedValueError) Is(target error) bool { return target == ErrRefusedValue }

func (t *T) mayDescope(k key.T, kw *keywords.Keyword, impersonate string) (string, error) {
	var (
		v   string
		err error
	)
	if kw.Scopable {
		v, err = t.descope(k, kw, impersonate)
	} else {
		v, err = t.GetStrict(k)
		if err != nil {
			for _, alias := range kw.Aliases {
				k.Option = alias
				v, err = t.GetStrict(k)
				if err == nil {
					break
				}
			}
		}
	}
	return v, err
}

// DereferenceAs returns the value of ref, a reference as a keyword value
// writes it between braces, evaluated in section for the node impersonate,
// and an error for a reference that resolves to nothing.
func (t *T) DereferenceAs(ref, section, impersonate string) (string, error) {
	return t.dereference("{"+ref+"}", section, impersonate, false, newDereferenceTrace())
}

func (t *T) replaceReferences(v string, section string, impersonate string, count bool, trace *dereferenceTrace) (string, error) {
	if v == "" {
		return "", nil
	}
	var errs error
	v = rawconfig.RegexpReference.ReplaceAllStringFunc(v, func(ref string) string {
		s, err := t.dereference(ref, section, impersonate, count, trace.Clone())
		if err == nil {
			return s
		}
		if !errors.Is(err, ErrUnknownReference) {
			// A reference known and not resolved, left as written:
			// what the value converts to is not known yet. A word in
			// braces that is no reference, as the ${VAR} of a
			// command, is part of the value.
			*trace.unresolved = true
		}
		if errors.Is(err, ErrInfiniteDeferenceRecursion) {
			errs = errors.Join(errs, err)
		}
		if _, ok := err.(ErrPostponedRef); ok {
			errs = errors.Join(errs, err)
		}
		if errors.Is(err, ErrRefNotAvailable) {
			errs = errors.Join(errs, err)
		}
		return ref
	})
	return v, errs
}

func (t T) SectionSig(section string) string {
	s, err := t.file.GetSection(section)
	if err != nil {
		return ""
	}
	sum := md5.New()
	for _, k := range s.Keys() {
		sum.Write([]byte(k.Value()))
	}
	return hex.EncodeToString(sum.Sum([]byte{}))
}

func (t T) SectionMap(section string) map[string]string {
	s, err := t.file.GetSection(section)
	if err != nil {
		return map[string]string{}
	}
	return s.KeysHash()
}

func (t T) SectionMapStrict(section string) (map[string]string, error) {
	s, err := t.file.GetSection(section)
	if err != nil {
		return nil, fmt.Errorf("%w: section '%s'", ErrExist, section)
	}
	return s.KeysHash(), nil
}

func (t *T) descope(k key.T, kw *keywords.Keyword, impersonate string) (string, error) {
	if impersonate == "" {
		impersonate = hostname.Hostname()
	}
	s, err := t.SectionMapStrict(k.Section)
	if err != nil {
		return "", err
	}
	l := append([]string{kw.Option}, kw.Aliases...)
	for _, o := range l {
		if v, ok := s[o+"@"+impersonate]; ok {
			return v, nil
		}
	}
	for _, o := range l {
		if v, ok := s[o+"@nodes"]; ok {
			if in, err := t.IsInNodes(impersonate); err != nil {
				return "", err
			} else if in {
				return v, nil
			}
		}
	}
	for _, o := range l {
		if v, ok := s[o+"@drpnodes"]; ok {
			if in, err := t.IsInDRPNodes(impersonate); err != nil {
				return "", err
			} else if in {
				return v, nil
			}
		}
	}
	for _, o := range l {
		if v, ok := s[o+"@encapnodes"]; ok {
			if in, err := t.IsInEncapNodes(impersonate); err != nil {
				return "", err
			} else if in {
				return v, nil
			}
		}
	}
	for _, o := range l {
		if v, ok := s[o]; ok {
			return v, nil
		}
	}
	return "", fmt.Errorf("%w: key '%s' not found (all scopes tried)", ErrExist, k)
}

func (t T) KeyList() key.L {
	keys := make(key.L, 0)
	for _, section := range t.file.SectionStrings() {
		for _, option := range t.Keys(section) {
			keys = append(keys, key.New(section, option))
		}
	}
	return keys
}

func (t T) Raw() rawconfig.T {
	r := rawconfig.T{}
	r.Data = orderedmap.New()
	for _, section := range t.file.Sections() {
		sectionMap := *orderedmap.New()
		m := section.KeysHash()
		for _, keyName := range section.KeyStrings() {
			value := m[keyName]
			sectionMap.Set(keyName, value)
		}
		r.Data.Set(section.Name(), sectionMap)
	}
	return r
}

// Ops returns the list of <section>.<option>[@<scope>]=<value>
// This format is used by the volume pools framework.
func (t T) Ops() []string {
	l := make([]string, 0)
	for _, section := range t.file.Sections() {
		m := section.KeysHash()
		for _, keyName := range section.KeyStrings() {
			value := m[keyName]
			op := fmt.Sprintf("%s.%s=%s", section.Name(), keyName, value)
			l = append(l, op)
		}
	}
	return l
}

func (t T) RawEvaluated() (rawconfig.T, error) {
	return t.RawEvaluatedAs("")
}

func (t T) RawEvaluatedAs(impersonate string) (rawconfig.T, error) {
	r := rawconfig.New()
	for _, s := range t.file.Sections() {
		sectionMap := *orderedmap.New()
		for _, k := range s.KeyStrings() {
			_k := key.New(s.Name(), k)
			_k.Option = _k.BaseOption()
			if v, err := t.EvalAs(_k, impersonate); err != nil {
				return rawconfig.New(), fmt.Errorf("eval: %w", err)
			} else {
				sectionMap.Set(_k.Option, v)
			}
		}
		r.Data.Set(s.Name(), sectionMap)
	}
	return r, nil
}

func (t T) HasSectionString(s string) bool {
	for _, e := range t.SectionStrings() {
		if s == e {
			return true
		}
	}
	return false
}

// SectionStrings returns list of section names.
func (t T) SectionStrings() []string {
	return t.file.SectionStrings()
}

func (t *T) IsInNodes(impersonate string) (bool, error) {
	nodes, err := t.Referrer.Nodes()
	if err != nil {
		return false, err
	}
	return slices.Contains(nodes, impersonate), nil
}

func (t *T) IsInDRPNodes(impersonate string) (bool, error) {
	nodes, err := t.Referrer.DRPNodes()
	if err != nil {
		return false, err
	}
	return slices.Contains(nodes, impersonate), nil
}

func (t *T) IsInEncapNodes(impersonate string) (bool, error) {
	if i, ok := t.Referrer.(encapNodeser); ok {
		nodes, err := i.EncapNodes()
		if err != nil {
			return false, err
		}
		return slices.Contains(nodes, impersonate), nil
	} else {
		return false, nil
	}
}

func (t T) dereference(ref string, section string, impersonate string, count bool, trace *dereferenceTrace) (string, error) {
	type f func(string) string
	var (
		modifier f
		err      error
	)
	val := ""
	ref = ref[1 : len(ref)-1]
	l := strings.SplitN(ref, ":", 2)
	switch l[0] {
	case "upper":
		modifier = strings.ToUpper
		ref = l[1]
	case "lower":
		modifier = strings.ToLower
		ref = l[1]
	case "capitalize":
		modifier = xstrings.Capitalize
		ref = l[1]
	case "title":
		modifier = strings.Title
		ref = l[1]
	case "swapcase":
		modifier = xstrings.SwapCase
		ref = l[1]
	default:
		modifier = func(s string) string { return s }
	}
	if strings.HasPrefix(ref, "#") {
		count = true
		ref = ref[1:]
	}

	var index *int
	matches := RegexpIndex.FindStringSubmatch(ref)
	if len(matches) == 2 {
		if i, err := strconv.Atoi(matches[1]); err != nil {
			return ref, fmt.Errorf("error parsing %s index: %w", ref, err)
		} else {
			index = &i
			ref = ref[:strings.Index(ref, "[")]
		}
	}

	if trace != nil && trace.deferred != nil && trace.deferred(ref) {
		return ref, fmt.Errorf("%w: %w: {%s}", ErrRefNotAvailable, ErrRefDeferred, ref)
	}
	switch {
	case strings.HasPrefix(ref, "node."):
		val, err = t.dereferenceNodeKey(ref, impersonate, count)
	default:
		val, err = t.dereferenceWellKnown(ref, section, impersonate, count, trace)
	}
	if trace != nil && trace.judge != nil {
		if refused := trace.judge(ref, val, err); refused != nil {
			return ref, fmt.Errorf("%w: %w", ErrRefNotAvailable, refused)
		}
	}
	if err != nil {
		return ref, err
	}
	if index != nil {
		l := strings.Fields(val)
		if *index > len(l)-1 {
			return "", fmt.Errorf("ref %s index %d out of range", ref, *index)
		}
		val = l[*index]
	}
	return modifier(val), nil
}

// SetNodeReferrer sets the function returning the referrer of the node
// configuration, called by the first {node.*} reference evaluated.
func (t *T) SetNodeReferrer(fn func() (Referrer, error)) {
	t.nodeReferrer = fn
}

// referenceConfiger is a node referrer saying the configuration a {node.*}
// reference reads a key in, when it is not the one Config returns.
type referenceConfiger interface {
	ReferenceConfig(key.T) *T
}

// NodeReferrer returns the referrer of the node configuration.
func (t T) NodeReferrer() (Referrer, error) {
	if t.nodeReferrer == nil {
		return nil, fmt.Errorf("no node configuration to refer to")
	}
	return t.nodeReferrer()
}

func (t T) dereferenceNodeKey(ref string, impersonate string, count bool) (string, error) {
	//
	// Extract the key string relative to the node configuration
	// Examples:
	//   "node.env" => "env"
	//   "node.labels.az" => "labels.az"
	//   "node.env.az" => "env.az"
	//
	l := strings.SplitN(ref, ".", 2)
	nodeRef := l[1]

	// Use "node" as the implicit section instead of "DEFAULT"
	if !strings.Contains(nodeRef, ".") {
		nodeRef = "node." + nodeRef
	}

	nodeKey := key.Parse(nodeRef)
	// The type of the section is read in the configuration of the node,
	// where the key is: reading it in the configuration of the object
	// answered the type of a section the object does not have.
	nodeReferrer, err := t.NodeReferrer()
	if err != nil {
		return ref, err
	}
	nodeConfig := nodeReferrer.Config()
	if i, ok := nodeReferrer.(referenceConfiger); ok {
		nodeConfig = i.ReferenceConfig(nodeKey)
	}
	sectionType := nodeConfig.SectionType(nodeKey)
	kw, err := getKeyword(nodeKey, sectionType, nodeReferrer)
	if err != nil {
		return ref, err
	}

	// Filter on node key section
	switch nodeKey.Section {
	case "env", "labels", "node":
		// allow
	default:
		// deny
		return ref, fmt.Errorf("denied reference to node key %s", ref)
	}

	// A secret of the node, as the uuid it authenticates to the collector
	// with, is the node's own: an object referencing it would hand it to
	// whoever reads the object configuration evaluated, or the files it
	// renders from it, as an install template does.
	if kw.RedactSecret {
		return ref, fmt.Errorf("denied reference to secret node key %s", ref)
	}

	val, err := nodeConfig.evalStringAs(nodeKey, kw, impersonate, count, newDereferenceTrace())
	if err != nil {
		return ref, err
	}
	return val, nil
}

func newDereferenceTrace() *dereferenceTrace {
	return &dereferenceTrace{
		m:          make(map[string]any),
		unresolved: new(bool),
	}
}

func (t *dereferenceTrace) Map() map[string]any {
	return t.m
}

func (t *dereferenceTrace) SetKey(k key.T) error {
	doneKey := k.String()
	return t.Set(doneKey)
}

func (t *dereferenceTrace) Unset(doneKey string) {
	delete(t.m, doneKey)
}

func (t *dereferenceTrace) Clone() *dereferenceTrace {
	trace := dereferenceTrace{m: make(map[string]any), judge: t.judge, deferred: t.deferred, unresolved: t.unresolved}
	for k := range t.m {
		trace.m[k] = nil
	}
	return &trace
}

func (t *dereferenceTrace) Set(doneKey string) error {
	if _, ok := t.m[doneKey]; ok {
		return fmt.Errorf("%w: %s", ErrInfiniteDeferenceRecursion, doneKey)
	} else {
		t.m[doneKey] = nil
	}
	return nil
}

func (t T) dereferenceKey(ref string, section string, impersonate string, count bool, trace *dereferenceTrace) (string, error) {
	refKey, err := key.ParseWithDefaultSection(ref, section)
	if err != nil {
		return "", err
	}

	if err := trace.SetKey(refKey); err != nil {
		return "", err
	}

	if count {
		return t.evalAsCount(refKey, impersonate, trace)
	} else {
		return t.evalAsNoConv(refKey, impersonate, trace)
	}
}

func (t T) dereferenceWellKnown(ref string, section string, impersonate string, count bool, trace *dereferenceTrace) (string, error) {
	if impersonate == "" {
		impersonate = hostname.Hostname()
	}
	switch ref {
	case "nodename":
		return impersonate, nil
	case "short_nodename":
		return strings.SplitN(impersonate, ".", 2)[0], nil
	case "rid":
		return section, nil
	case "rindex":
		l := strings.SplitN(section, "#", 2)
		if len(l) != 2 {
			return section, nil
		}
		return l[1], nil
	case "rgroup":
		l := strings.SplitN(section, "#", 2)
		if len(l) != 2 {
			return section, nil
		}
		return l[0], nil
	case "svcmgr":
		return os.Args[0] + " svc", nil
	case "nodemgr":
		return os.Args[0] + " node", nil
	case "etc":
		return rawconfig.Paths.Etc, nil
	case "var":
		return rawconfig.Paths.Var, nil
	}
	if t.Referrer != nil {
		v, err := t.Referrer.Dereference(ref)
		if err == nil {
			return v, nil
		}
		if _, ok := err.(ErrPostponedRef); ok {
			// The value stands in for what is not built yet, as it always
			// has. The error rides along so a caller reading the value as a
			// number knows it is not one yet.
			return v, err
		}
		if errors.Is(err, ErrUnknownReference) {
			// let intra config dereference happen
		} else {
			// unexpected error
			return v, err
		}
	}
	if v, err := t.dereferenceKey(ref, section, impersonate, count, trace); err == nil {
		return v, nil
	} else if errors.Is(err, ErrInfiniteDeferenceRecursion) {
		return "", err
	} else if errors.Is(err, ErrRefDeferred) {
		// The keyword referenced names a reference deferred: the value
		// referencing it is deferred too, not left with the reference.
		return "", err
	}
	return ref, fmt.Errorf("%w: %s", ErrUnknownReference, ref)
}

func (t *T) LoadRaw(configData rawconfig.T) error {
	t.changed = true
	file := ini.Empty()
	if configData.Data == nil {
		t.file = file
		return nil
	}
	for _, section := range configData.Data.Keys() {
		m, _ := configData.Data.Get(section)
		omap, ok := m.(orderedmap.OrderedMap)
		if !ok {
			return fmt.Errorf("invalid section in raw config format: %+v", m)
		}
		for _, option := range omap.Keys() {
			value, _ := omap.Get(option)
			var v string
			if value == nil {
				v = ""
			} else {
				v = value.(string)
			}
			file.Section(section).Key(option).SetValue(v)
		}
	}
	t.file = file
	return nil
}

func (t T) deleteSection(section string) {
	if _, err := t.file.GetSection(section); err != nil {
		return
	}
	t.file.DeleteSection(section)
}

// MaterializeDefaultSection gives the DEFAULT section a header, so the
// configuration is written with the "[DEFAULT]" line and the keywords of that
// section are visibly grouped under it instead of floating above the first
// driver section header.
//
// This is what the create codepaths do, so a new object configuration looks
// like the OpenSVC v2 ones. A configuration that already has the header is
// left untouched.
func (t *T) MaterializeDefaultSection() {
	t.file.MaterializeDefaultSection()
	t.changed = true
}

// initDefaultSection gives the configuration an id, in its DEFAULT section.
// A DEFAULT section holding no key yet, as the one of a cluster.conf with no
// DEFAULT section, is given its header first: the id would otherwise be
// written floating above the first section header, as if a "[DEFAULT]" line
// had been lost. So is the DEFAULT section of a configuration written for
// the first time, created file-less with keys set, as a sec a daemon
// bootstraps: it has no layout to keep. A DEFAULT section read with keys and
// no header, above the first section header, keeps its layout.
func (t T) initDefaultSection(firstWrite bool) error {
	defaultSection, err := t.file.GetSection("DEFAULT")
	if err != nil {
		defaultSection, err = t.file.NewSection("DEFAULT")
		if err != nil {
			return err
		}
	}
	if firstWrite || len(defaultSection.Keys()) == 0 {
		t.file.MaterializeDefaultSection()
	}
	if !defaultSection.HasKey("id") {
		_, err = defaultSection.NewKey("id", uuid.New().String())
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *T) rawCommit(configData rawconfig.T, configPath string, validate bool) error {
	if !t.changed {
		if t.Referrer == nil || t.Referrer.IsVolatile() {
			return nil
		}
		if t.Referrer.ConfigData() == nil {
			return nil
		}
	}
	if !configData.IsZero() {
		if err := t.LoadRaw(configData); err != nil {
			return err
		}
	}
	if configPath == "" {
		configPath = t.ConfigFilePath
	}
	if len(t.file.Sections()) == 0 {
		return nil
	}
	t.deleteSection("metadata")
	// the file written, whatever configPath says
	_, statErr := os.Stat(t.ConfigFilePath)
	if err := t.initDefaultSection(errors.Is(statErr, os.ErrNotExist)); err != nil {
		return err
	}
	if validate {
		if alerts, err := t.Validate(); err != nil {
			return fmt.Errorf("abort config commit: %w", err)
		} else if alerts.HasError() {
			// Say which keywords are wrong. The caller is often a driver
			// committing a configuration it generated itself, and "validation
			// errors" leaves nobody able to tell what it got wrong.
			return fmt.Errorf("abort config commit:\n%s", alerts.Errors().StringWithoutMeta())
		}
	}
	if t.Referrer != nil && !t.Referrer.IsVolatile() {
		if t.writeGuard != nil && t.base == nil {
			if err := t.writeGuard(); err != nil {
				return err
			}
		}
		if !t.changed {
			if err := t.writeReferrerConfigData(); err != nil {
				return err
			}
		} else {
			if err := t.write(); err != nil {
				return err
			}
		}
	}
	//t.clearRefCache()
	if t.postCommit != nil {
		return t.postCommit()
	}
	return nil
}

func (t *T) Recommit() error {
	t.changed = true
	return t.rawCommit(rawconfig.T{}, "", true)
}

func (t *T) RecommitInvalid() error {
	t.changed = true
	return t.rawCommit(rawconfig.T{}, "", false)
}

func (t *T) Commit() error {
	return t.rawCommit(rawconfig.T{}, "", true)
}

func (t *T) CommitInvalid() error {
	return t.rawCommit(rawconfig.T{}, "", false)
}

func (t *T) CommitTo(configPath string) error {
	return t.rawCommit(rawconfig.T{}, configPath, true)
}

func (t *T) CommitToInvalid(configPath string) error {
	return t.rawCommit(rawconfig.T{}, configPath, false)
}

func (t *T) CommitData(configData rawconfig.T) error {
	t.changed = true
	return t.rawCommit(configData, "", true)
}

func (t *T) CommitDataTo(configData rawconfig.T, configPath string) error {
	t.changed = true
	return t.rawCommit(configData, configPath, true)
}

func (t *T) CommitDataToInvalid(configData rawconfig.T, configPath string) error {
	t.changed = true
	return t.rawCommit(configData, configPath, false)
}

// DeleteSections deletes sections from the config and commit changes
func (t *T) DeleteSections(sections ...string) error {
	if err := t.PrepareDeleteSections(sections...); err != nil {
		return err
	}
	return t.Commit()
}

// PrepareDeleteSections deletes sections from the config without committing changes.
func (t *T) PrepareDeleteSections(sections ...string) error {
	for _, section := range sections {
		if section == "" {
			continue
		}
		if _, err := t.file.GetSection(section); err != nil {
			continue
		}
		t.file.DeleteSection(section)
		t.changed = true
	}
	return nil
}

func (t T) ModTime() time.Time {
	return file.ModTime(t.ConfigFilePath)
}

// PrepareSet applies key operations to config without committing changes.
func (t *T) PrepareSet(kops ...keyop.T) error {
	for _, op := range kops {
		if op.IsZero() {
			return fmt.Errorf("invalid set expression: %s", op)
		}
		if err := t.prepareSetKey(op); err != nil {
			return err
		}
	}
	return nil
}

// PrepareUpdate applies:
//
//	1- delete sections
//	2- unset keywords
//	3- apply key operations
//
// without committing changes.
func (t *T) PrepareUpdate(deleteSections []string, unsetKeys []key.T, keyOps []keyop.T) error {
	if err := t.PrepareDeleteSections(deleteSections...); err != nil {
		return err
	}
	if err := t.PrepareUnset(unsetKeys...); err != nil {
		return err
	}
	if err := t.PrepareSet(keyOps...); err != nil {
		return err
	}
	return nil
}

// Update applies:
//
//	1- delete sections
//	2- unset keywords
//	3- apply key operations
//
// and commit changes.
func (t *T) Update(deleteSections []string, unsetKeys []key.T, keyOps []keyop.T) error {
	if err := t.PrepareUpdate(deleteSections, unsetKeys, keyOps); err != nil {
		return err
	}
	return t.Commit()
}

// ErrUnknownType is the error of a write setting the type of a section to a
// driver om does not know.
var ErrUnknownType = errors.New("unknown type")

// checkTypeSet refuses a write setting the type of a driver section, as
// "pool#x.type = bogus", to a driver neither registered nor offered by the
// type keyword: the section was accepted with a warning, and ignored, as a
// pool missing from "om pool ls" with nothing saying why. A type the
// keyword offers is accepted, as one registered on other operating systems
// only. The sections a configuration already holds are warned of by the
// validation, so a configuration upgraded keeps loading and writable.
//
// The type of a volume is the type of its pool.
func (t *T) checkTypeSet(op keyop.T) error {
	if op.Key.BaseOption() != "type" || op.Value == "" {
		return nil
	}
	rid, err := resourceid.Parse(op.Key.Section)
	if err != nil {
		return nil
	}
	group := rid.DriverGroup()
	if group == driver.GroupUnknown {
		return nil
	}
	// A type is one driver: an append, a merge or a toggle would make it
	// a list of them, as "loop bogus", which no check above would see.
	if op.Op != keyop.Set {
		return fmt.Errorf("%w: %s: the type of a section is set with =, to one driver", ErrUnknownType, op.Key)
	}
	if group == driver.GroupVolume {
		group = driver.GroupPool
	}
	if driver.Exists(driver.NewID(group, op.Value)) {
		return nil
	}
	known := driver.NamesByGroup()[group]
	if len(known) == 0 {
		// A program knowing no driver of the group, as one with no
		// driver loaded, can not tell.
		return nil
	}
	if kw, err := getKeyword(key.New(op.Key.Section, "type"), "", t.Referrer); err == nil && kw != nil {
		if slices.Contains(kw.Candidates, op.Value) {
			return nil
		}
		known = append(known, kw.Candidates...)
	}
	slices.Sort(known)
	known = slices.Compact(known)
	return fmt.Errorf("%w: %s: no %s driver is named %s, the known ones are %s", ErrUnknownType, op.Key, group, op.Value, strings.Join(known, ", "))
}
