package schema

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/tensoli/hdf5/internal/format"
)

func TestSequenceRecording(t *testing.T) {
	s := compile(t, `{"required":["events"],"properties":{"events":{"shape":["N"],
	"dtype":{"type":"vlen","base":"int32"},"storage":{"chunks":[2],"unlimited":["N"]}}}}`)
	f, err := os.CreateTemp(t.TempDir(), "sequences")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := s.Begin(f, Inputs{Dimensions: map[string]uint64{"N": 0}})
	if err != nil {
		t.Fatal(err)
	}
	base := format.Datatype{Class: "int", Size: 4}
	v := &format.Values{Type: format.Datatype{Class: "vlen", Base: &base, Size: 16}, Shape: []uint64{1},
		Sequences: []format.Values{{Type: base, Shape: []uint64{2}, Raw: []byte{42, 0, 0, 0}}}}
	batch := map[string]*format.Values{"/events": v}
	before, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Append(batch); !errors.Is(err, format.ErrInvalid) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(f.Name())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected append changed file", err)
	}
	v.Sequences[0].Shape[0] = 1
	if err = r.SetAttributes("/", map[string]*format.Values{"example": v}); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		v.Sequences[0].Raw[0] = byte(i + 1)
		if err = r.Append(batch); err != nil {
			t.Fatal(err)
		}
		if err = r.Flush(); err != nil {
			t.Fatal(err)
		}
		src := source(t, f.Name())
		m, err := format.Inspect(src, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		got, err := m.Read(src, "/events", nil, 1<<20)
		if err != nil || len(got.Sequences) != i+1 {
			t.Fatal(got, err)
		}
		for j, seq := range got.Sequences {
			if !bytes.Equal(seq.Raw, []byte{byte(j + 1), 0, 0, 0}) {
				t.Fatal(seq)
			}
		}
		a, err := m.ReadAttribute(src, "/", "example", 1<<20)
		if err != nil || !bytes.Equal(a.Sequences[0].Raw, []byte{42, 0, 0, 0}) {
			t.Fatal(a, err)
		}
	}
	if err = r.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingRejectsReferences(t *testing.T) {
	s := compile(t, `{"kind":"group"}`)
	f, err := os.CreateTemp(t.TempDir(), "record")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := s.Begin(f, Inputs{})
	if err != nil {
		t.Fatal(err)
	}
	ref := &format.Values{Type: format.Datatype{Class: "reference", Size: 8}, References: []string{"/"}}
	if err = r.SetAttributes("/", map[string]*format.Values{"target": ref}); !errors.Is(err, format.ErrUnsupported) {
		t.Fatal(err)
	}
	group := compile(t, `{"required":["ref"],"properties":{"ref":{"dtype":"reference","shape":[]}}}`)
	if err = r.Define("/g", group, Inputs{}); !errors.Is(err, format.ErrUnsupported) {
		t.Fatal(err)
	}
	if err = r.Define("/g", s, Inputs{}); err != nil {
		t.Fatal(err)
	}
	if err = r.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestDynamicRecording(t *testing.T) {
	s := compile(t, `{"properties":{"ms":{"kind":"group"}},"additionalProperties":false,"attributes":{"properties":{"status":{"dtype":"uint8","maximum":2}}}}`)
	group := compile(t, `{"required":["missing","data"],"properties":{"missing":{"dtype":"uint8","shape":null},"data":{"dtype":"uint8","shape":["N"],"storage":{"chunks":[1],"unlimited":["N"]}}}}`)
	f, err := os.CreateTemp(t.TempDir(), "dynamic")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := s.Begin(f, Inputs{})
	if err != nil {
		t.Fatal(err)
	}
	in := Inputs{Dimensions: map[string]uint64{"N": 0}}
	const path = "/ms/function/1"
	if r.Define("/wrong", group, in) == nil {
		t.Fatal("accepted unknown group")
	}
	if err = r.Define(path, group, in); err != nil {
		t.Fatal(err)
	}
	if r.Define(path, group, in) == nil {
		t.Fatal("accepted duplicate group")
	}
	dt := format.Datatype{Class: "uint", Size: 1}
	rows := bytes.Repeat([]byte{42}, 5000)
	if err = r.Append(map[string]*format.Values{path + "/data": {Type: dt, Shape: []uint64{5000}, Raw: rows}}); err != nil {
		t.Fatal(err)
	}
	if err = r.Flush(); err != nil {
		t.Fatal(err)
	}
	status := &format.Values{Type: dt, Raw: []byte{3}}
	if r.SetAttributes("/", map[string]*format.Values{"status": status}) == nil {
		t.Fatal("accepted invalid status")
	}
	status.Raw[0] = 2
	if err = r.SetAttributes("/", map[string]*format.Values{"status": status}); err != nil {
		t.Fatal(err)
	}
	status.Raw[0] = 3
	if err = r.Finish(); err != nil {
		t.Fatal(err)
	}
	src := source(t, f.Name())
	m, err := format.Inspect(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := m.Lookup("/")
	null, err := m.Lookup(path + "/missing")
	if err != nil || !null.Dataset.Space.Null || !bytes.Equal(root.Attributes["status"].Raw, []byte{2}) {
		t.Fatal(err, root.Attributes)
	}
	v, err := m.Read(src, path+"/data", nil, 1<<20)
	if err != nil || !bytes.Equal(v.Raw, rows) {
		t.Fatal(err)
	}
}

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
