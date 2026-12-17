package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestStridedTileReadBudget(t *testing.T) {
	raw := make([]byte, 128*64)
	var want []byte
	for i := range raw {
		raw[i] = byte(i*17 + i/64)
		if i/64%3 == 1 && i%64%2 == 1 {
			want = append(want, raw[i])
		}
	}
	v := &Values{Type: Datatype{Class: "uint", Size: 1}, Shape: []uint64{128, 64}, Raw: raw}
	n := &Node{Data: v, Chunks: []uint64{32, 16}}
	file := writeTestFile(t, &Node{Children: map[string]*Node{"x": n}})
	m := inspectFile(t, file)
	src := sourceFile(t, file)
	sel := &Selection{Start: []uint64{1, 1}, Count: []uint64{43, 32}, Stride: []uint64{3, 2}}
	got, err := m.Read(src, "/x", sel, src.Size)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Raw, want) {
		t.Fatal("incorrect strided values across tiles")
	}
	if _, err := m.Read(src, "/x", sel, uint64(len(raw)-1)); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected read limit, got %v", err)
	}
}

func TestTileEdges(t *testing.T) {
	// All three axes end in partial tiles. Leave an interior tile empty.
	var raw, packed []byte
	for i := range 5 {
		packed = append(packed, 1, 2, 3)
		for j := range 3 {
			for k := range 7 {
				v := uint16(100*i + 10*j + k)
				if i >= 2 && i < 4 && j < 2 && k >= 3 && k < 6 {
					v = 65535
				}
				raw = binary.BigEndian.AppendUint16(raw, v)
				packed = binary.BigEndian.AppendUint16(packed, v)
			}
		}
	}
	for _, mode := range []string{"fixed", "unlimited", "rows"} {
		t.Run(mode, func(t *testing.T) {
			v := &Values{Type: Datatype{Class: "uint", Size: 2, BigEndian: true}, Shape: []uint64{5, 3, 7}, Raw: raw}
			level := 3
			n := &Node{Data: v, Chunks: []uint64{2, 2, 3}, Fill: []byte{255, 255}, Shuffle: true, Deflate: &level}
			if mode == "unlimited" {
				n.Unlimited = 1
			}
			if mode == "rows" {
				v.Raw = nil
				n.Rows = &RowSource{Reader: bytes.NewReader(packed), Offset: 3, Stride: 45}
			}
			file := writeTestFile(t, &Node{Children: map[string]*Node{"x": n}})
			m := inspectFile(t, file)
			src := sourceFile(t, file)
			ds := at(t, m, "/x").Dataset
			if !slices.Equal(ds.Chunks, n.Chunks) || (ds.Space.Max[0] == Undefined) != (n.Unlimited != 0) {
				t.Fatal(ds)
			}
			sel := &Selection{Start: []uint64{1, 1, 2}, Count: []uint64{2, 2, 3}, Stride: []uint64{2, 1, 2}}
			got, err := m.Read(src, "/x", sel, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			nums, err := Numbers[uint16](got)
			if err != nil || !slices.Equal(nums, []uint16{112, 114, 116, 122, 124, 126, 312, 65535, 316, 322, 324, 326}) {
				t.Fatal(nums, err)
			}
			checkFillBytes(t, file, raw)
			partial := filepath.Join(t.TempDir(), "partial")
			referenceTool(t, "h5dump", "-d", "/x", "-s", "1,1,2", "-S", "2,1,2", "-c", "2,2,3", "-b", "FILE", "-o", partial, file)
			expected, err := os.ReadFile(partial)
			if err != nil || !bytes.Equal(got.Raw, expected) {
				t.Fatal(got.Raw, expected, err)
			}
			header := referenceTool(t, "h5dump", "-pH", "-d", "/x", file)
			if !bytes.Contains(header, []byte("CHUNKED ( 2, 2, 3 )")) {
				t.Fatal(string(header))
			}
		})
	}
}

func TestTiledRecording(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "tiles")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dt := Datatype{Class: "uint", Size: 1}
	n := &Node{Data: &Values{Type: dt, Shape: []uint64{3, 5}}, Fill: []byte{9}, FillOnly: true, Unlimited: 1, Chunks: []uint64{2, 2}}
	other := &Node{Data: &Values{Type: dt, Shape: []uint64{0}}, Unlimited: 1, Chunks: []uint64{1}}
	r, err := Begin(f, &Node{Children: map[string]*Node{"x": n, "a": other}})
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte{9}, 15)
	checkFillBytes(t, f.Name(), want)
	// The second stream would exceed its index capacity. Reject the
	// entire batch before the first stream emits a complete chunk.
	before := r.w.end
	tooMany := uint64(maxIndexEntries / 3 * 2)
	err = r.Append(map[string]*Values{
		"/a": {Type: dt, Shape: []uint64{1}, Raw: []byte{7}},
		"/x": {Type: dt, Shape: []uint64{tooMany, 5}, Raw: make([]byte, tooMany*5)},
	})
	if !errors.Is(err, ErrLimit) || r.w.end != before || other.Data.Shape[0] != 0 {
		t.Fatal(err, r.w.end, before)
	}
	for _, batch := range [][]byte{{1, 2, 9, 9, 5, 6, 7, 8, 9, 10}, {11, 12, 13, 14, 15}, {16, 17, 18, 19, 20}} {
		if err = r.Append(map[string]*Values{"/x": {Type: dt, Shape: []uint64{uint64(len(batch) / 5), 5}, Raw: batch}}); err != nil {
			t.Fatal(err)
		}
		if err = r.Flush(); err != nil {
			t.Fatal(err)
		}
		want = append(want, batch...)
		checkFillBytes(t, f.Name(), want)
	}
	if err = r.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestTileBounds(t *testing.T) {
	dt := Datatype{Class: "uint", Size: 1}
	for _, tc := range []struct {
		shape, chunks []uint64
		want          error
	}{
		{[]uint64{0, 8}, []uint64{2, 0}, ErrInvalid},
		{[]uint64{0, 8}, []uint64{2, 9}, ErrInvalid},
		{[]uint64{0, 1025}, []uint64{65536, 32}, ErrLimit},
		{[]uint64{0, 1 << 63, 4}, []uint64{1, 1, 1}, ErrLimit},
	} {
		n := &Node{Data: &Values{Type: dt, Shape: tc.shape}, Chunks: tc.chunks, Unlimited: 1}
		if _, err := gridFor(n, true); !errors.Is(err, tc.want) {
			t.Fatal(tc, err)
		}
	}
	f, err := os.CreateTemp(t.TempDir(), "rows")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := &Node{Data: &Values{Type: dt, Shape: []uint64{3, 4}}, Chunks: []uint64{2, 3}, Rows: &RowSource{Reader: bytes.NewReader(make([]byte, 11))}}
	if _, err := Write(f, &Node{Children: map[string]*Node{"x": n}}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}
