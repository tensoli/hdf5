package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, root *Node) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "written.h5")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	size, err := Write(f, root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil || uint64(info.Size()) != size {
		t.Fatal(size, err)
	}
	if err = f.Sync(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChunkDimensionEncoding(t *testing.T) {
	for _, tc := range []struct {
		chunks []uint64
		size   uint64
		want   []byte // width followed by dimensions and element size
	}{
		{[]uint64{255}, 8, []byte{1, 255, 8}},
		{[]uint64{64, 394}, 8, []byte{2, 64, 0, 138, 1, 8, 0}},
		{[]uint64{1}, 256, []byte{2, 1, 0, 0, 1}},
		{[]uint64{65535}, 1, []byte{2, 255, 255, 1, 0}},
		{[]uint64{65536}, 1, []byte{3, 0, 0, 1, 1, 0, 0}},
		{[]uint64{1 << 24}, 1, []byte{4, 0, 0, 0, 1, 1, 0, 0, 0}},
	} {
		v := &Values{Type: Datatype{Size: tc.size}, Shape: tc.chunks}
		layout, err := new(writer).layout(&Node{Data: v, Chunks: tc.chunks}, chunkIndex{})
		if err != nil {
			t.Fatal(err)
		}
		// Single-chunk index type and address occupy the final nine bytes.
		if got := layout[4 : len(layout)-9]; !bytes.Equal(got, tc.want) {
			t.Errorf("chunks %v, element size %d: got %x, want %x", tc.chunks, tc.size, got, tc.want)
		}
	}
}

func TestDecimalBatchRetry(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "decimal")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	digits := 7
	dt := Datatype{Class: "float", Size: 8}
	root := &Node{Children: map[string]*Node{}}
	for _, name := range []string{"a", "b"} {
		root.Children[name] = &Node{Data: &Values{Type: dt, Shape: []uint64{0}}, Chunks: []uint64{2}, Unlimited: 1, ScaleOffset: &digits}
	}
	rec, err := Begin(f, root)
	if err != nil {
		t.Fatal(err)
	}
	rows := func(values ...float64) *Values {
		v := &Values{Type: dt, Shape: []uint64{uint64(len(values))}}
		for _, x := range values {
			v.Raw = binary.LittleEndian.AppendUint64(v.Raw, math.Float64bits(x))
		}
		return v
	}
	before := rec.w.end
	for _, invalid := range []*Values{rows(math.NaN()), rows(1, math.Inf(1)), rows(1, 2, math.Inf(-1))} {
		err := rec.Append(map[string]*Values{"/a": rows(1, 2), "/b": invalid})
		if !errors.Is(err, ErrInvalid) || rec.w.end != before {
			t.Fatal("invalid batch changed the recording", err)
		}
	}
	if err := rec.Append(map[string]*Values{"/a": rows(3), "/b": rows(4)}); err != nil {
		t.Fatal(err)
	}
	if err := rec.Finish(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]float64{"/a": 3, "/b": 4} {
		v, err := inspectFile(t, f.Name()).Read(sourceFile(t, f.Name()), path, nil, 1<<20)
		if err != nil || !bytes.Equal(v.Raw, rows(want).Raw) {
			t.Fatal(path, v, err)
		}
	}
}

func TestRecordingFailures(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "record")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dt := Datatype{Class: "uint", Size: 1}
	node := &Node{Unlimited: 1, Chunks: []uint64{1}, Data: &Values{Type: dt, Shape: []uint64{0}}}
	rec, err := Begin(f, &Node{Children: map[string]*Node{"x": node}})
	if err != nil {
		t.Fatal(err)
	}
	appendRows := func(n int) error {
		return rec.Append(map[string]*Values{"/x": {Type: dt, Shape: []uint64{uint64(n)}, Raw: bytes.Repeat([]byte{42}, n)}})
	}
	if err := appendRows(maxIndexEntries + 1); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	const count = 70000
	if err := appendRows(count); err != nil {
		t.Fatal(err)
	}
	if err := rec.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	failure := appendRows(1)
	if failure == nil || rec.Flush() != failure || rec.Finish() != failure {
		t.Fatal("lost write failure", failure)
	}
	v, err := inspectFile(t, f.Name()).Read(sourceFile(t, f.Name()), "/x", nil, 4<<20)
	if err != nil || !bytes.Equal(v.Raw, bytes.Repeat([]byte{42}, count)) {
		t.Fatal("lost last snapshot", err)
	}
}

