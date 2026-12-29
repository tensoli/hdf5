package hdf5_test

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tensoli/hdf5"
)

func capacitySchema(t *testing.T) *hdf5.Schema {
	t.Helper()
	s, err := hdf5.Compile(map[string]any{
		"dimensions": map[string]any{"N": map[string]any{"maximum": 36001}},
		"required":   []string{"time", "scan", "axis"},
		"properties": map[string]any{
			"time": map[string]any{"dtype": "uint8", "shape": []string{"N"}, "storage": map[string]any{"chunks": []int{256}, "unlimited": []string{"N"}}},
			"scan": map[string]any{"dtype": "uint8", "shape": []string{"N", "M"}, "storage": map[string]any{"chunks": []int{128, 2}, "unlimited": []string{"N"}, "fill": 99}},
			"axis": map[string]any{"dtype": "uint8", "shape": []string{"M"}, "default": 7},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func capacityBatch(start, count int) map[string]*hdf5.Values {
	dt := hdf5.Datatype{Class: "uint", Size: 1}
	times, scans := make([]byte, count), make([]byte, count*3)
	for i := range times {
		times[i] = byte(1 + start + i)
		copy(scans[3*i:], []byte{times[i], byte((start + i) >> 8), 42})
	}
	return map[string]*hdf5.Values{
		"/time": {Type: dt, Shape: []uint64{uint64(count)}, Raw: times},
		"/scan": {Type: dt, Shape: []uint64{uint64(count), 3}, Raw: scans},
	}
}

func checkCapacitySnapshot(t *testing.T, f *os.File, count int) {
	t.Helper()
	stat, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	r, err := hdf5.Inspect(hdf5.Source{Reader: f, Size: uint64(stat.Size()), Limit: 1 << 20}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := capacityBatch(0, count)
	want["/axis"] = &hdf5.Values{Shape: []uint64{3}, Raw: []byte{7, 7, 7}}
	for path, w := range want {
		got, err := r.Read(path, nil, 4<<20)
		if err != nil || !slices.Equal(got.Shape, w.Shape) || !bytes.Equal(got.Raw, w.Raw) {
			t.Fatalf("%s: expected shape %v and matching data: %v", path, w.Shape, err)
		}
	}
	t.Run(fmt.Sprintf("native-%d", count), func(t *testing.T) {
		if _, err := exec.LookPath("h5dump"); err != nil {
			t.Skip(err)
		}
		out, err := exec.Command("h5dump", "-H", "-d", "/scan", f.Name()).CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte(fmt.Sprintf("( %d, 3 ) / ( H5S_UNLIMITED, 3 )", count))) {
			t.Fatalf("%v: %s", err, out)
		}
		if count == 0 {
			return
		}
		for _, path := range []string{"/time", "/scan"} {
			dst := filepath.Join(t.TempDir(), "data.bin")
			if out, err := exec.Command("h5dump", "-d", path, "-b", "FILE", "-o", dst, f.Name()).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			data, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(data, want[path].Raw) {
				t.Fatal(path, err)
			}
		}
	})
}

func TestRecordingCapacity(t *testing.T) {
	s := capacitySchema(t)
	for _, tc := range []struct {
		estimate uint64
		rows     int
	}{
		{0, 4}, {36000, 0}, {36000, 35999}, {36000, 36000}, {36000, 36001}, {math.MaxUint64, 257},
	} {
		t.Run(fmt.Sprintf("%d-%d", tc.estimate, tc.rows), func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "run")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			in := hdf5.Inputs{Dimensions: map[string]uint64{"N": tc.estimate, "M": 3}}
			rec, err := s.Begin(f, in)
			if err != nil {
				t.Fatal(err)
			}
			checkCapacitySnapshot(t, f, 0)
			if tc.rows > 0 {
				if err = rec.Append(capacityBatch(0, 1)); err != nil {
					t.Fatal(err)
				}
				if err = rec.Flush(); err != nil {
					t.Fatal(err)
				}
				checkCapacitySnapshot(t, f, 1)
				if err = rec.Append(capacityBatch(1, tc.rows-1)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.rows == 36001 && rec.Append(capacityBatch(tc.rows, 1)) == nil {
				t.Fatal("accepted more than the schema maximum")
			}
			if err = rec.Finish(); err != nil {
				t.Fatal(err)
			}
			checkCapacitySnapshot(t, f, tc.rows)
			if in.Dimensions["N"] != tc.estimate {
				t.Fatal("changed caller's estimate")
			}
		})
	}
}

func TestInitialRecordingValues(t *testing.T) {
	s := capacitySchema(t)
	in := hdf5.Inputs{Dimensions: map[string]uint64{"N": 2, "M": 3}, Values: capacityBatch(0, 2)}
	f, err := os.CreateTemp(t.TempDir(), "run")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rec, err := s.Begin(f, in)
	if err != nil {
		t.Fatal(err)
	}
	checkCapacitySnapshot(t, f, 2)
	if err = rec.Append(capacityBatch(2, 1)); err != nil {
		t.Fatal(err)
	}
	if err = rec.Finish(); err != nil {
		t.Fatal(err)
	}
	checkCapacitySnapshot(t, f, 3)
	delete(in.Values, "/time")
	bad, err := os.CreateTemp(t.TempDir(), "bad")
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Close()
	if _, err = s.Begin(bad, in); err == nil {
		t.Fatal("accepted inconsistent initial stream lengths")
	}
}
