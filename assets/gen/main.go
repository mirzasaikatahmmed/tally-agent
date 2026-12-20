//go:build ignore

// Command gen draws the Tally Agent logo and writes assets/icon.ico (several sizes) and the PNG the window serves.
// Run from the repository root: go run assets/gen/main.go
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

const (
	ringRadius = 0.285
	ringHalf   = 0.042
	samples    = 5
)

type pt struct{ x, y float64 }

func insideRoundedSquare(x, y float64) bool {
	const margin, radius = 0.03, 0.21
	lo, hi := margin, 1-margin
	if x < lo || x > hi || y < lo || y > hi {
		return false
	}
	cx := math.Min(math.Max(x, lo+radius), hi-radius)
	cy := math.Min(math.Max(y, lo+radius), hi-radius)
	return math.Hypot(x-cx, y-cy) <= radius
}

func inTriangle(p, a, b, c pt) bool {
	sign := func(p1, p2, p3 pt) float64 { return (p1.x-p3.x)*(p2.y-p3.y) - (p2.x-p3.x)*(p1.y-p3.y) }
	d1, d2, d3 := sign(p, a, b), sign(p, b, c), sign(p, c, a)
	neg := d1 < 0 || d2 < 0 || d3 < 0
	pos := d1 > 0 || d2 > 0 || d3 > 0
	return !(neg && pos)
}

// inArc reports whether (x, y) is on the ring between the angles from and to (radians, clockwise on the screen).
func inArc(x, y, from, to float64) bool {
	dx, dy := x-0.5, y-0.5
	if math.Abs(math.Hypot(dx, dy)-ringRadius) > ringHalf {
		return false
	}
	theta := math.Atan2(dy, dx)
	for theta < from {
		theta += 2 * math.Pi
	}
	return theta <= to
}

// inArrowHead is the triangle at angle at, pointing clockwise along the ring.
func inArrowHead(x, y, at float64) bool {
	base := pt{0.5 + ringRadius*math.Cos(at), 0.5 + ringRadius*math.Sin(at)}
	tangent := pt{-math.Sin(at), math.Cos(at)}
	normal := pt{math.Cos(at), math.Sin(at)}
	const length, width = 0.115, 0.095
	tip := pt{base.x + tangent.x*length, base.y + tangent.y*length}
	left := pt{base.x + normal.x*width, base.y + normal.y*width}
	right := pt{base.x - normal.x*width, base.y - normal.y*width}
	return inTriangle(pt{x, y}, tip, left, right)
}

func inMark(x, y float64) bool {
	deg := math.Pi / 180
	if inArc(x, y, -165*deg, -28*deg) || inArc(x, y, 15*deg, 152*deg) {
		return true
	}
	if inArrowHead(x, y, -28*deg) || inArrowHead(x, y, 152*deg) {
		return true
	}
	bar := x >= 0.395 && x <= 0.605 && y >= 0.395 && y <= 0.445
	stem := x >= 0.4745 && x <= 0.5255 && y >= 0.395 && y <= 0.615
	return bar || stem
}

func render(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var r, g, b, a float64
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					x := (float64(px) + (float64(sx)+0.5)/samples) / float64(size)
					y := (float64(py) + (float64(sy)+0.5)/samples) / float64(size)
					if !insideRoundedSquare(x, y) {
						continue
					}
					a++
					if inMark(x, y) {
						r, g, b = r+255, g+255, b+255
						continue
					}
					t := y // gradient from a lighter top to a darker bottom
					r += 14 - 8*t
					g += 118 - 30*t
					b += 96 - 24*t
				}
			}
			if a == 0 {
				continue
			}
			total := float64(samples * samples)
			img.SetNRGBA(px, py, color.NRGBA{R: uint8(r / a), G: uint8(g / a), B: uint8(b / a), A: uint8(255 * a / total)})
		}
	}
	return img
}

func pngBytes(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func ico(sizes []int) []byte {
	var images [][]byte
	for _, s := range sizes {
		images = append(images, pngBytes(render(s)))
	}
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		dim := byte(s)
		if s >= 256 {
			dim = 0
		}
		out.Write([]byte{dim, dim, 0, 0})
		binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&out, binary.LittleEndian, uint32(len(images[i])))
		binary.Write(&out, binary.LittleEndian, uint32(offset))
		offset += len(images[i])
	}
	for _, data := range images {
		out.Write(data)
	}
	return out.Bytes()
}

func main() {
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	must(os.WriteFile("assets/icon.ico", ico([]int{16, 24, 32, 48, 64, 128, 256}), 0o644))
	must(os.WriteFile("assets/logo.png", pngBytes(render(256)), 0o644))
	must(os.WriteFile("internal/ui/logo.png", pngBytes(render(128)), 0o644))
}
