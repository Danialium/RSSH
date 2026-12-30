//go:build ignore

// gen_icons.go regenerates the RSSH tray/application icons with zero external tooling.
// Run from the repository root: go run ./internal/uiapp/gen_icons.go
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func smoothstep(e0, e1, x float64) float64 {
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3 - 2*t)
}

// roundedBoxSDF returns the signed distance to a rounded rectangle centered at the origin.
func roundedBoxSDF(px, py, hx, hy, r float64) float64 {
	qx := math.Abs(px) - hx + r
	qy := math.Abs(py) - hy + r
	ax := math.Max(qx, 0)
	ay := math.Max(qy, 0)
	return math.Hypot(ax, ay) + math.Min(math.Max(qx, qy), 0) - r
}

func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	wx, wy := px-ax, py-ay
	l2 := vx*vx + vy*vy
	t := 0.0
	if l2 > 0 {
		t = clamp01((wx*vx + wy*vy) / l2)
	}
	dx := px - (ax + t*vx)
	dy := py - (ay + t*vy)
	return math.Hypot(dx, dy)
}

func renderMaster() *image.NRGBA {
	const S = 1024
	img := image.NewNRGBA(image.Rect(0, 0, S, S))
	for y := 0; y < S; y++ {
		fy := (float64(y) + 0.5) / S
		for x := 0; x < S; x++ {
			fx := (float64(x) + 0.5) / S
			// Background rounded square.
			sdf := roundedBoxSDF((fx-0.5)*S, (fy-0.5)*S, 0.47*S, 0.47*S, 0.115*S)
			bgA := clamp01(0.5 - sdf)
			if bgA <= 0 {
				continue
			}
			// Vertical indigo gradient.
			top := [3]float64{99, 102, 241}   // #6366f1
			bottom := [3]float64{67, 56, 202} // #4338ca
			r := top[0] + (bottom[0]-top[0])*(fy*0.85)
			g := top[1] + (bottom[1]-top[1])*(fy*0.85)
			b := top[2] + (bottom[2]-top[2])*(fy*0.85)

			// Cyan radial glow in the upper-right corner.
			dx, dy := fx-0.82, fy-0.16
			glow := math.Exp(-(dx*dx+dy*dy)/(2*0.24*0.24)) * 0.55
			r = r*(1-glow) + 34*glow
			g = g*(1-glow) + 211*glow
			b = b*(1-glow) + 238*glow

			// Subtle inner top highlight.
			hl := smoothstep(0.05, 0.0, fy) * 0.14
			r += (255 - r) * hl
			g += (255 - g) * hl
			b += (255 - b) * hl

			// Foreground terminal prompt: >_
			const halfW = 0.043 * S
			d1 := distToSegment(fx*S, fy*S, 0.285*S, 0.325*S, 0.475*S, 0.5*S)
			d2 := distToSegment(fx*S, fy*S, 0.475*S, 0.5*S, 0.285*S, 0.675*S)
			d3 := distToSegment(fx*S, fy*S, 0.565*S, 0.675*S, 0.735*S, 0.675*S)
			chevron := clamp01(halfW + 0.85 - math.Min(d1, d2))
			underscore := clamp01(halfW + 0.85 - d3)

			// White chevron.
			r = r*(1-chevron*0.97) + 255*chevron*0.97
			g = g*(1-chevron*0.97) + 255*chevron*0.97
			b = b*(1-chevron*0.97) + 255*chevron*0.97
			// Light cyan underscore.
			r = r*(1-underscore) + 125*underscore
			g = g*(1-underscore) + 240*underscore
			b = b*(1-underscore) + 255*underscore

			a := bgA * 255
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(clamp01(r/255) * 255),
				G: uint8(clamp01(g/255) * 255),
				B: uint8(clamp01(b/255) * 255),
				A: uint8(clamp01(a/255) * 255),
			})
		}
	}
	return img
}

