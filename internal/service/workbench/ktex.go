package workbench

import (
	"encoding/binary"
	"fmt"
	"image"
	"math"
)

// decodeKTEX decodes the first mipmap of a Klei KTEX texture into RGBA pixels.
// DST ships its atlas textures as DXT1/DXT3/DXT5; raw RGB/RGBA variants are
// accepted as well. Rows remain in the file order (bottom-up for DST atlases);
// cropFrame flips each cropped icon into display order.
func decodeKTEX(data []byte) (*image.NRGBA, error) {
	if len(data) < 18 || string(data[:4]) != "KTEX" {
		return nil, fmt.Errorf("not a KTEX texture")
	}
	header := binary.LittleEndian.Uint32(data[4:8])
	compression := int((header >> 4) & 0x1F)
	mipmapCount := int((header >> 13) & 0x1F)
	if mipmapCount < 1 || mipmapCount > 32 {
		return nil, fmt.Errorf("invalid KTEX mipmap count %d", mipmapCount)
	}
	if len(data) < 8+mipmapCount*10 {
		return nil, fmt.Errorf("truncated KTEX mipmap metadata")
	}
	width := int(binary.LittleEndian.Uint16(data[8:10]))
	height := int(binary.LittleEndian.Uint16(data[10:12]))
	payloadSize := int(binary.LittleEndian.Uint32(data[14:18]))
	if width < 1 || height < 1 || width > 4096 || height > 4096 {
		return nil, fmt.Errorf("unsupported KTEX size %dx%d", width, height)
	}
	offset := 8 + mipmapCount*10
	if offset+payloadSize > len(data) || payloadSize < 0 {
		return nil, fmt.Errorf("truncated KTEX pixel data")
	}
	payload := data[offset : offset+payloadSize]
	switch compression {
	case 0:
		return decodeDXT(payload, width, height, dxt1Mode)
	case 1:
		return decodeDXT(payload, width, height, dxt3Mode)
	case 2:
		return decodeDXT(payload, width, height, dxt5Mode)
	case 4:
		if len(payload) < width*height*4 {
			return nil, fmt.Errorf("truncated RGBA payload")
		}
		img := image.NewNRGBA(image.Rect(0, 0, width, height))
		copy(img.Pix, payload[:width*height*4])
		return img, nil
	case 5:
		if len(payload) < width*height*3 {
			return nil, fmt.Errorf("truncated RGB payload")
		}
		img := image.NewNRGBA(image.Rect(0, 0, width, height))
		for i := 0; i < width*height; i++ {
			img.Pix[i*4] = payload[i*3]
			img.Pix[i*4+1] = payload[i*3+1]
			img.Pix[i*4+2] = payload[i*3+2]
			img.Pix[i*4+3] = 0xFF
		}
		return img, nil
	default:
		return nil, fmt.Errorf("unsupported KTEX compression %d", compression)
	}
}

type dxtMode int

const (
	dxt1Mode dxtMode = iota
	dxt3Mode
	dxt5Mode
)

func rgb565(value uint16) (byte, byte, byte) {
	r5 := int((value >> 11) & 0x1F)
	g6 := int((value >> 5) & 0x3F)
	b5 := int(value & 0x1F)
	return byte((r5*255 + 15) / 31), byte((g6*255 + 31) / 63), byte((b5*255 + 15) / 31)
}

