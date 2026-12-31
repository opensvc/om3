package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/andreazorzetto/yh/highlight"
	"github.com/fatih/color"
	"github.com/mattn/go-runewidth"
	"k8s.io/client-go/util/jsonpath"
	"sigs.k8s.io/yaml"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/flatten"
	"github.com/opensvc/om3/v3/util/render"
	"github.com/opensvc/om3/v3/util/render/palette"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	// RenderFunc is the protype of human format renderer functions.
	RenderFunc func() string

	// Renderer hosts the renderer options and data, and exposes the rendering
	// method.
	Renderer struct {
		DefaultOutput string
		Output        string

		// DefaultSort is the order a listing comes in when the caller asks
		// for none, as a comma separated list of the fields to order on, each
		// optionally prefixed with "-" to reverse it. Sort overrides it, and
		// a Sort beginning with "+" extends it, the way Output and
		// DefaultOutput already work. Without either, a listing is ordered
		// on its columns, left to right.
		DefaultSort string
		Sort        string

		Color         string
		Data          any
		HumanRenderer RenderFunc
		Colorize      *palette.ColorPaletteFunc
		Stream        bool
	}

	renderer interface {
		Render() string
	}

	getItemser interface {
		GetItems() any
	}
)

var (
	indent              = "    "
	regexpJSONKey       = regexp.MustCompile(`(".+":)`)
	regexpJSONReference = regexp.MustCompile(`({[\w.#-_:]+})`)
	regexpJSONScope     = regexp.MustCompile(`(@.+)(":)`)
	regexpJSONErrors    = regexp.MustCompile(`(")(down|err|error)(")`)
	regexpJSONOptimal   = regexp.MustCompile(`(")(up|standby|ok)(")([^:]|$)`)
	regexpJSONWarning   = regexp.MustCompile(`(")(warn)(")`)
	regexpJSONSecondary = regexp.MustCompile(`(")(n/a)(")`)

	regexpANSI = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

// Sprint returns the string representation of the data in one of the
// supported format (json, flat, human, ...).
//
// The human format needs a RenderFunc to be passed.
func (t Renderer) Sprint() (string, error) {
	var (
		options, format string
	)
	if t.DefaultOutput != "" {
		if t.Output == "auto" {
			t.Output = t.DefaultOutput
		}
		if strings.HasPrefix(t.Output, "+") {
			t.Output = t.DefaultOutput + "," + t.Output[1:]
		}
	}
	if t.DefaultSort != "" {
		switch {
		case t.Sort == "":
			t.Sort = t.DefaultSort
		case strings.HasPrefix(t.Sort, "+"):
			t.Sort = t.DefaultSort + "," + t.Sort[1:]
		}
	}
	if i := strings.Index(t.Output, "="); i > 0 {
		options = t.Output[i+1:]
		format = t.Output[:i]
	} else {
		format = t.Output
	}
	// Before the format is chosen, so that the json and the table come in the
	// same order. The columns are read first all the same, so that a sort can
	// name one: a reader sees TYPE, not data.status.type.
	if t.Sort == "" {
		// Neither the caller nor the command chose an order: the columns
		// of the listing give it, left to right, so it is the same at each
		// run.
		spec := t.DefaultOutput
		if strings.HasPrefix(t.Output, "tab=") {
			spec = t.Output
		}
		if err := sortDataByColumns(t.Data, spec); err != nil {
			return "", err
		}
	} else if err := sortData(t.Data, t.Sort, tabColumns(t.Output, t.DefaultOutput)); err != nil {
		return "", err
	}
	formatID := toID[format]

	render.SetColor(t.Color)
	if t.Colorize == nil {
		t.Colorize = palette.DefaultFuncPalette()
	}
	t.Data = emptyNotNull(t.Data)
	switch formatID {
	case Flat:
		var sep string
		if t.Stream {
			sep = "---\n"
		}
		b, err := json.Marshal(t.Data)
		if err != nil {
			panic(err)
		}
		if color.NoColor {
			return sep + flatten.SprintFlat(b), nil
		} else {
			return sep + flatten.SprintFlatColor(b, t.Colorize), nil
		}
	case JSON:
		b, err := json.MarshalIndent(t.Data, "", indent)
		if err != nil {
			return "", err
		}
		s := string(b) + "\n"
		s = regexpJSONKey.ReplaceAllString(s, t.Colorize.Primary("$1"))
		s = regexpJSONReference.ReplaceAllString(s, t.Colorize.Optimal("$1"))
		s = regexpJSONScope.ReplaceAllString(s, t.Colorize.Error("$1")+"$2")
		s = regexpJSONErrors.ReplaceAllString(s, "$1"+t.Colorize.Error("$2")+"$3")
		s = regexpJSONOptimal.ReplaceAllString(s, "$1"+t.Colorize.Optimal("$2")+"$3$4")
		s = regexpJSONWarning.ReplaceAllString(s, "$1"+t.Colorize.Warning("$2")+"$3")
		s = regexpJSONSecondary.ReplaceAllString(s, "$1"+t.Colorize.Secondary("$2")+"$3")
		return s, nil
	case JSONLine:
		b, err := json.Marshal(t.Data)
		if err != nil {
			return "", err
		}
		return string(b) + "\n", nil
	case YAML:
		var sep string
		if t.Stream {
			sep = "---\n"
		}
		b, err := yaml.Marshal(t.Data)
		if err != nil {
			return "", err
		}
		if color.NoColor {
			return string(b) + sep, nil
		} else {
			buf := bytes.NewBuffer(b)
			s, err := highlight.Highlight(buf)
			if err != nil {
				return "", err
			}
			return s + sep, nil
		}
	case Tab:
		s, err := t.renderTab(options)
		if err != nil {
			return "", err
		}
		return s, nil
	case Template:
		s, err := t.renderTemplate(options)
		if err != nil {
			return "", err
		}
		return s, nil
	default:
		if t.HumanRenderer != nil {
			return t.HumanRenderer(), nil
		}
		if r, ok := t.Data.(renderer); ok {
			return r.Render(), nil
		}
		b, err := json.MarshalIndent(t.Data, "", indent)
		if err != nil {
			return "", err
		}
		return string(b) + "\n", nil
	}
}

// unstructureder is the view a type composes for a tab render, when
// its columns are not its fields.
type unstructureder interface {
	Unstructured() map[string]any
}

var jsonRegexp = regexp.MustCompile(`^\{\.?([^{}]+)\}$|^\.?([^{}]+)$`)

// RelaxedJSONPathExpression attempts to be flexible with JSONPath expressions, it accepts:
//   - metadata.name (no leading '.' or curly braces '{...}'
//   - {metadata.name} (no leading '.')
//   - .metadata.name (no curly braces '{...}')
//   - {.metadata.name} (complete expression)
//
// And transforms them all into a valid jsonpath expression:
//
//	{.metadata.name}
func RelaxedJSONPathExpression(pathExpression string) (string, error) {
	if len(pathExpression) == 0 {
		return pathExpression, nil
	}
	submatches := jsonRegexp.FindStringSubmatch(pathExpression)
	if submatches == nil {
		return "", fmt.Errorf("unexpected path string, expected a 'name1.name2' or '.name1.name2' or '{name1.name2}' or '{.name1.name2}'")
	}
	if len(submatches) != 3 {
		return "", fmt.Errorf("unexpected submatch list: %v", submatches)
	}
	var fieldSpec string
	if len(submatches[1]) != 0 {
		fieldSpec = submatches[1]
	} else {
		fieldSpec = submatches[2]
	}
	return fmt.Sprintf("{.%s}", fieldSpec), nil
}

// indirect returns the value a cell is about, which for the optional
// fields of the api types is what their pointer points at. It reports
// false when there is nothing behind it.
func indirect(v reflect.Value) (reflect.Value, bool) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return v, false
		}
		v = v.Elem()
	}
	return v, v.IsValid()
}

