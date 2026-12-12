package stream

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
)

const (
	pgsPaletteSegment      = 0x14
	pgsObjectSegment       = 0x15
	pgsPresentationSegment = 0x16
	pgsEndSegment          = 0x80
)

type pgsSegment struct {
	pts     uint32
	typ     byte
	payload []byte
}

type pgsPaletteEntry struct {
	y, cr, cb, alpha byte
}

type pgsObject struct {
	width, height int
	data          []byte
}

type pgsPlacement struct {
	id, x, y int
}

type pgsPresentation struct {
	pts           float64
	width, height int
	objects       []pgsPlacement
}

type pgsComposition struct {
	PTS   float64
	Image *image.RGBA
}

type pgsDecoder struct {
	palettes     map[byte]map[byte]pgsPaletteEntry
	objects      map[int]pgsObject
	presentation pgsPresentation
	paletteID    byte
	canvas       *image.RGBA
}

func readPGSSegment(r *bufio.Reader) (pgsSegment, error) {
	header := make([]byte, 13)
	if _, err := io.ReadFull(r, header); err != nil {
		return pgsSegment{}, err
	}
	if string(header[:2]) != "PG" {
		return pgsSegment{}, fmt.Errorf("invalid PGS segment magic %q", header[:2])
	}
	// SUP stores the segment size as a 16-bit big-endian value. PGS object
	// lengths inside ODS payloads are the three-byte lengths.
	size := int(binary.BigEndian.Uint16(header[11:13]))
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return pgsSegment{}, fmt.Errorf("read PGS segment payload: %w", err)
	}
	return pgsSegment{pts: binary.BigEndian.Uint32(header[2:6]), typ: header[10], payload: payload}, nil
}

func newPGSDecoder() *pgsDecoder {
	return &pgsDecoder{
		palettes: make(map[byte]map[byte]pgsPaletteEntry),
		objects:  make(map[int]pgsObject),
	}
}

func (d *pgsDecoder) consume(segment pgsSegment) (*pgsComposition, error) {
	var err error
	switch segment.typ {
	case pgsPaletteSegment:
		err = d.consumePalette(segment.payload)
	case pgsObjectSegment:
		err = d.consumeObject(segment.payload)
	case pgsPresentationSegment:
		err = d.consumePresentation(segment.pts, segment.payload)
	case pgsEndSegment:
		if d.presentation.width == 0 {
			return nil, nil
		}
		composition, composeErr := d.compose()
		return &composition, composeErr
	}
	if err != nil {
		return nil, fmt.Errorf("decode PGS segment 0x%02x: %w", segment.typ, err)
	}
	return nil, nil
}

func (d *pgsDecoder) consumePalette(payload []byte) error {
	if len(payload) < 2 || (len(payload)-2)%5 != 0 {
		return fmt.Errorf("invalid palette payload length %d", len(payload))
	}
	palette := d.palettes[payload[0]]
	if palette == nil {
		palette = make(map[byte]pgsPaletteEntry)
		d.palettes[payload[0]] = palette
	}
	for offset := 2; offset < len(payload); offset += 5 {
		palette[payload[offset]] = pgsPaletteEntry{
			y: payload[offset+1], cr: payload[offset+2], cb: payload[offset+3], alpha: payload[offset+4],
		}
	}
	return nil
}

func (d *pgsDecoder) consumeObject(payload []byte) error {
	if len(payload) < 4 {
		return fmt.Errorf("object payload is truncated")
	}
	id := int(binary.BigEndian.Uint16(payload[:2]))
	sequence := payload[3]
	if sequence&0x80 != 0 {
		if len(payload) < 11 {
			return fmt.Errorf("first object fragment is truncated")
		}
		declared := int(payload[4])<<16 | int(payload[5])<<8 | int(payload[6])
		if declared < 4 {
			return fmt.Errorf("invalid object data length %d", declared)
		}
		d.objects[id] = pgsObject{
			width:  int(binary.BigEndian.Uint16(payload[7:9])),
			height: int(binary.BigEndian.Uint16(payload[9:11])),
			data:   append([]byte(nil), payload[11:]...),
		}
		return nil
	}
	object, ok := d.objects[id]
	if !ok {
		return fmt.Errorf("continuation for unknown object %d", id)
	}
	object.data = append(object.data, payload[4:]...)
	d.objects[id] = object
	return nil
}

func (d *pgsDecoder) consumePresentation(pts uint32, payload []byte) error {
	if len(payload) < 11 {
		return fmt.Errorf("presentation payload is truncated")
	}
	presentation := pgsPresentation{
		pts:   float64(pts) / 90000,
		width: int(binary.BigEndian.Uint16(payload[:2])), height: int(binary.BigEndian.Uint16(payload[2:4])),
	}
	d.paletteID = payload[9]
	count := int(payload[10])
	offset := 11
	for range count {
		if len(payload)-offset < 8 {
			return fmt.Errorf("presentation object is truncated")
		}
		placement := pgsPlacement{
			id: int(binary.BigEndian.Uint16(payload[offset : offset+2])),
			x:  int(binary.BigEndian.Uint16(payload[offset+4 : offset+6])),
			y:  int(binary.BigEndian.Uint16(payload[offset+6 : offset+8])),
		}
		flags := payload[offset+3]
		offset += 8
		if flags&0x80 != 0 {
			if len(payload)-offset < 8 {
				return fmt.Errorf("cropped presentation object is truncated")
			}
			offset += 8
		}
		presentation.objects = append(presentation.objects, placement)
	}
	d.presentation = presentation
	return nil
}

