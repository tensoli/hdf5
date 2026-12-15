package format

import (
	"bytes"
	"encoding/binary"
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

func TestWriteNumeric(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		count, chunk          int
		unlimited, compressed bool
	}{
		{"contiguous", 9, 0, false, false}, {"single", 2, 2, false, true}, {"fixed", 129, 128, false, true},
		{"inline", 3, 2, true, false}, {"direct", 223, 1, true, true}, {"empty", 0, 256, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &Values{Type: Datatype{Class: "float", Size: 4}, Shape: []uint64{uint64(tc.count), 2}}
			for i := range tc.count * 2 {
				v.Raw = binary.LittleEndian.AppendUint32(v.Raw, uint32(i*19283))
			}
			node := &Node{Data: v, Unlimited: tc.unlimited}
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
					n.Unlimited = len(ds.Space.Max) > 0 && ds.Space.Max[0] == Undefined
					if len(ds.Filters) > 0 {
						level := 4
						n.Deflate = &level
						n.Shuffle = true
					}
				}
				return n
			}
			dst := writeTestFile(t, clone("", m.Objects[m.Root]))
			inspectFile(t, dst)
			referenceTool(t, "h5diff", "-v", "-c", path, dst)
		})
	}
}
