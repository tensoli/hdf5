package schema

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

func (r *Recording) validate() error {
	if err := r.schema.validateObject(r.root); err != nil {
		return err
	}
	for group, spec := range r.groups {
		if err := spec.validateObject(group); err != nil {
			return err
		}
	}
	return nil
}

func names(path string) ([]string, error) {
	if path == "/" {
		return nil, nil
	}
	if len(path) > 65536 || !strings.HasPrefix(path, "/") || strings.Count(path, "/") > 128 {
		return nil, format.ErrInvalid
	}
	parts := strings.Split(path[1:], "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsRune(part, 0) {
			return nil, format.ErrInvalid
		}
	}
	return parts, nil
}

// Project a new node without rereading or rewriting the rest of the recording.
func plannedValue(kind string, v *format.Values, null bool) (*object, error) {
	if v == nil || v.Type.Size == 0 {
		return nil, format.ErrInvalid
	}
	if err := format.CheckType(v.Type); err != nil {
		return nil, err
	}
	if format.HasReferences(v.Type) {
		return nil, fmt.Errorf("references require Create: %w", format.ErrUnsupported)
	}
	shape := append([]uint64{}, v.Shape...)
	o := valueObject(kind, v.Type, format.Dataspace{Shape: shape, Null: null})
	if null {
		return o, nil
	}
	if err := format.CheckValues(v, 64<<20); err != nil {
		return nil, err
	}
	var err error
	if o.scalar() {
		switch {
		case v.Type.Class != "string":
			o.value, err = scalar(v.Type, v.Raw)
		case v.Type.Variable:
			o.value = string(v.Variable[0])
		default:
			var text []string
			text, err = v.Strings()
			if err == nil {
				o.value = text[0]
			}
		}
	}
	return o, err
}

func plannedObject(n *format.Node, depth int) (*object, error) {
	if depth > 128 {
		return nil, format.ErrLimit
	}
	o := &object{kind: "group", value: map[string]any{}}
	if n.Data != nil {
		var err error
		if n.FillOnly || n.Rows != nil {
			if err = format.CheckType(n.Data.Type); err == nil {
				o = valueObject("dataset", n.Data.Type, format.Dataspace{Shape: slices.Clone(n.Data.Shape)})
			}
		} else {
			o, err = plannedValue("dataset", n.Data, n.Null)
		}
		if err != nil {
			return nil, err
		}
	} else {
		for key, child := range n.Children {
			v, err := plannedObject(child, depth+1)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			o.value.(map[string]any)[key] = v
		}
	}
	o.attrs = make(map[string]*object)
	for key, v := range n.Attrs {
		if n.ScaleAttribute(key) && format.HasReferences(v.Type) {
			o.attrs[key] = valueObject("attribute", v.Type, format.Dataspace{Shape: v.Shape})
			continue
		}
		attr, err := plannedValue("attribute", v, false)
		if err != nil {
			return nil, fmt.Errorf("@%s: %w", key, err)
		}
		o.attrs[key] = attr
	}
	return o, nil
}

func (r *Recording) Define(path string, spec *Schema, in Inputs) error {
	parts, err := names(path)
	if err != nil || len(parts) == 0 || spec == nil || spec.schema == nil || len(in.Rows) > 0 || len(in.Links) > 0 {
		return fmt.Errorf("%s: invalid group definition", path)
	}
	parent, node := r.root, r.plan
	i := 0
	for i < len(parts) && parent.children[parts[i]] != nil {
		node = node.Children[parts[i]]
		parent = parent.children[parts[i]]
		i++
	}
	if i == len(parts) || parent.kind != "group" {
		return fmt.Errorf("%s: already defined or not a group", path)
	}
	plan, err := spec.plan(planner{Inputs: in, root: spec.document, prefix: path})
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	check := plannedScales(plan, path)
	for j := len(parts) - 1; j > i; j-- {
		plan = &format.Node{Children: map[string]*format.Node{parts[j]: plan}}
	}
	child, err := plannedObject(plan, i+1)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	child.project()
	group := child
	for _, name := range parts[i+1:] {
		group = group.children[name]
	}
	group.checkScales = check
	key := parts[i]
	parent.children[key] = child
	parent.value.(map[string]any)[key] = child.value
	r.groups[group] = spec
	node.Children[key] = plan
	err = r.validate()
	delete(node.Children, key)
	if err == nil {
		err = r.writer.Attach(node, key, "/"+strings.Join(parts[:i+1], "/"), plan)
	}
	if err != nil {
		delete(parent.children, key)
		delete(parent.value.(map[string]any), key)
		delete(r.groups, group)
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func cloneValues(v format.Values) format.Values {
	v.Shape = slices.Clone(v.Shape)
	v.Raw = slices.Clone(v.Raw)
	v.Variable = slices.Clone(v.Variable)
	for i, b := range v.Variable {
		v.Variable[i] = slices.Clone(b)
	}
	v.Sequences = slices.Clone(v.Sequences)
	for i, seq := range v.Sequences {
		v.Sequences[i] = cloneValues(seq)
	}
	return v
}

func (r *Recording) SetAttributes(path string, attrs map[string]*format.Values) error {
	parts, err := names(path)
	if err != nil {
		return err
	}
	o, node := r.root, r.plan
	for _, name := range parts {
		o = o.children[name]
		if o == nil {
			return fmt.Errorf("%s: unknown object", path)
		}
		node = node.Children[name]
	}
	next := make(map[string]*object, len(o.attrs)+len(attrs))
	maps.Copy(next, o.attrs)
	owned := make(map[string]*format.Values, len(attrs))
	for name, v := range attrs {
		a, err := plannedValue("attribute", v, false)
		if err != nil {
			return fmt.Errorf("%s/@%s: %w", strings.TrimSuffix(path, "/"), name, err)
		}
		next[name] = a
		copyValue := cloneValues(*v)
		owned[name] = &copyValue
	}
	old := o.attrs
	o.attrs = next
	if err = r.validate(); err == nil {
		err = r.writer.SetAttributes(node, owned)
	}
	if err != nil {
		o.attrs = old
	}
	return err
}
