// Package media reads authorized regular files. Callers retain ownership of file.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Info struct {
	Format   string   `json:"format"`
	Duration float64  `json:"duration"`
	Streams  []Stream `json:"streams"`
}

type Stream struct {
	Index    int    `json:"index"`
	Type     string `json:"codec_type"`
	Codec    string `json:"codec_name"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Tags     struct {
		Language string `json:"language,omitempty"`
		Title    string `json:"title,omitempty"`
	} `json:"tags"`
	Disposition struct {
		Default  int `json:"default"`
		Attached int `json:"attached_pic"`
	} `json:"disposition"`
}

var errMedia = errors.New("无法处理该媒体文件")
var slots = make(chan struct{}, 3)

// Force a single demuxer even for misleading extensions. Never auto-detect
// playlists, image sequences, concat scripts or other nested inputs.
var formats = map[string]string{
	".jpg": "jpeg_pipe", ".jpeg": "jpeg_pipe", ".png": "png_pipe", ".gif": "gif",
	".bmp": "bmp_pipe", ".webp": "webp_pipe", ".avif": "mov",
	".mp4": "mov", ".m4v": "mov", ".mov": "mov", ".webm": "matroska", ".mkv": "matroska",
	".avi": "avi", ".mpg": "mpeg", ".mpeg": "mpeg", ".ogv": "ogg", ".wmv": "asf",
	".mp3": "mp3", ".wav": "wav", ".m4a": "mov", ".aac": "aac", ".flac": "flac",
	".ogg": "ogg", ".oga": "ogg", ".opus": "ogg", ".wma": "asf", ".mka": "matroska",
}
var captions = map[string]string{".vtt": "webvtt", ".srt": "srt", ".ass": "ass", ".ssa": "ass"}

func format(name string) string { return formats[strings.ToLower(filepath.Ext(name))] }

type output struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
	cancel   context.CancelFunc
}

func (o *output) Write(p []byte) (int, error) {
	if len(p) > o.limit-o.buf.Len() {
		o.overflow = true
		o.cancel()
		return 0, errMedia
	}
	return o.buf.Write(p)
}

func run(parent context.Context, file *os.File, demuxer, tool string, limit int, args ...string) ([]byte, error) {
	if file == nil || demuxer == "" {
		return nil, errMedia
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, errMedia
	}
	// A new open-file description keeps seeking independent of the host's offset.
	input, err := os.Open("/proc/self/fd/" + strconv.FormatUint(uint64(file.Fd()), 10))
	runtime.KeepAlive(file)
	if err != nil {
		return nil, errMedia
	}
	defer input.Close()
	base := []string{"-v", "error", "-max_alloc", "67108864", "-threads", "1", "-protocol_whitelist", "fd", "-f", demuxer, "-i", "fd:"}
	if tool == "ffmpeg" {
		base = append([]string{"-nostdin", "-filter_threads", "1"}, base...)
	}
	cmd := exec.CommandContext(ctx, tool, append(base, args...)...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = input
	out := &output{limit: limit, cancel: cancel}
	cmd.Stdout = out
	err = cmd.Run()
	if out.overflow {
		return nil, errMedia
	}
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || out.buf.Len() == 0 {
		return nil, errMedia
	}
	return out.buf.Bytes(), nil
}

func Inspect(ctx context.Context, file *os.File, name string) (Info, error) {
	data, err := run(ctx, file, format(name), "ffprobe", 256<<10, "-of", "json", "-show_entries",
		"format=format_name,duration:stream=index,codec_type,codec_name,width,height,channels:stream_tags=title,language:stream_disposition=default,attached_pic")
	if err != nil {
		return Info{}, err
	}
	var probe struct {
		Format struct {
			Name     string `json:"format_name"`
			Duration string `json:"duration"`
		}
		Streams []Stream
	}
	if json.Unmarshal(data, &probe) != nil || len(probe.Streams) == 0 {
		return Info{}, errMedia
	}
	duration, err := strconv.ParseFloat(probe.Format.Duration, 64)
	if err != nil || duration < 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		duration = 0
	}
	return Info{Format: probe.Format.Name, Duration: duration, Streams: probe.Streams}, nil
}

func Thumbnail(ctx context.Context, file *os.File, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, cacheable := cacheKey(file, name)
	if cacheable {
		if cached, ok := readThumbCache(key); ok {
			return cached, nil
		}
	}
	var data []byte
	var err error
	switch {
	case strings.EqualFold(filepath.Ext(name), ".pdf"):
		data, err = pdfThumbnail(ctx, file)
	case strings.EqualFold(filepath.Ext(name), ".epub"):
		data, err = epubThumbnail(ctx, file)
	case isRAW(name):
		data, err = rawThumbnail(ctx, file)
	default:
		data, err = run(ctx, file, format(name), "ffmpeg", 1<<20, "-map", "0:v:0", "-frames:v", "1",
			"-vf", "scale=384:384:force_original_aspect_ratio=decrease", "-threads", "1", "-c:v", "png", "-f", "image2pipe", "pipe:1")
	}
	if err == nil && cacheable {
		writeThumbCache(key, data)
	}
	return data, err
}

// Subtitle selects a global stream index. Only -1 accepts a standalone subtitle.
func Subtitle(ctx context.Context, file *os.File, name string, track int) ([]byte, error) {
	demuxer := format(name)
	if track == -1 {
		demuxer = captions[strings.ToLower(filepath.Ext(name))]
		track = 0
		if file == nil {
			return nil, errMedia
		}
		if st, err := file.Stat(); err != nil || st.Size() > 8<<20 {
			return nil, errMedia
		}
	}
	if track < 0 || track > 65535 {
		return nil, errMedia
	}
	data, err := run(ctx, file, demuxer, "ffmpeg", 4<<20, "-map", "0:"+strconv.Itoa(track), "-vn", "-an", "-dn", "-c:s", "webvtt", "-f", "webvtt", "pipe:1")
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, []byte("WEBVTT")) || !bytes.Contains(data, []byte(" --> ")) || !utf8.Valid(data) {
		return nil, errMedia
	}
	return data, nil
}
