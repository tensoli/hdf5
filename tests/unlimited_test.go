package hdf5_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestUnlimitedRecording(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"required":["signal","calibration","empty"],"properties":{
		"signal":{"dtype":"uint8","shape":["T","X",2],"storage":{"chunks":[2,2,1],"unlimited":["X","T"],"deflate":2,"fletcher32":true}},
		"calibration":{"dtype":"uint8","shape":[2,"X"],"storage":{"chunks":[1,2],"unlimited":["X"]}},
		"empty":{"dtype":"uint8","shape":["T","Z"],"storage":{"chunks":[2,3],"unlimited":["T","Z"]}}
	}}`), &doc); err != nil {
		t.Fatal(err)
	}
	s, err := hdf5.Compile(doc)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(t.TempDir(), "unlimited")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	values := func(shape []uint64, raw ...byte) *hdf5.Values {
		return &hdf5.Values{Type: hdf5.Datatype{Class: "uint", Size: 1}, Shape: shape, Raw: raw}
	}
	rec, err := s.Begin(f, hdf5.Inputs{
		Dimensions: map[string]uint64{"T": 0, "X": 3, "Z": 0},
		Values:     map[string]*hdf5.Values{"/calibration": values([]uint64{2, 3}, 1, 2, 3, 4, 5, 6)},
	})
	if err != nil {
		t.Fatal(err)
	}
	var want []byte
	check := func() {
		t.Helper()
		stat, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		r, err := hdf5.Inspect(hdf5.Source{Reader: f, Size: uint64(stat.Size()), Limit: 1 << 20}, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		u := uint64(hdf5.Undefined)
		rows := uint64(len(want) / 6)
		for _, tc := range []struct {
			path, index string
			shape, max  []uint64
			raw         []byte
		}{
			{"/signal", "btree-v2", []uint64{rows, 3, 2}, []uint64{u, u, 2}, want},
			{"/calibration", "extensible-array", []uint64{2, 3}, []uint64{2, u}, []byte{1, 2, 3, 4, 5, 6}},
			{"/empty", "btree-v2", []uint64{rows, 0}, []uint64{u, u}, nil},
		} {
			obj, err := r.Lookup(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			ds := obj.Dataset
			if tc.path == "/signal" && (len(ds.Filters) != 2 || ds.Filters[0].ID != 1 || ds.Filters[1].ID != 3) {
				t.Fatal(ds.Filters)
			}
			if ds.Index != tc.index || !slices.Equal(ds.Space.Max, tc.max) || !slices.Equal(ds.Space.Shape, tc.shape) {
				t.Fatal(tc.path, ds)
			}
			v, err := r.Read(tc.path, nil, 1<<20)
			if err != nil || !bytes.Equal(v.Raw, tc.raw) {
				t.Fatal(tc.path, v, err)
			}
		}
	}
	check()
	for _, batch := range []map[string]*hdf5.Values{
		{"/signal": values([]uint64{1, 3, 2}, 1, 2, 3, 4, 5, 6)},
		{"/signal": values([]uint64{1, 2, 2}, 1, 2, 3, 4), "/empty": values([]uint64{1, 0})},
		{"/calibration": values([]uint64{1, 3}, 1, 2, 3)},
	} {
		if err = rec.Append(batch); err == nil {
			t.Fatal("accepted inconsistent batch")
		}
	}
	for _, raw := range [][]byte{{1, 2, 3, 4, 5, 6}, {7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18}} {
		n := uint64(len(raw) / 6)
		if err = rec.Append(map[string]*hdf5.Values{"/signal": values([]uint64{n, 3, 2}, raw...), "/empty": values([]uint64{n, 0})}); err != nil {
			t.Fatal(err)
		}
		if err = rec.Flush(); err != nil {
			t.Fatal(err)
		}
		want = append(want, raw...)
		check()
	}
	if err = rec.Finish(); err != nil {
		t.Fatal(err)
	}
	t.Run("h5dump", func(t *testing.T) {
		if _, err := exec.LookPath("h5dump"); err != nil {
			t.Skip(err)
		}
		out := filepath.Join(t.TempDir(), "signal")
		header, err := exec.Command("h5dump", "-d", "/signal", "-b", "FILE", "-o", out, f.Name()).CombinedOutput()
		if err != nil || !strings.Contains(string(header), "H5S_UNLIMITED, H5S_UNLIMITED, 2") {
			t.Fatalf("%v: %s", err, header)
		}
		raw, err := os.ReadFile(out)
		if err != nil || !bytes.Equal(raw, want) {
			t.Fatal(raw, err)
		}
	})
}
