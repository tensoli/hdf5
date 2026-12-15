package hdf5_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestSparseSelection(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"required":["tiled","flat","single"],"properties":{
		"tiled":{"dtype":"int32","shape":[30000,4000],"storage":{"chunks":[100,4000],"fill":-42,"deflate":3}},
		"flat":{"dtype":"int32","shape":[30000,4000],"storage":{"fill":-42}},
		"single":{"dtype":"int32","shape":[3,4],"storage":{"chunks":[3,4],"fill":-42,"deflate":3}}
	}}`), &doc); err != nil {
		t.Fatal(err)
	}
	file, src := createdSource(t, doc, hdf5.Inputs{})
	if src.Size > 16384 {
		t.Fatal("unexpected payload allocation", src.Size)
	}
	r, err := hdf5.Inspect(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/tiled", "/flat", "/single"} {
		o, err := r.Lookup(p)
		if err != nil || o.Dataset.Address != hdf5.Undefined {
			t.Fatal(p, o, err)
		}
		start := []uint64{29899, 3997}
		if p == "/single" {
			start = []uint64{1, 1}
		}
		sel := &hdf5.Selection{Start: start, Count: []uint64{2, 2}, Stride: []uint64{1, 2}}
		if _, err := r.Read(p, sel, 15); !errors.Is(err, hdf5.ErrLimit) {
			t.Fatal(p, err)
		}
		v, err := r.Read(p, sel, 16)
		if err != nil {
			t.Fatal(p, err)
		}
		got, err := hdf5.Numbers[int32](v)
		if err != nil || !slices.Equal(got, []int32{-42, -42, -42, -42}) {
			t.Fatal(p, got, err)
		}
		t.Run(p[1:], func(t *testing.T) {
			if _, err := exec.LookPath("h5dump"); err != nil {
				t.Skip(err)
			}
			out, err := exec.Command("h5dump", "-p", "-d", p, "-s", "0,0", "-c", "1,2", file).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "SIZE 0") || !strings.Contains(string(out), "-42, -42") {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

func TestSparseModels(t *testing.T) {
	if _, err := exec.LookPath("ncdump"); err != nil {
		t.Skip(err)
	}
	for _, model := range []string{"netCDF-4", "netCDF-4 classic model"} {
		t.Run(model, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal([]byte(`{"required":["x","a","b"],"properties":{
				"x":{"dtype":"int32","shape":[5],"scale":"x"},
				"a":{"dtype":"int32","shape":[5],"axes":[{"scales":["/x"]}],"storage":{"chunks":[2],"fill":-42}},
				"b":{"dtype":"float32","shape":[5],"axes":[{"scales":["/x"]}],"storage":{"fill":-1}}
			}}`), &doc); err != nil {
				t.Fatal(err)
			}
			if model == "netCDF-4 classic model" {
				doc["attributes"] = map[string]any{"required": []any{"_nc3_strict"}, "properties": map[string]any{"_nc3_strict": map[string]any{"dtype": "int32", "shape": []any{}, "default": 1}}}
			}
			file, _ := createdSource(t, doc, hdf5.Inputs{LinkOrder: map[string][]string{"/": {"x", "a", "b"}}})
			out, err := exec.Command("ncdump", "-k", file).CombinedOutput()
			if err != nil || strings.TrimSpace(string(out)) != model {
				t.Fatal(string(out), err)
			}
			out, err = exec.Command("ncdump", file).CombinedOutput()
			s := strings.Join(strings.Fields(string(out)), " ")
			if err != nil || !strings.Contains(s, "int x(x) ; int a(x) ; float b(x) ;") || !strings.Contains(s, "x = 0, 0, 0, 0, 0 ; a = -42, -42, -42, -42, -42 ; b = -1, -1, -1, -1, -1 ;") {
				t.Fatal(s, err)
			}
		})
	}
}

func TestNativeSparse(t *testing.T) {
	file := filepath.Join(t.TempDir(), "partial.h5")
	checkNative(t, "make-sparse.c", file)
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	r, err := hdf5.Inspect(hdf5.Source{Reader: f, Size: uint64(info.Size()), Limit: 1 << 20}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v, err := r.Read("/data", nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	got, err := hdf5.Numbers[int32](v)
	if err != nil || !slices.Equal(got, []int32{-7, -7, 11, 12, -7, -7, 23, 24, -7}) {
		t.Fatal(got, err)
	}
}
