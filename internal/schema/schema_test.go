package schema

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/tensoli/hdf5/internal/format"
)

func source(t *testing.T, path string) format.Source {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return format.Source{Reader: bytes.NewReader(b), Size: uint64(len(b)), Limit: 4 << 20}
}

func document(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var dst bytes.Buffer
	if err := json.Compact(&dst, b); err != nil {
		t.Fatal(err)
	}
	return dst.String()
}

func compile(t *testing.T, text string) *Schema {
	t.Helper()
	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	s, err := Compile(doc)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// These cases are adapted from TOM's store tests. The fixture documents
// are JSON serializations of the original YAML, not a new schema grammar.
func TestTOM(t *testing.T) {
	for _, tc := range []struct{ name, path, from, to, want string }{
		{"preview", "preview", "", "", ""},
		{"preview", "preview", "float32", "float64", "/1/intensity"},
		{"preview", "preview", "N+482", "N+481", "dimension N"},
		{"preview", "preview", `"minimum":2`, `"minimum":4`, "dimension C"},
		{"preview", "preview", `"counts"`, `"cps"`, "/1/intensity/@units"},
		{"preview", "preview", `"length":8`, `"length":12`, "string length"},
		{"preview", "preview", `"shape":[]`, `"shape":null`, "null dataspace"},
		{"preview", "preview", `"const":2566`, `"const":1`, "/1/count"},
		{"links", "schema", "", "", ""},
		{"links", "schema", `"dimensions":{"N":{"minimum":5}},`, "", "dimension N"},
		{"links", "schema", `"a":{"dtype":"float64"`, `"a":{"dtype":"float32"`, "/1/a"},
		{"links", "schema", `"b":{"dtype":"float64"`, `"b":{"dtype":"float32"`, "/2/b"},
		{"links", "schema", `"maxItems":10`, `"maxItems":9`, "/2/t"},
		{"links", "schema", `"minus":-1`, `"minus":1`, "enum member"},
		{"links", "schema", `"shape":[3]`, `"shape":[2]`, "array datatype shape"},
		{"links", "schema", `"bytes":{"base":"uint8","type":"vlen"},`, "", ""},
		{"links", "schema", `"type":"compound"`, `"type":"compound","additionalFields":false`, ""},
		{"links", "schema", `"fields":{"bytes":{"base":"uint8","type":"vlen"},`, `"additionalFields":false,"fields":{`, "unexpected compound fields"},
		{"links", "schema", `"nullspace","records"`, `"nullspace","records","missing"`, "missing"},
		{"links", "schema", `"nullspace","records"`, `"nullspace","records","indirect"`, "indirect"},
		{"links", "schema", `"nullspace","records"`, `"nullspace","records","loop"`, "loop"},
		{"links", "schema", `"a":{"dtype":"float64","shape":["N"]}`, `"a":{"oneOf":[{"shape":["N+1"]},{"shape":["N"]}]}`, ""},
		{"links", "schema", `"a":{"dtype":"float64","shape":["N"]}`, `"a":{"anyOf":[{"shape":["N+1"]},{"shape":["N+2"]}]}`, "dimension N"},
	} {
		t.Run(tc.name+"/"+tc.want, func(t *testing.T) {
			text := document(t, tc.name)
			if !strings.Contains(text, tc.from) {
				t.Fatal("stale mutation", tc.from)
			}
			s := compile(t, strings.Replace(text, tc.from, tc.to, 1))
			err := s.Validate(source(t, "testdata/"+tc.path+".h5"))
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestInvalidSchema(t *testing.T) {
	for _, text := range []string{
		`{"shape":["N*2"]}`, `{"attributes":{"properties":{"x":{"dtype":"bogus"}}}}`,
		`{"attributes":{"required":"bad"}}`, `{"dimensions":{"N":{"minimum":"bad"}}}`,
		`{"attributes":{"$ref":"#"}}`, `{"items":{"type":"number"}}`,
		`{"dtype":{"type":"compound","fields":{"x":{"type":"vlen","base":"bad"}}}}`,
		`{"properties":{"a":{"$dynamicRef":"https://example.org/"}}}`, `{"$schema":"http://json-schema.org/draft-07/schema#"}`,
	} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(text), &doc); err != nil {
			t.Fatal(err)
		}
		if _, err := Compile(doc); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
}

func TestProducers(t *testing.T) {
	sir := compile(t, document(t, "sir"))
	pda := compile(t, `{"required":["pda"],"properties":{"pda":{"required":["scan","channel_1"],"properties":{
		"scan":{"shape":["N","C"],"dtype":"float64","attributes":{"required":["units","wavelength_nm"],"properties":{"units":{"const":"AU"},"wavelength_nm":{"shape":["C"],"dtype":"float32"}}}},
		"channel_1":{"shape":["T"],"dtype":"float64"}},"dimensions":{"C":{"maximum":512}}}}}`)
	for _, tc := range []struct {
		name string
		s    *Schema
	}{
		{"tis-sir", sir},
		{"tis-mrm", compile(t, `{"required":["ms"],"properties":{"ms":{"required":["raw"],"properties":{"raw":{"shape":[1],"dtype":{"type":"vlen","base":"uint8"}}}}}}`)},
		{"tis-profile", compile(t, `{"properties":{"ms":{"required":["events","axes","raw"],"properties":{"raw":{"shape":[3]}}}},"required":["ms"]}`)},
		{"tup-pda", pda}, {"tup-boundary", pda},
		{"tup-graph", compile(t, `{"required":["sm","bsm"],"properties":{"sm":{"required":["sample_temperature"],"properties":{"sample_temperature":{"dtype":"float32","attributes":{"properties":{"units":{"const":"°C"}}}}}}}}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := source(t, "../../testdata/"+tc.name+".hd5")
			if err := tc.s.Validate(src); err != nil {
				t.Fatal(err)
			}
			if err := compile(t, `{}`).Validate(src); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := sir.Validate(source(t, "../../testdata/tup-pda.hd5")); err == nil || !strings.Contains(err.Error(), "ms") {
		t.Fatal("wrong producer accepted", err)
	}
	if err := compile(t, `{}`).Validate(format.Source{Reader: bytes.NewReader([]byte("\x89HDF\r\n\x1a\n")), Size: 8, Limit: 1024}); err == nil {
		t.Fatal("accepted signature without superblock")
	}
}
