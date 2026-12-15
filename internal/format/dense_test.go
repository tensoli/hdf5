package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeepDenseAttributes(t *testing.T) {
	dir := t.TempDir()
	cdl := filepath.Join(dir, "deep.cdl")
	file := filepath.Join(dir, "deep.nc")
	var doc strings.Builder
	doc.WriteString("netcdf deep {\nvariables:\nint x ;\n")
	// Exceed the direct rows of the producer's 4 x 64 KiB doubling table.
	const count = 1400
	text := strings.Repeat("a", 480)
	for i := range count {
		fmt.Fprintf(&doc, "x:item%d = \"%s%d\" ;\n", i, text, i)
	}
	doc.WriteString("}\n")
	if err := os.WriteFile(cdl, []byte(doc.String()), 0600); err != nil {
		t.Fatal(err)
	}
	referenceTool(t, "ncgen", "-k", "nc4", "-o", file, cdl)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	open := func() (*Metadata, error) {
		return Inspect(Source{bytes.NewReader(b), uint64(len(b)), 1 << 20}, 4<<20)
	}
	m, err := open()
	if err != nil {
		t.Fatal(err)
	}
	attrs := at(t, m, "/x").Attributes
	if len(attrs) != count {
		t.Fatal(len(attrs))
	}
	for i := range count {
		a := attrs[fmt.Sprintf("item%d", i)]
		if len(a.Strings) != 1 || a.Strings[0] != fmt.Sprintf("%s%d", text, i) {
			t.Fatal(i, a)
		}
	}
	for _, magic := range []string{"FRHP", "FHIB", "FHDB", "BTHD\x00\x08", "BTIN\x00\x08", "BTLF\x00\x08"} {
		pos := bytes.Index(b, []byte(magic))
		if pos < 0 {
			t.Fatalf("missing %q", magic)
		}
		b[pos+22] ^= 1
		_, err = open()
		b[pos+22] ^= 1
		if !errors.Is(err, ErrChecksum) {
			t.Fatalf("%q: %v", magic, err)
		}
	}
}

func TestTreeLevels(t *testing.T) {
	for _, count := range []int{1, 29, 30, 569, 570, 15000} {
		f, err := os.CreateTemp(t.TempDir(), "tree")
		if err != nil {
			t.Fatal(err)
		}
		var records encoder
		for i := range count {
			records.u64(uint64(i))
			records = append(records, make([]byte, 9)...)
		}
		w := writer{dst: f}
		addr, err := w.writeTree(8, 17, records)
		if err != nil {
			t.Fatal(err)
		}
		r := reader{Source: Source{f, w.end, 1024}, Metadata: Metadata{End: w.end}, remaining: w.end}
		i := 0
		err = r.treeRecords("/", addr, 8, 17, func(rec *decoder) {
			if len(rec.Data) != 17 || binary.LittleEndian.Uint64(rec.Data) != uint64(i) {
				t.Fatal(count, i)
			}
			i++
		})
		f.Close()
		if err != nil || i != count {
			t.Fatal(count, i, err)
		}
	}
}

func TestHeapSizes(t *testing.T) {
	for _, attrs := range []bool{false, true} {
		f, err := os.CreateTemp(t.TempDir(), "heap")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		var objects []heapObject
		for i := range 96 {
			n := []int{100, 4096, 4097}[i%3]
			objects = append(objects, heapObject{body: bytes.Repeat([]byte{byte(i)}, n)})
		}
		w := writer{dst: f, end: 48}
		addr, err := w.writeHeap(objects, attrs)
		if err != nil {
			t.Fatal(err)
		}
		r := reader{Source: Source{f, w.end, 1 << 20}, Metadata: Metadata{End: w.end}, remaining: w.end}
		h, err := r.openHeap("/", addr, len(objects[0].id))
		if err != nil {
			t.Fatal(err)
		}
		for i, obj := range objects {
			if (obj.id[0] == 0x10) != (len(obj.body) > 4096) {
				t.Fatal(i, obj.id)
			}
			id := decoder{Cursor: Cursor{Path: "/", Data: obj.id}}
			data, err := h.object(&r, &id)
			if err != nil || !bytes.Equal(data.Data, obj.body) {
				t.Fatal(i, err)
			}
		}
	}
}

func denseNumber(n int) *Values {
	return &Values{Type: Datatype{Class: "int", Size: 4}, Raw: binary.LittleEndian.AppendUint32(nil, uint32(n))}
}