// rows returns the values a tab render makes a row of.
//
// They are handed to the jsonpath as they are, typed. The jsonpath
// resolves a struct field by its json tag, which is the name the tab
// expressions already use, so nothing has to restate the types to be
// selectable: what the api sends and what a tab render selects cannot
// drift apart.
//
// A type whose columns are not its fields, the heartbeat table entry
// and its beating and stale words for example, implements Unstructured
// and is rendered from the map it returns. That is what the interface
// is for now: a view the type composes, not a copy of the type.
func rows(data any) []any {
	if data == nil {
		return nil
	}
	switch reflect.TypeOf(data).Kind() {
	case reflect.Slice, reflect.Array:
		v := reflect.ValueOf(data)
		l := make([]any, 0, v.Len())
		for i := 0; i < v.Len(); i++ {
			l = append(l, row(v.Index(i).Interface()))
		}
		return l
	default:
		return []any{row(data)}
	}
}

func row(v any) any {
	if i, ok := v.(unstructureder); ok {
		return i.Unstructured()
	}
	return v
}

// lookupItem is a row a jsonpath is evaluated on, typed first, and as the
// json decoder makes it of the row marshaled when the typed row has nothing
// at the path.
//
// The jsonpath does not resolve a field promoted from an embedded pointer
// to a struct, as the avail of an object status, nor a value its type
// marshals as something else than its fields: the json form has them under
// the keys the json output shows, which are the keys a tab expression or a
// sort key names.
type lookupItem struct {
	typed     any
	asJSON    any
	marshaled bool
}

