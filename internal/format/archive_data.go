package format

import (
	"errors"
	"math"
	"slices"
)

func (d *archiveDataset) each(visit func(Selection, *Values) error) error {
	return selections(d.ds.Space.Shape, d.block, func(s Selection) error {
		return d.read(s, visit)
	})
}

func (d *archiveDataset) read(s Selection, visit func(Selection, *Values) error) error {
	v, err := d.meta.Read(d.src, d.path, &s, 2*archiveLimit)
	if err == nil {
		return visit(s, v)
	}
	if !errors.Is(err, ErrLimit) {
		return err
	}
	for i, n := range s.Count {
		if n < 2 {
			continue
		}
		s.Count = slices.Clone(s.Count)
		s.Start = slices.Clone(s.Start)
		s.Count[i] = n / 2
		if err := d.read(s, visit); err != nil {
			return err
		}
		s.Start[i] += n / 2
		s.Count[i] = n - n/2
		return d.read(s, visit)
	}
	return err
}

func (w *writer) archiveContiguous(n *Node) (uint64, uint64, error) {
	total, err := ByteSize(n.Data.Type.Size, n.Data.Shape, math.MaxInt)
	if err != nil || total == 0 {
		return Undefined, 0, err
	}
	if uint64(total) > math.MaxInt64-w.end {
		return 0, 0, ErrLimit
	}
	start := w.end
	w.end += uint64(total)
	pos := start
	err = n.archive.each(func(_ Selection, v *Values) error {
		data, err := w.pack(v)
		if err != nil {
			return err
		}
		if err = w.materializeFill(n, data); err != nil {
			return err
		}
		if err = w.writeAt(data, pos); err != nil {
			return err
		}
		pos += uint64(len(data))
		return nil
	})
	if err == nil && pos-start != uint64(total) {
		err = ErrInvalid
	}
	return start, uint64(total), err
}

func (w *writer) archiveChunks(n *Node, idx *chunkIndex) error {
	return selections(n.Data.Shape, n.Chunks, func(tile Selection) error {
		buf := make([]byte, idx.size)
		repeatFill(buf, n.Fill)
		err := n.archive.read(tile, func(s Selection, v *Values) error {
			b, err := w.pack(v)
			if err != nil {
				return err
			}
			var scatter func(int, []byte)
			scatter = func(axis int, dst []byte) {
				step := len(dst) / int(n.Chunks[axis])
				dst = dst[int(s.Start[axis]-tile.Start[axis])*step:]
				if axis == len(n.Chunks)-1 {
					count := int(s.Count[axis]) * step
					copy(dst[:count], b[:count])
					b = b[count:]
					return
				}
				for range s.Count[axis] {
					scatter(axis+1, dst[:step])
					dst = dst[step:]
				}
			}
			scatter(0, buf)
			return nil
		})
		if err != nil {
			return err
		}
		return w.storeChunk(n, idx, buf)
	})
}
