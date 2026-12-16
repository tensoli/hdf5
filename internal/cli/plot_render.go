package cli

import (
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"
)

func (a *app) terminal() (cols, rows int) {
	if f, ok := a.out.(*os.File); ok {
		cols, rows = terminalSize(f)
	}
	if cols == 0 {
		cols, _ = strconv.Atoi(os.Getenv("COLUMNS"))
	}
	if rows == 0 {
		rows, _ = strconv.Atoi(os.Getenv("LINES"))
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return cols, rows
}

func (a *app) useColor(mode string, ascii bool) bool {
	_, noColor := os.LookupEnv("NO_COLOR")
	return !ascii && (mode == "always" || mode == "auto" && a.color && !noColor && os.Getenv("TERM") != "dumb")
}

func (c *chart) fit(a *app) {
	cols, rows := a.terminal()
	term := os.Getenv("TERM")
	if a.useColor(c.color, c.ascii) {
		switch {
		case c.color == "always" || strings.Contains(term, "direct") || strings.Contains(os.Getenv("COLORTERM"), "truecolor") || os.Getenv("COLORTERM") == "24bit":
			c.colors = 24
		case strings.Contains(term, "256color"):
			c.colors = 8
		default:
			c.colors = 4
		}
	}
	if c.width == 0 {
		c.width = min(4096, max(1, cols-13-len(c.x.label)))
	}
	if c.height == 0 {
		c.height = min(1024, max(1, rows-6))
	}
	c.width = int(min(uint64(c.width), c.x.count))
	if c.y.count > 1 {
		if c.colors != 0 {
			c.height *= 2
		}
		c.height = int(min(uint64(c.height), c.y.count))
	}
}

// Piecewise interpolation of the Inferno gradient.
var inferno = [][3]int{
	{0, 0, 4}, {31, 12, 72}, {85, 15, 109}, {136, 34, 106}, {188, 55, 84},
	{228, 90, 49}, {249, 142, 9}, {249, 201, 50}, {252, 255, 164},
}

func (c *chart) ink(t float64, bg bool) string {
	if c.colors == 0 {
		return ""
	}
	base := 30
	if bg {
		base = 40
	}
	if t < 0 {
		return fmt.Sprintf("\x1b[%dm", base+9)
	}
	if c.colors == 4 {
		palette := [...]int{0, 4, 5, 1, 61, 3, 63, 67}
		return fmt.Sprintf("\x1b[%dm", base+palette[int(t*7+.5)])
	}
	u := t * float64(len(inferno)-1)
	i := min(int(u), len(inferno)-2)
	rgb := inferno[i]
	for j, n := range rgb {
		rgb[j] += int(math.Round(float64(inferno[i+1][j]-n) * (u - float64(i))))
	}
	if c.colors == 8 {
		q := func(n int) int { return (n + 25) / 51 }
		return fmt.Sprintf("\x1b[%d;5;%dm", base+8, 16+36*q(rgb[0])+6*q(rgb[1])+q(rgb[2]))
	}
	return fmt.Sprintf("\x1b[%d;2;%d;%d;%dm", base+8, rgb[0], rgb[1], rgb[2])
}

func (c *chart) level(v float64) float64 {
	if c.lo == c.hi {
		return .5
	}
	t := (v - c.lo) / (c.hi - c.lo)
	if math.IsInf(c.hi-c.lo, 0) {
		t = (v/2 - c.lo/2) / (c.hi/2 - c.lo/2)
	}
	t = max(0, min(1, t))
	switch c.scale {
	case "sqrt":
		return math.Sqrt(t)
	case "log":
		return math.Log1p(999*t) / math.Log(1000)
	}
	return t
}

func (c *chart) heat(x, y int, reverse bool) float64 {
	if y >= c.height {
		return -1
	}
	if reverse {
		y = c.height - 1 - y
	}
	b := c.bins[y*c.width+x]
	if b.n == 0 {
		return -1
	}
	return c.level(b.value)
}

func (c *chart) cell(x, y int, reverse bool) string {
	if c.y.count > 1 {
		t := c.heat(x, y, reverse)
		if c.colors != 0 {
			return c.ink(t, false) + c.ink(c.heat(x, y+1, reverse), true) + "▀"
		}
		if t < 0 {
			return " "
		}
		ramp := []rune("·░▒▓█")
		if c.ascii {
			ramp = []rune(".:-=+*#%@")
		}
		return string(ramp[int(t*float64(len(ramp)-1)+.5)])
	}
	b := c.bins[x]
	if b.n == 0 {
		return " "
	}
	t := c.level(b.value)
	h := int(math.Round(t*float64(8*c.height))) - 8*(c.height-1-y)
	if h <= 0 {
		return " "
	}
	if c.ascii {
		return "#"
	}
	return c.ink(t, false) + string([]rune(" ▁▂▃▄▅▆▇█")[min(h, 8)])
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, s)
}

