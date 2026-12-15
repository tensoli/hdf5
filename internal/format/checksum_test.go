package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Independent offsets and first header chunk lengths for this fixture set.
// These tests don't require a superblock or object-header parser.
var fixtures = []struct {
	name             string
	root, headerSize uint64
}{
	{"tis-mrm", 48, 147},
	{"tis-profile", 48, 370},
	{"tis-sir", 48, 370},
	{"tup-graph", 5048, 256},
	{"tup-pda", 5048, 256},
	{"tup-boundary", 5048, 256},
}

func fixturePath(name string) string {
	return filepath.Join("..", "..", "testdata", name+".hd5")
}

func TestProducerMetadata(t *testing.T) {
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			file, err := os.Open(fixturePath(tc.name))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			s := Source{Reader: file, Size: uint64(info.Size()), Limit: 512}
			sb, err := s.Read("/", 0, 48)
			if err != nil {
				t.Fatal(err)
			}
			c := Cursor{Path: "/", Data: sb}
			if err := c.VerifyChecksum(); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Take(12); err != nil {
				t.Fatal(err)
			}
			for _, want := range []uint64{0, Undefined, s.Size, tc.root} {
				got, err := c.Address(int(sb[9]))
				if err != nil || got != want {
					t.Fatalf("address: got %d, want %d: %v", got, want, err)
				}
			}
			h, err := s.Read("/", tc.root, tc.headerSize)
			if err != nil {
				t.Fatal(err)
			}
			c = Cursor{Path: "/", Offset: tc.root, Data: h}
			if !bytes.HasPrefix(h, []byte("OHDR")) {
				t.Fatal("missing root header")
			}
			if err := c.VerifyChecksum(); err != nil {
				t.Fatal(err)
			}
			h[10] ^= 1
			var at *Error
			err = c.VerifyChecksum()
			if !errors.Is(err, ErrChecksum) || !errors.As(err, &at) || at.Offset != tc.root+tc.headerSize-4 {
				t.Fatal(err)
			}
		})
	}
}

func TestChecksumShortInput(t *testing.T) {
	c := Cursor{Data: []byte{1, 2, 3}}
	if err := c.VerifyChecksum(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if got := Checksum(nil); got != 0xdeadbeef {
		t.Fatalf("empty checksum: %x", got)
	}
}

// Reference tools are optional and never used by the library itself.
func referenceTool(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	path, err := exec.LookPath(name)
	if errors.Is(err, exec.ErrNotFound) {
		t.Skipf("%s unavailable", name)
	}
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(path, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
	return out
}

func TestReferenceMetadata(t *testing.T) {
	// Change a valid v2 superblock to v3 on a private copy. The versions
	// share these fields. h5diff must be able to read the rewritten checksum.
	for _, name := range []string{"tis-sir", "tup-boundary"} {
		t.Run(name, func(t *testing.T) {
			src := fixturePath(name)
			data, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) < 48 || data[8] != 2 || data[9] != 8 {
				t.Fatal("unexpected fixture superblock")
			}
			data[8] = 3
			binary.LittleEndian.PutUint32(data[44:48], Checksum(data[:44]))
			dst := filepath.Join(t.TempDir(), "v3.hd5")
			if err := os.WriteFile(dst, data, 0600); err != nil {
				t.Fatal(err)
			}
			referenceTool(t, "h5diff", "-c", src, dst)
		})
	}
}

func BenchmarkChecksum(b *testing.B) {
	buf := make([]byte, 4096)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		Checksum(buf)
	}
}
