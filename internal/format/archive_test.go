package format

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func rebuildArchive(t *testing.T, original string) string {
	t.Helper()
	a, err := PlanArchive(sourceFile(t, original))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "archive.h5")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = a.Write(f); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = a.Verify(sourceFile(t, path)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestArchiveProducers(t *testing.T) {
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			src := fixturePath(tc.name)
			dst := rebuildArchive(t, src)
			referenceTool(t, "h5diff", "-q", src, dst)
			referenceTool(t, "h5dump", "-pBH", dst)
		})
	}
}

func TestArchiveNetCDF(t *testing.T) {
	for _, tc := range netCDFCases {
		t.Run(tc.name, func(t *testing.T) {
			src := netCDFFile(t, tc.name)
			dst := rebuildArchive(t, src)
			referenceTool(t, "h5diff", "-q", src, dst)
			for _, args := range [][]string{{"-k"}, {"-n", "corpus"}} {
				want := referenceTool(t, "ncdump", append(args, src)...)
				got := referenceTool(t, "ncdump", append(args, dst)...)
				if !bytes.Equal(got, want) {
					t.Fatalf("ncdump %v differs", args)
				}
			}
		})
	}
}

func TestArchiveGraph(t *testing.T) {
	dt := Datatype{Class: "uint", Size: 1}
	ref := Datatype{Class: "reference", Size: 8}
	root := &Node{Children: map[string]*Node{
		"target": {Data: &Values{Type: dt, Raw: []byte{42}}},
		"refs":   {Data: &Values{Type: ref, Shape: []uint64{4}, References: []string{"/target", "/", "/refs", ""}}},
		"null":   {Data: &Values{Type: dt}, Null: true},
	}, linkOrder: []string{"target", "alias", "cycle", "external", "soft", "refs", "null"}}
	err := root.AddLinks(map[string]LinkTarget{
		"/alias": {Hard: "/target"}, "/cycle": {Hard: "/"}, "/soft": {Soft: "target"},
		"/external": {ExternalFile: "absent.h5", ExternalPath: "/x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := rebuildArchive(t, writeTestFile(t, root))
	m := inspectFile(t, path)
	v, err := m.Read(sourceFile(t, path), "/refs", nil, 1<<20)
	if err != nil || !slices.Equal(v.References, []string{"/alias", "/", "/refs", ""}) {
		t.Fatal(v, err)
	}
}

func TestArchiveSparseMatrix(t *testing.T) {
	raw := bytes.Repeat([]byte{9}, 35)
	raw[0], raw[34] = 1, 2
	root := &Node{Children: map[string]*Node{"data": {
		Data:   &Values{Type: Datatype{Class: "uint", Size: 1}, Shape: []uint64{5, 7}, Raw: raw},
		Chunks: []uint64{2, 3}, Unlimited: 1, Fill: []byte{9}, Fletcher32: true,
	}}}
	src := writeTestFile(t, root)
	dst := rebuildArchive(t, src)
	ds := at(t, inspectFile(t, dst), "/data").Dataset
	if ds.Index != "fixed-array" || len(ds.Filters) != 1 || ds.Filters[0].ID != 3 || !slices.Equal(ds.Chunks, []uint64{2, 3}) {
		t.Fatal(ds)
	}
	referenceTool(t, "h5diff", "-q", src, dst)
}

func TestArchiveFloatBits(t *testing.T) {
	raw := make([]byte, 8*65539)
	for i := range len(raw) / 8 {
		binary.LittleEndian.PutUint64(raw[i*8:], []uint64{0x8000000000000000, 0x7ff8000000000042, 0xfff8000000000123, 0}[i%4])
	}
	root := &Node{Children: map[string]*Node{"data": {Data: &Values{Type: Datatype{Class: "float", Size: 8}, Shape: []uint64{65539}, Raw: raw}}}}
	dst := rebuildArchive(t, writeTestFile(t, root))
	m := inspectFile(t, dst)
	ds := at(t, m, "/data").Dataset
	if !slices.Equal(ds.Chunks, []uint64{32768}) || len(ds.Filters) != 3 || ds.Filters[0].ID != 2 || ds.Filters[1].ID != 1 || ds.Filters[1].Parameters[0] != 4 || ds.Filters[2].ID != 3 {
		t.Fatal(ds)
	}
	v, err := m.Read(sourceFile(t, dst), "/data", nil, 2<<20)
	if err != nil || !bytes.Equal(v.Raw, raw) {
		t.Fatal("float bits", err)
	}
	out := filepath.Join(t.TempDir(), "partial.bin")
	referenceTool(t, "h5dump", "-d", "/data", "-s", "32766", "-c", "5", "-b", "FILE", "-o", out, dst)
	b, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(b, raw[32766*8:32771*8]) {
		t.Fatal("cross-chunk read", err)
	}
}