func newLookupItem(v any) *lookupItem {
	return &lookupItem{typed: v}
}

func (t *lookupItem) json() any {
	if !t.marshaled {
		t.marshaled = true
		if b, err := json.Marshal(t.typed); err == nil {
			var v any
			if err := json.Unmarshal(b, &v); err == nil {
				t.asJSON = v
			}
		}
	}
	return t.asJSON
}

// FindResults returns the values at the path of the jsonpath, and the
// error of the typed row when its json form has none either.
func (t *lookupItem) FindResults(jp *jsonpath.JSONPath) ([][]reflect.Value, error) {
	values, err := jp.FindResults(t.typed)
	if err == nil && len(values) > 0 && len(values[0]) > 0 {
		return values, nil
	}
	asJSON := t.json()
	if asJSON == nil {
		return values, err
	}
	if jsonValues, jsonErr := jp.FindResults(asJSON); jsonErr == nil && len(jsonValues) > 0 && len(jsonValues[0]) > 0 {
		return jsonValues, nil
	}
	return values, err
}

func (t Renderer) renderTab(options string) (string, error) {
	var (
		hasHeader bool
	)
	jsonPaths := make([]*jsonpath.JSONPath, 0)
	headers := make([]string, 0)
	formats := make([]string, 0)
	for _, option := range strings.Split(options, ",") {
		l := strings.Split(option, ":")
		var header, jp string
		switch len(l) {
		case 2:
			header = l[0]
			jp = l[1]
		case 1:
			jp = option
		default:
			continue
		}
		format := ""
		if base, f, ok := strings.Cut(jp, "|"); ok && cellFormats[f] {
			jp, format = base, f
		}
		if rjp, err := RelaxedJSONPathExpression(jp); err != nil {
			return "", err
		} else {
			jp = rjp
		}
		jsonPath := jsonpath.New(option)
		if err := jsonPath.Parse(jp); err != nil {
			return "", err
		}
		headers = append(headers, header)
		jsonPaths = append(jsonPaths, jsonPath)
		formats = append(formats, format)
		if header != "" {
			hasHeader = true
		}
	}
	var data any
	if i, ok := t.Data.(getItemser); ok {
		data = i.GetItems()
	} else {
		data = t.Data
	}
	lines := rows(data)
	w := bytes.NewBuffer([]byte{})
	needAlign := len(jsonPaths) > 1

	calculateColumnWidths := func(rows [][]string) []int {
		widths := make([]int, len(rows[0]))
		for _, row := range rows {
			for i, cell := range row {
				plain := regexpANSI.ReplaceAllString(cell, "")
				w := runewidth.StringWidth(plain)
				if w > widths[i] {
					widths[i] = w
				}
			}
		}
		return widths
	}

	sprintAligned := func(rows [][]string) {
		if len(rows) == 0 {
			return
		}
		columnWidths := calculateColumnWidths(rows)

		for _, row := range rows {
			for i, cell := range row {
				if needAlign {
					plain := regexpANSI.ReplaceAllString(cell, "")
					padding := columnWidths[i] - runewidth.StringWidth(plain)
					fmt.Fprint(w, cell)
					if padding > 0 {
						fmt.Fprint(w, strings.Repeat(" ", padding))
					}
					fmt.Fprint(w, "  ")
				} else {
					fmt.Fprint(w, cell)
				}
			}
			fmt.Fprintln(w)
		}
	}

	rows := make([][]string, 0)
	if hasHeader {
		rows = append(rows, headers)
	}
	for _, line := range lines {
		item := newLookupItem(line)
		row := make([]string, len(jsonPaths))
		for i, jsonPath := range jsonPaths {
			values, err := item.FindResults(jsonPath)
			if err != nil {
				row[i] = "-"
				continue
			}
			valueStrings := []string{}
			if len(values) == 0 || len(values[0]) == 0 {
				row[i] = "-"
				continue
			}
			for arrIx := range values {
				for valIx := range values[arrIx] {
					v, ok := indirect(values[arrIx][valIx])
					if !ok {
						// An optional field the sender left out has
						// nothing to print, as an absent key had.
						continue
					}
					if s, ok := formatCell(formats[i], v); ok {
						valueStrings = append(valueStrings, s)
						continue
					}
					switch i := v.Interface().(type) {
					case time.Time:
						valueStrings = append(valueStrings, i.Format(time.RFC3339))
					case float64:
						// A whole number decoded from json arrives as a
						// float64, and %v renders one in exponent form past
						// six digits: a 209715200 bytes size read as
						// 2.097152e+08, and a 500ms delay as 5e+08. Print the
						// digits, which is what was sent and what a reader or
						// a script can use.
						valueStrings = append(valueStrings, strconv.FormatFloat(i, 'f', -1, 64))
					default:
						valueStrings = append(valueStrings, fmt.Sprintf("%v", i))
					}
				}
			}
			if len(valueStrings) == 0 {
				row[i] = "-"
				continue
			}
			row[i] = colorCell(formats[i], strings.Join(valueStrings, ","), t.Colorize)
		}
		rows = append(rows, row)
	}
	sprintAligned(rows)
	return w.String(), nil
}

