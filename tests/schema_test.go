package hdf5_test

import (
	"os"
	"strings"
	"testing"

	js "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/tensoli/hdf5"
)

func TestDefinitionSchema(t *testing.T) {
	meta, err := js.NewCompiler().Compile("../docs/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	check := func(input string, valid bool) {
		t.Helper()
		doc, err := js.UnmarshalJSON(strings.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		if err := meta.Validate(doc); (err == nil) != valid {
			t.Errorf("meta-schema: expected valid=%t for %s: %v", valid, input, err)
		}
		if _, err := hdf5.Compile(doc.(map[string]any)); (err == nil) != valid {
			t.Errorf("compiler: expected valid=%t for %s: %v", valid, input, err)
		}
	}
	for _, name := range []string{"links", "preview", "sir"} {
		data, err := os.ReadFile("../internal/schema/testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		check(string(data), true)
	}
	for _, input := range []string{
		`{}`,
		`{"properties":{"$ref":{"shape":null},"other":false},"additionalProperties":false}`,
		`{"dtype":"float64","shape":["N","C"],"storage":{"chunks":[128,"C"],"unlimited":["N"],"shuffle":true,"scale_offset":7,"deflate":4,"fletcher32":true}}`,
		`{"dtype":{"type":"array","shape":[2],"base":{"type":"enum","base":"int16","members":{"a":-1}}}}`,
		`{"properties":{"token":{"kind":"datatype","dtype":{"type":"opaque","size":8}},"x":{"dtype":{"committed":"/token"},"shape":["N+1"],"axes":[{"scales":["/time"]}]}}}`,
		`{"dtype":{"type":"vlen","base":"reference"},"storage":{"fill":[]}}`,
	} {
		check(input, true)
	}
	for _, input := range []string{
		`{"properties":{"x":{"dtype":"int128"}}}`,
		`{"patternProperties":{"x":{"items":{}}}}`,
		`{"anyOf":[{"$ref":"#"}]}`,
		`{"attributes":{"properties":{"x":{"shape":["*+1"]}}}}`,
		`{"dimensions":{"2bad":{}}}`,
		`{"dimensions":{"N":{"enum":[[1]]}}}`,
		`{"type":"bogus"}`,
		`{"kind":"datatype","shape":[]}`,
		`{"dtype":{"type":"compound","fields":{"x":{"type":"string","length":0}}}}`,
		`{"dtype":{"type":"enum","base":"float32"}}`,
		`{"dtype":{"type":"int32","charset":"ascii"}}`,
		`{"dtype":{"committed":"/a/../b"}}`,
		`{"axes":[{"scales":["/x","/x"]}]}`,
		`{"scale":"x","axes":[{"scales":["/y"]}]}`,
		`{"storage":{"shuffle":true}}`,
		`{"shape":["N"],"storage":{"chunks":[1],"unlimited":["N","N"]}}`,
		`{"dtype":"float64","shape":[3],"storage":{"chunks":[2],"scale_offset":7,"fill":0}}`,
		`{"shape":[3],"storage":{"chunks":[2],"deflate":10}}`,
	} {
		check(input, false)
	}
}
