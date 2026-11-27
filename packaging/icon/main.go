// Generates the application icon from source, so the release pipeline does not
// depend on an image tool being installed and the icon is reproducible rather
// than a binary blob nobody can edit.
//
// The format follows the output file's extension:
//
//	.png  the raster the web UI and the Linux desktop entry use
//	.ico  what Windows wants: the setup .exe, the shortcuts and the taskbar
//
// Usage: go run ./packaging/icon <out.png|out.ico> [size]
package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	out := "icon.png"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	size := 256
	if len(os.Args) > 2 {
		if n, err := strconv.Atoi(os.Args[2]); err == nil && n > 0 {
			size = n
		}
	}

	var err error
	if strings.EqualFold(filepath.Ext(out), ".ico") {
		// An ICO entry records its size in a byte, with 0 standing for 256, so
		// 256 is the largest and the only size Windows happily scales down
		// from. Draw at 256 regardless of [size]: a multi-resolution icon
		// would be better still, but one crisp 256 px image is what the
		// installer and the shell actually use.
		size = 256
		err = writeICO(out, draw(size))
	} else {
		err = writePNG(out, draw(size))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "icon:", err)
		os.Exit(1)
	}
	fmt.Printf("%s: %dx%d\n", out, size, size)
}

// The mark: the app's blue, rounded, with a white quaver. Geometry is in
// fractions of the size, so the same code draws 32 px and 512 px.
func draw(size int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	bg := color.RGBA{0x1E, 0x5C, 0xD8, 0xFF}
	fg := color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}

	// A rounded square, the shape every launcher grid expects.
	const radius = 0.22
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx := (float64(x) + 0.5) / float64(size)
			fy := (float64(y) + 0.5) / float64(size)
			if insideRounded(fx, fy, radius) {
				img.SetRGBA(x, y, bg)
			}
		}
	}

	// The note: a stem on the right, a beam at the top, and a filled head at
	// the bottom left. Drawn as shapes rather than text so no font is needed.
	stemX, stemW := 0.62, 0.075
	stemTop, stemBottom := 0.24, 0.70
	beamH := 0.085
	headCX, headCY, headRX, headRY := 0.46, 0.70, 0.155, 0.115

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx := (float64(x) + 0.5) / float64(size)
			fy := (float64(y) + 0.5) / float64(size)

			// Stem.
			if fx >= stemX && fx <= stemX+stemW && fy >= stemTop && fy <= stemBottom {
				img.SetRGBA(x, y, fg)
				continue
			}
			// Beam, slanting up to the right.
			if fy >= stemTop && fy <= stemTop+beamH && fx >= 0.33 && fx <= stemX+stemW {
				img.SetRGBA(x, y, fg)
				continue
			}
			// Head, as an ellipse.
			dx := (fx - headCX) / headRX
			dy := (fy - headCY) / headRY
			if dx*dx+dy*dy <= 1 {
				img.SetRGBA(x, y, fg)
			}
		}
	}
	return img
}

// insideRounded reports whether a point is inside a square with rounded
// corners, both in 0..1 coordinates.
func insideRounded(x, y, r float64) bool {
	if x < 0 || x > 1 || y < 0 || y > 1 {
		return false
	}
	cx := math.Min(math.Max(x, r), 1-r)
	cy := math.Min(math.Max(y, r), 1-r)
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

// writePNG encodes the image with the standard library and writes it out.
func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// writeICO writes a one-image ICO in the bitmap flavour: an ICONDIR, one
// ICONDIRENTRY, and then a DIB — a BITMAPINFOHEADER, the pixels bottom-up as
// 32-bit BGRA, and a 1-bit AND mask.
//
// A PNG-compressed entry (32 bpp with a PNG payload) is legal since Vista and
// much smaller, but it is only understood by Windows itself: older shells,
// resource editors, and NSIS, which stamps the installer's icon at build time,
// do not read it reliably and fall back to a blank icon. The bitmap form is
// what every version has accepted since Windows 95, so that is what is written
// here. It costs ~260 KB at 256 px, which is nothing next to the binary it
// decorates.
func writeICO(path string, img *image.RGBA) error {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w != h || w > 256 || w < 1 {
		return fmt.Errorf("ICO wants a square image of 1..256 px, got %dx%d", w, h)
	}

	// XOR bitmap: rows bottom-up, BGR order plus alpha. Transparency lives in
	// the alpha channel, so the mask below stays empty.
	xor := make([]byte, 0, w*h*4)
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
			xor = append(xor, c.B, c.G, c.R, c.A)
		}
	}
	// AND mask: 1 bit per pixel, each row padded to four bytes. All zeroes
	// means "not transparent", which is the correct default: the rounded
	// corners are already transparent through their alpha byte.
	maskRow := (w + 31) / 32 * 4
	mask := make([]byte, maskRow*h)

	// BITMAPINFOHEADER. biHeight counts both bitmaps, which is why it is
	// doubled: the format keeps the XOR image and the mask under one header.
	const bitmapInfoHeaderSize = 40
	dib := make([]byte, 0, bitmapInfoHeaderSize+len(xor)+len(mask))
	dib = binary.LittleEndian.AppendUint32(dib, bitmapInfoHeaderSize) // biSize
	dib = binary.LittleEndian.AppendUint32(dib, uint32(w))            // biWidth
	dib = binary.LittleEndian.AppendUint32(dib, uint32(h)*2)          // biHeight
	dib = binary.LittleEndian.AppendUint16(dib, 1)                    // biPlanes
	dib = binary.LittleEndian.AppendUint16(dib, 32)                   // biBitCount
	dib = binary.LittleEndian.AppendUint32(dib, 0)                    // biCompression: BI_RGB
	dib = binary.LittleEndian.AppendUint32(dib, uint32(len(xor)+len(mask)))
	dib = binary.LittleEndian.AppendUint32(dib, 0) // biXPelsPerMeter
	dib = binary.LittleEndian.AppendUint32(dib, 0) // biYPelsPerMeter
	dib = binary.LittleEndian.AppendUint32(dib, 0) // biClrUsed
	dib = binary.LittleEndian.AppendUint32(dib, 0) // biClrImportant
	dib = append(dib, xor...)
	dib = append(dib, mask...)

	// ICONDIR: reserved, type 1 (icon), one entry. ICONDIRENTRY: dimensions as
	// bytes (0 means 256), no palette, one colour plane, 32 bpp, the size of
	// the DIB and its offset right after the 22-byte header.
	const iconDirSize = 6 + 16
	dir := make([]byte, 0, iconDirSize)
	dir = binary.LittleEndian.AppendUint16(dir, 0)                // reserved
	dir = binary.LittleEndian.AppendUint16(dir, 1)                // type: icon
	dir = binary.LittleEndian.AppendUint16(dir, 1)                // image count
	dir = append(dir, byte(w&0xff), byte(h&0xff), 0, 0)           // width, height, colours, reserved
	dir = binary.LittleEndian.AppendUint16(dir, 1)                // colour planes
	dir = binary.LittleEndian.AppendUint16(dir, 32)               // bits per pixel
	dir = binary.LittleEndian.AppendUint32(dir, uint32(len(dib))) // bytes in resource
	dir = binary.LittleEndian.AppendUint32(dir, iconDirSize)      // offset of the DIB

	ico := make([]byte, 0, iconDirSize+len(dib))
	ico = append(ico, dir...)
	ico = append(ico, dib...)
	return os.WriteFile(path, ico, 0o644)
}
