package cli

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
)

type object = inspect.Map
type line struct {
	name, value string
	children    []*line
}

func (l *line) add(name, value string) *line {
	c := &line{name: name, value: value}
	l.children = append(l.children, c)
	return c
}
func (l *line) fields(t format.Datatype) {
	for _, f := range t.Fields {
		l.add("."+f.Name, inspect.Label(f.Type)).fields(f.Type)
	}
}
func (a *app) render(root *line) error {
	var rows [][2]string
	width := 0
	var walk func(*line, string, string)
	walk = func(l *line, prefix, branch string) {
		name := prefix + branch + l.name
		rows = append(rows, [2]string{name, l.value})
		width = max(width, utf8.RuneCountInString(name))
		if branch == "├── " {
			prefix += "│   "
		} else if branch != "" {
			prefix += "    "
		}
		for i, c := range l.children {
			b := "├── "
			if i == len(l.children)-1 {
				b = "└── "
			}
			walk(c, prefix, b)
		}
	}
	walk(root, "", "")
	for _, r := range rows {
		text := r[0]
		if r[1] != "" {
			v := r[1]
			if a.color {
				v = "\033[38;5;147m" + v + "\033[0m"
			}
			text += strings.Repeat(" ", width-utf8.RuneCountInString(text)+2) + v
		}
		if _, err := fmt.Fprintln(a.out, text); err != nil {
			return err
		}
	}
	return nil
}
func (a *app) dumpKey(name string, attr bool) string {
	prefix := "_"
	if a.json {
		prefix = "@"
	}
	n := len(name) - len(strings.TrimLeft(name, prefix))
	if attr {
		n++
	}
	return strings.Repeat(prefix, n) + name
}
func (a *app) view(f *inspect.File, kind, root string) error {
	if a.depth < -1 {
		return fmt.Errorf("invalid depth")
	}
	root = path.Clean(root)
	if kind == "info" && strings.HasPrefix(path.Base(root), "@") {
		o, err := f.Lookup(path.Dir(root))
		if err != nil {
			return err
		}
		v, ok := o.Attributes[strings.TrimPrefix(path.Base(root), "@")]
		if !ok {
			return fmt.Errorf("%s: attribute not found", root)
		}
		x, err := f.PreviewValue(root, v.Type, v.Space, a.limit)
		if err != nil {
			return err
		}
		return a.emit(object{"path": root, "kind": "attribute", "dtype": inspect.Type(v.Type), "shape": inspect.Space(v.Space), "value": x})
	}
	depth := a.depth
	if kind == "info" && !a.recursive && root != "/" {
		depth = 0
	}
	summary := object{"file": f.Name(), "size": f.Source.Size, "superblock": f.Version}
	counts := map[string]int{"group": 0, "dataset": 0, "datatype": 0}
	links := map[string]int{"hard": 0, "soft": 0, "external": 0}
	attrCount := 0
	all := object{}
	scales := make(inspect.ScaleSummaries)
	parents := map[string]object{}
	lines := map[string]*line{}
	var result any
	err := f.Walk(root, depth, func(p string, o *format.Object, link string, d int) error {
		name := path.Base(p)
		if d == 0 {
			name = p
		}
		if kind == "info" {
			if o == nil {
				all[p] = object{"link": link}
				return nil
			}
			m := inspect.Describe(o)
			m["path"] = p
			counts[m["kind"].(string)]++
			attrCount += len(o.Attributes)
			for _, l := range o.Links {
				switch {
				case l.External != "":
					links["external"]++
				case l.Soft != "":
					links["soft"]++
				default:
					links["hard"]++
				}
			}
			if a.recursive || d == 0 {
				if o.Dataset != nil {
					axes, err := scales.Axes(f, p, o.Dataset)
					if err != nil {
						return err
					}
					m["axes"] = axes
				}
				attrs := object{}
				for k, v := range o.Attributes {
					x, err := f.PreviewValue(inspect.Join(p, "@"+k), v.Type, v.Space, a.limit)
					if err != nil {
						return err
					}
					attrs["@"+k] = object{"dtype": inspect.Type(v.Type), "shape": inspect.Space(v.Space), "value": x}
				}
				if len(attrs) > 0 {
					m["attributes"] = attrs
				}
				all[p] = m
			}
			return nil
		}
		if kind == "tree" {
			l := &line{name: name, value: link}
			lines[p] = l
			if d > 0 {
				par := lines[path.Dir(p)]
				par.children = append(par.children, l)
			}
			if o == nil {
				return nil
			}
			if o.Links != nil {
				if name != "/" {
					l.name += "/"
				}
				if d == depth && len(o.Links) > 0 {
					l.name += " …"
				}
			}
			if a.attrs {
				for _, k := range inspect.Keys(o.Attributes) {
					v := o.Attributes[k]
					x, err := f.PreviewValue(inspect.Join(p, "@"+k), v.Type, v.Space, a.limit)
					if err != nil {
						return err
					}
					b, err := json.Marshal(x)
					if err != nil {
						return err
					}
					l.add("@"+k, string(b))
				}
			}
			if t := o.Datatype; t != nil {
				l.value = "datatype " + inspect.Label(*t)
				if a.fields {
					l.fields(*t)
				}
			}
			if ds := o.Dataset; ds != nil {
				l.value = inspect.Label(ds.Type) + inspect.Shape(ds.Space)
				if a.fields {
					l.fields(ds.Type)
				}
				if a.storage {
					st := inspect.Storage(ds)
					l.value += "  " + ds.Layout
					delete(st, "layout")
					for _, k := range inspect.Keys(st) {
						l.value += fmt.Sprintf(" %s:%v", k, st[k])
					}
				}
			}
			return nil
		}
		var value any = link
		if o != nil {
			m := object{}
			parents[p] = m
			value = m
			for k, v := range o.Attributes {
				x, err := f.PreviewValue(inspect.Join(p, "@"+k), v.Type, v.Space, a.limit)
				if err != nil {
					return err
				}
				m[a.dumpKey(k, true)] = x
			}
			if t := o.Datatype; t != nil {
				m["dtype"] = inspect.Type(*t)
			}
			if ds := o.Dataset; ds != nil && !a.attrsOnly {
				x, err := f.PreviewValue(p, ds.Type, ds.Space, a.limit)
				if err != nil {
					return err
				}
				if len(m) == 0 {
					value = x
				} else {
					m["value"] = x
				}
			}
		}
		if d == 0 {
			result = value
		} else {
			parents[path.Dir(p)][a.dumpKey(name, false)] = value
		}
		return nil
	})
	if err != nil {
		return err
	}
	switch kind {
	case "tree":
		if a.json {
			m := object{}
			for p, l := range lines {
				m[p] = l.value
				for _, c := range l.children {
					if strings.HasPrefix(c.name, "@") || strings.HasPrefix(c.name, ".") {
						m[inspect.Join(p, c.name)] = c.value
					}
				}
			}
			return a.emit(m)
		}
		return a.render(lines[root])
	case "info":
		if root != "/" {
			if a.recursive {
				return a.emit(all)
			}
			return a.emit(all[root])
		}
		for k, n := range counts {
			summary[k+"s"] = n
		}
		summary["attributes"] = attrCount
		summary["links"] = links
		if a.recursive {
			summary["objects"] = all
		}
		return a.emit(summary)
	}
	return a.emit(result)
}
