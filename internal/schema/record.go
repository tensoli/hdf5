package schema

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

// Recording holds the metadata projection of the accepted batches.
// Callers serialize Append, Flush, Finish and reads from the same file.
type Recording struct {
	writer *format.Recording
	schema *Schema
	file   *os.File
	root   *object
	plan   *format.Node
	groups map[*object]*Schema
}

func (s *Schema) Begin(file *os.File, in Inputs) (*Recording, error) {
	if len(in.Links) != 0 {
		return nil, fmt.Errorf("links require Create: %w", format.ErrUnsupported)
	}
	if s.schema == nil {
		return nil, fmt.Errorf("recording requires a schema")
	}
	plan, err := s.recordingPlan(in, "")
	if err != nil {
		return nil, err
	}
	w, err := format.Begin(file, plan)
	if err != nil {
		return nil, err
	}
	rec := &Recording{writer: w, file: file, schema: s, plan: plan, groups: make(map[*object]*Schema)}
	src, err := rec.source()
	if err != nil {
		return nil, err
	}
	rec.root, err = inspect(src, s.hasScales)
	if err != nil {
		return nil, err
	}
	rec.root.project()
	if err = s.validateObject(rec.root); err != nil {
		return nil, err
	}
	rec.root.checkScales = plannedScales(plan, "")
	return rec, nil
}

func (s *Schema) recordingPlan(in Inputs, prefix string) (*format.Node, error) {
	return s.plan(planner{Inputs: in, root: s.document, prefix: prefix, recording: true})
}

func (r *Recording) source() (format.Source, error) {
	info, err := r.file.Stat()
	if err != nil {
		return format.Source{}, err
	}
	return format.Source{Reader: r.file, Size: uint64(info.Size()), Limit: 64 << 20}, nil
}

func (r *Recording) Append(batch map[string]*format.Values) error {
	// Check future extents against every sibling and dimension rule using
	// the original schema engine. Restore them if any preflight fails.
	previous := make(map[*object]uint64)
	accepted := false
	defer func() {
		if !accepted {
			for o, n := range previous {
				o.shape[0] = n
			}
		}
	}()
	for path, v := range batch {
		if !strings.HasPrefix(path, "/") {
			return fmt.Errorf("%s: expected absolute stream path", path)
		}
		o := r.root
		for name := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
			o = o.children[name]
			if o == nil {
				return fmt.Errorf("%s: unknown stream", path)
			}
		}
		if o.kind != "dataset" || len(o.shape) == 0 || v == nil || len(v.Shape) == 0 || v.Shape[0] > math.MaxUint64-o.shape[0] {
			return fmt.Errorf("%s: invalid row extent", path)
		}
		previous[o] = o.shape[0]
		o.shape[0] += v.Shape[0]
	}
	if err := r.validate(); err != nil {
		return err
	}
	if err := r.writer.Append(batch); err != nil {
		return err
	}
	accepted = true
	return nil
}

func (r *Recording) Flush() error { return r.writer.Flush() }

func (r *Recording) Finish() error {
	if err := r.writer.Finish(); err != nil {
		return err
	}
	src, err := r.source()
	if err != nil {
		return err
	}
	return r.schema.Validate(src)
}
