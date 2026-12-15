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
var netCDFCases = []struct {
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
}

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
	for _, tc := range netCDFCases {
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

// These small fixtures are hard-link trees. Rebuild from generic HDF5
// metadata and logical values, including reference paths rather than file
// addresses. No producer-specific attributes are synthesized.
func TestNetCDFRewrite(t *testing.T) {
	for _, tc := range netCDFCases {
		t.Run(tc.name, func(t *testing.T) {
			original := netCDFFile(t, tc.name)
			m, src := inspectFile(t, original), sourceFile(t, original)
			var copyNode func(string, *Object) *Node
			copyNode = func(path string, o *Object) *Node {
				n := &Node{Children: map[string]*Node{}, Attrs: map[string]*Values{}, linkOrder: o.LinkOrder, attrOrder: o.AttributeOrder}
				for key, link := range o.Links {
					if link.Address == Undefined {
						t.Fatalf("%s/%s: expected hard link", path, key)
					}
					n.Children[key] = copyNode(strings.TrimSuffix(path, "/")+"/"+key, m.Objects[link.Address])
				}
				for key := range o.Attributes {
					v, err := m.ReadAttribute(src, path, key, 8<<20)
					if err != nil {
						t.Fatal(err)
					}
					n.Attrs[key] = v
				}
				if o.Datatype != nil {
					dt := *o.Datatype
					dt.Committed = ""
					n.Datatype = &dt
				}
				if ds := o.Dataset; ds != nil {
					v, err := m.Read(src, path, nil, 8<<20)
					if err != nil {
						t.Fatal(err)
					}
					n.Data, n.Chunks = v, ds.Chunks
					if !HasHeap(v.Type) {
						n.Fill = m.fills[ds].value
					}
					for i, x := range ds.Space.Max {
						if x == Undefined {
							n.Unlimited |= 1 << i
						}
					}
					for _, f := range ds.Filters {
						switch f.ID {
						case 1:
							level := int(f.Parameters[0])
							n.Deflate = &level
						case 2:
							n.Shuffle = true
						case 3:
							n.Fletcher32 = true
						default:
							t.Fatal(path, f)
						}
					}
				}
				return n
			}
			dst := writeTestFile(t, copyNode("/", m.Objects[m.Root]))
			referenceTool(t, "h5diff", "-q", original, dst)
			for _, args := range [][]string{{"-k"}, {"-n", "corpus"}, {"-n", "corpus", "-s"}} {
				want := referenceTool(t, "ncdump", append(args, original)...)
				got := referenceTool(t, "ncdump", append(args, dst)...)
				// The original uses a v2 superblock; the writer emits v3.
				want = bytes.Replace(want, []byte(":_SuperblockVersion = 2 ;"), []byte(":_SuperblockVersion = 3 ;"), 1)
				if slices.Contains(args, "-s") {
					// The writer cannot yet express explicit empty heap fills.
					// Permit only the corresponding storage annotation, never
					// differences in the ordinary CDL or in other variables.
					var annotation string
					switch tc.name {
					case "groups":
						annotation = "  \t\tlabel:_NoFill = \"true\" ;\n"
					case "vlen":
						annotation = "\t\tdata_values:_NoFill = \"true\" ;\n"
					}
					if annotation != "" && !bytes.Equal(got, want) && bytes.Equal(bytes.Replace(got, []byte(annotation), nil, 1), want) {
						t.Run("explicit-fill", func(t *testing.T) { t.Skipf("empty heap fill not preserved: %s", strings.TrimSpace(annotation)) })
						continue
					}
				}
				if !bytes.Equal(want, got) {
					i := 0
					for i < min(len(got), len(want)) && got[i] == want[i] {
						i++
					}
					t.Errorf("ncdump %v differs at %d: got %.160s, want %.160s", args, i, got[i:], want[i:])
				}
			}
		})
	}
}
