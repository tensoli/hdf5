package hdf5_test

import (
	"bytes"
	"fmt"
	"os"

	"github.com/tensoli/hdf5"
)

func ExampleReader_Read() {
	b, err := os.ReadFile("testdata/tup-boundary.hd5")
	if err != nil {
		panic(err)
	}
	src := hdf5.Source{Reader: bytes.NewReader(b), Size: uint64(len(b)), Limit: 8 << 20}
	r, err := hdf5.Inspect(src, 8<<20)
	if err != nil {
		panic(err)
	}
	sel := hdf5.Selection{Start: []uint64{127, 0}, Count: []uint64{2, 2}}
	v, err := r.Read("/pda/scan", &sel, 8<<20)
	if err != nil {
		panic(err)
	}
	x, err := hdf5.Numbers[float64](v)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%v %.4f\n", v.Shape, x)
	// Output: [2 2] [43.0000 -1.3333 43.3333 -1.3333]
}