func downsample(src *image.NRGBA, size int) *image.NRGBA {
	sw := src.Bounds().Dx()
	factor := sw / size
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var sr, sg, sb, sa float64
			n := float64(factor * factor)
			for dy := 0; dy < factor; dy++ {
				for dx := 0; dx < factor; dx++ {
					c := src.NRGBAAt(x*factor+dx, y*factor+dy)
					a := float64(c.A) / 255
					sr += float64(c.R) * a
					sg += float64(c.G) * a
					sb += float64(c.B) * a
					sa += a
				}
			}
			out := color.NRGBA{}
			if sa > 0 {
				out.R = uint8(math.Round(sr / sa))
				out.G = uint8(math.Round(sg / sa))
				out.B = uint8(math.Round(sb / sa))
				out.A = uint8(math.Round(sa / n * 255))
			}
			dst.SetNRGBA(x, y, out)
		}
	}
	return dst
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// icoDIB encodes a classic 32-bit BGRA icon frame with an AND mask for maximum Windows compatibility.
func icoDIB(img *image.NRGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	var buf bytes.Buffer
	// BITMAPINFOHEADER
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // BI_RGB
	_ = binary.Write(&buf, binary.LittleEndian, uint32(w*h*4))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	// XOR mask: bottom-up BGRA.
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			buf.WriteByte(c.B)
			buf.WriteByte(c.G)
			buf.WriteByte(c.R)
			buf.WriteByte(c.A)
		}
	}
	// AND mask: 1 bit per pixel, rows padded to 32 bits.
	rowBytes := ((w + 31) / 32) * 4
	for y := h - 1; y >= 0; y-- {
		row := make([]byte, rowBytes)
		for x := 0; x < w; x++ {
			if img.NRGBAAt(x, y).A < 128 {
				row[x/8] |= 1 << (7 - uint(x%8))
			}
		}
		buf.Write(row)
	}
	return buf.Bytes()
}

func buildICO(sizes []*image.NRGBA, pngFrameSizes map[int]bool) []byte {
	type frame struct {
		size int
		data []byte
	}
	var frames []frame
	for _, img := range sizes {
		sz := img.Bounds().Dx()
		if pngFrameSizes[sz] {
			frames = append(frames, frame{sz, encodePNG(img)})
		} else {
			frames = append(frames, frame{sz, icoDIB(img)})
		}
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // icon type
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(frames)))
	offset := 6 + 16*len(frames)
	for _, f := range frames {
		if f.size >= 256 {
			buf.WriteByte(0)
		} else {
			buf.WriteByte(byte(f.size))
		}
		if f.size >= 256 {
			buf.WriteByte(0)
		} else {
			buf.WriteByte(byte(f.size))
		}
		buf.WriteByte(0)                                                 // palette
		buf.WriteByte(0)                                                 // reserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))           // planes
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))          // bpp
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(f.data))) // bytes
		_ = binary.Write(&buf, binary.LittleEndian, uint32(offset))      // offset
		offset += len(f.data)
	}
	for _, f := range frames {
		buf.Write(f.data)
	}
	return buf.Bytes()
}

func writeFile(path string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		panic(err)
	}
}

func main() {
	master := renderMaster()
	img256 := downsample(master, 256)
	img128 := downsample(master, 128)
	img64 := downsample(master, 64)
	img48 := downsample(master, 48)
	img32 := downsample(master, 32)
	img16 := downsample(master, 16)

	png256 := encodePNG(img256)
	writeFile("internal/uiapp/assets/icon.png", png256)
	writeFile("internal/uiserver/web/assets/icon.png", png256)
	writeFile("internal/uiapp/assets/icon-32.png", encodePNG(img32))

	ico := buildICO([]*image.NRGBA{img16, img32, img48, img64, img128, img256}, map[int]bool{256: true})
	writeFile("internal/uiapp/assets/icon.ico", ico)
}
