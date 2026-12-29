package hdf5

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/tensoli/hdf5/internal/format"
)

func archiveInput(t *testing.T) (string, []byte) {
	t.Helper()
	b, err := os.ReadFile("testdata/tis-profile.hd5")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "run.h5")
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path, b
}

type fullDisk struct{ io.WriterAt }

func (d fullDisk) WriteAt(p []byte, off int64) (int, error) {
	if off >= 128 {
		return 0, syscall.ENOSPC
	}
	return d.WriterAt.WriteAt(p, off)
}

func TestArchiveFailures(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	for _, step := range []string{"write", "verify", "sync", "rename", "directory"} {
		t.Run(step, func(t *testing.T) {
			path, before := archiveInput(t)
			ops := fileOps()
			fail := errors.New(step)
			switch step {
			case "write":
				fail = syscall.ENOSPC
				ops.write = func(a *format.Archive, dst io.WriterAt) error { return a.Write(fullDisk{dst}) }
			case "verify":
				fail = ErrInvalid
				ops.write = func(a *format.Archive, dst io.WriterAt) error {
					if err := a.Write(dst); err != nil {
						return err
					}
					f := dst.(*os.File)
					info, err := f.Stat()
					if err != nil {
						return err
					}
					m, err := format.Inspect(Source{Reader: f, Size: uint64(info.Size()), Limit: 1 << 20}, 1<<20)
					if err != nil {
						return err
					}
					for _, o := range m.Objects {
						if d := o.Dataset; d != nil && d.Layout == "contiguous" && d.Address != Undefined && d.Size > 0 && !format.HasHeap(d.Type) {
							var x [1]byte
							if _, err = f.ReadAt(x[:], int64(d.Address)); err != nil {
								return err
							}
							x[0] ^= 1
							_, err = f.WriteAt(x[:], int64(d.Address))
							return err
						}
					}
					return errors.New("fixture has no suitable dataset")
				}
			case "sync", "directory":
				ops.sync = func(f *os.File) error {
					if (f.Name() == filepath.Dir(path)) == (step == "directory") {
						return fail
					}
					return f.Sync()
				}
			case "rename":
				ops.rename = func(string, string) error { return fail }
			}
			err := ops.optimize(path, path, true)
			if !errors.Is(err, fail) || errors.Is(err, ErrDurability) != (step == "directory") {
				t.Fatal(err)
			}
			after, err := os.ReadFile(path)
			if err != nil || bytes.Equal(before, after) == (step == "directory") {
				t.Fatal("unexpected publication state", err)
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil || len(entries) != 1 {
				t.Fatal(entries, err)
			}
		})
	}
}

func TestArchiveInterruption(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	if len(os.Args) >= 3 && os.Args[len(os.Args)-3] == "--archive-interruption" {
		path, stage := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
		ops := fileOps()
		ops.rename = func(src, dst string) error {
			if stage == "after" {
				if err := os.Rename(src, dst); err != nil {
					return err
				}
			}
			os.Exit(42)
			return nil
		}
		t.Fatal(ops.optimize(path, path, true))
	}
	for _, stage := range []string{"before", "after"} {
		path, before := archiveInput(t)
		cmd := exec.Command(os.Args[0], "-test.run=^TestArchiveInterruption$", "--", "--archive-interruption", path, stage)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 42 {
			t.Fatalf("%s: %v %s", stage, err, out)
		}
		b, err := os.ReadFile(path)
		if err != nil || bytes.Equal(b, before) != (stage == "before") {
			t.Fatal(stage, err)
		}
		a, err := format.PlanArchive(Source{Reader: bytes.NewReader(before), Size: uint64(len(before))})
		if err != nil {
			t.Fatal(err)
		}
		if stage == "after" {
			if err = a.Verify(Source{Reader: bytes.NewReader(b), Size: uint64(len(b))}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestArchiveDestinationRace(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	path, before := archiveInput(t)
	dir := t.TempDir()
	dest := filepath.Join(dir, "archive.h5")
	ops := fileOps()
	ops.sync = func(f *os.File) error {
		if filepath.Dir(f.Name()) != dir {
			t.Fatalf("unexpected staging directory: %s", f.Name())
		}
		if err := os.WriteFile(dest, []byte("other writer"), 0600); err != nil {
			return err
		}
		return f.Sync()
	}
	if err := ops.optimize(path, dest, false); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	for p, want := range map[string][]byte{dest: []byte("other writer"), path: before} {
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal(p, err)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}
