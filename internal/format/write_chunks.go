package format

import (
	"bytes"
	"compress/zlib"
	"math"
	"math/bits"
)

func (w *writer) dataset(msgs *encoder, node *Node) error {
	v := node.Data
	t, err := encodeType(v.Type, 0)
	if err != nil {
		return err
	}
	s, err := encodeSpace(v.Shape, node.Unlimited)
	if err != nil {
		return err
	}
	if err := msgs.message(1, s); err != nil {
		return err
	}
	if err := msgs.message(3, t); err != nil {
		return err
	}
	chunked := len(node.Chunks) > 0
	fill := encoder{3, 10} // late allocation, fill if set
	if chunked {
		fill[1] = 11
	}
	if node.Fill != nil {
		if uint64(len(node.Fill)) != v.Type.Size || v.Type.Variable || v.Type.Class == "vlen" {
			return ErrInvalid
		}
		fill[1] |= 32
		fill.u32(v.Type.Size)
		fill = append(fill, node.Fill...)
	}
	if err := msgs.message(5, fill); err != nil {
		return err
	}
	var data []byte
	stream := w.streams[node]
	if stream == nil {
		data, err = w.pack(v)
		if err != nil {
			return err
		}
	}
	if !chunked {
		if node.Unlimited || node.Shuffle || node.Deflate != nil {
			return ErrInvalid
		}
		addr := uint64(Undefined)
		if len(data) > 0 {
			addr, err = w.emit(data)
			if err != nil {
				return err
			}
		}
		layout := encoder{4, 1}
		layout.u64(addr)
		layout.u64(uint64(len(data)))
		return msgs.message(8, layout)
	}
	if len(node.Chunks) != len(v.Shape) {
		return ErrInvalid
	}
	for i, n := range node.Chunks {
		if n == 0 || n > math.MaxUint32 || n > v.Shape[i] && !(i == 0 && node.Unlimited) {
			return ErrInvalid
		}
		if i > 0 && n != v.Shape[i] {
			return ErrUnsupported
		}
	}
	size, err := ByteSize(v.Type.Size, node.Chunks, 64<<20)
	if err != nil {
		return err
	}
	pipeline := encoder{2, 0}
	if node.Shuffle {
		pipeline[1]++
		pipeline = append(pipeline, 2, 0, 1, 0, 1, 0)
		pipeline.u32(v.Type.Size)
	}
	if node.Deflate != nil {
		if *node.Deflate < 0 || *node.Deflate > 9 {
			return ErrInvalid
		}
		pipeline[1]++
		pipeline = append(pipeline, 1, 0, 1, 0, 1, 0)
		pipeline.u32(uint64(*node.Deflate))
	}
	if pipeline[1] > 0 {
		if err := msgs.message(11, pipeline); err != nil {
			return err
		}
	}
	index := chunkIndex{size: size, filtered: pipeline[1] > 0, unlimited: node.Unlimited}
	if stream != nil {
		index = stream.index
		data = stream.tail
	}
	for len(data) > 0 {
		n := min(size, len(data))
		p := data[:n:n]
		data = data[n:]
		if n < size {
			padded := make([]byte, size)
			copy(padded, p)
			if node.Fill != nil {
				for i := n; i < size; i += len(node.Fill) {
					copy(padded[i:], node.Fill)
				}
			}
			p = padded
		}
		if err := w.storeChunk(node, &index, p); err != nil {
			return err
		}
	}
	layout, err := w.layout(node, index)
	if err != nil {
		return err
	}
	return msgs.message(8, layout)
}

func (w *writer) storeChunk(node *Node, index *chunkIndex, p []byte) error {
	if node.Shuffle {
		dst := make([]byte, len(p))
		width := int(node.Data.Type.Size)
		for i, b := range p {
			dst[(i%width)*(len(p)/width)+i/width] = b
		}
		p = dst
	}
	if node.Deflate != nil {
		var buf bytes.Buffer
		z, err := zlib.NewWriterLevel(&buf, *node.Deflate)
		if err != nil {
			return err
		}
		if _, err = z.Write(p); err != nil {
			return err
		}
		if err = z.Close(); err != nil {
			return err
		}
		p = buf.Bytes()
	}
	addr, err := w.emit(p)
	if err != nil {
		return err
	}
	index.entries = append(index.entries, chunkRef{addr, uint64(len(p)), 0})
	return nil
}

