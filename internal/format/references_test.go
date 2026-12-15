package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"testing"
)

func TestReferenceMembers(t *testing.T) {
	ref := Datatype{Class: "reference", Size: 8}
	array := Datatype{Class: "array", Base: &ref, Shape: []uint64{2}, Size: 16}
	record := Datatype{Class: "compound", Size: 32, Fields: []Field{
		{Name: "targets", Type: array},
		{Name: "axis", Offset: 16, Type: Datatype{Class: "uint", Size: 4}},
		{Name: "other", Offset: 24, Type: ref},
	}}
	raw := make([]byte, 64)
	raw[16], raw[48] = 1, 2
	v := &Values{Type: record, Shape: []uint64{2}, Raw: raw, References: []string{"/one", "/two", "", "", "/one", "/two"}}
	root := &Node{Children: map[string]*Node{"one": {}, "two": {}, "records": {Data: v}}}
	path := writeTestFile(t, root)
	if bytes.Count(raw, []byte{0}) != 62 {
		t.Fatal("modified caller's record bytes")
	}
	m := inspectFile(t, path)
	got, err := m.Read(sourceFile(t, path), "/records", nil, 1<<20)
	if err != nil || !slices.Equal(got.References, v.References) {
		t.Fatal(got, err)
	}
	fields, err := got.Field("targets")
	if err != nil || !slices.Equal(fields.References, []string{"/one", "/two", "", "/one"}) {
		t.Fatal(fields, err)
	}
	others, err := got.Field("other")
	if err != nil || !slices.Equal(others.References, []string{"", "/two"}) {
		t.Fatal(others, err)
	}
	axis, err := got.Field("axis")
	if err != nil || len(axis.References) != 0 || !bytes.Equal(axis.Raw, []byte{1, 0, 0, 0, 2, 0, 0, 0}) {
		t.Fatal(axis, err)
	}
	referenceTool(t, "h5dump", "-d", "/records", path)
}

func TestInvalidReferences(t *testing.T) {
	ref := Datatype{Class: "reference", Size: 8}
	v := &Values{Type: ref}
	root := &Node{Children: map[string]*Node{"x": {Data: v}}}
	if err := root.AddLinks(map[string]LinkTarget{"/soft": {Soft: "/x"}, "/external": {ExternalFile: "missing", ExternalPath: "/"}}); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{{"/missing"}, {"x"}, {"/soft"}, {"/external"}, {"/x", "/x"}} {
		v.References = paths
		if _, err := Write(noWrite{t}, root); !errors.Is(err, ErrInvalid) {
			t.Fatal(paths, err)
		}
	}
	v.References = []string{"/x"}
	path := writeTestFile(t, root)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := inspectFile(t, path)
	offset := m.Base + at(t, m, "/x").Dataset.Address
	binary.LittleEndian.PutUint64(data[offset:], Undefined)
	src := Source{bytes.NewReader(data), uint64(len(data)), 1 << 20}
	_, err = m.Read(src, "/x", nil, 1<<20)
	var located *Error
	if !errors.Is(err, ErrInvalid) || !errors.As(err, &located) || located.Path != "/x" || located.Offset != offset {
		t.Fatal(err)
	}
}

type noWrite struct{ t *testing.T }

func (w noWrite) WriteAt([]byte, int64) (int, error) {
	w.t.Fatal("wrote invalid reference")
	return 0, ErrInvalid
}
