package cli

import (
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-shellwords"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/tensoli/hdf5/internal/inspect"
)

// Retain token boundaries for painting and the unfinished quote for Tab.
// Execution always parses the complete line with shellwords.
type inputWord struct {
	start, end   int
	value, quote string
}

func inputWords(line string) []inputWord {
	var words []inputWord
	start := -1
	var quote rune
	escaped := false
	flush := func(end int) {
		if start < 0 {
			return
		}
		w := inputWord{start: start, end: end, value: line[start:end]}
		if quote != 0 {
			w.quote = string(quote)
		}
		if args, err := shellwords.Parse(w.value + w.quote); err == nil && len(args) == 1 {
			w.value = args[0]
		}
		words = append(words, w)
		start = -1
	}
	for i, r := range line {
		if !escaped && quote == 0 && unicode.IsSpace(r) {
			flush(i)
			continue
		}
		if start < 0 {
			start = i
		}
		switch {
		case escaped:
			escaped = false
		case r == '\\' && quote != '\'':
			escaped = true
		case quote == r:
			quote = 0
		case quote == 0 && (r == '\'' || r == '"'):
			quote = r
		}
	}
	flush(len(line))
	return words
}

func (s *shell) lookupCommand(name string) *cobra.Command {
	for _, cmd := range s.syntax.Commands() {
		if cmd.Name() == name || slices.Contains(cmd.Aliases, name) {
			return cmd
		}
	}
	return nil
}

func (s *shell) validPath(p string) bool {
	p = s.resolve(p)
	if strings.HasPrefix(path.Base(p), "@") {
		o, err := s.file.Lookup(path.Dir(p))
		if err != nil {
			return false
		}
		_, ok := o.Attributes[path.Base(p)[1:]]
		return ok
	}
	_, err := s.file.Lookup(p)
	return err == nil
}

func (s *shell) paint(line []rune, _ int) []rune {
	if len(line) == 1 && unicode.IsControl(line[0]) {
		return line
	}
	text := string(line)
	var buf strings.Builder
	var cmd *cobra.Command
	end := 0
	value := ""
	for i, w := range inputWords(text) {
		buf.WriteString(text[end:w.start])
		style := "37"
		switch {
		case i == 0 || cmd != nil && cmd.Name() == "help":
			cmd = s.lookupCommand(w.value)
			style = "34"
			if cmd == nil {
				style = "91"
			}
		case cmd == nil:
		case value != "":
			style = "94"
			value = ""
		case strings.HasPrefix(w.value, "--"):
			key, _, assigned := strings.Cut(w.value[2:], "=")
			cmd.InitDefaultHelpFlag()
			flag := cmd.Flag(key)
			style = "91"
			if flag != nil {
				style = "94"
				if !assigned && flag.NoOptDefVal == "" {
					value = key
				}
			}
		case strings.Contains(cmd.Use, "PATH") && !(i > 1 && (cmd.Name() == "head" || cmd.Name() == "tail")):
			style = "36"
			if !s.validPath(w.value) && !(cmd.Name() == "cd" && w.value == "-") {
				style = "91"
			}
		}
		buf.WriteString(s.style(style, text[w.start:w.end]))
		end = w.end
	}
	buf.WriteString(text[end:])
	return []rune(buf.String())
}

func (s *shell) Do(line []rune, pos int) ([][]rune, int) {
	text := string(line[:pos])
	words := inputWords(text)
	var prefix, quote string
	if n := len(words); n > 0 && words[n-1].end == len(text) {
		prefix, quote = words[n-1].value, words[n-1].quote
		words = words[:n-1]
	}
	var choices []string
	if len(words) == 0 || words[0].value == "help" {
		for _, cmd := range s.syntax.Commands() {
			choices = append(choices, cmd.Name())
		}
	} else {
		cmd := s.lookupCommand(words[0].value)
		if cmd == nil {
			return nil, 0
		}
		cmd.InitDefaultHelpFlag()
		cmd.InheritedFlags()
		flag, target := "", ""
		for _, w := range words[1:] {
			if flag != "" {
				flag = ""
				continue
			}
			if strings.HasPrefix(w.value, "--") {
				name, _, assigned := strings.Cut(w.value[2:], "=")
				if opt := cmd.Flag(name); opt != nil && !assigned && opt.NoOptDefVal == "" {
					flag = name
				}
			} else if target == "" {
				target = w.value
			}
		}
		if key, value, ok := strings.Cut(prefix, "="); ok && strings.HasPrefix(key, "--") {
			flag, prefix = key[2:], value
		}
		switch {
		case strings.HasPrefix(prefix, "--"):
			cmd.Flags().VisitAll(func(f *pflag.Flag) {
				if !f.Hidden {
					choices = append(choices, "--"+f.Name)
				}
			})
		case flag == "field":
			prefix = prefix[strings.LastIndex(prefix, ",")+1:]
			if o, err := s.file.Lookup(s.resolve(target)); err == nil {
				if o.Dataset != nil {
					for _, field := range o.Dataset.Type.Fields {
						choices = append(choices, field.Name)
					}
				} else {
					choices = inspect.Keys(o.Links)
				}
			}
		case flag == "x" || flag == "y" || flag == "" && strings.Contains(cmd.Use, "PATH"):
			dir, base := path.Split(prefix)
			o, err := s.file.Lookup(s.resolve(dir))
			if err != nil {
				return nil, 0
			}
			prefix = base
			for name, link := range o.Links {
				child := s.file.Objects[link.Address]
				if link.Soft != "" || link.External != "" {
					child = nil
				}
				if child != nil && child.Links != nil {
					name += "/"
				} else if cmd.Name() == "cd" {
					continue
				}
				choices = append(choices, name)
			}
			if cmd.Name() == "read" || cmd.Name() == "info" {
				for name := range o.Attributes {
					choices = append(choices, "@"+name)
				}
			}
		}
	}
	slices.Sort(choices)
	var matches [][]rune
	for _, name := range choices {
		if !strings.HasPrefix(name, prefix) || printable(name) != name {
			continue
		}
		suffix := name[len(prefix):]
		if quote == "" {
			suffix = strings.NewReplacer(`\`, `\\`, " ", `\ `, `"`, `\"`, `'`, `\'`, ";", `\;`, "|", `\|`, "&", `\&`).Replace(suffix)
		}
		if !strings.HasSuffix(name, "/") {
			suffix += quote + " "
		}
		matches = append(matches, []rune(suffix))
	}
	return matches, utf8.RuneCountInString(prefix)
}
