package hdf5_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestNativeChunkIndexes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "indexes.h5")
	checkNative(t, "make-indexes.c", file)
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	r, err := hdf5.Inspect(hdf5.Source{Reader: f, Size: uint64(info.Size()), Limit: 32 << 10}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fixed", "grow", "tree", "fixed_z", "grow_z", "tree_z"} {
		t.Run(name, func(t *testing.T) {
			check := func(pos uint64, want byte) {
				t.Helper()
				v, err := r.Read("/"+name, &hdf5.Selection{Start: []uint64{pos, 0}, Count: []uint64{1, 1}}, 32<<10)
				if err != nil || len(v.Raw) != 1 || v.Raw[0] != want {
					t.Fatalf("position %d: %v, %v; want %d", pos, v, err, want)
				}
			}
			for i, pos := range []uint64{0, 3, 4, 19, 20, 243, 244, 1023, 1024, 4096, 65500, 70000, 1050000} {
				check(pos, byte(i+1))
			}
			for _, pos := range []uint64{2, 18, 21, 242, 245, 1022, 1025, 2048, 69000, 1049000} {
				check(pos, 0)
			}
		})
	}
}
