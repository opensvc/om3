package output

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"k8s.io/client-go/util/jsonpath"
)

// sortKey is one term of a sort expression: what to order on, and which way.
type sortKey struct {
	path *jsonpath.JSONPath
	expr string
	desc bool

	// self is the term ".", which names the item itself rather than a field
	// of it, for a listing whose items are bare values.
	self bool
}

// parseSort reads a comma separated sort expression, each term naming either a
// column of the listing, by the header the table shows it under, or the field
// a tab expression would select, optionally prefixed with "-" to reverse it.
//
//	--sort=-STARTED_AT,PATH
//	--sort=-started_at,path
//
// The column comes first, because that is the name a reader has seen. The
// field remains, because a listing can carry more than it shows.
//
// The "-" has to be written with "--sort=" rather than "--sort ", or the
// shell's flag parser reads it as the next option.
func parseSort(s string, columns map[string]string) ([]sortKey, error) {
	keys := make([]sortKey, 0)
	for _, term := range strings.Split(s, ",") {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		key := sortKey{}
		if strings.HasPrefix(term, "-") {
			key.desc = true
			term = term[1:]
		} else if strings.HasPrefix(term, "+") {
			term = term[1:]
		}
		if term == "" {
			continue
		}
		key.expr = term
		if expr, ok := columns[strings.ToUpper(term)]; ok {
			term = expr
		}
		if term == "." {
			key.self = true
			keys = append(keys, key)
			continue
		}
		expr, err := RelaxedJSONPathExpression(term)
		if err != nil {
			return nil, fmt.Errorf("sort %s: %w", term, err)
		}
		p := jsonpath.New(term)
		if err := p.Parse(expr); err != nil {
			return nil, fmt.Errorf("sort %s: %w", term, err)
		}
		key.path = p
		keys = append(keys, key)
	}
	return keys, nil
}

// sortValue is one field of one item, reduced to something comparable.
//
// A field the item does not carry is absent rather than empty, and absent
// sorts last whichever way the order runs: a listing puts what it knows first,
// and reversing the order is not a reason to lead with what it does not.
type sortValue struct {
	absent bool
	number float64
	text   string
	isNum  bool
}

func (a sortValue) compare(b sortValue) int {
	if a.isNum && b.isNum {
		switch {
		case a.number < b.number:
			return -1
		case a.number > b.number:
			return 1
		default:
			return 0
		}
	}
	return naturalCompare(a.text, b.text)
}

