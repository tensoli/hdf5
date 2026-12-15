package hdf5_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestCommitted(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"required":["series","data"],"properties":{
		"series":{"kind":"datatype","dtype":{"type":"vlen","base":"int32"}},
		"data":{"shape":[],"dtype":{"committed":"/series"},"attributes":{
			"required":["example"],"properties":{"example":{"shape":[],"dtype":{"committed":"/series"}}}}}
	}}`), &doc); err != nil {
		t.Fatal(err)
	}
	base := hdf5.Datatype{Class: "int", Size: 4}
	v := &hdf5.Values{Type: hdf5.Datatype{Class: "vlen", Size: 16, Base: &base}, Sequences: []hdf5.Values{{Type: base, Shape: []uint64{2}, Raw: []byte{7, 0, 0, 0, 248, 255, 255, 255}}}}
	file, src := createdSource(t, doc, hdf5.Inputs{Values: map[string]*hdf5.Values{"/data": v, "/data/@example": v}, Links: map[string]hdf5.LinkTarget{"/alias": {Hard: "/series"}}})
	if v.Type.Committed != "" {
		t.Fatal("input mutated")
	}
	check := func(src hdf5.Source, path string) {
		t.Helper()
		r, err := hdf5.Inspect(src, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		o, err := r.Lookup("/data")
		if err != nil || o.Dataset.Type.Committed != path || o.Attributes["example"].Type.Committed != path {
			t.Fatal(o, err)
		}
		n, err := r.Lookup(path)
		if err != nil || n.Datatype == nil || n.Datatype.Committed != path {
			t.Fatal(n, err)
		}
	}
	check(src, "/alias")
	t.Run("ncdump", func(t *testing.T) {
		if _, err := exec.LookPath("ncdump"); err != nil {
			t.Skip(err)
		}
		file, _ := createdSource(t, doc, hdf5.Inputs{Values: map[string]*hdf5.Values{"/data": v, "/data/@example": v}, LinkOrder: map[string][]string{"/": {"series", "data"}}})
		out, err := exec.Command("ncdump", file).CombinedOutput()
		text := strings.Join(strings.Fields(string(out)), " ")
		for _, want := range []string{"int(*) series", "series data ;", "series data :example = {7, -8} ;", "data = {7, -8} ;"} {
			if err != nil || !strings.Contains(text, want) {
				t.Fatalf("%v: missing %q: %s", err, want, text)
			}
		}
	})
	t.Run("native", func(t *testing.T) {
		// The native probe checks the Go output, then creates its own input.
		p := filepath.Join(t.TempDir(), "input.h5")
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		checkNative(t, "check-committed.c", p)
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		check(hdf5.Source{Reader: f, Size: uint64(info.Size()), Limit: 1 << 20}, "/number")
	})
}

func TestCommittedIdentity(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"required":["first","second","data","inline"],"properties":{
		"first":{"kind":"datatype","dtype":"int32"},
		"second":{"kind":"datatype","dtype":"int32"},
		"data":{"shape":[],"dtype":{"committed":"/first"},"default":42},
		"inline":{"shape":[],"dtype":"int32","default":42}
	}}`), &doc); err != nil {
		t.Fatal(err)
	}
	_, src := createdSource(t, doc, hdf5.Inputs{})
	for _, tc := range []struct{ name, path string }{{"data", "/second"}, {"inline", "/first"}, {"data", "/missing"}, {"data", "/inline"}} {
		s, err := hdf5.Compile(map[string]any{"properties": map[string]any{tc.name: map[string]any{"dtype": map[string]any{"committed": tc.path}}}})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Validate(src); err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Fatal(tc, err)
		}
	}
	for _, p := range []string{"relative", "/", "/a/../b", ""} {
		if _, err := hdf5.Compile(map[string]any{"dtype": map[string]any{"committed": p}}); err == nil {
			t.Fatal(p)
		}
	}
}
