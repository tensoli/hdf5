package hdf5_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestObjectReferences(t *testing.T) {
	s, err := hdf5.Compile(map[string]any{
		"required": []any{"a", "z", "empty"},
		"properties": map[string]any{
			"a":     map[string]any{"dtype": "reference", "shape": []any{5}, "storage": map[string]any{"chunks": []any{2}, "deflate": 2}},
			"z":     map[string]any{"dtype": "reference", "shape": []any{}},
			"empty": map[string]any{"dtype": "reference", "shape": []any{}},
		},
		"attributes": map[string]any{"properties": map[string]any{
			"axes": map[string]any{"shape": []any{}, "dtype": map[string]any{"type": "vlen", "base": "reference"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ref := hdf5.Datatype{Class: "reference", Size: 8}
	in := hdf5.Inputs{
		Links: map[string]hdf5.LinkTarget{"/alias": {Hard: "/z"}},
		Values: map[string]*hdf5.Values{
			"/a": {Type: ref, Shape: []uint64{5}, References: []string{"/z", "/a", "/", "", "/alias"}},
			"/z": {Type: ref, References: []string{"/a"}},
			"/@axes": {Type: hdf5.Datatype{Class: "vlen", Base: &ref, Size: 16}, Sequences: []hdf5.Values{
				{Type: ref, Shape: []uint64{2}, References: []string{"/z", "/a"}},
			}},
		},
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "refs.h5"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = s.Create(f, in); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	r, err := hdf5.Inspect(hdf5.Source{Reader: f, Size: uint64(info.Size()), Limit: 1 << 20}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	check := func(v *hdf5.Values, paths ...string) {
		t.Helper()
		if len(v.References) != len(paths) {
			t.Fatal(v.References)
		}
		for i, p := range paths {
			var want *hdf5.Object
			if p != "" {
				var err error
				want, err = r.Lookup(p)
				if err != nil {
					t.Fatal(err)
				}
			}
			obj, err := r.ResolveReference(v, i)
			if err != nil || obj != want {
				t.Fatalf("reference %d: want %q, got %v (%v)", i, p, v.References, err)
			}
		}
		for _, i := range []int{-1, len(paths)} {
			if _, err := r.ResolveReference(v, i); !errors.Is(err, hdf5.ErrInvalid) {
				t.Fatal(err)
			}
		}
	}
	a, err := r.Read("/a", nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	check(a, "/z", "/a", "/", "", "/alias")
	if !slices.Equal(a.References, []string{"/alias", "/a", "/", "", "/alias"}) {
		t.Fatal(a.References)
	}
	part, err := r.Read("/a", &hdf5.Selection{Start: []uint64{1}, Count: []uint64{2}, Stride: []uint64{2}}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	check(part, "/a", "")
	z, err := r.Read("/alias", nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	check(z, "/a")
	empty, err := r.Read("/empty", nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	check(empty, "")
	axes, err := r.ReadAttribute("/", "axes", 1<<20)
	if err != nil || len(axes.Sequences) != 1 {
		t.Fatal(axes, err)
	}
	check(&axes.Sequences[0], "/alias", "/a")
	t.Run("h5dump", func(t *testing.T) {
		if _, err := exec.LookPath("h5dump"); err != nil {
			t.Skip(err)
		}
		// A whole-file dump recursively follows the intentional dataset cycle.
		out, err := exec.Command("h5dump", "-a", "/axes", f.Name()).CombinedOutput()
		if err != nil || !strings.Contains(string(out), `"/a"`) || !(strings.Contains(string(out), `"/z"`) || strings.Contains(string(out), `"/alias"`)) {
			t.Fatalf("%v\n%s", err, out)
		}
	})
	t.Run("native", func(t *testing.T) { checkNative(t, "check-references.c", f.Name()) })
}

func checkNative(t *testing.T, source, file string) {
	t.Helper()
	if _, err := exec.LookPath("h5cc"); err != nil {
		t.Skip(err)
	}
	src, err := filepath.Abs(filepath.Join("..", "testdata", source))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	probe := filepath.Join(dir, "check")
	args := []string{src, "-o", probe}
	if source == "check-scales.c" {
		// Some h5cc wrappers only link the core library by default.
		args = append(args, "-lhdf5_hl")
	}
	build := exec.Command("h5cc", args...)
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	run := exec.Command(probe, file)
	run.Dir = dir
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	} else if len(out) != 0 {
		t.Logf("%s", out)
	}
}
