package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func testPalmRecords(records ...[]byte) []byte {
	header := make([]byte, 78+8*len(records)+2)
	copy(header[60:], "BOOKMOBI")
	binary.BigEndian.PutUint16(header[76:], uint16(len(records)))
	offset := len(header)
	for i, record := range records {
		binary.BigEndian.PutUint32(header[78+8*i:], uint32(offset))
		offset += len(record)
	}
	for _, record := range records {
		header = append(header, record...)
	}
	return header
}

func testMOBIHeader(version uint32, encrypted bool, imageStart uint32, exth ...[2]uint32) []byte {
	const mobiSize = 264
	buf := make([]byte, 16+mobiSize+12+12*len(exth))
	put := binary.BigEndian.PutUint32
	if encrypted {
		binary.BigEndian.PutUint16(buf[12:], 2)
	}
	copy(buf[16:], "MOBI")
	put(buf[20:], mobiSize)
	put(buf[36:], version)
	put(buf[108:], imageStart)
	put(buf[128:], 0x40)
	ext := buf[16+mobiSize:]
	copy(ext, "EXTH")
	put(ext[4:], uint32(len(ext)))
	put(ext[8:], uint32(len(exth)))
	for i, entry := range exth {
		rec := ext[12+i*12:]
		put(rec, entry[0])
		put(rec[4:], 12)
		put(rec[8:], entry[1])
	}
	return buf
}

func TestMOBICoverThumbnail(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 800))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var cover bytes.Buffer
	if err := png.Encode(&cover, img); err != nil {
		t.Fatal(err)
	}
	coverOffset := [2]uint32{201, 0}
	for _, tc := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"normal.mobi", testPalmRecords(testMOBIHeader(6, false, 1, coverOffset), cover.Bytes()), true},
		{"standalone.AZW3", testPalmRecords(testMOBIHeader(8, false, 1, coverOffset), cover.Bytes()), true},
		{"thumb-only.kf8", testPalmRecords(testMOBIHeader(8, false, 1, [2]uint32{201, 99}, [2]uint32{202, 0}), cover.Bytes()), true},
		{"fallback.mobi", testPalmRecords(testMOBIHeader(6, false, 1, coverOffset, [2]uint32{202, 1}), []byte("invalid"), cover.Bytes()), true},
		{"combo.mobi", testPalmRecords(testMOBIHeader(6, false, 1, [2]uint32{121, 2}), cover.Bytes(), testMOBIHeader(8, false, 99, coverOffset)), true},
		{"protected.azw3", testPalmRecords(testMOBIHeader(8, true, 1, coverOffset), cover.Bytes()), false},
		{"protected-combo.mobi", testPalmRecords(testMOBIHeader(6, false, 1, coverOffset, [2]uint32{121, 2}), cover.Bytes(), testMOBIHeader(8, true, 99, coverOffset)), false},
		{"no-cover.mobi", testPalmRecords(testMOBIHeader(6, false, 1), cover.Bytes()), false},
		{"overflow.mobi", testPalmRecords(testMOBIHeader(6, false, ^uint32(0), [2]uint32{201, 2}), cover.Bytes()), false},
		{"broken-exth.mobi", testPalmRecords(testMOBIHeader(6, false, 1, coverOffset)[:285], cover.Bytes()), false},
		{"short.mobi", []byte("BOOKMOBI"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.name)
			if err := os.WriteFile(path, tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			data, err := Thumbnail(t.Context(), f, tc.name)
			if !tc.ok {
				if err == nil || len(data) != 0 {
					t.Fatal("unexpected thumbnail")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := png.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Width != 192 || cfg.Height != 384 {
				t.Fatalf("thumbnail config: %+v, %v", cfg, err)
			}
		})
	}
}