func TestWriteNumeric(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		count, chunk          int
		unlimited, compressed bool
	}{
		{"contiguous", 9, 0, false, false}, {"single", 2, 2, false, true}, {"fixed", 129, 128, false, true},
		{"inline", 3, 2, true, false}, {"direct", 223, 1, true, true}, {"empty", 0, 256, true, true},
		{"long-fixed", 1025, 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &Values{Type: Datatype{Class: "float", Size: 4}, Shape: []uint64{uint64(tc.count), 2}}
			for i := range tc.count * 2 {
				v.Raw = binary.LittleEndian.AppendUint32(v.Raw, uint32(i*19283))
			}
			node := &Node{Data: v}
			if tc.unlimited {
				node.Unlimited = 1
			}
			if tc.chunk != 0 {
				node.Chunks = []uint64{uint64(tc.chunk), 2}
			}
			if tc.compressed {
				level := 4
				node.Deflate = &level
				node.Shuffle = true
			}
			file := writeTestFile(t, &Node{Children: map[string]*Node{"x": node}})
			m := inspectFile(t, file)
			read, err := m.Read(sourceFile(t, file), "/x", nil, 4<<20)
			if err != nil || !bytes.Equal(read.Raw, v.Raw) {
				t.Fatalf("readback: %v", err)
			}
			out := filepath.Join(t.TempDir(), "data")
			referenceTool(t, "h5dump", "-b", "FILE", "-o", out, "-d", "/x", file)
			b, err := os.ReadFile(out)
			if err != nil || !bytes.Equal(b, v.Raw) {
				t.Fatalf("reference readback %d/%d: %v", len(b), len(v.Raw), err)
			}
		})
	}
}

func TestFletcher32(t *testing.T) {
	// Odd-sized tiles, a hole, and a padded final tile.
	raw := []byte{12, 34, 56, 0, 0, 0, 78, 90}
	for _, chunk := range []uint64{3, 8} {
		t.Run(fmt.Sprint(chunk), func(t *testing.T) {
			v := &Values{Type: Datatype{Class: "uint", Size: 1}, Shape: []uint64{8}, Raw: bytes.Clone(raw)}
			n := &Node{Data: v, Chunks: []uint64{chunk}, Fletcher32: true}
			file := writeTestFile(t, &Node{Children: map[string]*Node{"x": n}})
			if !bytes.Equal(v.Raw, raw) {
				t.Fatal("modified caller input")
			}
			m := inspectFile(t, file)
			ds := at(t, m, "/x").Dataset
			if len(ds.Filters) != 1 || ds.Filters[0].ID != 3 || ds.Filters[0].Flags != 0 {
				t.Fatal(ds.Filters)
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			pos := bytes.Index(data, raw[:chunk])
			if pos < 0 {
				t.Fatal("missing first tile")
			}
			for _, off := range []int{pos, pos + int(chunk)} {
				data[off] ^= 1
				src := Source{Reader: bytes.NewReader(data), Size: uint64(len(data)), Limit: 1 << 20}
				if chunk == 3 {
					got, err := m.Read(src, "/x", &Selection{Start: []uint64{3}, Count: []uint64{5}}, 1<<20)
					if err != nil || !bytes.Equal(got.Raw, raw[3:]) {
						t.Fatal(got, err)
					}
				}
				_, err = m.Read(src, "/x", nil, 1<<20)
				var loc *Error
				if !errors.Is(err, ErrChecksum) || !errors.As(err, &loc) || loc.Path != "/x" || loc.Offset != uint64(pos) {
					t.Fatal(err)
				}
				data[off] ^= 1
			}
			checkFillBytes(t, file, raw)
			repacked := filepath.Join(t.TempDir(), "native.h5")
			referenceTool(t, "h5repack", "-L", "-f", "/x:FLET", file, repacked)
			checkFillBytes(t, repacked, raw)
		})
	}
}

func TestDecimalWriter(t *testing.T) {
	v := &Values{Type: Datatype{Class: "float", Size: 8}, Shape: []uint64{25}}
	for _, x := range []float64{-2.123456789012345, 0, 0.000000012, 1.432156789012345, 1.125, -1.125, 4, 1.01, 0, 0, 0, 0, 0, 0, 0, 0, 3, 3, 3, 3, 3, 3, 3, 3, -1.7} {
		v.Raw = binary.LittleEndian.AppendUint64(v.Raw, math.Float64bits(x))
	}
	node := &Node{Data: v, Chunks: []uint64{8}}
	root := &Node{Children: map[string]*Node{"x": node}}
	plain := writeTestFile(t, root)
	for digits := range 16 {
		t.Run(fmt.Sprint(digits), func(t *testing.T) {
			level := 4
			node.ScaleOffset = &digits
			node.Fletcher32 = true
			node.Shuffle = true
			node.Deflate = &level
			dst := writeTestFile(t, root)
			ref := filepath.Join(t.TempDir(), "ref.h5")
			referenceTool(t, "h5repack", "-f", fmt.Sprintf("/x:SOFF=%d,DS", digits), plain, ref)
			referenceTool(t, "h5diff", "-v", ref, dst)
			got, err := inspectFile(t, dst).Read(sourceFile(t, dst), "/x", nil, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "x")
			referenceTool(t, "h5dump", "-d", "/x", "-b", "FILE", "-o", out, ref)
			want, err := os.ReadFile(out)
			if err != nil || !bytes.Equal(got.Raw, want) {
				t.Fatalf("decoded bytes differ: %v", err)
			}
		})
	}
}

func TestRewriteProducer(t *testing.T) {
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			path := fixturePath(tc.name)
			src := sourceFile(t, path)
			m := inspectFile(t, path)
			var clone func(string, *Object) *Node
			clone = func(path string, o *Object) *Node {
				n := &Node{Children: map[string]*Node{}, Attrs: map[string]*Values{}}
				for name, a := range o.Attributes {
					v := &Values{Type: a.Type, Raw: a.Raw, Shape: a.Space.Shape}
					if a.Type.Variable {
						for _, s := range a.Strings {
							v.Variable = append(v.Variable, []byte(s))
						}
					}
					n.Attrs[name] = v
				}
				for name, l := range o.Links {
					n.Children[name] = clone(path+"/"+name, m.Objects[l.Address])
				}
				if ds := o.Dataset; ds != nil {
					v, err := m.Read(src, path, nil, 4<<20)
					if err != nil {
						t.Fatal(err)
					}
					n.Data = v
					n.Chunks = ds.Chunks
					for axis, max := range ds.Space.Max {
						if max == Undefined {
							n.Unlimited |= 1 << axis
						}
					}
					if len(ds.Filters) > 0 {
						level := 4
						n.Deflate = &level
						n.Shuffle = true
					}
				}
				return n
			}
			root := clone("", m.Objects[m.Root])
			dst := writeTestFile(t, root)
			inspectFile(t, dst)
			referenceTool(t, "h5diff", "-v", "-c", path, dst)
			if tc.name == "tis-profile" || tc.name == "tup-boundary" {
				replay(t, root, path)
			}
		})
	}
}

