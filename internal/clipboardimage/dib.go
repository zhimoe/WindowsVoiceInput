package clipboardimage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math/bits"
)

const (
	bitmapInfoHeaderSize = 40
	bitmapV4HeaderSize   = 108
	biRGB                = 0
	biBitFields          = 3
	biAlphaBitFields     = 6
)

func PNGFromDIB(dib []byte) ([]byte, error) {
	if len(dib) < bitmapInfoHeaderSize {
		return nil, errors.New("clipboard DIB header is incomplete")
	}
	headerSize := int(binary.LittleEndian.Uint32(dib[0:4]))
	if headerSize < bitmapInfoHeaderSize || headerSize > len(dib) {
		return nil, fmt.Errorf("unsupported clipboard DIB header size %d", headerSize)
	}
	width := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawHeight := int32(binary.LittleEndian.Uint32(dib[8:12]))
	planes := binary.LittleEndian.Uint16(dib[12:14])
	bitCount := binary.LittleEndian.Uint16(dib[14:16])
	compression := binary.LittleEndian.Uint32(dib[16:20])
	if width <= 0 || rawHeight == 0 {
		return nil, errors.New("clipboard DIB has invalid dimensions")
	}
	if planes != 1 || (bitCount != 24 && bitCount != 32) {
		return nil, fmt.Errorf("unsupported clipboard DIB format: planes=%d bit_count=%d", planes, bitCount)
	}
	if compression != biRGB && compression != biBitFields && compression != biAlphaBitFields {
		return nil, fmt.Errorf("unsupported clipboard DIB compression %d", compression)
	}
	if bitCount == 24 && compression != biRGB {
		return nil, errors.New("compressed 24-bit clipboard DIB is unsupported")
	}

	height := int(rawHeight)
	topDown := height < 0
	if topDown {
		height = -height
	}
	if height <= 0 || int64(width)*int64(height) > 40_000_000 {
		return nil, errors.New("clipboard image dimensions are too large")
	}

	pixelOffset := headerSize
	redMask, greenMask, blueMask, alphaMask := uint32(0x00ff0000), uint32(0x0000ff00), uint32(0x000000ff), uint32(0)
	if compression == biBitFields || compression == biAlphaBitFields {
		maskOffset := bitmapInfoHeaderSize
		maskBytes := 12
		if compression == biAlphaBitFields {
			maskBytes = 16
		}
		if headerSize == bitmapInfoHeaderSize {
			if len(dib) < headerSize+maskBytes {
				return nil, errors.New("clipboard DIB color masks are incomplete")
			}
			pixelOffset += maskBytes
		} else if headerSize < bitmapV4HeaderSize {
			return nil, fmt.Errorf("unsupported clipboard DIB bitfield header size %d", headerSize)
		}
		redMask = binary.LittleEndian.Uint32(dib[maskOffset : maskOffset+4])
		greenMask = binary.LittleEndian.Uint32(dib[maskOffset+4 : maskOffset+8])
		blueMask = binary.LittleEndian.Uint32(dib[maskOffset+8 : maskOffset+12])
		if maskBytes == 16 || headerSize >= bitmapV4HeaderSize {
			alphaMask = binary.LittleEndian.Uint32(dib[maskOffset+12 : maskOffset+16])
		}
	}
	colorCount := int(binary.LittleEndian.Uint32(dib[32:36]))
	if colorCount > (len(dib)-pixelOffset)/4 {
		return nil, errors.New("clipboard DIB color table is incomplete")
	}
	pixelOffset += colorCount * 4

	bytesPerPixel := int(bitCount / 8)
	rowStride := (width*bytesPerPixel + 3) &^ 3
	pixelBytes := int64(rowStride) * int64(height)
	if pixelOffset < 0 || pixelBytes > int64(len(dib)-pixelOffset) {
		return nil, errors.New("clipboard DIB pixel data is incomplete")
	}

	output := image.NewNRGBA(image.Rect(0, 0, width, height))
	anyAlpha := false
	for y := range height {
		sourceY := y
		if !topDown {
			sourceY = height - 1 - y
		}
		row := dib[pixelOffset+sourceY*rowStride:]
		for x := range width {
			source := row[x*bytesPerPixel:]
			destination := output.Pix[y*output.Stride+x*4:]
			if bitCount == 24 {
				destination[0], destination[1], destination[2], destination[3] = source[2], source[1], source[0], 0xff
				continue
			}
			pixel := binary.LittleEndian.Uint32(source[:4])
			destination[0] = maskValue(pixel, redMask)
			destination[1] = maskValue(pixel, greenMask)
			destination[2] = maskValue(pixel, blueMask)
			destination[3] = 0xff
			if alphaMask != 0 {
				destination[3] = maskValue(pixel, alphaMask)
				anyAlpha = anyAlpha || destination[3] != 0
			}
		}
	}
	if alphaMask != 0 && !anyAlpha {
		for index := 3; index < len(output.Pix); index += 4 {
			output.Pix[index] = 0xff
		}
	}

	var encoded bytes.Buffer
	if err := png.Encode(&encoded, output); err != nil {
		return nil, fmt.Errorf("encode clipboard image as PNG: %w", err)
	}
	return encoded.Bytes(), nil
}

func maskValue(pixel, mask uint32) uint8 {
	if mask == 0 {
		return 0
	}
	shift := bits.TrailingZeros32(mask)
	maximum := mask >> shift
	value := (pixel & mask) >> shift
	return uint8((uint64(value)*255 + uint64(maximum)/2) / uint64(maximum))
}
