package format

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Keep the producer and its conventions entirely in the reference tests.
func netCDFFile(t *testing.T, name string) string {
	t.Helper()
	kind := "nc4"
	if name == "classic" {
		kind = "nc7"
	}
	return netCDFModelFile(t, name, kind)
}

func netCDFModelFile(t *testing.T, name, kind string) string {
	t.Helper()
	dir := t.TempDir()
	cdl := filepath.Join("..", "..", "testdata", "netcdf", name+".cdl")
	switch name {
	case "dense", "large", "links":
		var b strings.Builder
		b.WriteString("netcdf metadata {\nvariables:\nint value ;\n")
		switch name {
		case "dense":
			for i := range 256 {
				fmt.Fprintf(&b, "value:a%d = %d ;\n", i, i)
			}
		case "large":
			fmt.Fprintf(&b, "value:text = %q ;\n", strings.Repeat("x", 70000))
		case "links":
			for i := range 256 {
				fmt.Fprintf(&b, "int extra%d ;\n", i)
			}
		}
		b.WriteString("data:\nvalue = 42 ;\n}\n")
		cdl = filepath.Join(dir, name+".cdl")
		if err := os.WriteFile(cdl, []byte(b.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, name+".nc")
	referenceTool(t, "ncgen", "-k", kind, "-o", file, cdl)
	return file
}

func TestNetCDFReference(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"classic", []string{"/sample", "/t", "/label", "/gain"}},
		{"groups", []string{"/run/label", "/run/nested/signal"}},
		{"numeric", []string{"/i8", "/u8", "/i16", "/u16", "/i32", "/u32", "/i64", "/u64", "/f32", "/f64"}},
		{"unlimited", []string{"/grid"}},
		{"sparse", []string{"/tiled", "/contiguous"}},
		{"vlen", []string{"/data_values"}},
		{"types", []string{"/item"}},
		{"dense", []string{"/value"}},
		{"large", []string{"/value"}},
		{"links", []string{"/value"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := netCDFFile(t, tc.name)
			referenceTool(t, "ncdump", "-s", file)
			referenceTool(t, "h5dump", "-pBH", file)
			src := sourceFile(t, file)
			m, err := Inspect(src, 8<<20)
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "vlen", "types":
				types := map[string]string{"/series": "vlen"}
				if tc.name == "types" {
					types = map[string]string{"/point": "compound", "/record": "compound", "/state": "enum", "/token": "opaque"}
				}
				for p, class := range types {
					dt := at(t, m, p).Datatype
					if dt == nil || dt.Committed != p || dt.Class != class {
						t.Fatal(p, dt)
					}
				}
				if at(t, m, tc.paths[0]).Dataset.Type.Committed != "" {
					t.Fatal("inline copy reported as committed")
				}
				if tc.name == "vlen" {
					a, err := m.ReadAttribute(src, "/data_values", "example", 1<<20)
					if err != nil || len(a.Sequences) != 1 {
						t.Fatal(a, err)
					}
					if x, err := Numbers[int32](&a.Sequences[0]); err != nil || !slices.Equal(x, []int32{1, 2}) {
						t.Fatal(x, err)
					}
				}
			case "classic":
				budget := uint64(1 << 20)
				scales, err := m.DimensionScales(src, "/sample", &budget)
				if err != nil || scales.IsScale || len(scales.Axes) != 2 || !slices.Equal(scales.Axes[0].Scales, []string{"/t"}) || !slices.Equal(scales.Axes[1].Scales, []string{"/x"}) {
					t.Fatal(scales, err)
				}
				x, err := m.DimensionScales(src, "/x", &budget)
				if err != nil || !x.IsScale || !strings.HasPrefix(x.Name, "This is a netCDF dimension") {
					t.Fatal(x, err)
				}
				dims, err := m.ReadAttribute(src, "/sample", "DIMENSION_LIST", 1<<20)
				if err != nil || len(dims.Sequences) != 2 {
					t.Fatal(dims, err)
				}
				for i, axis := range dims.Sequences {
					if axis.Type.Class != "reference" || !slices.Equal(axis.Shape, []uint64{1}) || len(axis.Raw) != 8 {
						t.Fatal(axis)
					}
					obj, err := m.ResolveReference(&axis, 0)
					if err != nil || obj != at(t, m, []string{"/t", "/x"}[i]) {
						t.Fatal("wrong dimension target", i, err)
					}
				}
				reverse, err := m.ReadAttribute(src, "/t", "REFERENCE_LIST", 1<<20)
				if err != nil {
					t.Fatal(err)
				}
				targets, err := reverse.Field("dataset")
				if err != nil {
					t.Fatal(err)
				}
				obj, err := m.ResolveReference(targets, 0)
				if err != nil || obj != at(t, m, "/sample") {
					t.Fatal("wrong reverse target", err)
				}
				s := &Selection{Start: []uint64{1, 1}, Count: []uint64{2, 2}}
				v, err := m.Read(src, "/sample", s, 8<<20)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := Numbers[float32](v); err != nil || !slices.Equal(got, []float32{5, 6, 8, 9}) {
					t.Fatal(got, err)
				}
			case "groups":
				budget := uint64(1 << 20)
				scales, err := m.DimensionScales(src, "/run/nested/signal", &budget)
				if err != nil || len(scales.Axes) != 1 || !slices.Equal(scales.Axes[0].Scales, []string{"/x"}) {
					t.Fatal(scales, err)
				}
				aliases, err := m.ReadAttribute(src, "/run/label", "aliases", 1<<20)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := aliases.Strings(); err != nil || !slices.Equal(got, []string{"a", "b"}) {
					t.Fatal(got, err)
				}
			case "unlimited":
				space := at(t, m, "/grid").Dataset.Space
				if !slices.Equal(space.Shape, []uint64{2, 3}) || !slices.Equal(space.Max, []uint64{Undefined, Undefined}) {
					t.Fatal(space)
				}
			case "dense":
				attrs := at(t, m, "/value").Attributes
				if len(attrs) != 256 {
					t.Fatal("missing attributes")
				}
				for i := range 256 {
					a := attrs[fmt.Sprintf("a%d", i)]
					if a.Type.Class != "int" || len(a.Raw) != 4 || binary.NativeEndian.Uint32(a.Raw) != uint32(i) {
						t.Fatal(i, a)
					}
				}
			case "large":
				if !slices.Equal(at(t, m, "/value").Attributes["text"].Strings, []string{strings.Repeat("x", 70000)}) {
					t.Fatal("large attribute mismatch")
				}
			case "links":
				for i := range 256 {
					at(t, m, fmt.Sprintf("/extra%d", i))
				}
			}
			for _, path := range tc.paths {
				t.Run(path[1:], func(t *testing.T) {
					v, err := m.Read(src, path, nil, 8<<20)
					if err != nil {
						t.Fatal(path, err)
					}
					if path == "/run/label" {
						if s, err := v.Strings(); err != nil || !slices.Equal(s, []string{"first", "second"}) {
							t.Fatal(s, err)
						}
						return
					}
					out := filepath.Join(t.TempDir(), "payload")
					referenceTool(t, "h5dump", "-d", path, "-b", "FILE", "-o", out, file)
					want, err := os.ReadFile(out)
					got := v.Raw
					if path == "/data_values" {
						if len(v.Sequences) != 2 {
							t.Fatal(v)
						}
						got = nil
						for i, expected := range [][]int32{{7, -8, 9}, {42}} {
							if x, e := Numbers[int32](&v.Sequences[i]); e != nil || !slices.Equal(x, expected) {
								t.Fatal(x, e)
							}
							got = append(got, v.Sequences[i].Raw...)
						}
					}
					if err != nil || !bytes.Equal(got, want) {
						t.Errorf("%s: got %x, want %x (%v)", path, got, want, err)
					}
				})
			}
		})
	}
}
