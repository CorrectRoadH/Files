package media

import (
	"context"
	"encoding/binary"
	"io"
)

// Palm database record positions are absolute, while EXTH cover/thumbnail
// offsets are relative to the first image record in the MOBI header.
func readMOBICover(ctx context.Context, r io.ReaderAt, size int64) ([]byte, error) {
	var header [78]byte
	if size < int64(len(header)) {
		return nil, errMedia
	}
	if _, err := r.ReadAt(header[:], 0); err != nil || string(header[60:68]) != "BOOKMOBI" {
		return nil, errMedia
	}
	count := int(binary.BigEndian.Uint16(header[76:]))
	tableEnd := int64(len(header) + count*8)
	if count < 2 || tableEnd >= size {
		return nil, errMedia
	}
	table := make([]byte, count*8)
	if _, err := r.ReadAt(table, int64(len(header))); err != nil {
		return nil, errMedia
	}
	offsets := make([]int64, count+1)
	for i := range count {
		offsets[i] = int64(binary.BigEndian.Uint32(table[i*8:]))
		if offsets[i] < tableEnd || offsets[i] >= size || i > 0 && offsets[i] <= offsets[i-1] {
			return nil, errMedia
		}
	}
	offsets[count] = size
	record := func(index int, limit int64) []byte {
		if index < 0 || index >= count || ctx.Err() != nil {
			return nil
		}
		start, end := offsets[index], offsets[index+1]
		if end-start > limit {
			return nil
		}
		data := make([]byte, end-start)
		if _, err := r.ReadAt(data, start); err != nil {
			return nil
		}
		return data
	}

	first, ok := parseMOBIHeader(record(0, 1<<20))
	if !ok {
		return nil, errMedia
	}
	headers := []mobiCoverHeader{first}
	if first.hasBoundary && first.boundary > 0 && first.boundary < uint32(count) {
		secondary := record(int(first.boundary), 1<<20)
		// Never expose image records of a protected KF8 part in a combo book.
		if len(secondary) >= 20 && string(secondary[16:20]) == "MOBI" {
			if binary.BigEndian.Uint16(secondary[12:14]) != 0 {
				return nil, errMedia
			}
			if kf8, ok := parseMOBIHeader(secondary); ok {
				// Combo books share the primary header's resource region.
				kf8.firstImage = first.firstImage
				headers = append([]mobiCoverHeader{kf8}, headers...)
			}
		}
	}
	for _, h := range headers {
		for _, offset := range []uint32{h.cover, h.thumb} {
			index := uint64(h.firstImage) + uint64(offset)
			if h.firstImage > 0 && index < uint64(count) {
				data := record(int(index), 16<<20)
				if validCoverConfig(data) {
					return data, nil
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errMedia
}

type mobiCoverHeader struct {
	firstImage, cover, thumb, boundary uint32
	hasBoundary                        bool
}

func parseMOBIHeader(data []byte) (mobiCoverHeader, bool) {
	h := mobiCoverHeader{cover: ^uint32(0), thumb: ^uint32(0)}
	if len(data) < 132 || string(data[16:20]) != "MOBI" || binary.BigEndian.Uint16(data[12:14]) != 0 {
		return h, false
	}
	u32 := binary.BigEndian.Uint32
	headerLen := int64(u32(data[20:24]))
	if headerLen < 116 || headerLen > int64(len(data)-16) || u32(data[128:132])&0x40 == 0 {
		return h, false
	}
	h.firstImage = u32(data[108:112])
	exth := data[16+headerLen:]
	if len(exth) < 12 || string(exth[:4]) != "EXTH" {
		return h, false
	}
	length, count := int64(u32(exth[4:8])), int64(u32(exth[8:12]))
	if length < 12 || length > int64(len(exth)) || count > (length-12)/8 {
		return h, false
	}
	exth = exth[12:length]
	for range count {
		if len(exth) < 8 {
			return h, false
		}
		kind, length := u32(exth[:4]), int64(u32(exth[4:8]))
		if length < 8 || length > int64(len(exth)) {
			return h, false
		}
		if length == 12 {
			value := u32(exth[8:12])
			switch kind {
			case 121:
				h.boundary, h.hasBoundary = value, true
			case 201:
				h.cover = value
			case 202:
				h.thumb = value
			}
		}
		exth = exth[length:]
	}
	return h, true
}