func TestWriteDense(t *testing.T) {
	for _, n := range []int{8, 9, 257, 1500} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			root := &Node{Children: map[string]*Node{}, Attrs: map[string]*Values{}}
			for i := range n {
				root.Children[fmt.Sprintf("x%d", i)] = &Node{Data: denseNumber(i)}
				root.Attrs[fmt.Sprintf("a%d", i)] = denseNumber(i)
			}
			file := writeTestFile(t, root)
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			count := bytes.Count(data, []byte("FRHP\x00"))
			if n <= 8 && count != 0 || n > 8 && count != 2 {
				t.Fatal("heap count", count)
			}
			src := sourceFile(t, file)
			m := inspectFile(t, file)
			for i := range n {
				p := fmt.Sprintf("/x%d", i)
				attr := m.Objects[m.Root].Attributes[fmt.Sprintf("a%d", i)]
				v, err := m.Read(src, p, nil, 1<<20)
				if err != nil || !bytes.Equal(v.Raw, denseNumber(i).Raw) || !bytes.Equal(v.Raw, attr.Raw) {
					t.Fatal(i, v, attr, err)
				}
			}
			t.Run("independent", func(t *testing.T) {
				out := referenceTool(t, "h5dump", "-a", fmt.Sprintf("/a%d", n-1), "-d", fmt.Sprintf("/x%d", n-1), file)
				if bytes.Count(out, []byte(fmt.Sprintf("(0): %d", n-1))) != 2 {
					t.Fatalf("%.1000s", out)
				}
				out = referenceTool(t, "h5dump", "-H", file)
				if bytes.Count(out, []byte("ATTRIBUTE \"")) != n || bytes.Count(out, []byte("DATASET \"")) != n {
					t.Fatal("incomplete enumeration")
				}
			})
		})
	}
}

func TestRewriteDenseAttributes(t *testing.T) {
	for kind, model := range map[string]string{"nc4": "netCDF-4", "nc7": "netCDF-4 classic model"} {
		for _, name := range []string{"large", "dense"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				file := netCDFModelFile(t, name, kind)
				m := inspectFile(t, file)
				copyAttrs := func(path string) map[string]*Values {
					attrs := map[string]*Values{}
					for k, a := range at(t, m, path).Attributes {
						attrs[k] = &Values{Type: a.Type, Raw: a.Raw, Shape: a.Space.Shape}
					}
					return attrs
				}
				root := &Node{Attrs: copyAttrs("/"), Children: map[string]*Node{
					"value": {Attrs: copyAttrs("/value"), Data: denseNumber(42)},
				}}
				out := writeTestFile(t, root)
				referenceTool(t, "h5diff", "-c", file, out)
				if got := strings.TrimSpace(string(referenceTool(t, "ncdump", "-k", out))); got != model {
					t.Fatalf("model %q, want %q", got, model)
				}
				dump := referenceTool(t, "ncdump", out)
				if !bytes.Contains(dump, []byte("value = 42")) {
					t.Fatal("missing variable")
				}
				if name == "large" && !bytes.Contains(dump, bytes.Repeat([]byte("x"), 70000)) {
					t.Fatal("missing text")
				}
				if name == "dense" {
					for i := range 256 {
						if !bytes.Contains(dump, []byte(fmt.Sprintf("value:a%d = %d ;", i, i))) {
							t.Fatal(i)
						}
					}
				}
			})
		}
	}
}

func TestDenseLinks(t *testing.T) {
	root := &Node{Children: map[string]*Node{"z": {Data: denseNumber(17)}}}
	links := map[string]LinkTarget{
		"/root": {Hard: "/"}, "/alias": {Hard: "/z"}, "/soft": {Soft: "z"},
		"/external": {ExternalFile: "not-opened.h5", ExternalPath: "/x"},
	}
	for i := range 12 {
		links[fmt.Sprintf("/a%d", i)] = LinkTarget{Hard: "/z"}
	}
	if err := root.AddLinks(links); err != nil {
		t.Fatal(err)
	}
	file := writeTestFile(t, root)
	m := inspectFile(t, file)
	z := at(t, m, "/z")
	for _, p := range []string{"/root/alias", "/soft", "/a9"} {
		if got, err := m.Lookup(p); err != nil || got != z {
			t.Fatal(p, err)
		}
	}
	if _, err := m.Lookup("/external"); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	dump := referenceTool(t, "h5dump", "-d", "/alias", file)
	if !bytes.Contains(dump, []byte("(0): 17")) {
		t.Fatal(string(dump))
	}
}
