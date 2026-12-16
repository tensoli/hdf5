package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"

	"github.com/ergochat/readline"
	"github.com/mattn/go-shellwords"
	"github.com/spf13/cobra"

	"github.com/tensoli/hdf5/internal/inspect"
)

type shell struct {
	file          *inspect.File
	cwd, previous string
	out, stderr   io.Writer
	history       []string
	color, done   bool
	syntax        *cobra.Command
}

func (a *app) shellCommand() *cobra.Command {
	var start string
	cmd := &cobra.Command{Use: "shell FILE", Short: "Browse an HDF5 file interactively (read-only)", Args: cobra.ExactArgs(1)}
	cmd.Flags().StringVar(&start, "cd", "/", "initial HDF5 group")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if a.json {
			return fmt.Errorf("use --json on individual shell commands")
		}
		s := &shell{out: a.out, stderr: cmd.ErrOrStderr(), color: a.useColor("auto", false)}
		if err := s.open(args[0], false); err != nil {
			return err
		}
		defer func() { s.file.Close() }()
		if err := s.cd(start); err != nil {
			return err
		}
		return s.run(cmd.InOrStdin())
	}
	return cmd
}

func (s *shell) open(name string, reload bool) error {
	if strings.HasPrefix(name, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		name = filepath.Join(home, name[2:])
	}
	f, err := inspect.Open(name)
	if err != nil {
		return err
	}
	if s.file != nil {
		s.file.Close()
	}
	s.file = f
	if s.syntax != nil {
		s.initSyntax()
	}
	if reload {
		if o, err := f.Lookup(s.cwd); err == nil && o.Links != nil {
			return nil
		}
		fmt.Fprintln(s.stderr, "Current group no longer exists; returning to /")
	}
	s.cwd, s.previous = "/", ""
	return nil
}

func (s *shell) resolve(p string) string {
	if strings.HasPrefix(p, "/") {
		return path.Clean(p)
	}
	return path.Join(s.cwd, p)
}

func (s *shell) cd(p string) error {
	if p == "-" {
		if s.previous == "" {
			return fmt.Errorf("no previous group")
		}
		p = s.previous
	}
	p = s.resolve(p)
	o, err := s.file.Lookup(p)
	if err != nil || o.Links == nil {
		return fmt.Errorf("%s: expected an existing group", p)
	}
	if p != s.cwd {
		s.previous, s.cwd = s.cwd, p
	}
	return nil
}

func isTerminal(w any) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func (s *shell) initSyntax() {
	s.syntax = s.commands(context.Background())
	s.syntax.InitDefaultHelpCmd()
}

func (s *shell) run(in io.Reader) error {
	if !isTerminal(in) || !isTerminal(s.out) {
		scan := bufio.NewScanner(in)
		for n := 1; !s.done && scan.Scan(); n++ {
			if err := s.execute(scan.Text()); err != nil {
				return fmt.Errorf("shell line %d: %w", n, err)
			}
		}
		return scan.Err()
	}
	s.initSyntax()
	cfg := &readline.Config{Stdin: in, Stdout: s.out, Stderr: s.stderr, AutoComplete: s, HistorySearchFold: true}
	if s.color {
		cfg.Listener = func(line []rune, pos int, key rune) ([]rune, int, bool) { return line, pos, key >= ' ' && key != 127 }
		cfg.Painter = s.paint
	}
	editor, err := readline.NewFromConfig(cfg)
	if err != nil {
		return err
	}
	defer editor.Close()
	for !s.done {
		prompt := printable(filepath.Base(s.file.Name()) + ":" + s.cwd + "> ")
		editor.SetPrompt(s.style("32", prompt))
		line, err := editor.ReadLine()
		if errors.Is(err, readline.ErrInterrupt) {
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = s.execute(line); err != nil {
			fmt.Fprintln(s.stderr, s.style("91", printable(err.Error())))
		}
	}
	return nil
}

func (s *shell) style(code, text string) string {
	if !s.color {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s *shell) execute(line string) error {
	parser := shellwords.NewParser()
	args, err := parser.Parse(line)
	if err != nil {
		return err
	}
	if parser.Position >= 0 {
		return fmt.Errorf("enter one HDF5 command per line")
	}
	if len(args) == 0 {
		return nil
	}
	s.history = append(s.history, line)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	root := s.commands(ctx)
	root.SetArgs(args)
	err = root.ExecuteContext(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type interruptReader struct {
	context.Context
	io.ReaderAt
}

func (r interruptReader) ReadAt(b []byte, off int64) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.ReaderAt.ReadAt(b, off)
}

// Build fresh flags for every line. Only expose read-only CLI commands,
// binding FILE to the open snapshot after Cobra has parsed the options.
func (s *shell) commands(ctx context.Context) *cobra.Command {
	a := newApp(s.out)
	a.color = s.color
	snapshot := *s.file
	snapshot.Source.Reader = interruptReader{ctx, s.file.Source.Reader}
	a.current = &snapshot
	root := a.commands(s.stderr)
	root.Short = "Browse the open HDF5 file. Paths are relative to the current group."
	root.SetHelpFunc(func(c *cobra.Command, _ []string) {
		if c == root {
			fmt.Fprintln(s.out, root.Short)
			for _, sub := range root.Commands() {
				fmt.Fprintf(s.out, "  %-21s %s\n", sub.Use, sub.Short)
			}
			fmt.Fprintln(s.out, "\nUse help COMMAND for flags.")
			return
		}
		fmt.Fprintf(s.out, "%s\n\nUsage: %s", c.Short, c.Use)
		c.InitDefaultHelpFlag()
		c.InheritedFlags()
		fmt.Fprintf(s.out, " [flags]\n\n%s", c.Flags().FlagUsages())
	})
	for _, cmd := range root.Commands() {
		var use string
		switch cmd.Name() {
		case "tree", "dump", "info":
			use = cmd.Name() + " [PATH]"
		case "read", "plot", "table", "axes":
			use = cmd.Name() + " PATH"
		case "stats":
			use = "stat PATH"
			cmd.Aliases = []string{"stats"}
		case "verify", "schema":
			use = cmd.Name()
		case "validate":
			use = "validate SCHEMA"
		case "diff":
			use = "diff FILE"
		case "version":
			continue
		default:
			root.RemoveCommand(cmd)
			continue
		}
		cmd.Use = use
		check, run := cmd.Args, cmd.RunE
		cmd.Args = func(c *cobra.Command, args []string) error {
			if err := check(c, append([]string{s.file.Name()}, args...)); err != nil {
				return fmt.Errorf("usage: %s", use)
			}
			return nil
		}
		cmd.RunE = func(c *cobra.Command, args []string) error {
			if strings.Contains(use, "PATH") {
				if len(args) == 0 {
					args = []string{"."}
				}
				args[0] = s.resolve(args[0])
			}
			if c.Name() == "plot" {
				for _, name := range []string{"x", "y"} {
					if v, _ := c.Flags().GetString(name); v != "" {
						if err := c.Flags().Set(name, s.resolve(v)); err != nil {
							return err
						}
					}
				}
			}
			if c.Name() == "validate" && args[0] == "-" {
				return fmt.Errorf("supply a schema filename inside the shell")
			}
			return run(c, append([]string{s.file.Name()}, args...))
		}
	}
	s.addBuiltins(root, a)
	return root
}
