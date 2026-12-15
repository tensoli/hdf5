package format

import (
	"encoding/binary"
	"math"
)

const maxManaged = 4096

type heapObject struct {
	name     string
	body     encoder
	id       encoder
	hash     uint32
	position uint32
}

// Write an unfiltered heap. Size the table for this complete batch, using
// only its first two equal-size rows. Growing an existing heap isn't needed
// for fresh files or append-only metadata snapshots.
func (w *writer) writeHeap(objects []heapObject, attrs bool) (uint64, error) {
	offBytes, start := 4, 512
	if attrs {
		offBytes, start = 5, 1024
	}
	header := 17 + offBytes
	managedBytes, managedCount := uint64(0), uint64(0)
	for _, obj := range objects {
		if len(obj.body) <= maxManaged {
			managedBytes += uint64(len(obj.body))
			managedCount++
		}
	}
	for start < 8192 && uint64(start-header) < managedBytes {
		start *= 2
	}
	if w.end > math.MaxInt64-146 {
		return 0, ErrLimit
	}
	addr := w.end
	w.end += 146
	var hugeRecords encoder
	var hugeBytes, hugeCount uint64
	var blocks []uint64
	var block encoder
	flush := func() error {
		if block == nil {
			return nil
		}
		block = append(block, make([]byte, start-len(block))...)
		binary.LittleEndian.PutUint32(block[header-4:], Checksum(block))
		a, err := w.emit(block)
		if err != nil {
			return err
		}
		blocks = append(blocks, a)
		return nil
	}
	for i := range objects {
		obj := &objects[i]
		n := uint64(len(obj.body))
		if n > maxManaged {
			a, err := w.emit(obj.body)
			if err != nil {
				return 0, err
			}
			hugeCount++
			hugeBytes += n
			hugeRecords.u64(a)
			hugeRecords.u64(n)
			hugeRecords.u64(hugeCount)
			obj.id, err = AppendUint(encoder{0x10}, offBytes+2, hugeCount)
			if err != nil {
				return 0, err
			}
			continue
		}
		if block == nil || len(block)+len(obj.body) > start {
			if err := flush(); err != nil {
				return 0, err
			}
			block = encoder("FHDB\x00")
			block.u64(addr)
			var err error
			block, err = AppendUint(block, offBytes, uint64(len(blocks))*uint64(start))
			if err != nil {
				return 0, err
			}
			block.u32(0)
		}
		offset := uint64(len(blocks))*uint64(start) + uint64(len(block))
		var err error
		obj.id, err = AppendUint(encoder{0}, offBytes, offset)
		if err != nil {
			return 0, err
		}
		obj.id.u16(n)
		block = append(block, obj.body...)
	}
	if err := flush(); err != nil {
		return 0, err
	}
	hugeIndex := uint64(Undefined)
	if hugeCount != 0 {
		var err error
		hugeIndex, err = w.writeTree(1, 24, hugeRecords)
		if err != nil {
			return 0, err
		}
	}
	root, rows, width := uint64(Undefined), 0, 4
	slots := len(blocks)
	if slots == 1 {
		root = blocks[0]
	} else if slots > 1 {
		for slots > 2*width {
			width *= 2
			if width > math.MaxUint16 {
				return 0, ErrLimit
			}
		}
		rows = (slots + width - 1) / width
		slots = rows * width
		table := encoder("FHIB\x00")
		table.u64(addr)
		table = append(table, make([]byte, offBytes)...)
		for i := range slots {
			child := uint64(Undefined)
			if i < len(blocks) {
				child = blocks[i]
			}
			table.u64(child)
		}
		var err error
		root, err = w.emit(table.seal())
		if err != nil {
			return 0, err
		}
	}
	h := encoder("FRHP\x00")
	h.u16(uint64(offBytes + 3))
	h.u16(0)         // no filters
	h = append(h, 2) // direct-block checksums
	h.u32(maxManaged)
	h.u64(hugeCount)
	h.u64(hugeIndex)
	h.u64(uint64(slots*(start-header)) - managedBytes)
	h.u64(Undefined) // no persisted free-space manager
	h.u64(uint64(slots * start))
	h.u64(uint64(len(blocks) * start))
	h.u64(uint64(len(blocks) * start))
	h.u64(managedCount)
	h.u64(hugeBytes)
	h.u64(hugeCount)
	h.u64(0)
	h.u64(0)
	h.u16(uint64(width))
	h.u64(uint64(start))
	h.u64(65536)
	h.u16(uint64(offBytes * 8))
	h.u16(1)
	h.u64(root)
	h.u16(uint64(rows))
	return addr, w.writeAt(h.seal(), addr)
}
