package format

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"
)

func TestPackedFields(t *testing.T) {
	// A 24-bit length, an absent 32-bit address and a 16-bit address.
	wire := []byte{0x56, 0x34, 0x12, 0xff, 0xff, 0xff, 0xff, 0xfe, 0xff}
	c := Cursor{Path: "/ms", Offset: 512, Data: wire}
	n, err := c.Uint(3)
	if err != nil || n != 0x123456 {
		t.Fatal(n, err)
	}
	for _, field := range []struct {
		width int
		addr  uint64
	}{{4, Undefined}, {2, 65534}} {
		addr, err := c.Address(field.width)
		if err != nil || addr != field.addr {
			t.Fatal(addr, err)
		}
	}
	_, err = c.Uint(1)
	var at *Error
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.As(err, &at) || at.Offset != 521 || at.Path != "/ms" {
		t.Fatal(err)
	}
	dst, err := AppendUint(nil, 3, n)
	if err != nil {
		t.Fatal(err)
	}
	dst, err = AppendAddress(dst, 4, Undefined)
	if err != nil {
		t.Fatal(err)
	}
	dst, err = AppendAddress(dst, 2, 65534)
	if err != nil || !bytes.Equal(dst, wire) {
		t.Fatalf("%x %v", dst, err)
	}
	if _, err := AppendAddress(nil, 2, 65535); !errors.Is(err, ErrInvalid) {
		t.Fatal("address aliases undefined", err)
	}
	if _, err := AppendUint(nil, 2, 65535); err != nil {
		t.Fatal("all-ones length is representable", err)
	}
}

func TestBounds(t *testing.T) {
	s := Source{Reader: bytes.NewReader([]byte("abc")), Size: 4, Limit: 3}
	for _, tc := range []struct {
		off, n uint64
		want   error
	}{
		{0, 4, ErrLimit}, {3, 2, io.ErrUnexpectedEOF}, {2, 2, io.ErrUnexpectedEOF},
		{math.MaxUint64, 2, io.ErrUnexpectedEOF}, {1, math.MaxUint64, io.ErrUnexpectedEOF},
	} {
		if _, err := s.Read("/pda", tc.off, tc.n); !errors.Is(err, tc.want) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	s.Size = math.MaxUint64
	if _, err := s.Read("/", math.MaxInt64, 1); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dims []uint64
		want int
		err  error
	}{
		{nil, 8, nil}, {[]uint64{128, 2}, 2048, nil}, {[]uint64{129, 2}, 0, ErrLimit},
		{[]uint64{math.MaxUint64, 0}, 0, nil}, {[]uint64{1 << 62, 4}, 0, ErrLimit},
	} {
		n, err := ByteSize(8, tc.dims, 2048)
		if n != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%v: %d %v", tc.dims, n, err)
		}
	}
}

func FuzzFields(f *testing.F) {
	f.Add([]byte{1, 2, 3}, 3, uint64(0))
	f.Add(bytes.Repeat([]byte{255}, 8), 8, uint64(0))
	f.Add([]byte{0}, 1, uint64(math.MaxUint64))
	f.Add([]byte{}, 16, uint64(0))
	f.Fuzz(func(t *testing.T, b []byte, width int, pos uint64) {
		c := Cursor{Path: "/", Data: b, Offset: pos}
		addr, err := c.Address(width)
		valid := width >= 1 && width <= 8 && width <= len(b) && uint64(width) <= math.MaxUint64-pos
		if !valid {
			if err == nil || c.Offset != pos || len(c.Data) != len(b) {
				t.Fatal("invalid field consumed")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		out, err := AppendAddress(nil, width, addr)
		if err != nil || !bytes.Equal(out, b[:width]) || c.Offset != pos+uint64(width) {
			t.Fatal(addr, err)
		}
	})
}
