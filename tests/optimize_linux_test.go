package hdf5_test

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/tensoli/hdf5"
)

func TestOptimizeToAcrossFilesystems(t *testing.T) {
	dir := t.TempDir()
	var sourceFS, destFS syscall.Stat_t
	if err := syscall.Stat(dir, &sourceFS); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Stat("/dev/shm", &destFS); err != nil || sourceFS.Dev == destFS.Dev {
		t.Skip("no separate /dev/shm filesystem")
	}
	out, err := os.MkdirTemp("/dev/shm", "hdf5-archive-")
	if err != nil {
		t.Skip(err)
	}
	defer os.RemoveAll(out)
	before, err := os.ReadFile("../testdata/tis-profile.hd5")
	if err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(dir, "run.h5"), filepath.Join(out, "archive.h5")
	if err = os.WriteFile(src, before, 0600); err != nil {
		t.Fatal(err)
	}
	if err = hdf5.OptimizeTo(src, dst); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(src)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("source changed", err)
	}
	archive, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	r, err := hdf5.Inspect(hdf5.Source{Reader: bytes.NewReader(archive), Size: uint64(len(archive)), Limit: 1 << 20}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := r.Read("/ms/raw", nil, 1<<20)
	if err != nil || len(raw.Variable) != 3 {
		t.Fatal("archived raw events", err)
	}
}
