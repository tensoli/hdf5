package cli

import (
	"strings"
	"testing"
)

func TestPlotPDA(t *testing.T) {
	const file = "../../testdata/tup-boundary.hd5"
	plot := func(args ...string) string {
		t.Helper()
		return run(t, 0, append([]string{"plot", file, "/pda/scan"}, args...)...)
	}
	// Stride across the 128-row chunk boundary and keep the true peak
	// coordinates even when the display bins average several scans.
	s := plot("--slice", "124:129:2,:", "--reduce", "mean", "--width", "1")
	if !strings.Contains(s, "-1.3333 .. 42.667") ||
		!strings.Contains(s, "Max 43.333333 AU @ 0.10666667 min, 190.23 nm") ||
		strings.Contains(s, "\x1b") {
		t.Fatal(s)
	}
	s = plot("--slice", "128,:", "--ascii", "--height", "3")
	if !strings.Contains(s, "Max 43.333333 AU @ 190.23 nm") ||
		!strings.Contains(s, "|# ") || strings.ContainsAny(s, "│×\x1b") {
		t.Fatal(s)
	}
	s = plot("--slice", "124:129:2,0", "--color", "always")
	if !strings.Contains(s, "Max 43.333333 AU @ 0.10666667 min") || !strings.Contains(s, "\x1b[38;2;") {
		t.Fatal(s)
	}
	s = plot("--color", "always", "--x", "/pda/channel_1")
	if !strings.Contains(s, "▀") || !strings.Contains(s, "\x1b[48;2;") || !strings.Contains(s, " AU, 190.23 nm") {
		t.Fatal(s)
	}
	for _, args := range [][]string{{"--slice", "0:0,:"}, {"--y", "/pda/channel_1"}, {"--height", "-1"}, {"--scale", "bad"}, {"--palette", "inferno"}, {"--json"}} {
		run(t, 2, append([]string{"plot", file, "/pda/scan"}, args...)...)
	}
}

func TestPlotPackedContinuum(t *testing.T) {
	const file = "../../testdata/tis-profile.hd5"
	const path = "/ms/function/1/continuum"
	s := run(t, 0, "plot", file, path, "--color", "never")
	if !strings.Contains(s, "Max 4 @ 0 sample, 2 s") || !strings.Contains(s, "max/log") {
		t.Fatal(s)
	}
	s = run(t, 0, "plot", file, path, "--slice", "1,:", "--x", path+"/retention_time_s")
	if !strings.Contains(s, "scan 1  RT 2 s") || !strings.Contains(s, "Max 4 @ 1 "+path+"/retention_time_s") {
		t.Fatal(s)
	}
	run(t, 2, "plot", file, path, "--slice", "2,:")
	run(t, 2, "plot", file, "/ms")
	run(t, 2, "plot", file, "/ms/events/message")
}
