package cli

import (
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
)

func (s *shell) addBuiltins(root *cobra.Command, a *app) {
	add := func(use, short string, min, max int, fn func([]string) error) {
		root.AddCommand(&cobra.Command{Use: use, Short: short, Args: cobra.RangeArgs(min, max), RunE: func(_ *cobra.Command, args []string) error { return fn(args) }})
	}
	add("pwd", "Print the current group", 0, 0, func([]string) error { _, err := fmt.Fprintln(s.out, printable(s.cwd)); return err })
	add("cd [PATH]", "Change group (default /, - for previous)", 0, 1, func(args []string) error {
		if len(args) == 0 {
			return s.cd("/")
		}
		return s.cd(args[0])
	})
	for name, desc := range map[string]string{"ls": "List names", "lw": "List names, datatypes and dimensions", "la": "List objects with attributes", "attrs": "Show attributes and values"} {
		add(name+" [PATH]", desc, 0, 1, func(args []string) error {
			p := s.cwd
			if len(args) > 0 {
				p = s.resolve(args[0])
			}
			if name == "attrs" {
				a.depth = 0
				a.attrsOnly = true
				return a.view(a.current, "dump", p)
			}
			return s.list(a.current, name, p)
		})
	}
	add("fields PATH", "List compound fields and datatypes", 1, 1, func(args []string) error {
		p := s.resolve(args[0])
		o, err := s.file.Lookup(p)
		if err != nil {
			return fmt.Errorf("%s: object not found", p)
		}
		typ := o.Datatype
		if o.Dataset != nil {
			typ = &o.Dataset.Type
		}
		if typ == nil || typ.Class != "compound" {
			return fmt.Errorf("%s: expected compound datatype", p)
		}
		l := &line{name: printable(p), value: "compound"}
		l.fields(*typ)
		return a.render(l)
	})
	add("find PATTERN", "Match names below the current group with a glob", 1, 1, func(args []string) error {
		pattern := args[0]
		if _, err := path.Match(pattern, ""); err != nil {
			return err
		}
		return s.file.Walk(s.cwd, -1, func(p string, _ *format.Object, _ string, d int) error {
			name := path.Base(p)
			if strings.Contains(pattern, "/") {
				name = strings.TrimPrefix(p, strings.TrimSuffix(s.cwd, "/")+"/")
			}
			if ok, _ := path.Match(pattern, name); ok && d > 0 {
				_, err := fmt.Fprintln(s.out, printable(p))
				return err
			}
			return nil
		})
	})
	for _, name := range []string{"head", "tail"} {
		where := "first"
		if name == "tail" {
			where = "last"
		}
		add(name+" PATH [N]", "Show the "+where+" N rows (default 10)", 1, 2, func(args []string) error {
			n := 10
			if len(args) > 1 {
				var err error
				n, err = strconv.Atoi(args[1])
				if err != nil || n <= 0 {
					return fmt.Errorf("expected a positive row count")
				}
			}
			opts := tableOptions{limit: n, window: n, color: "auto"}
			if name == "tail" {
				opts.window = -n
			}
			return a.table([]string{s.file.Name(), s.resolve(args[0])}, opts)
		})
	}
	add("file", "Show the current file summary", 0, 0, func([]string) error { return a.view(a.current, "info", "/") })
	add("open FILE", "Open another file at its root", 1, 1, func(args []string) error { return s.open(args[0], false) })
	add("reload", "Refresh the current file snapshot", 0, 0, func([]string) error { return s.open(s.file.Name(), true) })
	add("history", "List commands from this session", 0, 0, func([]string) error {
		for i, line := range s.history {
			if _, err := fmt.Fprintln(s.out, i+1, printable(line)); err != nil {
				return err
			}
		}
		return nil
	})
	add("clear", "Clear the terminal", 0, 0, func([]string) error {
		if isTerminal(s.out) {
			_, err := fmt.Fprint(s.out, "\x1b[2J\x1b[H")
			return err
		}
		return nil
	})
	add("exit", "End the session", 0, 0, func([]string) error { s.done = true; return nil })
}

func (s *shell) list(f *inspect.File, mode, p string) error {
	type entry struct{ name, desc, color string }
	var entries []entry
	widest := 0
	add := func(name, desc, color string) {
		name = printable(name)
		entries = append(entries, entry{name, printable(desc), color})
		widest = max(widest, textWidth(name))
	}
	err := f.Walk(p, 1, func(q string, o *format.Object, link string, depth int) error {
		name, desc, color := path.Base(q), link, "33"
		if o == nil {
			add(name, desc, color)
			return nil
		}
		switch {
		case o.Links != nil:
			if q != "/" {
				name += "/"
			}
			desc, color = "group", "36"
		case o.Dataset != nil:
			desc, color = inspect.Label(o.Dataset.Type)+inspect.Shape(o.Dataset.Space), "34"
		case o.Datatype != nil:
			desc = "datatype " + inspect.Label(*o.Datatype)
		}
		if depth != 0 || o.Links == nil {
			add(name, desc, color)
		}
		if mode == "la" {
			for _, k := range inspect.Keys(o.Attributes) {
				v := o.Attributes[k]
				x, err := f.PreviewValue(inspect.Join(q, "@"+k), v.Type, v.Space, 10)
				if err != nil {
					return err
				}
				var value strings.Builder
				encoder := json.NewEncoder(&value)
				encoder.SetEscapeHTML(false)
				if err := encoder.Encode(jsonValue(x)); err != nil {
					return err
				}
				label := "@" + k
				if depth != 0 || o.Links == nil {
					label = "  " + label
				}
				add(label, strings.TrimSuffix(value.String(), "\n"), "35")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var buf strings.Builder
	cols, _ := (&app{out: s.out}).terminal()
	used := 0
	for _, e := range entries {
		w := textWidth(e.name)
		if mode == "ls" && used > 0 {
			if used+2+w > cols {
				buf.WriteByte('\n')
				used = 0
			} else {
				buf.WriteString("  ")
				used += 2
			}
		}
		buf.WriteString(s.style(e.color, e.name))
		used += w
		if mode != "ls" {
			buf.WriteString(strings.Repeat(" ", widest-w+2) + e.desc + "\n")
		}
	}
	if mode == "ls" {
		buf.WriteByte('\n')
	}
	_, err = fmt.Fprint(s.out, buf.String())
	return err
}