// Stream the original raw records and PDA matrix through partial chunks.
// Retain all other objects for a whole-file logical comparison.
func replay(t *testing.T, root *Node, original string) {
	t.Helper()
	path := "/ms/raw"
	node := root.Children["ms"]
	if node == nil {
		path = "/pda/scan"
		node = root.Children["pda"].Children["scan"]
	} else {
		node = node.Children["raw"]
	}
	v := node.Data
	shape := append([]uint64{0}, v.Shape[1:]...)
	node.Data = &Values{Type: v.Type, Shape: shape}
	node.Unlimited = 1
	f, err := os.CreateTemp(t.TempDir(), "replay-*.h5")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rec, err := Begin(f, root)
	if err != nil {
		t.Fatal(err)
	}
	rows := int(v.Shape[0])
	width := len(v.Raw) / rows
	start := 0
	for _, end := range []int{1, rows - 1, rows} {
		part := &Values{Type: v.Type, Shape: append([]uint64{uint64(end - start)}, shape[1:]...)}
		if v.Variable != nil {
			part.Variable = v.Variable[start:end]
		} else {
			part.Raw = v.Raw[start*width : end*width]
		}
		if err := rec.Append(map[string]*Values{path: part}); err != nil {
			t.Fatal(err)
		}
		if err := rec.Flush(); err != nil {
			t.Fatal(err)
		}
		got, err := inspectFile(t, f.Name()).Read(sourceFile(t, f.Name()), path, nil, 4<<20)
		if err != nil {
			t.Fatal(err)
		}
		want := v.Raw[:end*width]
		if v.Variable != nil {
			want = bytes.Join(v.Variable[:end], nil)
			if len(got.Variable) != end {
				t.Fatal("wrong record count")
			}
			for i, p := range got.Variable {
				if !bytes.Equal(p, v.Variable[i]) {
					t.Fatal("record mismatch", i)
				}
			}
		} else if !bytes.Equal(got.Raw, want) {
			t.Fatal("matrix mismatch")
		}
		out := filepath.Join(t.TempDir(), "prefix")
		referenceTool(t, "h5dump", "-b", "FILE", "-o", out, "-d", path, f.Name())
		b, err := os.ReadFile(out)
		if err != nil || !bytes.Equal(b, want) {
			t.Fatal("reference prefix mismatch", end, err)
		}
		start = end
	}
	if err := rec.Finish(); err != nil {
		t.Fatal(err)
	}
	referenceTool(t, "h5diff", "-v", "-c", original, f.Name())
}
