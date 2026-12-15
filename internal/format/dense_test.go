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
