package hdf5_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestRecordingDimensionScales(t *testing.T) {
	compile := func(text string) *hdf5.Schema {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal([]byte(text), &doc); err != nil {
			t.Fatal(err)
		}
		s, err := hdf5.Compile(doc)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	const doc = `{"dimensions":{"N":{"minimum":0}},"required":["axes","signal","mean","other"],"properties":{
		"axes":{"required":["t","x"],"properties":{
			"t":{"dtype":"uint8","scale":"elapsed","shape":["N"],"storage":{"chunks":[2],"unlimited":["N"]}},
			"x":{"dtype":"uint8","scale":"channel","shape":[2]}}},
		"signal":{"dtype":"uint8","shape":["N",2],"storage":{"chunks":[2,2],"unlimited":["N"]},
			"axes":[{"label":"time","scales":["/axes/t","/axes/x"]},{"label":"sample"}]},
		"mean":{"dtype":"uint8","shape":["N"],"storage":{"chunks":[2],"unlimited":["N"]},
			"axes":[{"scales":["/axes/t"]}]},
		"other":{"dtype":"uint8","shape":["M"],"storage":{"chunks":[2],"unlimited":["M"]},
			"axes":[{"label":"event"}]}
	}}`
	values := func(data ...byte) *hdf5.Values {
		return &hdf5.Values{Type: hdf5.Datatype{Class: "uint", Size: 1}, Shape: []uint64{uint64(len(data))}, Raw: data}
	}
	for _, prefix := range []string{"", "/runs/one"} {
		t.Run("root"+prefix, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			f, err := os.Create(filepath.Join(t.TempDir(), "recording.h5"))
			must(err)
			defer f.Close()
			spec := compile(doc)
			in := hdf5.Inputs{Dimensions: map[string]uint64{"N": 2, "M": 100}, Values: map[string]*hdf5.Values{"/axes/x": values(8, 9)}}
			var rec *hdf5.Recording
			if prefix == "" {
				rec, err = spec.Begin(f, in)
				must(err)
			} else {
				root := compile(`{"properties":{"runs":{"properties":{"one":{"properties":{
					"signal":{"axes":[{"label":"time","scales":["/runs/one/axes/t","/runs/one/axes/x"]},{"label":"sample"}]}
				}}}}}}`)
				rec, err = root.Begin(f, hdf5.Inputs{})
				must(err)
				if rec.Define(prefix, compile(strings.Replace(doc, `"/axes/x"`, `"/missing"`, 1)), in) == nil {
					t.Fatal("accepted missing scale")
				}
				must(rec.Define(prefix, spec, in))
				must(rec.Flush())
			}
			var fixedAddress uint64
			snapshot := func(rows int, edited bool) {
				t.Helper()
				stat, err := f.Stat()
				must(err)
				src := hdf5.Source{Reader: f, Size: uint64(stat.Size()), Limit: 1 << 20}
				if prefix == "" {
					must(spec.Validate(src))
				}
				r, err := hdf5.Inspect(src, 1<<20)
				must(err)
				fixed, err := r.Lookup(prefix + "/axes/x")
				must(err)
				if rows == 0 {
					fixedAddress = fixed.Dataset.Address
				} else if fixed.Dataset.Address != fixedAddress {
					t.Fatal("fixed scale payload moved")
				}
				for path, want := range map[string][]hdf5.Axis{
					"/signal": {{Label: "time", Scales: []string{prefix + "/axes/t", prefix + "/axes/x"}}, {Label: "sample"}},
					"/mean":   {{Scales: []string{prefix + "/axes/t"}}},
					"/other":  {{Label: "event"}},
				} {
					d, err := r.DimensionScales(prefix+path, 1<<20)
					must(err)
					if !reflect.DeepEqual(d.Axes, want) {
						t.Fatalf("%s: %+v", path, d)
					}
				}
				for path, name := range map[string]string{"/axes/t": "elapsed", "/axes/x": "channel"} {
					d, err := r.DimensionScales(prefix+path, 1<<20)
					must(err)
					if !d.IsScale || d.Name != name {
						t.Fatal(path, d)
					}
				}
				for path, want := range map[string][]byte{
					"/axes/t": {1, 2, 3}, "/axes/x": {8, 9}, "/signal": {11, 12, 13, 14, 15, 16}, "/mean": {4, 5, 6}, "/other": {7},
				} {
					v, err := r.Read(prefix+path, nil, 1<<20)
					must(err)
					n := rows
					switch path {
					case "/axes/x":
						n = 2
					case "/other":
						n = min(1, rows)
					}
					width := 1
					if path == "/signal" {
						width = 2
					}
					if int(v.Shape[0]) != n || !bytes.Equal(v.Raw, want[:n*width]) {
						t.Fatalf("%s: %v %v", path, v.Shape, v.Raw)
					}
				}
				if edited {
					v, err := r.ReadAttribute(prefix+"/axes/x", "unit", 1<<20)
					must(err)
					if !bytes.Equal(v.Raw, []byte{42}) {
						t.Fatal(v)
					}
				}
				t.Run("h5dump", func(t *testing.T) {
					if _, err := exec.LookPath("h5dump"); err != nil {
						t.Skip(err)
					}
					out, err := exec.Command("h5dump", f.Name()).CombinedOutput()
					if err != nil {
						t.Fatalf("%v: %s", err, out)
					}
					expected := []string{"DIMENSION_LIST", "REFERENCE_LIST", "elapsed", "sample", "event", "8, 9", prefix + "/axes/t", prefix + "/axes/x", prefix + "/signal", prefix + "/mean"}
					if rows > 0 {
						expected = append(expected, "11, 12")
					}
					if rows == 3 {
						expected = append(expected, "15, 16", "4, 5, 6", "1, 2, 3")
					}
					for _, text := range expected {
						if !bytes.Contains(out, []byte(text)) {
							t.Fatalf("missing %s: %s", text, out)
						}
					}
				})
			}
			snapshot(0, false)
			appendRows := func(start, end int) {
				signal := values([]byte{11, 12, 13, 14, 15, 16}[2*start : 2*end]...)
				signal.Shape = []uint64{uint64(end - start), 2}
				must(rec.Append(map[string]*hdf5.Values{
					prefix + "/axes/t": values([]byte{1, 2, 3}[start:end]...),
					prefix + "/mean":   values([]byte{4, 5, 6}[start:end]...),
					prefix + "/signal": signal,
				}))
			}
			appendRows(0, 1)
			must(rec.Append(map[string]*hdf5.Values{prefix + "/other": values(7)}))
			must(rec.Flush())
			snapshot(1, false)
			before, err := os.ReadFile(f.Name())
			must(err)
			if rec.Append(map[string]*hdf5.Values{prefix + "/axes/t": values(2, 3)}) == nil {
				t.Fatal("accepted inconsistent batch")
			}
			if rec.SetAttributes(prefix+"/axes/x", map[string]*hdf5.Values{"NAME": values(1)}) == nil {
				t.Fatal("overwrote managed attribute")
			}
			must(rec.Flush())
			after, err := os.ReadFile(f.Name())
			must(err)
			if !bytes.Equal(before, after) {
				t.Fatal("rejection changed file")
			}
			must(rec.SetAttributes(prefix+"/axes/x", map[string]*hdf5.Values{"unit": values(42)}))
			must(rec.Flush())
			snapshot(1, true)
			appendRows(1, 3)
			must(rec.Finish())
			snapshot(3, true)
		})
	}
}
