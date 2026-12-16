package cli

import (
	"bufio"
	"fmt"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/width"
)

// Compact a timestamp column only if the omitted date and zone can be
// recovered from a single footer. Preserve the finest displayed precision.
func (c *tableColumn) compact(shared string) {
	if c.dtype != "string" {
		return
	}
	date, precision := "", 0
	for _, s := range c.cells {
		if s == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return
		}
		key := at.Format("2006-01-02 Z07:00")
		if strings.HasSuffix(key, " Z") {
			key = key[:10] + " UTC"
		}
		if date != "" && date != key || shared != "" && shared != key {
			return
		}
		date = key
		precision = max(precision, len(at.Format("15:04:05.999999999"))-9)
	}
	if date == "" {
		return
	}
	layout := "15:04:05"
	if precision > 0 {
		layout += "." + strings.Repeat("0", precision)
	}
	for i, s := range c.cells {
		if s != "" {
			at, _ := time.Parse(time.RFC3339Nano, s)
			c.cells[i] = at.Format(layout)
		}
	}
	c.date = date
}

func cellWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func textWidth(s string) int {
	n := 0
	for _, r := range s {
		n += cellWidth(r)
	}
	return n
}

func (t *tableView) clean(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || t.ascii && r > 126 {
			return '?'
		}
		return r
	}, s)
}

func (t *tableView) clip(s string, n int) string {
	if t.all || textWidth(s) <= n {
		return s
	}
	mark := "…"
	if t.ascii {
		mark = "~"
	}
	for i, r := range s {
		n -= cellWidth(r)
		if n < 1 {
			return s[:i] + mark
		}
	}
	return s
}

func (t *tableView) layout() ([]tableColumn, string) {
	date := ""
	for i := range t.columns {
		c := &t.columns[i]
		c.compact(date)
		if c.date != "" {
			date = c.date
		}
		c.name = t.clean(c.name)
		c.width = textWidth(c.name)
		if t.types {
			c.width = max(c.width, len(c.dtype))
		}
		for j, s := range c.cells {
			c.cells[j] = t.clean(s)
			c.width = max(c.width, textWidth(c.cells[j]))
		}
	}
	if t.all {
		return t.columns, date
	}
	// Prefer descriptive text over numeric metadata in wide records.
	// Explicit projections always retain the requested order.
	remaining := t.width - t.columns[0].width
	keep := make([]bool, len(t.columns))
	for pass := 0; pass < 2; pass++ {
		for i := 1; i < len(t.columns); i++ {
			c := &t.columns[i]
			deferred := t.field == "" && c.number && i > 1
			if deferred != (pass == 1) {
				continue
			}
			if c.width+2 > remaining {
				if i != 1 && (c.number || remaining < max(10, textWidth(c.name)+2)) {
					continue
				}
				c.width = max(1, remaining-2)
			}
			keep[i] = true
			remaining -= c.width + 2
		}
	}
	shown := []tableColumn{t.columns[0]}
	date = ""
	for i, c := range t.columns {
		if keep[i] {
			shown = append(shown, c)
			if c.date != "" {
				date = c.date
			}
		}
	}
	return shown, date
}

func (t *tableView) render(a *app) error {
	return t.renderGrid(a, true)
}

func (t *tableView) renderGrid(a *app, footerEnabled bool) error {
	cols, date := t.layout()
	gapWidth := 2
	if !footerEnabled {
		gapWidth = 1
	}
	rowWidth := 0
	for _, c := range cols {
		rowWidth += c.width + gapWidth
	}
	if rowWidth > 1<<20 || len(cols[0].cells) > (128<<20)/rowWidth {
		return fmt.Errorf("table too large to render; use --slice or --field")
	}
	w := bufio.NewWriter(a.out)
	color := a.useColor(t.color, t.ascii)
	rule, gap, times, sep := "─", "⋮", "×", " · "
	if t.ascii {
		rule, gap, times, sep = "-", "~", "x", " | "
	}
	fmt.Fprintln(w, t.clip(t.clean(t.title), t.width))
	fmt.Fprintln(w)
	const (
		heading   = -3
		datatypes = -2
		separator = -1
	)
	line := func(row int) {
		end := len(cols)
		if row >= 0 {
			for end > 1 && cols[end-1].cells[row] == "" {
				end--
			}
		}
		for i, c := range cols[:end] {
			if i > 0 {
				fmt.Fprint(w, strings.Repeat(" ", gapWidth))
			}
			var s, style string
			switch row {
			case heading:
				s, style = c.name, "1;36"
			case datatypes:
				s, style = c.dtype, "2"
			case separator:
				s, style = strings.Repeat(rule, c.width), "2"
			default:
				s = c.cells[row]
				switch {
				case i == 0:
					style = "2"
				case c.date != "":
					style = "36"
				case c.number:
					style = "33"
				}
			}
			s = t.clip(s, c.width)
			padding := strings.Repeat(" ", max(0, c.width-textWidth(s)))
			if c.number {
				fmt.Fprint(w, padding)
			}
			if color && style != "" && s != "" {
				fmt.Fprintf(w, "\x1b[%sm%s\x1b[0m", style, s)
			} else {
				fmt.Fprint(w, s)
			}
			if !c.number && i < end-1 {
				fmt.Fprint(w, padding)
			}
		}
		fmt.Fprintln(w)
	}
	line(heading)
	if t.types {
		line(datatypes)
	}
	line(separator)
	for i := range cols[0].cells {
		line(i)
		if i+1 == t.breakAt {
			fmt.Fprintf(w, "%*s\n", cols[0].width, gap)
		}
	}
	if !footerEnabled {
		return w.Flush()
	}
	fmt.Fprintln(w)
	count := func(n uint64, unit string) string {
		if n != 1 {
			unit += "s"
		}
		return fmt.Sprintf("%d %s", n, unit)
	}
	footer := count(t.rows, "row") + " " + times + " " + count(t.fields, "field")
	appendNote := func(note string) {
		if !t.all && textWidth(footer+sep+note) > t.width {
			fmt.Fprintln(w, footer)
			footer = note
		} else {
			footer += sep + note
		}
	}
	if hidden := t.fields - uint64(len(cols)-1); hidden > 0 {
		appendNote(fmt.Sprintf("%d hidden", hidden))
	}
	if date != "" {
		appendNote(date)
	}
	fmt.Fprintln(w, footer)
	return w.Flush()
}
