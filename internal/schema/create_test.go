package schema

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tensoli/hdf5/internal/format"
)

const measurement = `{
 "kind":"group","dimensions":{"N":{"minimum":0},"C":{"minimum":1}},
 "required":["intensity"],"properties":{
   "intensity":{"kind":"dataset","dtype":"float32","shape":["N","C"],
     "storage":{"chunks":[256,"C"],"unlimited":["N"],"shuffle":true,"deflate":4,"fill":0},
     "attributes":{"required":["units"],"properties":{"units":{"dtype":"string","shape":[],"default":"counts","const":"counts"}}}
   }
 }
}`

func TestCreateLinkedTypes(t *testing.T) {
	s := compile(t, `{"required":["a","z","alias","table"],"properties":{
	"a":{"kind":"group","required":["local"]},
	"z":{"dtype":"float64","shape":[1]},
	"table":{"shape":[2],"dtype":{"type":"compound","fields":{
	"code":{"type":"enum","base":"int16","members":{"minus":-1,"two":2}},
	"vector":{"type":"array","shape":[3],"base":"float32"},
	"bytes":{"type":"vlen","base":"uint8"}}}}}}`)
	in := Inputs{Values: map[string]*format.Values{
		"/z": {Type: format.Datatype{Class: "float", Size: 8, BigEndian: true}, Shape: []uint64{1}, Raw: binary.BigEndian.AppendUint64(nil, math.Float64bits(1.5))},
	}, Links: map[string]format.LinkTarget{
		"/a/root": {Hard: "/"}, "/a/local": {Hard: "/z"}, "/alias": {Soft: "a/local"},
		"/external": {ExternalFile: "elsewhere.h5", ExternalPath: "/z"}, "/loop": {Soft: "/loop"},
	}}
	path := filepath.Join(t.TempDir(), "links.h5")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = s.Create(f, in); err != nil {
		t.Fatal(err)
	}
	src := source(t, path)
	m, err := format.Inspect(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	z, err := m.Lookup("/z")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := m.Lookup("/a/root/alias")
	if err != nil || alias != z {
		t.Fatal("lost hard-link identity", err)
	}
	v, err := m.Read(src, "/alias", nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	x, err := format.Numbers[float64](v)
	if err != nil || !slices.Equal(x, []float64{1.5}) {
		t.Fatal(x, err)
	}
	if _, err = m.Lookup("/external"); !errors.Is(err, format.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err = m.Lookup("/loop"); !errors.Is(err, format.ErrLimit) {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("h5dump"); err == nil {
		out, err := exec.Command("h5dump", path).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		for _, want := range []string{"HARDLINK", "SOFTLINK", "EXTERNAL_LINK", "H5T_IEEE_F64BE", "1.5", "H5T_ENUM", "minus", "H5T_ARRAY", "H5T_VLEN"} {
			if !bytes.Contains(out, []byte(want)) {
				t.Fatalf("missing %s: %s", want, out)
			}
		}
	}
}

func TestInvalidCreationLinks(t *testing.T) {
	s := compile(t, `{"kind":"group"}`)
	for _, link := range []format.LinkTarget{{}, {Hard: "/no"}, {Hard: "/", Soft: "x"}, {ExternalFile: "x"}, {Soft: "x\u0000y"}} {
		if _, err := s.Plan(Inputs{Links: map[string]format.LinkTarget{"/link": link}}); err == nil {
			t.Fatalf("accepted %+v", link)
		}
	}
	if _, err := s.Begin(nil, Inputs{Links: map[string]format.LinkTarget{"/link": {Hard: "/"}}}); !errors.Is(err, format.ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestRejectNonzeroNestedHeapReference(t *testing.T) {
	s := compile(t, `{"required":["table"],"properties":{"table":{"shape":[1],"dtype":{"type":"compound","fields":{"bytes":{"type":"vlen","base":"uint8"}}}}}}`)
	plan, err := s.Plan(Inputs{})
	if err != nil {
		t.Fatal(err)
	}
	v := plan.Children["table"].Data
	v.Raw = make([]byte, v.Type.Size)
	v.Raw[0] = 1
	f, err := os.CreateTemp(t.TempDir(), "invalid")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := s.Create(f, Inputs{Values: map[string]*format.Values{"/table": v}}); !errors.Is(err, format.ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestRowSources(t *testing.T) {
	s := compile(t, `{"properties":{"signals":{"properties":{
	"second":{"shape":[5],"dtype":"uint8","storage":{"chunks":[3],"deflate":4,"fill":9}},
	"all":{"shape":[5,2],"dtype":"uint8"}}}}}`)
	raw := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	in := Inputs{Rows: map[string]format.RowSource{
		"/signals/second": {Reader: bytes.NewReader(raw), Offset: 1, Stride: 2},
		"/signals/all":    {Reader: bytes.NewReader(raw)},
	}}
	f, err := os.CreateTemp(t.TempDir(), "rows")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = s.Create(f, in); err != nil {
		t.Fatal(err)
	}
	src := source(t, f.Name())
	m, err := format.Inspect(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{"/signals/second": {1, 3, 5, 7, 9}, "/signals/all": raw[:10]} {
		v, err := m.Read(src, path, nil, 1<<20)
		if err != nil || !bytes.Equal(v.Raw, want) {
			t.Fatal(path, v, err)
		}
	}
	for _, tc := range []struct {
		stride uint64
		want   error
	}{{3, io.ErrUnexpectedEOF}, {^uint64(0), format.ErrLimit}} {
		if err = f.Truncate(0); err != nil {
			t.Fatal(err)
		}
		in.Rows["/signals/second"] = format.RowSource{Reader: bytes.NewReader(raw), Stride: tc.stride}
		if err = s.Create(f, in); !errors.Is(err, tc.want) {
			t.Fatal(err)
		}
	}
}

func TestCreateMeasurement(t *testing.T) {
	s := compile(t, measurement)
	path := filepath.Join(t.TempDir(), "measurement.h5")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	in := Inputs{Dimensions: map[string]uint64{"N": 0, "C": 3}}
	if err = s.Create(f, in); err != nil {
		t.Fatal(err)
	}
	if err = s.Create(f, in); err == nil {
		t.Fatal("overwrote existing file")
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	src := source(t, path)
	m, err := format.Inspect(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	o, err := m.Lookup("/intensity")
	if err != nil {
		t.Fatal(err)
	}
	ds := o.Dataset
	if !slices.Equal(ds.Space.Shape, []uint64{0, 3}) || !slices.Equal(ds.Space.Max, []uint64{format.Undefined, 3}) || !slices.Equal(ds.Chunks, []uint64{256, 3}) || !slices.Equal(o.Attributes["units"].Strings, []string{"counts"}) {
		t.Fatal(ds, o.Attributes)
	}
	if _, err := exec.LookPath("h5dump"); err == nil {
		out, err := exec.Command("h5dump", "-p", path).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		for _, want := range []string{"H5S_UNLIMITED", "CHUNKED ( 256, 3 )", "SHUFFLE", "DEFLATE { LEVEL 4 }", "counts"} {
			if !bytes.Contains(out, []byte(want)) {
				t.Errorf("missing %s: %s", want, out)
			}
		}
	}
}

func TestEmptyHeapFill(t *testing.T) {
	for _, tc := range []struct {
		dtype, fill string
		valid       bool
	}{
		{`"string"`, `""`, true},
		{`"string"`, `"text"`, false},
		{`"string"`, `[]`, false},
		{`{"type":"vlen","base":"uint8"}`, `[]`, true},
		{`{"type":"vlen","base":"int32"}`, `[1]`, false},
		{`{"type":"vlen","base":"int32"}`, `""`, false},
		{`"uint8"`, `[]`, false},
	} {
		s := compile(t, `{"required":["x"],"properties":{"x":{"shape":[3],"dtype":`+tc.dtype+`,"storage":{"fill":`+tc.fill+`}}}}`)
		plan, err := s.Plan(Inputs{})
		if (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
		if err == nil && (!plan.Children["x"].FillOnly || len(plan.Children["x"].Fill) != 16) {
			t.Fatal(tc, plan.Children["x"])
		}
	}
}

func TestStorageSettings(t *testing.T) {
	for _, flag := range []any{true, false, "true", 1, nil} {
		_, err := Compile(map[string]any{"shape": []any{3}, "storage": map[string]any{"fletcher32": flag}})
		if (err == nil) != (flag == false) {
			t.Fatalf("unchunked fletcher32=%v: %v", flag, err)
		}
	}
	decimal := strings.NewReplacer(`"float32"`, `"float64"`, `"fill":0`, `"scale_offset":7`).Replace(measurement)
	plan7, err := compile(t, decimal).Plan(Inputs{Dimensions: map[string]uint64{"N": 129, "C": 2}})
	if err != nil {
		t.Fatal(err)
	}
	if d := plan7.Children["intensity"].ScaleOffset; d == nil || *d != 7 {
		t.Fatal("missing precision")
	}
	for _, tc := range []struct{ from, to string }{
		{`"fill":0`, `"scale_offset":7`},
		{`"deflate":4`, `"deflate":10`}, {`"chunks":[256,"C"]`, `"chunks":[0,"C"]`},
		{`"unlimited":["N"]`, `"unlimited":["N","N"]`},
		{`"unlimited":["N"]`, `"unlimited":["N","absent"]`},
		{`"unlimited":["N"]`, `"unlimited":["*"]`},
		{`"unlimited":["N"]`, `"unlimited":[]`},
		{`"unlimited":["N"]`, `"unlimited":["N",2]`},
		{`"shuffle":true`, `"other":true`},
		{`"shuffle":true`, `"fletcher32":1`},
	} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(strings.Replace(measurement, tc.from, tc.to, 1)), &doc); err != nil {
			t.Fatal(err)
		}
		if _, err := Compile(doc); err == nil {
			t.Fatal("accepted", tc.to)
		}
	}
	if _, err := compile(t, measurement).Plan(Inputs{}); err == nil {
		t.Fatal("accepted unresolved shape")
	}
	s := compile(t, `{"required":["x"],"properties":{"x":{"dtype":"int16","shape":[3],"storage":{"fill":-2}}}}`)
	plan, err := s.Plan(Inputs{})
	if err != nil {
		t.Fatal(err)
	}
	if x := plan.Children["x"]; !x.FillOnly || !bytes.Equal(x.Fill, []byte{254, 255}) || len(x.Data.Raw) != 0 {
		t.Fatal("missing fill")
	}
}
