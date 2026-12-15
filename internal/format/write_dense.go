package format

import (
	"cmp"
	"math"
	"slices"
)

// Each collection transitions independently. Even one entry needs dense
// storage if its encoded body cannot fit an object header message.
func (w *writer) collection(msgs *messages, objects []heapObject, attrs bool, order []string) error {
	infoID, messageID := byte(2), byte(6)
	if attrs {
		infoID, messageID = 21, 12
	}
	if order != nil {
		if len(order) != len(objects) {
			return ErrInvalid
		}
		byName := make(map[string]heapObject, len(objects))
		for _, obj := range objects {
			byName[obj.name] = obj
		}
		for i, name := range order {
			obj, ok := byName[name]
			if !ok {
				return ErrInvalid
			}
			delete(byName, name)
			if attrs {
				obj.position = uint32(i)
			} else {
				// Creation order follows the optional explicit link type.
				at := 2
				if obj.body[1]&8 != 0 {
					at++
				}
				b := slices.Clone(obj.body[:at])
				b[1] |= 4
				b.u64(uint64(i))
				obj.body = append(b, obj.body[at:]...)
			}
			objects[i] = obj
		}
	}
	dense := len(objects) > 8 || slices.ContainsFunc(objects, func(obj heapObject) bool { return len(obj.body) > math.MaxUint16 })
	heap, index := uint64(Undefined), uint64(Undefined)
	orderIndex := uint64(Undefined)
	if dense {
		var err error
		heap, err = w.writeHeap(objects, attrs)
		if err != nil {
			return err
		}
		if order != nil {
			orderIndex, err = w.orderIndex(objects, attrs)
			if err != nil {
				return err
			}
		}
		index, err = w.nameIndex(objects, attrs, order != nil)
		if err != nil {
			return err
		}
	}
	info := encoder{0, 0}
	if order != nil {
		info[1] = 3
		if attrs {
			info.u16(uint64(len(order)))
		} else {
			info.u64(uint64(len(order)))
		}
	}
	info.u64(heap)
	info.u64(index)
	if order != nil {
		info.u64(orderIndex)
	}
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

func (w *writer) orderIndex(objects []heapObject, attrs bool) (uint64, error) {
	var records encoder
	for i, obj := range objects {
		if attrs {
			records = append(records, obj.id...)
			records = append(records, 0)
			records.u32(uint64(i))
		} else {
			records.u64(uint64(i))
			records = append(records, obj.id...)
		}
	}
	if attrs {
		return w.writeTree(9, 13, records)
	}
	return w.writeTree(6, 15, records)
}

func (w *writer) nameIndex(objects []heapObject, attrs, tracked bool) (uint64, error) {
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
			if tracked {
				records.u32(uint64(obj.position))
			} else {
				records.u32(math.MaxUint32)
			}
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
