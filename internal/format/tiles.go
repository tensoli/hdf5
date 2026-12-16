package format

import (
	"math"
	"math/bits"
	"slices"
)

// A band is chunks[0] complete logical rows, without edge padding.
// Its tiles occupy consecutive slots in either array index.
type tileGrid struct {
	tileBytes, rowBytes, bandBytes int
	tilesPerBand, maxRows          uint64
}

// CheckChunks checks creation feasibility without reading row sources.
func CheckChunks(node *Node) error {
	_, err := gridFor(node, false)
	return err
}

func gridFor(node *Node, recording bool) (tileGrid, error) {
	var g tileGrid
	v, c := node.Data, node.Chunks
	if v == nil || len(c) == 0 || len(c) > 32 || len(c) != len(v.Shape) {
		return g, ErrInvalid
	}
	for i, n := range c {
		if n == 0 || n > math.MaxUint32 || n > v.Shape[i] && node.Unlimited&(1<<i) == 0 {
			return g, ErrInvalid
		}
	}
	var err error
	g.tileBytes, err = ByteSize(v.Type.Size, c, 64<<20)
	if err != nil {
		return g, err
	}
	if !recording && (node.FillOnly || slices.Contains(v.Shape, uint64(0))) {
		return g, nil
	}
	g.rowBytes, err = ByteSize(v.Type.Size, v.Shape[1:], math.MaxInt)
	if err != nil {
		return g, err
	}
	if g.rowBytes == 0 {
		// A zero-width row changes the dataspace but consumes no slots.
		g.maxRows = Undefined - 1
		return g, nil
	}
	limit := uint64(math.MaxInt)
	if recording {
		limit = 64 << 20
	}
	g.bandBytes, err = ByteSize(uint64(g.rowBytes), c[:1], limit)
	if err != nil {
		return g, err
	}
	slots := uint64(maxIndexEntries)
	if recording && bits.OnesCount32(node.Unlimited) > 1 {
		// A flush must be able to publish even a completely populated tree.
		idx := node.chunkIndex(g.tileBytes)
		slots = min(slots, uint64(maxChunkRecordsBytes/idx.treeRecordWidth(len(c))))
	}
	g.tilesPerBand = 1
	for i := 1; i < len(c); i++ {
		n := (v.Shape[i]-1)/c[i] + 1
		if n > slots/g.tilesPerBand {
			return g, ErrLimit
		}
		g.tilesPerBand *= n
	}
	g.maxRows = slots / g.tilesPerBand * c[0]
	if v.Shape[0] > g.maxRows {
		return g, ErrLimit
	}
	return g, nil
}

// Pack one tile at a time. Walk contiguous spans of the last axis, using
// logical strides for the source and physical chunk strides for the target.
// A RowSource can supply spans directly, even when a band exceeds 64 MiB.
func (w *writer) storeBand(node *Node, idx *chunkIndex, g tileGrid, data []byte, first, rows, stride uint64) error {
	if g.tilesPerBand == 1 && data != nil && len(data) == g.tileBytes {
		return w.storeChunk(node, idx, data)
	}
	c := node.Chunks
	shape := slices.Clone(node.Data.Shape)
	shape[0] = rows
	width := int(node.Data.Type.Size)
	origin := make([]uint64, len(c))
	tile := make([]byte, g.tileBytes)
	var gather func(int, int, []byte) error
	gather = func(axis, src int, dst []byte) error {
		n := int(min(c[axis], shape[axis]-origin[axis]))
		if axis == len(c)-1 {
			off := (src*int(shape[axis]) + int(origin[axis])) * width
			if data != nil {
				copy(dst[:n*width], data[off:off+n*width])
				return nil
			}
			return node.Rows.readSpan(dst[:n*width], (first+uint64(off/g.rowBytes))*stride+uint64(off%g.rowBytes))
		}
		step := len(dst) / int(c[axis])
		for i := 0; i < n; i++ {
			next := src*int(shape[axis]) + int(origin[axis]) + i
			if err := gather(axis+1, next, dst[i*step:(i+1)*step]); err != nil {
				return err
			}
		}
		return nil
	}
	for range g.tilesPerBand {
		repeatFill(tile, node.Fill)
		if err := gather(0, 0, tile); err != nil {
			return err
		}
		if err := w.storeChunk(node, idx, tile); err != nil {
			return err
		}
		for i := len(c) - 1; i > 0; i-- {
			origin[i] += c[i]
			if origin[i] < shape[i] {
				break
			}
			origin[i] = 0
		}
	}
	return nil
}

func (w *writer) storeBands(node *Node, idx *chunkIndex, g tileGrid, data []byte) error {
	if node.Rows != nil {
		if g.tilesPerBand == 1 {
			return node.Rows.copyRows(node, g.tileBytes, func(b []byte) error { return w.storeChunk(node, idx, b) })
		}
		rows := node.Data.Shape[0]
		stride, err := node.Rows.stride(rows, uint64(g.rowBytes))
		if err != nil {
			return err
		}
		for first := uint64(0); first < rows; first += node.Chunks[0] {
			if err := w.storeBand(node, idx, g, nil, first, min(rows-first, node.Chunks[0]), stride); err != nil {
				return err
			}
		}
		return nil
	}
	for len(data) > 0 {
		n := min(len(data), g.bandBytes)
		if err := w.storeBand(node, idx, g, data[:n], 0, uint64(n/g.rowBytes), 0); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}
