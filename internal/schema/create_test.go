package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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

func TestStorageSettings(t *testing.T) {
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
		{`"unlimited":["N"]`, `"unlimited":["C"]`}, {`"shuffle":true`, `"other":true`},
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
	if !bytes.Equal(plan.Children["x"].Data.Raw, []byte{254, 255, 254, 255, 254, 255}) {
		t.Fatal("missing fill")
	}
}
