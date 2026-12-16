package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"

	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
	"github.com/tensoli/hdf5/internal/schema"
)

func load(name string, dst any) error {
	f := os.Stdin
	if name != "-" {
		var err error
		f, err = os.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
	}
	limited := &io.LimitedReader{R: f, N: inspect.Budget + 1}
	d := yaml.NewDecoder(limited)
	d.KnownFields(true)
	if err := d.Decode(dst); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) || limited.N == 0 {
		return fmt.Errorf("%s: expected a single YAML document up to 64 MiB", name)
	}
	return nil
}
func loadSchema(name string) (*schema.Schema, error) {
	var doc object
	if err := load(name, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, fmt.Errorf("%s: expected schema mapping", name)
	}
	return schema.Compile(doc)
}
func (a *app) verdict(err error) error {
	if err == nil {
		return a.emit(object{"valid": true})
	}
	var fileError *os.PathError
	if errors.As(err, &fileError) {
		return err
	}
	if e := a.emit(object{"valid": false, "errors": []string{err.Error()}}); e != nil {
		return e
	}
	return mismatch
}
func (a *app) extract(name string, opts inspect.ExtractOptions) error {
	f, err := a.open(name)
	if err != nil {
		return err
	}
	defer a.release(f)
	doc, err := f.ExtractSchema(opts)
	if err != nil {
		return err
	}
	s, err := schema.Compile(doc)
	if err != nil {
		return err
	}
	if err = s.Validate(f.Source); err != nil {
		return fmt.Errorf("extracted schema: %w", err)
	}
	return a.emit(doc)
}
func (a *app) validate(args []string) error {
	s, err := loadSchema(args[1])
	if err != nil {
		return err
	}
	if a.current != nil {
		return a.verdict(s.Validate(a.current.Source))
	}
	f, err := os.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return a.verdict(s.Validate(format.Source{Reader: f, Size: uint64(st.Size()), Limit: inspect.Budget}))
}
