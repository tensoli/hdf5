package format

import (
	"math"
	"os"
	"testing"
)

func TestRecordingIndexCapacity(t *testing.T) {
	for _, tc := range []struct {
		estimate uint64
		capacity int
	}{{5, 6}, {math.MaxUint64, 256}} {
		f, err := os.CreateTemp(t.TempDir(), "capacity")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		dt := Datatype{Class: "uint", Size: 1}
		n := &Node{Data: &Values{Type: dt, Shape: []uint64{0, 3}}, Unlimited: 1, Chunks: []uint64{2, 2}, ExpectedRows: tc.estimate, FillOnly: true}
		r, err := Begin(f, &Node{Children: map[string]*Node{"x": n}})
		if err != nil {
			t.Fatal(err)
		}
		st := r.w.streams[n]
		if cap(st.index.entries) != 0 || cap(st.tail) != 0 {
			t.Fatal("allocated storage before first append")
		}
		for i := range 2 {
			if err = r.Append(map[string]*Values{"/x": {Type: dt, Shape: []uint64{1, 3}, Raw: []byte{1, 2, 3}}}); err != nil {
				t.Fatal(err)
			}
			if err = r.Flush(); err != nil {
				t.Fatal(err)
			}
			if len(st.index.entries) != i*2 || cap(st.index.entries) != i*tc.capacity {
				t.Fatalf("estimate %d after %d rows: got length %d capacity %d", tc.estimate, i+1, len(st.index.entries), cap(st.index.entries))
			}
		}
		if err = r.Finish(); err != nil {
			t.Fatal(err)
		}
	}
}
