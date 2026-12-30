package media

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"io"
	"strings"

	"github.com/CorrectRoadH/Files/internal/epub"
	"golang.org/x/text/encoding/htmlindex"
)

type coverReader struct {
	ctx context.Context
	r   io.Reader
}

func (r coverReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(data)
}

func readFB2Cover(ctx context.Context, r io.Reader) ([]byte, error) {
	dec := xml.NewDecoder(coverReader{ctx, io.LimitReader(r, epub.MaxEPUBSize)})
	dec.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		enc, err := htmlindex.Get(label)
		if err != nil {
			return nil, err
		}
		return enc.NewDecoder().Reader(input), nil
	}
	var coverID string
	var coverDepth, depth int
	for {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch el := t.(type) {
		case xml.EndElement:
			if coverDepth == depth {
				coverDepth = 0
			}
			depth--
		case xml.StartElement:
			depth++
			if depth == 1 && el.Name.Local != "FictionBook" {
				return nil, errMedia
			}
			switch el.Name.Local {
			case "coverpage":
				coverDepth = depth
			case "image":
				if coverDepth != 0 {
					for _, attr := range el.Attr {
						if attr.Name.Local == "href" && strings.HasPrefix(attr.Value, "#") {
							coverID = attr.Value[1:]
						}
					}
				}
			case "binary":
				if depth != 2 || coverID == "" {
					continue
				}
				for _, attr := range el.Attr {
					if attr.Name.Local == "id" && attr.Value == coverID {
						return decodeFB2Cover(dec)
					}
				}
			}
		}
	}
}

func decodeFB2Cover(dec *xml.Decoder) ([]byte, error) {
	var data strings.Builder
	for {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch v := t.(type) {
		case xml.CharData:
			if len(v)+data.Len() > base64.StdEncoding.EncodedLen(epub.MaxCoverSize) {
				return nil, errMedia
			}
			for _, b := range v {
				switch b {
				case ' ', '\t', '\r', '\n':
				default:
					data.WriteByte(b)
				}
			}
		case xml.EndElement:
			return base64.StdEncoding.DecodeString(data.String())
		case xml.StartElement:
			return nil, errMedia
		}
	}
}
