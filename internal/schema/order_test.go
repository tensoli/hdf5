package schema

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/tensoli/hdf5/internal/format"
)

func TestOrderPlanning(t *testing.T) {
	s := compile(t, `{"required":["a","z"],"properties":{"a":{"shape":[],"dtype":"int32"},"z":{"kind":"group"}}}`)
	for _, in := range []Inputs{
		{LinkOrder: map[string][]string{"/": {"a"}}},
		{LinkOrder: map[string][]string{"/": {"z", "z"}}},
		{LinkOrder: map[string][]string{"/": {"a", "x"}}},
		{LinkOrder: map[string][]string{"/a": {}}},
		{AttributeOrder: map[string][]string{"/absent": {}}},
		{AttributeOrder: map[string][]string{"/": {"a"}}},
	} {
		if _, err := s.Plan(in); !errors.Is(err, format.ErrInvalid) {
			t.Fatal(in, err)
		}
	}
	f, err := os.CreateTemp(t.TempDir(), "order")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	order := []string{"soft", "z", "a", "alias"}
	if err = s.Create(f, Inputs{
		Links:          map[string]format.LinkTarget{"/alias": {Hard: "/a"}, "/soft": {Soft: "z"}},
		LinkOrder:      map[string][]string{"/": order},
		AttributeOrder: map[string][]string{"/a": {}},
	}); err != nil {
		t.Fatal(err)
	}
	m, err := format.Inspect(source(t, f.Name()), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	root := m.Objects[m.Root]
	if !slices.Equal(root.LinkOrder, order) || root.AttributeOrder != nil || m.Objects[root.Links["a"].Address].AttributeOrder == nil {
		t.Fatal(root)
	}
}

func TestRecordingOrder(t *testing.T) {
	s := compile(t, `{"kind":"group"}`)
	f, err := os.CreateTemp(t.TempDir(), "order")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	in := Inputs{LinkOrder: map[string][]string{"/": {}}, AttributeOrder: map[string][]string{"/": {}}}
	r, err := s.Begin(f, in)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	v := &format.Values{Type: format.Datatype{Class: "int", Size: 4}, Raw: make([]byte, 4)}
	for i := 9; i > 0; i-- {
		name := fmt.Sprintf("n%d", i)
		names = append(names, name)
		if err = r.Define("/"+name, s, in); err != nil {
			t.Fatal(err)
		}
		if err = r.SetAttributes("/", map[string]*format.Values{name: v, "n9": v}); err != nil {
			t.Fatal(err)
		}
		if i > 2 {
			continue
		}
		if err = r.Flush(); err != nil {
			t.Fatal(err)
		}
		m, err := format.Inspect(source(t, f.Name()), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		root := m.Objects[m.Root]
		if !slices.Equal(root.LinkOrder, names) || !slices.Equal(root.AttributeOrder, names) {
			t.Fatal(root)
		}
	}
	if err = r.Finish(); err != nil {
		t.Fatal(err)
	}
}