func (c *chart) render(out io.Writer, d *plotData, p string) error {
	var buf strings.Builder
	vertical, corner, line, sep := "│", "└", "─", " × "
	if c.ascii {
		vertical, corner, line, sep = "|", "+", "-", " x "
	}
	reset := ""
	if c.colors != 0 {
		reset = "\x1b[0m"
	}
	var shape []string
	for _, axis := range d.axes {
		shape = append(shape, strconv.FormatUint(axis.count, 10))
	}
	fmt.Fprintf(&buf, "%s  %s[%s]", printable(p), d.dtype, strings.Join(shape, sep))
	for _, label := range []string{d.units, d.detail} {
		if label != "" {
			fmt.Fprintf(&buf, "  %s", printable(label))
		}
	}
	fmt.Fprintf(&buf, "  %s/%s\n", c.reduce, c.scale)
	heat := c.y.count > 1
	if heat {
		fmt.Fprintf(&buf, "%10s  %.5g .. %.5g", printable(c.y.label), c.lo, c.hi)
		if c.colors != 0 {
			buf.WriteString("  ")
			for i := range 20 {
				buf.WriteString(c.ink(float64(i)/19, true) + " ")
			}
			buf.WriteString(reset)
		}
		buf.WriteByte('\n')
	}
	step := 1
	if heat && c.colors != 0 {
		step = 2
	}
	for row := 0; row < c.height; row += step {
		var label string
		if heat {
			y := row
			if d.transpose {
				y = c.height - 1 - row
			}
			// Label each bin with its central coordinate, not a point
			// interpolated between the two ends of the entire axis.
			idx := uint64(2*y+1) * c.y.count / uint64(2*c.height)
			v, err := c.y.at(d.file, idx)
			if err != nil {
				return err
			}
			label = fmt.Sprintf("%.5g", v)
		} else if row == 0 || row == c.height-1 || row%max(2, c.height/4) == 0 {
			t := 1 - float64(row)/float64(max(1, c.height-1))
			switch c.scale {
			case "sqrt":
				t *= t
			case "log":
				t = math.Expm1(t*math.Log(1000)) / 999
			}
			label = fmt.Sprintf("%.4g", c.hi*t+c.lo*(1-t))
		}
		fmt.Fprintf(&buf, "%10s %s", label, vertical)
		for x := range c.width {
			buf.WriteString(c.cell(x, row, d.transpose))
		}
		buf.WriteString(reset + "\n")
	}
	buf.WriteString("           " + corner + strings.Repeat(line, c.width) + "\n            ")
	ticks := max(1, c.width/14)
	end := 0
	for i := 0; i <= ticks; i++ {
		idx := uint64(i) * (c.x.count - 1) / uint64(ticks)
		v, err := c.x.at(d.file, idx)
		if err != nil {
			return err
		}
		text := fmt.Sprintf("%.6g", v)
		pos := i * (c.width - 1) / ticks
		if i == ticks {
			pos = c.width - len(text)
		}
		if i > 0 && pos <= end {
			continue
		}
		buf.WriteString(strings.Repeat(" ", pos-end) + text)
		end = pos + len(text)
	}
	fmt.Fprintf(&buf, " %s\n", printable(c.x.label))
	x, err := c.x.at(d.file, c.peakX)
	if err != nil {
		return err
	}
	fmt.Fprintf(&buf, "Max %.8g", c.peak)
	if d.units != "" {
		buf.WriteString(" " + printable(d.units))
	}
	fmt.Fprintf(&buf, " @ %.8g", x)
	if c.x.label != "" {
		buf.WriteString(" " + printable(c.x.label))
	}
	if heat {
		y, err := c.y.at(d.file, c.peakY)
		if err != nil {
			return err
		}
		fmt.Fprintf(&buf, ", %.8g", y)
		if c.y.label != "" {
			buf.WriteString(" " + printable(c.y.label))
		}
	}
	buf.WriteByte('\n')
	_, err = io.WriteString(out, buf.String())
	return err
}
