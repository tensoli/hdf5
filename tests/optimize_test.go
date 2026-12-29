package hdf5_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestOptimizeRecording(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var doc map[string]any
	must(json.Unmarshal([]byte(`{"dimensions":{"N":{}},"required":["time","signal","events","empty"],"properties":{
		"time":{"dtype":"uint8","shape":["N"],"scale":"clock","storage":{"chunks":[4],"unlimited":["N"]}},
		"signal":{"dtype":"uint8","shape":["N",2],"axes":[{"label":"time","scales":["/time"]},{"label":"channel"}],"storage":{"chunks":[4,2],"unlimited":["N"]}},
		"events":{"dtype":{"type":"vlen","base":"uint8"},"shape":["N"],"storage":{"chunks":[4],"unlimited":["N"]}},
		"empty":{"dtype":"uint8","shape":["M"],"storage":{"chunks":[4],"unlimited":["M"]}}
	}}`), &doc))
	s, err := hdf5.Compile(doc)
	must(err)
	path := filepath.Join(t.TempDir(), "run.h5")
	f, err := os.Create(path)
	must(err)
	rec, err := s.Begin(f, hdf5.Inputs{Dimensions: map[string]uint64{"N": 0, "M": 0}})
	must(err)
	dt := hdf5.Datatype{Class: "uint", Size: 1}
	for i := byte(1); i <= 9; i++ {
		must(rec.Append(map[string]*hdf5.Values{
			"/time":   {Type: dt, Shape: []uint64{1}, Raw: []byte{i}},
			"/signal": {Type: dt, Shape: []uint64{1, 2}, Raw: []byte{i, i + 1}},
			"/events": {Type: hdf5.Datatype{Class: "vlen", Base: &dt, Size: 16}, Shape: []uint64{1}, Variable: [][]byte{bytes.Repeat([]byte{i}, int(i))}},
		}))
		must(rec.Flush())
	}
	must(rec.Finish())
	must(f.Close())
	before, err := os.ReadFile(path)
	must(err)
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		if err = hdf5.Optimize(path); !errors.Is(err, hdf5.ErrUnsupported) {
			t.Fatal(err)
		}
		if err = hdf5.OptimizeTo(path, path+".out"); !errors.Is(err, hdf5.ErrUnsupported) {
			t.Fatal(err)
		}
		return
	}
	must(os.Chmod(path, 0640))
	dst := filepath.Join(t.TempDir(), "archive.h5")
	must(hdf5.OptimizeTo(path, dst))
	original, err := os.ReadFile(path)
	must(err)
	if !bytes.Equal(before, original) {
		t.Fatal("source changed")
	}
	for _, p := range []string{path, dst} {
		if err := hdf5.OptimizeTo(path, p); !errors.Is(err, os.ErrExist) {
			t.Fatal(p, err)
		}
	}
	must(hdf5.Optimize(path))
	info, err := os.Stat(path)
	must(err)
	if info.Size() >= int64(len(before)) || info.Mode().Perm() != 0640 {
		t.Fatal(info)
	}
	b, err := os.ReadFile(path)
	must(err)
	separate, err := os.ReadFile(dst)
	must(err)
	if !bytes.Equal(b, separate) {
		t.Fatal("archive output differs")
	}
	copyPath := filepath.Join(t.TempDir(), "copy.h5")
	must(hdf5.OptimizeTo(path, copyPath))
	copied, err := os.ReadFile(copyPath)
	must(err)
	copyInfo, err := os.Stat(copyPath)
	must(err)
	if !bytes.Equal(copied, b) || os.SameFile(info, copyInfo) {
		t.Fatal("expected independent copy of eligible archive")
	}
	src := hdf5.Source{Reader: bytes.NewReader(b), Size: uint64(len(b)), Limit: 1 << 20}
	must(s.Validate(src))
	r, err := hdf5.Inspect(src, 1<<20)
	must(err)
	empty, err := r.Lookup("/empty")
	must(err)
	if empty.Dataset.Space.Shape[0] != 0 || empty.Dataset.Space.Max[0] != 0 {
		t.Fatal(empty.Dataset)
	}
	for _, p := range []string{"/signal", "/events", "/time"} {
		o, err := r.Lookup(p)
		must(err)
		if o.Dataset.Space.Max[0] != 9 || o.Dataset.Layout != "contiguous" {
			t.Fatal(p, o.Dataset)
		}
	}
	d, err := r.DimensionScales("/signal", 1<<20)
	must(err)
	if !slices.Equal(d.Axes[0].Scales, []string{"/time"}) || d.Axes[1].Label != "channel" {
		t.Fatal(d)
	}
	v, err := r.Read("/events", nil, 1<<20)
	must(err)
	for i, b := range v.Variable {
		if !bytes.Equal(b, bytes.Repeat([]byte{byte(i + 1)}, i+1)) {
			t.Fatal(i, b)
		}
	}
	must(hdf5.Optimize(path))
	again, err := os.Stat(path)
	must(err)
	if !os.SameFile(info, again) {
		t.Fatal("replaced an equivalent archive")
	}
	t.Run("native", func(t *testing.T) {
		if _, err := exec.LookPath("h5diff"); err != nil {
			t.Skip(err)
		}
		old := filepath.Join(t.TempDir(), "original.h5")
		if err := os.WriteFile(old, before, 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("h5diff", "-q", old, path).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	})
}
