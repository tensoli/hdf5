package hdf5

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/tensoli/hdf5/internal/format"
)

var ErrDurability = errors.New("verified archive visible but directory sync failed")

type archiveOps struct {
	write  func(*format.Archive, io.WriterAt) error
	sync   func(*os.File) error
	rename func(string, string) error
}

func fileOps() archiveOps {
	return archiveOps{(*format.Archive).Write, (*os.File).Sync, os.Rename}
}

func Optimize(path string) error {
	return fileOps().optimize(path, path, true)
}

func OptimizeTo(source, destination string) error {
	return fileOps().optimize(source, destination, false)
}

func (ops archiveOps) optimize(path, destination string, replace bool) error {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return fmt.Errorf("atomic archive publication on %s: %w", runtime.GOOS, ErrUnsupported)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: expected regular file: %w", path, ErrInvalid)
	}
	if !replace {
		if destination == "" {
			return fmt.Errorf("empty destination: %w", ErrInvalid)
		}
		if _, err := os.Lstat(destination); err == nil {
			return &os.PathError{Op: "create", Path: destination, Err: os.ErrExist}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	dir, err := os.Open(filepath.Dir(destination))
	if err != nil {
		return err
	}
	defer dir.Close()
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	a, err := format.PlanArchive(Source{Reader: in, Size: uint64(info.Size())})
	if err != nil {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	name, size, err := ops.stage(dir.Name(), info.Mode().Perm(), a, func(f *os.File) error { return ops.write(a, f) })
	if err != nil {
		return fmt.Errorf("rebuild %s: %w", path, err)
	}
	defer func() {
		if name != "" {
			os.Remove(name)
		}
	}()
	retain := size >= info.Size() && a.CanRetain()
	if retain && !replace {
		if err = os.Remove(name); err != nil {
			return err
		}
		name, _, err = ops.stage(dir.Name(), info.Mode().Perm(), a, func(f *os.File) error {
			_, err := io.CopyN(f, in, info.Size())
			return err
		})
		if err != nil {
			return fmt.Errorf("copy %s: %w", path, err)
		}
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
		return fmt.Errorf("%s changed during optimization: %w", path, ErrInvalid)
	}
	var cleanup error
	if replace {
		if retain {
			return nil
		}
		if err = ops.rename(name, destination); err != nil {
			return fmt.Errorf("publish archive: %w", err)
		}
		name = ""
	} else {
		if err = os.Link(name, destination); err != nil {
			return fmt.Errorf("publish archive: %w", err)
		}
		if err = os.Remove(name); err != nil {
			cleanup = fmt.Errorf("archive published but temporary link removal failed: %w", err)
		} else {
			name = ""
		}
	}
	if err = ops.sync(dir); err != nil {
		return errors.Join(cleanup, fmt.Errorf("%w: %w", ErrDurability, err))
	}
	return cleanup
}

func (ops archiveOps) stage(dir string, mode os.FileMode, a *format.Archive, write func(*os.File) error) (string, int64, error) {
	tmp, err := os.CreateTemp(dir, ".hdf5-*")
	if err != nil {
		return "", 0, err
	}
	name := tmp.Name()
	if err = write(tmp); err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = ops.sync(tmp)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(name)
		return "", 0, err
	}
	size, err := verifyArchive(a, name)
	if err != nil {
		os.Remove(name)
		return "", 0, fmt.Errorf("verify archive: %w", err)
	}
	return name, size, nil
}

func verifyArchive(a *format.Archive, name string) (int64, error) {
	f, err := os.Open(name)
	if err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err == nil {
		err = a.Verify(Source{Reader: f, Size: uint64(info.Size())})
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
