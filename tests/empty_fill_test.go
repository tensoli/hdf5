package hdf5_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestEmptyFill(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"required":["labels","events","contiguous"],"properties":{
		"labels":{"shape":["N"],"dtype":"string","storage":{"chunks":[2],"unlimited":["N"],"fill":""}},
		"events":{"shape":["N"],"dtype":{"type":"vlen","base":"int32"},"storage":{"chunks":[2],"unlimited":["N"],"fill":[]}},
		"contiguous":{"shape":[3],"dtype":"string","storage":{"fill":""}}
	}}`), &doc); err != nil {
		t.Fatal(err)
	}
	s, err := hdf5.Compile(doc)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(t.TempDir(), "fill")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	in := hdf5.Inputs{Dimensions: map[string]uint64{"N": 3}}
	if err := s.Create(f, in); err != nil {
		t.Fatal(err)
	}
	check := func(f *os.File, want []string) {
		t.Helper()
		stat, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		r, err := hdf5.Inspect(hdf5.Source{Reader: f, Size: uint64(stat.Size()), Limit: 1 << 20}, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		v, err := r.Read("/labels", nil, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := v.Strings(); err != nil || !slices.Equal(got, want) {
			t.Fatal(got, err)
		}
		v, err = r.Read("/events", nil, 1<<20)
		if err != nil || len(v.Sequences) != len(want) {
			t.Fatal(v, err)
		}
		for i := range v.Sequences {
			x, err := hdf5.Numbers[int32](&v.Sequences[i])
			if err != nil || i < 3 && len(x) != 0 || i == 3 && !slices.Equal(x, []int32{42}) {
				t.Fatal(x, err)
			}
		}
	}
	check(f, []string{"", "", ""})
	t.Run("initial", func(t *testing.T) { checkNative(t, "check-empty-fill.c", f.Name()) })
	stream, err := os.CreateTemp(t.TempDir(), "stream")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	rec, err := s.Begin(stream, in)
	if err != nil {
		t.Fatal(err)
	}
	check(stream, nil)
	base := hdf5.Datatype{Class: "int", Size: 4}
	labels := hdf5.Datatype{Class: "string", Size: 16, Variable: true, UTF8: true}
	events := hdf5.Datatype{Class: "vlen", Size: 16, Base: &base}
	empty := hdf5.Values{Type: base, Shape: []uint64{0}}
	if err = rec.Append(map[string]*hdf5.Values{
		"/labels": {Type: labels, Shape: []uint64{3}, Variable: make([][]byte, 3)},
		"/events": {Type: events, Shape: []uint64{3}, Sequences: []hdf5.Values{empty, empty, empty}},
	}); err != nil {
		t.Fatal(err)
	}
	if err = rec.Append(map[string]*hdf5.Values{
		"/labels": {Type: labels, Shape: []uint64{1}, Variable: [][]byte{[]byte("ok")}},
		"/events": {Type: events, Shape: []uint64{1}, Sequences: []hdf5.Values{{Type: base, Shape: []uint64{1}, Raw: []byte{42, 0, 0, 0}}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err = rec.Finish(); err != nil {
		t.Fatal(err)
	}
	check(stream, []string{"", "", "", "ok"})
	t.Run("appended", func(t *testing.T) { checkNative(t, "check-empty-fill.c", stream.Name()) })
}