// naturalCompare orders two texts the way a reader counts: the digit runs
// compare as the numbers they write, so disk#2 comes before disk#10, and n2
// before n10. The rest compares as text.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		da, db := isDigit(a[0]), isDigit(b[0])
		switch {
		case da && db:
			na, ra := digitRun(a)
			nb, rb := digitRun(b)
			// The run without its leading zeros is the number: the longer
			// one is the larger, and runs of one length compare as text.
			ta, tb := strings.TrimLeft(na, "0"), strings.TrimLeft(nb, "0")
			if len(ta) != len(tb) {
				if len(ta) < len(tb) {
					return -1
				}
				return 1
			}
			if c := strings.Compare(ta, tb); c != 0 {
				return c
			}
			if c := strings.Compare(na, nb); c != 0 {
				return c
			}
			a, b = ra, rb
		case da != db, a[0] != b[0]:
			return strings.Compare(a[:1], b[:1])
		default:
			a, b = a[1:], b[1:]
		}
	}
	return strings.Compare(a, b)
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// digitRun splits s after its leading digits.
func digitRun(s string) (string, string) {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

// valueOf reduces what a jsonpath found on an item to something comparable.
//
// An instant is compared as an instant and not as the string it is rendered
// as: two nodes of one cluster can report the same moment with different utc
// offsets, and the text of those does not order the way the moments do.
func valueOf(key sortKey, item *lookupItem) (sortValue, bool) {
	var v reflect.Value
	if key.self {
		v = reflect.ValueOf(item.typed)
	} else {
		results, err := item.FindResults(key.path)
		if err != nil {
			// The item has no such field. Told apart from a field it has and
			// has nothing in, which is absent rather than unknown.
			return sortValue{absent: true}, false
		}
		if len(results) == 0 || len(results[0]) == 0 {
			return sortValue{absent: true}, true
		}
		v = results[0][0]
	}
	iv, ok := indirect(v)
	if !ok {
		return sortValue{absent: true}, true
	}
	v = iv
	switch i := v.Interface().(type) {
	case time.Time:
		return sortValue{isNum: true, number: float64(i.UnixNano())}, true
	case time.Duration:
		return sortValue{isNum: true, number: float64(i)}, true
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return sortValue{isNum: true, number: float64(v.Int())}, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return sortValue{isNum: true, number: float64(v.Uint())}, true
	case reflect.Float32, reflect.Float64:
		return sortValue{isNum: true, number: v.Float()}, true
	case reflect.Bool:
		n := 0.0
		if v.Bool() {
			n = 1
		}
		return sortValue{isNum: true, number: n}, true
	}
	return sortValue{text: fmt.Sprintf("%v", v.Interface())}, true
}

// sortData orders the items of a listing in place.
//
// It is done here rather than by whoever assembled the data, and rather than
// by the daemon that served it, because a listing is often the union of what
// several nodes answered: each of them can only order its own share, and the
// order of the whole is the client's to decide once it holds the whole.
//
// It is done before the format is chosen, so that a machine reading the json
// and a person reading the table are given the same order.
func sortData(data any, s string, columns map[string]string) error {
	if s == "" || data == nil {
		return nil
	}
	keys, err := parseSort(s, columns)
	if err != nil {
		return err
	}
	return sortDataKeys(data, keys, columns, true)
}

// sortDataByColumns orders the items of a listing on its columns, left to
// right, the order a listing comes in when neither the caller nor the
// command chose one: without it, a listing assembled from maps and from the
// answers of several nodes comes in a different order at each run.
//
// A column the sort can not read, or that no item carries, is passed over
// rather than refused: the caller did not name it.
func sortDataByColumns(data any, spec string) error {
	if data == nil || !strings.HasPrefix(spec, "tab=") {
		return nil
	}
	columns := tabColumns(spec)
	keys := make([]sortKey, 0)
	for _, option := range strings.Split(spec[len("tab="):], ",") {
		header, expr, ok := strings.Cut(option, ":")
		if !ok || header == "" || expr == "" {
			continue
		}
		l, err := parseSort(header, columns)
		if err != nil {
			continue
		}
		keys = append(keys, l...)
	}
	return sortDataKeys(data, keys, columns, false)
}

// sortDataKeys orders the items of a listing on keys. Strict, a key no item
// carries is an error, else it is passed over.
func sortDataKeys(data any, keys []sortKey, columns map[string]string, strict bool) error {
	if len(keys) == 0 {
		return nil
	}
	// A listing that wraps its items is unwrapped the way the table renderer
	// unwraps it, or a sort would quietly do nothing to the listings that
	// need it most. The slice a wrapper hands back shares its backing array,
	// so ordering it orders what the wrapper holds.
	if i, ok := data.(getItemser); ok {
		data = i.GetItems()
	}
	v := reflect.ValueOf(data)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		// One item is already in order.
		return nil
	}
	n := v.Len()
	if n < 2 {
		return nil
	}

	// The values are read once per item rather than on every comparison: a
	// jsonpath lookup is reflection, and a sort asks O(n log n) times.
	values := make([][]sortValue, n)
	known := make([]bool, len(keys))
	for i := 0; i < n; i++ {
		item := newLookupItem(row(v.Index(i).Interface()))
		values[i] = make([]sortValue, len(keys))
		for j, key := range keys {
			value, ok := valueOf(key, item)
			values[i][j] = value
			known[j] = known[j] || ok
		}
	}
	if !strict {
		kept := keys[:0:0]
		for j, key := range keys {
			if known[j] {
				kept = append(kept, key)
			}
		}
		if len(kept) != len(keys) {
			return sortDataKeys(data, kept, columns, true)
		}
	}
	for j, ok := range known {
		if !ok {
			// Not one item of the listing has this field. Ordering on it
			// would do nothing at all, and a misspelled name that quietly
			// does nothing is worse than one that says so. The columns are
			// named, because they are what the reader has in front of them.
			if l := headers(columns); len(l) > 0 {
				return fmt.Errorf("sort %s: the listing has no such column or field. Columns: %s",
					keys[j].expr, strings.Join(l, ", "))
			}
			return fmt.Errorf("sort %s: the listing has no such field", keys[j].expr)
		}
	}
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		for j, key := range keys {
			va, vb := values[order[a]][j], values[order[b]][j]
			if va.absent != vb.absent {
				// Decided before the direction is applied, so that reversing
				// the order does not bring what the listing does not know to
				// the top.
				return vb.absent
			}
			c := va.compare(vb)
			if c == 0 {
				continue
			}
			if key.desc {
				return c > 0
			}
			return c < 0
		}
		return false
	})

	sorted := reflect.MakeSlice(reflect.SliceOf(v.Type().Elem()), n, n)
	for i, j := range order {
		sorted.Index(i).Set(v.Index(j))
	}
	reflect.Copy(v, sorted)
	return nil
}

// tabColumns maps the header of each column of a tab expression to what it
// selects, so a sort can name a column the way the table shows it.
//
// The listing's own columns are read even when the format asked for is json:
// the fields are the same, and a reader who has seen the table knows them by
// their headers whichever format they then ask for.
func tabColumns(outputs ...string) map[string]string {
	columns := make(map[string]string)
	for _, output := range outputs {
		if !strings.HasPrefix(output, "tab=") {
			continue
		}
		for _, option := range strings.Split(output[len("tab="):], ",") {
			header, expr, ok := strings.Cut(option, ":")
			if !ok || header == "" || expr == "" {
				continue
			}
			// The column orders on its field, not on the format it is
			// shown in, a size as a number of bytes.
			if base, f, ok := strings.Cut(expr, "|"); ok && cellFormats[f] {
				expr = base
			}
			if _, done := columns[strings.ToUpper(header)]; !done {
				columns[strings.ToUpper(header)] = expr
			}
		}
	}
	return columns
}

// headers lists the column names a sort can name, for an error to say what it
// could have been.
func headers(columns map[string]string) []string {
	l := make([]string, 0, len(columns))
	for header := range columns {
		l = append(l, header)
	}
	sort.Strings(l)
	return l
}
