package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"testing"
)

const sequenceFile = "../../testdata/sequences.h5"

func checkSequences(t *testing.T, v *Values, want ...[]int32) {
	t.Helper()
	if !slices.Equal(v.Shape, []uint64{uint64(len(want))}) || len(v.Sequences) != len(want) {
		t.Fatal(v.Shape, len(v.Sequences))
	}
	for i, seq := range v.Sequences {
		got, err := Numbers[int32](&seq)
		if err != nil || !slices.Equal(seq.Shape, []uint64{uint64(len(want[i]))}) || !slices.Equal(got, want[i]) {
			t.Fatalf("sequence %d: %v %v %v", i, seq.Shape, got, err)
		}
	}
}

func TestSequences(t *testing.T) {
	src := sourceFile(t, sequenceFile)
	m := inspectFile(t, sequenceFile)
	s := &Selection{Start: []uint64{0}, Count: []uint64{2}, Stride: []uint64{2}}
	selected, err := m.Read(src, "/events", s, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	checkSequences(t, selected, []int32{7, -8, 9}, []int32{42})
	a, err := m.ReadAttribute(src, "/events", "example", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	checkSequences(t, a, []int32{7, -8, 9}, nil, []int32{42})
	g, err := m.Read(src, "/groups", nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Sequences) != 3 {
		t.Fatal(len(g.Sequences))
	}
	checkSequences(t, &g.Sequences[0], []int32{7, -8, 9}, nil, []int32{42})
	checkSequences(t, &g.Sequences[1], []int32{42})
	checkSequences(t, &g.Sequences[2])
	if _, err := m.ReadAttribute(src, "/events", "example", 100); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err := m.ReadAttribute(src, "/events", "absent", 1<<20); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Read(src, "/groups", nil, 128); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func TestSequenceExtent(t *testing.T) {
	data, err := os.ReadFile(sequenceFile)
	if err != nil {
		t.Fatal(err)
	}
	m := inspectFile(t, sequenceFile)
	pos := at(t, m, "/events").Dataset.Address + m.Base
	src := Source{bytes.NewReader(data), uint64(len(data)), 1 << 20}
	for count, want := range map[uint32]error{4: ErrInvalid, 0xffffffff: ErrLimit} {
		binary.LittleEndian.PutUint32(data[pos:], count)
		_, err := m.Read(src, "/events", nil, 1<<20)
		var e *Error
		if !errors.Is(err, want) || !errors.As(err, &e) || e.Path != "/events" {
			t.Fatal(err)
		}
	}
}

func TestReferenceSequences(t *testing.T) {
	src := sourceFile(t, sequenceFile)
	m := inspectFile(t, sequenceFile)
	root := &Node{Children: make(map[string]*Node)}
	for _, name := range []string{"groups", "events"} {
		v, err := m.Read(src, "/"+name, nil, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		root.Children[name] = &Node{Data: v}
	}
	a, err := m.ReadAttribute(src, "/events", "example", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	root.Children["events"].Attrs = map[string]*Values{"example": a}
	path := writeTestFile(t, root)
	out := referenceTool(t, "h5dump", path)
	if !bytes.Contains(out, []byte("((7, -8, 9), (), (42)), ((42)), ()")) {
		t.Fatal(string(out))
	}
	referenceTool(t, "h5diff", "-c", sequenceFile, path)
}

func TestSequenceOfRecords(t *testing.T) {
	record := Datatype{Class: "compound", Size: 4, Fields: []Field{
		{Name: "value", Type: Datatype{Class: "int", Size: 4}},
	}}
	v := &Values{Type: Datatype{Class: "vlen", Size: 16, Base: &record}, Sequences: []Values{
		{Type: record, Shape: []uint64{2}, Raw: []byte{1, 0, 0, 0, 2, 0, 0, 0}},
	}}
	path := writeTestFile(t, &Node{Children: map[string]*Node{"records": {Data: v}}})
	m := inspectFile(t, path)
	got, err := m.Read(sourceFile(t, path), "/records", nil, 1<<20)
	if err != nil || len(got.Sequences) != 1 {
		t.Fatal(got, err)
	}
	field, err := got.Sequences[0].Field("value")
	if err != nil || !bytes.Equal(field.Raw, v.Sequences[0].Raw) {
		t.Fatal(field, err)
	}
	referenceTool(t, "h5dump", "-d", "/records", path)
}
