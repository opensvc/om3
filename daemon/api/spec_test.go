package api

import (
	"regexp"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// The spec the daemon serves at /api/openapi is a valid OpenAPI document, so
// the clients and the tools generating code from it read it as written:
// a schema in a form the loader does not know is silently left untyped.
func TestSpecValidates(t *testing.T) {
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// The properties of the schemas are named in lower_snake case. A few were
// not, the ones added next to them following their neighbours.
func TestSpecPropertiesAreLowerSnake(t *testing.T) {
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	valid := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	var check func(where string, ref *openapi3.SchemaRef)
	check = func(where string, ref *openapi3.SchemaRef) {
		// A reference is checked where it is defined.
		if ref == nil || ref.Ref != "" || ref.Value == nil {
			return
		}
		for name, property := range ref.Value.Properties {
			if !valid.MatchString(name) {
				t.Errorf("%s.%s: the property is not in lower_snake case", where, name)
			}
			check(where+"."+name, property)
		}
		check(where+"[]", ref.Value.Items)
		check(where+"{}", ref.Value.AdditionalProperties.Schema)
		for _, l := range []openapi3.SchemaRefs{ref.Value.AllOf, ref.Value.AnyOf, ref.Value.OneOf} {
			for _, one := range l {
				check(where, one)
			}
		}
	}
	for name, schema := range spec.Components.Schemas {
		check(name, schema)
	}
}
