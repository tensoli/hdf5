// Package inspect implements read-only operations on a single HDF5 snapshot.
package inspect

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

const Budget = 64 << 20

type Map = map[string]any
type File struct {
	*os.File
	*format.Metadata
	Source format.Source
}

func Open(name string) (*File, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	src := format.Source{Reader: f, Size: uint64(st.Size()), Limit: Budget}
	m, err := format.Inspect(src, Budget)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &File{f, m, src}, nil
}

func Keys[T any](m map[string]T) []string { return slices.Sorted(maps.Keys(m)) }
func Join(p, name string) string          { return strings.TrimSuffix(p, "/") + "/" + name }
func Label(t format.Datatype) string {
	switch t.Class {
	case "int", "uint", "float":
		return fmt.Sprintf("%s%d", t.Class, t.Size*8)
	case "vlen", "array":
		if t.Base != nil {
			return t.Class + "<" + Label(*t.Base) + ">"
		}
	}
	return t.Class
}
func Shape(s format.Dataspace) string {
	if s.Null {
		return "[null]"
	}
	return strings.ReplaceAll(fmt.Sprint(s.Shape), " ", ", ")
}

// Walk emits each hard-linked object once. Aliases and symbolic links are leaves.
func (f *File) Walk(root string, depth int, visit func(string, *format.Object, string, int) error) error {
	seen := map[*format.Object]string{}
	var walk func(string, int) error
	walk = func(p string, d int) error {
		if d > 128 {
			return format.ErrLimit
		}
		o, err := f.Lookup(p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if first, ok := seen[o]; ok {
			return visit(p, nil, "=> "+first, d)
		}
		seen[o] = p
		if err := visit(p, o, "", d); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if d == depth {
			return nil
		}
		for _, name := range Keys(o.Links) {
			l := o.Links[name]
			next := Join(p, name)
			if l.External != "" || l.Soft != "" {
				target := l.Soft
				if l.External != "" {
					target = l.External + ":" + target
				} else if _, err := f.Lookup(next); err != nil {
					target += " [dangling]"
				}
				if err := visit(next, nil, "-> "+target, d+1); err != nil {
					return err
				}
			} else if err := walk(next, d+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, 0)
}
