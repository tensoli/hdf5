package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLargeArrayIndexes(t *testing.T) {
	for _, axis := range []uint32{0, 1} {
		t.Run(fmt.Sprint(axis), func(t *testing.T) {
			// Disjoint pages, multiple paged direct blocks and a short
			// final page. Keep the file sparse even at a million slots.
			raw := make([]byte, 1050001)
			for i, pos := range []int{0, 4, 243, 244, 1023, 1024, 70000, 300001, 302050, 304099, 1050000} {
				raw[pos] = byte(i + 1)
			}
			level := 2
			n := &Node{Data: &Values{Type: Datatype{Class: "uint", Size: 1}, Shape: []uint64{uint64(len(raw))}, Raw: raw}, Chunks: []uint64{1}, Unlimited: axis, Deflate: &level}
			file := writeTestFile(t, &Node{Children: map[string]*Node{"x": n}})
			m := inspectFile(t, file)
			src := sourceFile(t, file)
			src.Limit = 32 << 10
			for _, i := range []int{0, 242, 1022, 3000, 69999, 300000, 302049, 304098, 1049998} {
				sel := &Selection{Start: []uint64{uint64(i)}, Count: []uint64{3}}
				got, err := m.Read(src, "/x", sel, 64<<10)
				if err != nil || !bytes.Equal(got.Raw, raw[i:i+3]) {
					t.Fatal(i, got, err)
				}
				out := filepath.Join(t.TempDir(), "block")
				referenceTool(t, "h5dump", "-d", "/x", "-s", fmt.Sprint(i), "-c", "3", "-b", "FILE", "-o", out, file)
				b, err := os.ReadFile(out)
				if err != nil || !bytes.Equal(b, got.Raw) {
					t.Fatal(i, b, got.Raw, err)
				}
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			pos := bytes.Index(data, []byte("FADB"))
			target := uint64(0)
			if axis == 0 {
				if pos < 0 {
					t.Fatal("missing fixed array")
				}
				pos += 18 + (len(raw)+8191)/8192
			} else {
				pos = bytes.LastIndex(data, []byte("EASB"))
				target = 1050000
			}
			if pos < 0 {
				t.Fatal("missing index block")
			}
			data[pos+2] ^= 1
			src.Reader = bytes.NewReader(data)
			for _, i := range []uint64{target, 70000} {
				_, err = m.Read(src, "/x", &Selection{Start: []uint64{i}, Count: []uint64{1}}, 32<<10)
				if i == target && !errors.Is(err, ErrChecksum) || i != target && err != nil {
					t.Fatal(i, err)
				}
			}
		})
	}
}

func TestIndexedModels(t *testing.T) {
	for _, model := range []string{"netCDF-4", "netCDF-4 classic model"} {
		t.Run(model, func(t *testing.T) {
			values := func(shape ...uint64) *Values {
				v := &Values{Type: Datatype{Class: "int", Size: 4}, Shape: shape}
				n := uint64(1)
				for _, x := range shape {
					n *= x
				}
				for i := range n {
					v.Raw = binary.LittleEndian.AppendUint32(v.Raw, uint32(i+1))
				}
				return v
			}
			level := 2
			a := &Node{Data: values(33), Chunks: []uint64{4}, Unlimited: 1, Scales: &DimensionScales{IsScale: true, Name: "a"}}
			b := &Node{Data: values(35), Chunks: []uint64{4}, Unlimited: 1, Scales: &DimensionScales{IsScale: true, Name: "b"}}
			grid := &Node{Data: values(33, 35), Chunks: []uint64{1, 1}, Deflate: &level, Unlimited: 3, Scales: &DimensionScales{Axes: []Axis{{Scales: []string{"/a"}}, {Scales: []string{"/b"}}}}}
			root := &Node{Children: map[string]*Node{"a": a, "b": b, "grid": grid}, linkOrder: []string{"a", "b", "grid"}}
			dims := "a = UNLIMITED ; // (33 currently) b = UNLIMITED ; // (35 currently)"
			if model == "netCDF-4 classic model" {
				root.Attrs = map[string]*Values{"_nc3_strict": denseNumber(1)}
				grid.Unlimited, b.Unlimited = 1, 0
				dims = "a = UNLIMITED ; // (33 currently) b = 35 ;"
			}
			if err := root.AddDimensionScales(""); err != nil {
				t.Fatal(err)
			}
			file := writeTestFile(t, root)
			if got := strings.TrimSpace(string(referenceTool(t, "ncdump", "-k", file))); got != model {
				t.Fatal(got)
			}
			dump := strings.Join(strings.Fields(string(referenceTool(t, "ncdump", file))), " ")
			if !strings.Contains(dump, dims) || !strings.Contains(dump, "int a(a) ; int b(b) ; int grid(a, b) ;") {
				t.Fatalf("%.350s", dump)
			}
			for name, n := range map[string]int{"a": 33, "b": 35, "grid": 33 * 35} {
				var want strings.Builder
				fmt.Fprintf(&want, "%s = ", name)
				grouped := name == "grid" && grid.Unlimited == 3
				for i := 0; i < n; i++ {
					if i > 0 {
						want.WriteString(", ")
					}
					if grouped && i%35 == 0 {
						want.WriteByte('{')
					}
					fmt.Fprint(&want, i+1)
					if grouped && i%35 == 34 {
						want.WriteByte('}')
					}
				}
				if !strings.Contains(dump, want.String()+" ;") {
					t.Fatalf("incorrect %s values: %.650s", name, dump)
				}
			}
			out := filepath.Join(t.TempDir(), "grid")
			referenceTool(t, "h5dump", "-d", "/grid", "-b", "FILE", "-o", out, file)
			raw, err := os.ReadFile(out)
			if err != nil || !bytes.Equal(raw, grid.Data.Raw) {
				t.Fatal("grid bytes", err)
			}
		})
	}
}

func TestIndexedAxes(t *testing.T) {
	for _, mask := range []uint32{2, 4, 3, 5, 7} {
		for _, filtered := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/%t", mask, filtered), func(t *testing.T) {
				v := &Values{Type: Datatype{Class: "uint", Size: 2}, Shape: []uint64{13, 19, 11}}
				for i := range 13 * 19 * 11 {
					val := i + 1
					if i < 2*19*11 {
						val = 0
					}
					v.Raw = binary.LittleEndian.AppendUint16(v.Raw, uint16(val))
				}
				n := &Node{Data: v, Chunks: []uint64{2, 2, 3}, Unlimited: mask}
				if filtered {
					level := 1
					n.Deflate = &level
				}
				file := writeTestFile(t, &Node{Children: map[string]*Node{"x": n}})
				m := inspectFile(t, file)
				ds := at(t, m, "/x").Dataset
				for i, x := range ds.Space.Max {
					if (mask&(1<<i) != 0) != (x == Undefined) {
						t.Fatal(ds.Space)
					}
				}
				checkFillBytes(t, file, v.Raw)
				if ds.Index != "btree-v2" {
					return
				}
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				pos := bytes.Index(data, []byte("BTLF"))
				if pos < 0 || bytes.Count(data, []byte("BTLF")) < 2 {
					t.Fatal("expected multiple leaves")
				}
				data[pos+6] ^= 1
				src := Source{Reader: bytes.NewReader(data), Size: uint64(len(data)), Limit: 8192}
				for _, x := range []uint64{12, 2} {
					_, err = m.Read(src, "/x", &Selection{Start: []uint64{x, 0, 0}, Count: []uint64{1, 1, 1}}, 8192)
					if x == 12 && err != nil || x == 2 && !errors.Is(err, ErrChecksum) {
						t.Fatal(x, err)
					}
				}
			})
		}
	}
}

func TestRepackedChunkTree(t *testing.T) {
	original := netCDFFile(t, "unlimited")
	for _, filter := range []string{"NONE", "GZIP=2"} {
		t.Run(filter, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "modern.h5")
			referenceTool(t, "h5repack", "-L", "-l", "grid:CHUNK=1x1", "-f", "grid:"+filter, original, file)
			m := inspectFile(t, file)
			ds := at(t, m, "/grid").Dataset
			if ds.Index != "btree-v2" || !slices.Equal(ds.Space.Max, []uint64{Undefined, Undefined}) {
				t.Fatal(ds)
			}
			v, err := m.Read(sourceFile(t, file), "/grid", nil, 64<<10)
			if err != nil {
				t.Fatal(err)
			}
			x, err := Numbers[int32](v)
			if err != nil || !slices.Equal(x, []int32{1, 2, 3, 4, 5, 6}) {
				t.Fatal(x, err)
			}
		})
	}
}
