package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func runScript(t *testing.T, script string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newApp(&out).shellCommand()
	cmd.SetIn(strings.NewReader(script))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err := cmd.Execute()
	return out.String(), err
}

func TestShellScript(t *testing.T) {
	const tup = "../../testdata/tup-boundary.hd5"
	out, err := runScript(t, `pwd
ls
lw
la scan
read scan/@units
cd ..
cd -
read scan --slice '0:1,0' --format csv
tail channel_1 2
stat scan
plot scan --slice '128,:' --height 2
open ../../testdata/tis-mrm.hd5
cd /ms/function/1/channels
fields definition
table definition --field product_mz,ordinal --slice 1:2 --all
find '*mz*'
stats retention_time_s
exit
bad
`, tup, "--cd", "/pda")
	if err != nil {
		t.Fatal(err, out)
	}
	for _, want := range []string{"/pda\nchannel_1  scan\n", "float64[129, 2]", "@units", "AU\n0.6666666666666667", "127   65.5", "128     66", "count: 258", "Max 43.333333 AU @ 190.23 nm", ".first_mz", "product_mz  ordinal", "1 row × 2 fields", "path: /ms/function/1/channels/retention_time_s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") || strings.Contains(out, "Opened ") {
		t.Fatal(out)
	}
}

func TestShellStopsOnError(t *testing.T) {
	for _, bad := range []string{"ls -l", "ls -a", "cd /pda/scan", "create schema output", "pwd; exit", "read 'unfinished", "read", "open absent.h5"} {
		out, err := runScript(t, "pwd\n"+bad+"\nls\n", "../../testdata/tup-pda.hd5")
		if err == nil || !strings.Contains(err.Error(), "shell line 2:") || out != "/\n" {
			t.Errorf("%s: %v %q", bad, err, out)
		}
	}
}

func TestShellSnapshot(t *testing.T) {
	var out bytes.Buffer
	s := shell{out: &out, stderr: &out}
	name := "with space.h5"
	data, err := os.ReadFile("../../testdata/tup-pda.hd5")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err = os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.open(name, false); err != nil {
		t.Fatal(err)
	}
	defer func() { s.file.Close() }()
	if err = s.execute("cd pda"); err != nil {
		t.Fatal(err)
	}
	// Make the relative path unavailable without unlinking an open file
	// (which Windows disallows). The original snapshot must stay readable.
	t.Chdir(t.TempDir())
	if s.execute("reload") == nil {
		t.Fatal("unexpected reload")
	}
	if err = s.execute("read scan/@units"); err != nil || out.String() != "AU\n" {
		t.Fatal(err, out.String())
	}
	if err = os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.execute("reload"); err != nil || s.cwd != "/pda" {
		t.Fatal(err, s.cwd)
	}
	if err = s.execute(`open "` + name + `"`); err != nil || s.cwd != "/" {
		t.Fatal(err, s.cwd)
	}
}

func TestShellCompletion(t *testing.T) {
	var out bytes.Buffer
	s := shell{out: &out, stderr: &out, color: true}
	if err := s.open("../../testdata/tup-pda.hd5", false); err != nil {
		t.Fatal(err)
	}
	defer func() { s.file.Close() }()
	s.initSyntax()
	check := func(text, want string) {
		t.Helper()
		line := []rune(text)
		got, _ := s.Do(line, len(line))
		if len(got) != 1 || string(got[0]) != want {
			t.Fatalf("%s: %q", text, got)
		}
	}
	check("plo", "t ")
	check("cd pd", "a/")
	check("read /pda/scan/@un", "its ")
	check("table /pda/scan --ty", "pes ")
	check(`info "/pda/sc`, `an" `)
	if err := s.execute("open ../../testdata/tis-mrm.hd5"); err != nil {
		t.Fatal(err)
	}
	check("table /ms/function/1/channels/definition --field ordinal,pro", "duct_mz ")
	check("table /ms/function/1/channels/definition --field=ord", "inal ")
}
