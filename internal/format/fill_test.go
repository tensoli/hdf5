package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func checkFillBytes(t *testing.T, file string, want []byte) {
	t.Helper()
	src := sourceFile(t, file)
	m := inspectFile(t, file)
	v, err := m.Read(src, "/x", nil, 1<<20)
	if err != nil || !bytes.Equal(v.Raw, want) {
		t.Fatalf("read %v: %v, want %x", err, v, want)
	}
	out := filepath.Join(t.TempDir(), "values")
	referenceTool(t, "h5dump", "-d", "/x", "-b", "FILE", "-o", out, file)
	raw, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatalf("h5dump %v: %x, want %x", err, raw, want)
	}
}

func TestSparseMixedChunks(t *testing.T) {
	// Big-endian NaN fill; signed zero and distinct NaNs must survive.
	const fill = 0x7fc00001
	var raw []byte
	for _, n := range []uint32{fill, fill, 0x80000000, 0, fill, fill, fill + 1, fill, fill} {
		raw = binary.BigEndian.AppendUint32(raw, n)
	}
	for _, unlimited := range []bool{false, true} {
		for _, filtered := range []bool{false, true} {
			t.Run(fmt.Sprintf("unlimited=%t/filtered=%t", unlimited, filtered), func(t *testing.T) {
				node := &Node{Data: &Values{Type: Datatype{Class: "float", Size: 4, BigEndian: true}, Shape: []uint64{9}, Raw: raw}, Chunks: []uint64{2}, Fill: raw[:4]}
				if unlimited {
					node.Unlimited = 1
				}
				if filtered {
					level := 4
					node.Deflate = &level
					node.Shuffle = true
				}
				file := writeTestFile(t, &Node{Children: map[string]*Node{"x": node}})
				m := inspectFile(t, file)
				src := sourceFile(t, file)
				sel := &Selection{Start: []uint64{0}, Count: []uint64{5}, Stride: []uint64{2}}
				v, err := m.Read(src, "/x", sel, 1<<20)
				var want []byte
				for i := 0; i < len(raw); i += 8 {
					want = append(want, raw[i:i+4]...)
				}
				if err != nil || !bytes.Equal(v.Raw, want) {
					t.Fatal(v, err)
				}
				checkFillBytes(t, file, raw)
				if !filtered {
					out := referenceTool(t, "h5dump", "-pH", "-d", "/x", file)
					if !bytes.Contains(out, []byte("SIZE 16\n")) {
						t.Fatal(string(out))
					}
				}
			})
		}
	}
}

func TestSparseRecording(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "sparse")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dt := Datatype{Class: "uint", Size: 1}
	n := &Node{Data: &Values{Type: dt, Shape: []uint64{5}}, Fill: []byte{9}, FillOnly: true, Unlimited: 1, Chunks: []uint64{2}}
	r, err := Begin(f, &Node{Children: map[string]*Node{"x": n}})
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte{9}, 5)
	checkFillBytes(t, f.Name(), want)
	for _, data := range [][]byte{{7, 9, 9, 9}, {9, 3, 4, 9}} {
		if err = r.Append(map[string]*Values{"/x": {Type: dt, Shape: []uint64{uint64(len(data))}, Raw: data}}); err != nil {
			t.Fatal(err)
		}
		if err = r.Flush(); err != nil {
			t.Fatal(err)
		}
		want = append(want, data...)
		checkFillBytes(t, f.Name(), want)
	}
	if err = r.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestFillMessages(t *testing.T) {
	for _, data := range [][]byte{{1, 2, 2, 1, 2, 0, 0, 0, 3, 4}, {2, 3, 0, 1, 2, 0, 0, 0, 3, 4}, {3, 42, 2, 0, 0, 0, 3, 4}} {
		d := decoder{Cursor: Cursor{Data: data}}
		f := decodeFill(&d, false)
		if d.err != nil || f.disabled || !bytes.Equal(f.value, []byte{3, 4}) {
			t.Fatal(f, d.err)
		}
	}
	for _, data := range [][]byte{{3, 48}, {2, 3, 4, 1}, {3, 42, 5, 0, 0, 0, 1}, {4}} {
		d := decoder{Cursor: Cursor{Data: data}}
		decodeFill(&d, false)
		if d.err == nil {
			t.Fatal(data)
		}
	}
	for _, data := range [][]byte{{3, 6}, {3, 18}, {2, 2, 2, 0}} {
		d := decoder{Cursor: Cursor{Data: data}}
		ds := &Dataset{}
		r := reader{Metadata: Metadata{fills: map[*Dataset]fillValue{ds: decodeFill(&d, false)}}, remaining: 4}
		if d.err != nil || !errors.Is(r.fillData(ds, make([]byte, 4)), ErrUnsupported) {
			t.Fatal(data, d.err)
		}
	}
}