func (d *pgsDecoder) compose() (pgsComposition, error) {
	p := d.presentation
	if d.canvas == nil || d.canvas.Rect.Dx() != p.width || d.canvas.Rect.Dy() != p.height {
		d.canvas = image.NewRGBA(image.Rect(0, 0, p.width, p.height))
	} else {
		clear(d.canvas.Pix)
	}
	palette := d.palettes[d.paletteID]
	for _, placement := range p.objects {
		object, ok := d.objects[placement.id]
		if !ok {
			return pgsComposition{}, fmt.Errorf("presentation references unknown object %d", placement.id)
		}
		indices, err := decodePGSRLE(object.data, object.width, object.height)
		if err != nil {
			return pgsComposition{}, fmt.Errorf("decode object %d RLE: %w", placement.id, err)
		}
		paintPGSObject(d.canvas, indices, object.width, object.height, placement.x, placement.y, palette)
	}
	return pgsComposition{PTS: p.pts, Image: d.canvas}, nil
}

func decodePGSRLE(data []byte, width, height int) ([]byte, error) {
	pixels := make([]byte, width*height)
	x, y, offset := 0, 0, 0
	for offset < len(data) && y < height {
		value := data[offset]
		offset++
		if value != 0 {
			if x < width {
				pixels[y*width+x] = value
			}
			x++
			continue
		}
		if offset >= len(data) {
			return nil, io.ErrUnexpectedEOF
		}
		control := data[offset]
		offset++
		if control == 0 {
			x, y = 0, y+1
			continue
		}
		run := int(control & 0x3f)
		if control&0x40 != 0 {
			if offset >= len(data) {
				return nil, io.ErrUnexpectedEOF
			}
			run = run<<8 | int(data[offset])
			offset++
		}
		colour := byte(0)
		if control&0x80 != 0 {
			if offset >= len(data) {
				return nil, io.ErrUnexpectedEOF
			}
			colour = data[offset]
			offset++
		}
		for range run {
			if x < width {
				pixels[y*width+x] = colour
			}
			x++
		}
	}
	return pixels, nil
}

func paintPGSObject(canvas *image.RGBA, indices []byte, width, height, originX, originY int, palette map[byte]pgsPaletteEntry) {
	var colours [256]color.RGBA
	var visible [256]bool
	for index, entry := range palette {
		if index != 0 && entry.alpha != 0 {
			colours[index] = pgsRGBA(entry)
			visible[index] = true
		}
	}
	for y := range height {
		canvasY := originY + y
		if canvasY < 0 || canvasY >= canvas.Rect.Dy() {
			continue
		}
		for x := range width {
			index := indices[y*width+x]
			if !visible[index] {
				continue
			}
			canvasX := originX + x
			if canvasX < 0 || canvasX >= canvas.Rect.Dx() {
				continue
			}
			offset := canvas.PixOffset(canvasX, canvasY)
			colour := colours[index]
			canvas.Pix[offset] = colour.R
			canvas.Pix[offset+1] = colour.G
			canvas.Pix[offset+2] = colour.B
			canvas.Pix[offset+3] = colour.A
		}
	}
}

func pgsRGBA(entry pgsPaletteEntry) color.RGBA {
	y := float64(entry.y)
	cr := float64(entry.cr) - 128
	cb := float64(entry.cb) - 128
	return color.RGBA{
		R: clampPGS(y + 1.402*cr),
		G: clampPGS(y - 0.344136*cb - 0.714136*cr),
		B: clampPGS(y + 1.772*cb),
		A: entry.alpha,
	}
}

func clampPGS(value float64) byte {
	return byte(math.Round(min(255, max(0, value))))
}

func decodePGS(r io.Reader, emit func(pgsComposition) error) error {
	reader := bufio.NewReader(r)
	decoder := newPGSDecoder()
	for {
		segment, err := readPGSSegment(reader)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read PGS: %w", err)
		}
		composition, err := decoder.consume(segment)
		if err != nil {
			return err
		}
		if composition != nil {
			if err := emit(*composition); err != nil {
				return err
			}
		}
	}
}

func parsePGS(r io.Reader) ([]pgsComposition, error) {
	var compositions []pgsComposition
	err := decodePGS(r, func(composition pgsComposition) error {
		copyImage := image.NewRGBA(composition.Image.Rect)
		copy(copyImage.Pix, composition.Image.Pix)
		composition.Image = copyImage
		compositions = append(compositions, composition)
		return nil
	})
	return compositions, err
}

func pgsImageEmpty(img *image.RGBA) bool {
	for offset := 3; offset < len(img.Pix); offset += 4 {
		if img.Pix[offset] != 0 {
			return false
		}
	}
	return true
}
