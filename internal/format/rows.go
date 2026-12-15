package format

import (
	"fmt"
	"io"
	"math"
)

// RowSource supplies packed file-order rows. Offset and Stride are in
// bytes. Zero stride selects consecutive rows. Reader stays caller-owned.
type RowSource struct {
	Reader         io.ReaderAt
	Offset, Stride uint64
}

func (src RowSource) stride(rows, w uint64) (uint64, error) {
	stride := src.Stride
	if stride == 0 {
		stride = w
	}
	if src.Reader == nil || stride < w || w == 0 {
		return 0, ErrInvalid
	}
	if w > math.MaxInt64 || src.Offset > math.MaxInt64-w || rows > 0 && rows-1 > (math.MaxInt64-w-src.Offset)/stride {
		return 0, ErrLimit
	}
	return stride, nil
}

func (src RowSource) readSpan(b []byte, relative uint64) error {
	offset := src.Offset + relative
	got, err := src.Reader.ReadAt(b, int64(offset))
	if got != len(b) || err != nil && err != io.EOF {
		if err == nil || err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return fmt.Errorf("read rows at byte %d: %w", offset, err)
	}
	return nil
}

// copyRows gathers interleaved columns into one output block at a time.
// A chunked destination receives a full, padded final block.
func (src RowSource) copyRows(node *Node, chunk int, emit func([]byte) error) error {
	v := node.Data
	width, err := ByteSize(v.Type.Size, v.Shape[1:], 64<<20)
	if err != nil {
		return err
	}
	rows := v.Shape[0]
	if rows == 0 || width == 0 {
		return nil
	}
	w := uint64(width)
	stride, err := src.stride(rows, w)
	if err != nil {
		return err
	}
	block := chunk
	if block == 0 {
		block = max(1, (1<<20)/width) * width
	}
	buf := make([]byte, block)
	var scratch []byte
	if stride != w {
		n := min(uint64(block/width), 1+(max(1<<20, w)-w)/stride)
		scratch = make([]byte, (n-1)*stride+w)
	}
	for first := uint64(0); first < rows; {
		n := min(rows-first, uint64(block/width))
		dst := buf[:n*w]
		for done := uint64(0); done < n; {
			k := n - done
			b := dst[done*w:]
			if scratch != nil {
				k = min(k, 1+(uint64(len(scratch))-w)/stride)
				b = scratch[:(k-1)*stride+w]
			}
			if err := src.readSpan(b, (first+done)*stride); err != nil {
				return err
			}
			if scratch != nil {
				for i := range k {
					copy(dst[(done+i)*w:], b[i*stride:i*stride+w])
				}
			}
			done += k
		}
		if chunk != 0 && len(dst) < chunk {
			tail := buf[len(dst):]
			repeatFill(tail, node.Fill)
			dst = buf
		}
		if err := emit(dst); err != nil {
			return err
		}
		first += n
	}
	return nil
}
