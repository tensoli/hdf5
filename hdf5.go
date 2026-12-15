// Package hdf5 reads, validates and creates HDF5 files in pure Go.
// The caller owns the source and destination handles throughout.
package hdf5

import (
	"os"

	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/schema"
)

// Metadata returned by a Reader is shared. Treat it as read-only.
type (
	Source          = format.Source
	Object          = format.Object
	Link            = format.Link
	LinkTarget      = format.LinkTarget
	Attribute       = format.Attribute
	Dataset         = format.Dataset
	Datatype        = format.Datatype
	Dataspace       = format.Dataspace
	Axis            = format.Axis
	DimensionScales = format.DimensionScales
	Field           = format.Field
	Filter          = format.Filter
	Selection       = format.Selection
	Values          = format.Values
	Number          = format.Number
	Error           = format.Error
	Inputs          = schema.Inputs
	RowSource       = format.RowSource
)

// Undefined denotes an unlimited maximum extent or absent file address.
const Undefined = format.Undefined

var (
	ErrInvalid     = format.ErrInvalid
	ErrUnsupported = format.ErrUnsupported
	ErrLimit       = format.ErrLimit
	ErrChecksum    = format.ErrChecksum
)

// Reader binds inspected metadata to its source. Keep the source stable
// during reads and inspect again after flushing a recording.
type Reader struct {
	src  Source
	meta *format.Metadata
}

// Inspect traverses metadata within a cumulative byte budget.
func Inspect(src Source, budget uint64) (*Reader, error) {
	m, err := format.Inspect(src, budget)
	if err != nil {
		return nil, err
	}
	return &Reader{src: src, meta: m}, nil
}

// Lookup resolves local links. External targets are never opened.
func (r *Reader) Lookup(path string) (*Object, error) { return r.meta.Lookup(path) }

// Read returns row-major values. A nil selection reads the entire dataset.
func (r *Reader) Read(path string, sel *Selection, budget uint64) (*Values, error) {
	return r.meta.Read(r.src, path, sel, budget)
}

// ReadAttribute returns a complete attribute, resolving variable-length
// elements within budget. Name is local to the object at path.
func (r *Reader) ReadAttribute(path, name string, budget uint64) (*Values, error) {
	return r.meta.ReadAttribute(r.src, path, name, budget)
}

// ResolveReference returns the indexed object in this snapshot, or (nil, nil)
// for a null reference. Index is relative to the selected values.
func (r *Reader) ResolveReference(v *Values, index int) (*Object, error) {
	return r.meta.ResolveReference(v, index)
}

// DimensionScales reads a dataset's HDF5 scale name, axis labels and
// attachments. It checks reciprocal references without reading array data.
func (r *Reader) DimensionScales(path string, budget uint64) (*DimensionScales, error) {
	return r.meta.DimensionScales(r.src, path, &budget)
}

// Preview returns a descriptor and, for small simple datasets, inline values.
func (r *Reader) Preview(path string, elements, budget uint64) (*Dataset, *Values, error) {
	return r.meta.Preview(r.src, path, elements, budget)
}

// Numbers decodes an exact-width numeric type without implicit conversion.
func Numbers[T Number](v *Values) ([]T, error) { return format.Numbers[T](v) }

// Schema is an offline, reusable HDF5 validation and creation definition.
type Schema struct{ compiled *schema.Schema }

// Compile accepts the parsed mapping under representations.hdf5.
func Compile(doc map[string]any) (*Schema, error) {
	s, err := schema.Compile(doc)
	if err != nil {
		return nil, err
	}
	return &Schema{compiled: s}, nil
}

// Validate checks the file against the schema. An empty schema checks the root.
func (s *Schema) Validate(src Source) error { return s.compiled.Validate(src) }

// Create initializes, syncs and validates an empty staging file.
func (s *Schema) Create(f *os.File, in Inputs) error { return s.compiled.Create(f, in) }

// Begin publishes the initial state to an empty staging file. Serialize
// operations on the returned recording and finish before publication.
func (s *Schema) Begin(f *os.File, in Inputs) (*Recording, error) {
	r, err := s.compiled.Begin(f, in)
	if err != nil {
		return nil, err
	}
	return &Recording{r}, nil
}

// Recording manages one caller-owned file. Serialize calls and reads.
type Recording struct{ rec *schema.Recording }

// Define creates a new group at an absolute path. Input paths start at
// the group's root. Missing parents are created as plain groups.
func (r *Recording) Define(path string, definition *Schema, in Inputs) error {
	if definition == nil {
		return ErrInvalid
	}
	return r.rec.Define(path, definition.compiled, in)
}

// SetAttributes adds or replaces named attributes together.
func (r *Recording) SetAttributes(path string, attrs map[string]*Values) error {
	return r.rec.SetAttributes(path, attrs)
}

// Append checks the complete row batch before accepting it. It grows only
// the leading unlimited axis; all trailing extents must match the dataset.
func (r *Recording) Append(batch map[string]*Values) error { return r.rec.Append(batch) }

// Flush publishes a readable snapshot.
func (r *Recording) Flush() error { return r.rec.Flush() }

// Finish flushes and validates the recording, leaving the file open.
func (r *Recording) Finish() error { return r.rec.Finish() }