type chunkIndex struct {
	size                int
	filtered, unlimited bool
	entries             []chunkRef
}

func (idx chunkIndex) encoding() (kind, width byte) {
	if !idx.filtered {
		return 0, 8
	}
	// Layout v4 uses one extra byte beyond the uncompressed chunk size.
	return 1, byte(13 + (bits.Len(uint(idx.size))+7)/8)
}

func (idx chunkIndex) records(b encoder, first, n int) (encoder, error) {
	_, width := idx.encoding()
	for i := first; i < first+n; i++ {
		entry := chunkRef{addr: Undefined}
		if i < len(idx.entries) {
			entry = idx.entries[i]
		}
		b.u64(entry.addr)
		if idx.filtered {
			var err error
			b, err = AppendUint(b, int(width)-12, entry.size)
			if err != nil {
				return nil, err
			}
			b.u32(entry.mask)
		}
	}
	return b, nil
}

func (w *writer) layout(node *Node, idx chunkIndex) (encoder, error) {
	layout := encoder{4, 2, 0, byte(len(node.Chunks) + 1), 4}
	for _, n := range node.Chunks {
		layout.u32(n)
	}
	layout.u32(node.Data.Type.Size)
	addr := uint64(Undefined)
	var err error
	switch {
	case idx.unlimited:
		layout = append(layout, 4, 32, 4, 4, 16, 10)
		if len(idx.entries) > 0 {
			addr, err = w.extensibleIndex(idx)
		}
	case len(idx.entries) == 1:
		layout = append(layout, 1)
		addr = idx.entries[0].addr
		if idx.filtered {
			layout[2] = 2
			layout.u64(idx.entries[0].size)
			layout.u32(idx.entries[0].mask)
		}
	default:
		layout = append(layout, 3, 10)
		addr, err = w.fixedIndex(idx)
	}
	layout.u64(addr)
	return layout, err
}

func (w *writer) fixedIndex(idx chunkIndex) (uint64, error) {
	if len(idx.entries) > 1024 {
		return 0, ErrLimit
	}
	addr := w.end
	kind, width := idx.encoding()
	h := append(encoder("FAHD\x00"), kind, width, 10)
	h.u64(uint64(len(idx.entries)))
	h.u64(addr + 28)
	if _, err := w.emit(h.seal()); err != nil {
		return 0, err
	}
	b := append(encoder("FADB\x00"), kind)
	b.u64(addr)
	b, err := idx.records(b, 0, len(idx.entries))
	if err != nil {
		return 0, err
	}
	_, err = w.emit(b.seal())
	return addr, err
}

const maxDirectChunks = 244 // four inline entries plus six direct blocks

var directSizes = []int{16, 32, 32, 32, 64, 64}

func (w *writer) extensibleIndex(idx chunkIndex) (uint64, error) {
	if len(idx.entries) > maxDirectChunks {
		return 0, ErrLimit
	}
	addr := w.end
	kind, width := idx.encoding()
	b := append(encoder("EAIB\x00"), kind)
	b.u64(addr)
	b, err := idx.records(b, 0, 4)
	if err != nil {
		return 0, err
	}
	first := 4
	var blocks []byte
	var count uint64
	for i := range 31 {
		if first >= len(idx.entries) {
			b.u64(Undefined)
			continue
		}
		n := directSizes[i]
		b.u64(addr + 72 + 18 + 4*uint64(width) + 31*8 + uint64(len(blocks)))
		block := append(encoder("EADB\x00"), kind)
		block.u64(addr)
		// HDF5 encodes the data block offset relative to its doubling-table row.
		block.u32([]uint64{0, 48, 112, 144, 368, 432}[i])
		block, err = idx.records(block, first, n)
		if err != nil {
			return 0, err
		}
		blocks = append(blocks, block.seal()...)
		first += n
		count++
	}
	h := append(encoder("EAHD\x00"), kind, width, 32, 4, 16, 4, 10)
	for _, v := range []uint64{0, 0, count, uint64(len(blocks)), uint64(len(idx.entries)), uint64(first), addr + 72} {
		h.u64(v)
	}
	if _, err = w.emit(h.seal()); err != nil {
		return 0, err
	}
	if _, err = w.emit(b.seal()); err != nil {
		return 0, err
	}
	_, err = w.emit(blocks)
	return addr, err
}
