package schema

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/tensoli/hdf5/internal/format"
)

func TestRecording(t *testing.T) {
	s := compile(t, `{"required":["x","time","raw"],"dimensions":{"N":{"maximum":6}},
	"properties":{
	  "x":{"shape":["N",2],"dtype":"uint8","storage":{"chunks":[3,2],"unlimited":["N"],"deflate":4}},
	  "time":{"shape":["N"],"dtype":"uint8","storage":{"chunks":[2],"unlimited":["N"]}},
	  "raw":{"shape":["R"],"dtype":"uint8","storage":{"chunks":[2],"unlimited":["R"]}}
	}}`)
	f, err := os.CreateTemp(t.TempDir(), "record")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := s.Begin(f, Inputs{Dimensions: map[string]uint64{"N": 0, "R": 0}})
	if err != nil {
		t.Fatal(err)
	}
	values := func(shape []uint64, raw ...byte) *format.Values {
		return &format.Values{Type: format.Datatype{Class: "uint", Size: 1}, Shape: shape, Raw: raw}
	}
	check := func(x, time, raw []byte) {
		t.Helper()
		src := source(t, f.Name())
		if err := s.Validate(src); err != nil {
			t.Fatal(err)
		}
		m, err := format.Inspect(src, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string][]byte{"/x": x, "/time": time, "/raw": raw} {
			v, err := m.Read(src, path, nil, 1<<20)
			if err != nil || !bytes.Equal(v.Raw, want) {
				t.Fatalf("%s: got %v, want %v: %v", path, v, want, err)
			}
		}
	}
	first := map[string]*format.Values{
		"/x":    values([]uint64{2, 2}, 1, 2, 3, 4),
		"/time": values([]uint64{2}, 10, 20),
		"/raw":  values([]uint64{3}, 7, 8, 9),
	}
	if err := r.Append(first); err != nil {
		t.Fatal(err)
	}
	check(nil, nil, nil)
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]*format.Values{
		{"/time": first["/time"]},
		{"/time": first["/time"], "/x": values([]uint64{2, 2}, 1)},
		{"/time": first["/time"], "time": first["/time"]},
		{"/time": values([]uint64{5}), "/x": values([]uint64{5, 2})},
	} {
		if err := r.Append(bad); err == nil {
			t.Fatal("accepted bad batch")
		}
		if err := r.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.ReadFile(f.Name())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected batch changed file", err)
	}
	check([]byte{1, 2, 3, 4}, []byte{10, 20}, []byte{7, 8, 9})
	if err := r.Append(map[string]*format.Values{
		"/x": values([]uint64{2, 2}, 5, 6, 7, 8), "/time": values([]uint64{2}, 30, 40),
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	check([]byte{1, 2, 3, 4, 5, 6, 7, 8}, []byte{10, 20, 30, 40}, []byte{7, 8, 9})
	if !errors.Is(r.Flush(), os.ErrClosed) {
		t.Fatal("flush after finish")
	}
}