// Print prints the representation of the data in one of the
// supported format (json, flat, human, ...).
//
// The human format needs a RenderFunc to be passed.
// Print writes the rendered data to stdout, and returns what stopped it from
// rendering.
//
// The error is returned rather than written to stderr, so that a command whose
// output could not be rendered fails instead of succeeding silently. A
// misspelled column or sort field used to print a line to stderr and exit 0,
// which a script reading the empty stdout had no way to notice.
func (t Renderer) Print() error {
	s, err := t.Sprint()
	if err != nil {
		return err
	}
	fmt.Print(s)
	return nil
}

// emptyNotNull returns data with a nil slice in place of an empty one, as
// JSON Marshal renders "null" for a slice never allocated: a listing of
// nothing is an empty list, which a script iterates, not null. The slice is
// data itself, or the Items of the list an api answers with, which a listing
// prints as it is in the machine formats. A list is copied, never changed.
func emptyNotNull(data any) any {
	v := reflect.ValueOf(data)
	switch {
	case !v.IsValid():
		return data
	case v.Kind() == reflect.Slice:
		if v.IsNil() {
			return reflect.MakeSlice(v.Type(), 0, 0).Interface()
		}
	case v.Kind() == reflect.Struct:
		items := v.FieldByName("Items")
		if items.IsValid() && items.Kind() == reflect.Slice && items.IsNil() {
			c := reflect.New(v.Type()).Elem()
			c.Set(v)
			c.FieldByName("Items").Set(reflect.MakeSlice(items.Type(), 0, 0))
			return c.Interface()
		}
	case v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Kind() == reflect.Struct:
		items := v.Elem().FieldByName("Items")
		if items.IsValid() && items.Kind() == reflect.Slice && items.IsNil() {
			c := reflect.New(v.Elem().Type())
			c.Elem().Set(v.Elem())
			c.Elem().FieldByName("Items").Set(reflect.MakeSlice(items.Type(), 0, 0))
			return c.Interface()
		}
	}
	return data
}

// cellFormats are the formats a column of a tab render may name after its
// path, as SIZE:data.size|size.
var cellFormats = map[string]bool{
	"error":  true,
	"ref":    true,
	"size":   true,
	"status": true,
}

// colorCell returns the text of a cell in the color its column's format gives
// it, for the issues to stand out in a listing: "status" colors a state word as
// the other outputs do, and "error" says in red what went wrong, a text or a
// count, 0 being none. A word with no color is one that is neither good nor bad.
//
// The color is given to the text only, once the value is formatted, so neither
// the sort nor the json see it.
func colorCell(format, s string, colorize *palette.ColorPaletteFunc) string {
	switch format {
	case "error":
		// "[]" is how an empty list of errors prints.
		if s != "" && s != "0" && s != "[]" {
			return colorize.Error(s)
		}
	case "status":
		switch s {
		case "up", "standby":
			return colorize.Optimal(s)
		case "warn", "aborted":
			return colorize.Warning(s)
		case "down", "failed", "refused":
			return colorize.Error(s)
		case "n/a", "undef":
			return colorize.Secondary(s)
		}
		// The states of the monitors: "start failed", "drain failed".
		if strings.HasSuffix(s, " failed") {
			return colorize.Error(s)
		}
	}
	return s
}

// formatCell returns the value of a cell in the format its column names,
// and false for a column naming none, or a value the format does not take,
// which is then printed as it is: "size" prints a number of bytes in the
// compact binary units, 4gi for 4294967296, and "ref" an object path as a
// keyword names an object of its kind, its kind implied: its name alone for
// an object of the system namespace, system/store/tar1 as tar1, and
// <namespace>//<name> otherwise, test/store/tar1 as test//tar1 and
// registry/corp, of the root namespace, as root//corp. A value naming no
// object path, as the name of a section, is printed as it is.
func formatCell(format string, v reflect.Value) (string, bool) {
	switch format {
	case "ref":
		if v.Kind() != reflect.String {
			return "", false
		}
		return naming.KindRefOf(v.String())
	case "size":
	default:
		// "status" and "error" give a color, not a form: see colorCell.
		return "", false
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return sizeconv.BSizeCompact(float64(v.Int())), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return sizeconv.BSizeCompact(float64(v.Uint())), true
	case reflect.Float32, reflect.Float64:
		return sizeconv.BSizeCompact(v.Float()), true
	}
	return "", false
}
