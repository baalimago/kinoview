package stream

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func makePGSSegment(typ byte, pts uint32, payload []byte) []byte {
	segment := make([]byte, 13+len(payload))
	copy(segment, "PG")
	binary.BigEndian.PutUint32(segment[2:6], pts)
	segment[10] = typ
	binary.BigEndian.PutUint16(segment[11:13], uint16(len(payload)))
	copy(segment[13:], payload)
	return segment
}

func TestReadPGSSegment(t *testing.T) {
	tests := []struct {
		name    string
		data    []byte
		wantErr error
	}{
		{name: "presentation", data: makePGSSegment(pgsPresentationSegment, 90000, []byte{1, 2})},
		{name: "unknown", data: makePGSSegment(0x42, 0, nil)},
		{name: "truncated payload", data: makePGSSegment(pgsPaletteSegment, 0, []byte{1})[:13], wantErr: io.ErrUnexpectedEOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			segment, err := readPGSSegment(bufio.NewReader(bytes.NewReader(tt.data)))
			if tt.wantErr != nil {
				if err == nil {
					t.Fatal("readPGSSegment succeeded")
				}
				return
			}
			if err != nil {
				t.Fatalf("readPGSSegment: %v", err)
			}
			if segment.typ != tt.data[10] {
				t.Fatalf("type = %#x, want %#x", segment.typ, tt.data[10])
			}
		})
	}
}

func TestDecodePGSRLE(t *testing.T) {
	tests := []struct {
		name    string
		data    []byte
		width   int
		height  int
		want    []byte
		wantErr bool
	}{
		{name: "literal pixels and end of line", data: []byte{1, 2, 0, 0}, width: 2, height: 1, want: []byte{1, 2}},
		{name: "short coloured run", data: []byte{0, 0x83, 7, 0, 0}, width: 3, height: 1, want: []byte{7, 7, 7}},
		{name: "long coloured run", data: []byte{0, 0xc1, 0x02, 9, 0, 0}, width: 258, height: 1, want: bytes.Repeat([]byte{9}, 258)},
		{name: "transparent run", data: []byte{0, 3, 0, 0}, width: 3, height: 1, want: []byte{0, 0, 0}},
		{name: "truncated run", data: []byte{0, 0x83}, width: 3, height: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodePGSRLE(tt.data, tt.width, tt.height)
			if tt.wantErr {
				if err == nil {
					t.Fatal("decodePGSRLE succeeded")
				}
				return
			}
			if err != nil {
				t.Fatalf("decodePGSRLE: %v", err)
			}
			if !bytes.Equal(got, tt.want) {
				t.Fatalf("pixels = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPGSFixture(t *testing.T) {
	compositions := fixtureCompositions(t)
	if len(compositions) != 13 {
		t.Fatalf("compositions = %d, want 13", len(compositions))
	}
	nonEmpty := 0
	opaqueCounts := make([]int, 0, 7)
	for i, composition := range compositions {
		count, minY := fixtureOpaque[i], fixtureMinY[i]
		if count == 0 {
			// opaqueStats scanned every alpha value, so zero proves that the
			// composition is fully transparent.
			continue
		}
		nonEmpty++
		opaqueCounts = append(opaqueCounts, count)
		if count <= 1000 {
			t.Errorf("composition %d opaque pixels = %d", i, count)
		}
		if minY < composition.Image.Rect.Dy()/2 {
			t.Errorf("composition %d minimum opaque y = %d", i, minY)
		}
		if nonEmpty == 1 && composition.PTS != 0 {
			t.Errorf("first cue PTS = %v", composition.PTS)
		}
	}
	if nonEmpty != 7 {
		t.Fatalf("non-empty compositions = %d, want 7", nonEmpty)
	}
	t.Logf("opaque pixel counts: %v", opaqueCounts)
}

func TestCuePNGPreservesOpaquePixels(t *testing.T) {
	compositions := fixtureCompositions(t)
	var first pgsComposition
	firstIndex := -1
	for i, composition := range compositions {
		if fixtureOpaque[i] != 0 {
			first = composition
			firstIndex = i
			break
		}
	}
	pngProofOnce.Do(func() {
		dir, err := os.MkdirTemp("", "pgs-png-test-*")
		if err != nil {
			pngProofFailure = err
			return
		}
		defer os.RemoveAll(dir)
		path := filepath.Join(dir, "cue.png")
		if err := writeCuePNG(path, first); err != nil {
			pngProofFailure = err
			return
		}
		file, err := os.Open(path)
		if err != nil {
			pngProofFailure = err
			return
		}
		decoded, err := png.Decode(file)
		file.Close()
		if err != nil {
			pngProofFailure = err
			return
		}
		pngProofOpaque, _ = opaqueStats(decoded)
	})
	if pngProofFailure != nil {
		t.Fatalf("PNG round trip: %v", pngProofFailure)
	}
	want := fixtureOpaque[firstIndex]
	if pngProofOpaque != want {
		t.Fatalf("decoded opaque pixels = %d, want %d", pngProofOpaque, want)
	}
}

var (
	fixtureOnce         sync.Once
	fixtureParsed       []pgsComposition
	fixtureParseFailure error
	fixtureOpaque       []int
	fixtureMinY         []int
	pngProofOnce        sync.Once
	pngProofFailure     error
	pngProofOpaque      int
)

func fixtureCompositions(t *testing.T) []pgsComposition {
	t.Helper()
	fixtureOnce.Do(func() {
		file, err := os.Open("testdata/slice.sup")
		if err != nil {
			fixtureParseFailure = err
			return
		}
		defer file.Close()
		fixtureParsed, fixtureParseFailure = parsePGS(file)
		for _, composition := range fixtureParsed {
			count, minY := opaqueStats(composition.Image)
			fixtureOpaque = append(fixtureOpaque, count)
			fixtureMinY = append(fixtureMinY, minY)
		}
	})
	if fixtureParseFailure != nil {
		t.Fatalf("parse fixture: %v", fixtureParseFailure)
	}
	return fixtureParsed
}

func opaqueStats(img image.Image) (int, int) {
	if rgba, ok := img.(*image.RGBA); ok {
		return opaquePixStats(rgba.Pix, rgba.Stride, rgba.Rect)
	}
	if nrgba, ok := img.(*image.NRGBA); ok {
		return opaquePixStats(nrgba.Pix, nrgba.Stride, nrgba.Rect)
	}
	count := 0
	minY := img.Bounds().Max.Y
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			_, _, _, alpha := img.At(x, y).RGBA()
			if alpha != 0 {
				count++
				minY = min(minY, y)
			}
		}
	}
	return count, minY
}

func opaquePixStats(pixels []byte, stride int, bounds image.Rectangle) (int, int) {
	count := 0
	minY := bounds.Max.Y
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		row := pixels[(y-bounds.Min.Y)*stride:]
		for x := 3; x < bounds.Dx()*4; x += 4 {
			if row[x] != 0 {
				count++
				minY = min(minY, y)
			}
		}
	}
	return count, minY
}
