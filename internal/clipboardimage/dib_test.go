package clipboardimage

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestPNGFromBottomUp24BitDIB(t *testing.T) {
	dib := make([]byte, 40+8)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], 2)
	binary.LittleEndian.PutUint32(dib[8:12], 1)
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 24)
	copy(dib[40:], []byte{
		0x00, 0x00, 0xff,
		0x00, 0xff, 0x00,
		0x00, 0x00,
	})

	encoded, err := PNGFromDIB(dib)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	red := decoded.At(0, 0)
	r, g, b, _ := red.RGBA()
	if r != 0xffff || g != 0 || b != 0 {
		t.Fatalf("first pixel = (%d, %d, %d), want red", r, g, b)
	}
	green := decoded.At(1, 0)
	r, g, b, _ = green.RGBA()
	if r != 0 || g != 0xffff || b != 0 {
		t.Fatalf("second pixel = (%d, %d, %d), want green", r, g, b)
	}
}

func TestPNGFromTopDown32BitDIB(t *testing.T) {
	dib := make([]byte, 44)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], 1)
	binary.LittleEndian.PutUint32(dib[8:12], ^uint32(0))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	copy(dib[40:], []byte{0xff, 0x00, 0x00, 0x00})

	encoded, err := PNGFromDIB(dib)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := decoded.At(0, 0).RGBA()
	if r != 0 || g != 0 || b != 0xffff || a != 0xffff {
		t.Fatalf("pixel = (%d, %d, %d, %d), want opaque blue", r, g, b, a)
	}
}

func TestPNGFromV5BitFieldsTreatsUnusedAlphaAsOpaque(t *testing.T) {
	dib := make([]byte, 128)
	binary.LittleEndian.PutUint32(dib[0:4], 124)
	binary.LittleEndian.PutUint32(dib[4:8], 1)
	binary.LittleEndian.PutUint32(dib[8:12], 1)
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], biBitFields)
	binary.LittleEndian.PutUint32(dib[40:44], 0x00ff0000)
	binary.LittleEndian.PutUint32(dib[44:48], 0x0000ff00)
	binary.LittleEndian.PutUint32(dib[48:52], 0x000000ff)
	binary.LittleEndian.PutUint32(dib[52:56], 0xff000000)
	copy(dib[124:], []byte{0x00, 0x00, 0xff, 0x00})

	encoded, err := PNGFromDIB(dib)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := decoded.At(0, 0).RGBA()
	if r != 0xffff || g != 0 || b != 0 || a != 0xffff {
		t.Fatalf("pixel = (%d, %d, %d, %d), want opaque red", r, g, b, a)
	}
}
