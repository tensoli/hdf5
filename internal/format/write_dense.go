package format

import (
	"cmp"
	"math"
	"slices"
)

// Each collection transitions independently. Even one entry needs dense
// storage if its encoded body cannot fit an object header message.
func (w *writer) collection(msgs *encoder, objects []heapObject, attrs bool) error {
	infoID, messageID := byte(2), byte(6)
	if attrs {
		infoID, messageID = 21, 12
	}
	dense := len(objects) > 8 || slices.ContainsFunc(objects, func(obj heapObject) bool { return len(obj.body) > math.MaxUint16 })
	heap, index := uint64(Undefined), uint64(Undefined)
	if dense {
		var err error
		heap, err = w.writeHeap(objects, attrs)
		if err != nil {
			return err
		}
		index, err = w.nameIndex(objects, attrs)
		if err != nil {
			return err
		}
	}
	info := encoder{0, 0}
	info.u64(heap)
	info.u64(index)
	if err := msgs.message(infoID, info); err != nil {
		return err
	}
	if !dense {
		for _, obj := range objects {
			if err := msgs.message(messageID, obj.body); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *writer) nameIndex(objects []heapObject, attrs bool) (uint64, error) {
	for i := range objects {
		objects[i].hash = Checksum([]byte(objects[i].name))
	}
	slices.SortFunc(objects, func(a, b heapObject) int {
		if c := cmp.Compare(a.hash, b.hash); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})
	var records encoder
	for _, obj := range objects {
		if attrs {
			records = append(records, obj.id...)
			records = append(records, 0) // not shared
			records.u32(math.MaxUint32)  // no creation order
			records.u32(uint64(obj.hash))
		} else {
			records.u32(uint64(obj.hash))
			records = append(records, obj.id...)
		}
	}
	if attrs {
		return w.writeTree(8, 17, records)
	}
	return w.writeTree(5, 11, records)
}