func decodeDXT(data []byte, width, height int, mode dxtMode) (*image.NRGBA, error) {
	blockBytes := 8
	if mode == dxt5Mode {
		blockBytes = 16
	}
	blocksWide := (width + 3) / 4
	blocksHigh := (height + 3) / 4
	needed := blocksWide * blocksHigh * blockBytes
	if len(data) < needed {
		return nil, fmt.Errorf("truncated DXT payload: need %d have %d", needed, len(data))
	}
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for by := 0; by < blocksHigh; by++ {
		for bx := 0; bx < blocksWide; bx++ {
			block := data[(by*blocksWide+bx)*blockBytes : (by*blocksWide+bx+1)*blockBytes]
			var alpha [16]byte
			var colorBlock []byte
			transparent := false
			switch mode {
			case dxt5Mode:
				decodeBC3Alpha(block[:8], &alpha)
				colorBlock = block[8:16]
			case dxt3Mode:
				for i := 0; i < 8; i++ {
					alpha[i*2] = (block[i] & 0x0F) * 17
					alpha[i*2+1] = (block[i] >> 4) * 17
				}
				colorBlock = block[8:16]
			default:
				for i := range alpha {
					alpha[i] = 0xFF
				}
				colorBlock = block[:8]
				transparent = true
			}
			c0 := binary.LittleEndian.Uint16(colorBlock[0:2])
			c1 := binary.LittleEndian.Uint16(colorBlock[2:4])
			var palette [4][3]byte
			palette[0][0], palette[0][1], palette[0][2] = rgb565(c0)
			palette[1][0], palette[1][1], palette[1][2] = rgb565(c1)
			c0r, c0g, c0b := palette[0][0], palette[0][1], palette[0][2]
			c1r, c1g, c1b := palette[1][0], palette[1][1], palette[1][2]
			if c0 > c1 {
				palette[2] = [3]byte{byte((2*int(c0r) + int(c1r)) / 3), byte((2*int(c0g) + int(c1g)) / 3), byte((2*int(c0b) + int(c1b)) / 3)}
				palette[3] = [3]byte{byte((int(c0r) + 2*int(c1r)) / 3), byte((int(c0g) + 2*int(c1g)) / 3), byte((int(c0b) + 2*int(c1b)) / 3)}
			} else {
				palette[2] = [3]byte{byte((int(c0r) + int(c1r)) / 2), byte((int(c0g) + int(c1g)) / 2), byte((int(c0b) + int(c1b)) / 2)}
				palette[3] = [3]byte{0, 0, 0}
			}
			indices := binary.LittleEndian.Uint32(colorBlock[4:8])
			for py := 0; py < 4; py++ {
				y := by*4 + py
				if y >= height {
					continue
				}
				for px := 0; px < 4; px++ {
					x := bx*4 + px
					if x >= width {
						continue
					}
					pixel := py*4 + px
					colorIndex := (indices >> (2 * pixel)) & 0x3
					color := palette[colorIndex]
					a := alpha[pixel]
					if transparent && c0 <= c1 && colorIndex == 3 {
						a = 0
					}
					offset := y*img.Stride + x*4
					img.Pix[offset] = color[0]
					img.Pix[offset+1] = color[1]
					img.Pix[offset+2] = color[2]
					img.Pix[offset+3] = a
				}
			}
		}
	}
	return img, nil
}

func decodeBC3Alpha(block []byte, out *[16]byte) {
	a0, a1 := block[0], block[1]
	var palette [8]byte
	palette[0], palette[1] = a0, a1
	if a0 > a1 {
		for i := 1; i <= 6; i++ {
			palette[i+1] = byte(((7-i)*int(a0) + i*int(a1)) / 7)
		}
	} else {
		for i := 1; i <= 4; i++ {
			palette[i+1] = byte(((5-i)*int(a0) + i*int(a1)) / 5)
		}
		palette[6] = 0
		palette[7] = 0xFF
	}
	indices := uint64(block[2]) | uint64(block[3])<<8 | uint64(block[4])<<16 |
		uint64(block[5])<<24 | uint64(block[6])<<32 | uint64(block[7])<<40
	for i := 0; i < 16; i++ {
		out[i] = palette[(indices>>(3*i))&0x7]
	}
}

func cropFrame(source *image.NRGBA, uv [4]float64) *image.NRGBA {
	width, height := source.Bounds().Dx(), source.Bounds().Dy()
	x1 := int(math.Round(uv[0]*float64(width) - 0.5))
	x2 := int(math.Round(uv[1]*float64(width) + 0.5))
	y1 := int(math.Round(uv[2]*float64(height) - 0.5))
	y2 := int(math.Round(uv[3]*float64(height) + 0.5))
	x1 = max(0, min(width, x1))
	x2 = max(x1+1, min(width, x2))
	y1 = max(0, min(height, y1))
	y2 = max(y1+1, min(height, y2))
	dst := image.NewNRGBA(image.Rect(0, 0, x2-x1, y2-y1))
	dstW, dstH := dst.Bounds().Dx(), dst.Bounds().Dy()
	for y := 0; y < dstH; y++ {
		srcY := y2 - 1 - y
		srcRow := srcY*source.Stride + x1*4
		dstRow := y * dst.Stride
		copy(dst.Pix[dstRow:dstRow+dstW*4], source.Pix[srcRow:srcRow+dstW*4])
	}
	return dst
}
