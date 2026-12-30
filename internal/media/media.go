// Package media reads authorized regular files. Callers retain ownership of file.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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
var (
	slots          = make(chan struct{}, 4)
	probeSlots     = make(chan struct{}, 6)
	transcodeSlots = make(chan struct{}, 2)
)

// Force a single demuxer even for misleading extensions. Never auto-detect
// playlists, image sequences, concat scripts or other nested inputs.
var formats = map[string]string{
	".jpg": "jpeg_pipe", ".jpeg": "jpeg_pipe", ".png": "png_pipe", ".gif": "gif",
	".bmp": "bmp_pipe", ".webp": "webp_pipe", ".avif": "mov",
	".mp4": "mov", ".m4v": "mov", ".mov": "mov", ".3gp": "mov",
	".webm": "matroska", ".mkv": "matroska",
	".ts": "mpegts", ".m2ts": "mpegts", ".flv": "flv",
	".avi": "avi", ".mpg": "mpeg", ".mpeg": "mpeg", ".ogv": "ogg", ".wmv": "asf",
	".mp3": "mp3", ".wav": "wav", ".m4a": "mov", ".aac": "aac", ".flac": "flac",
	".ogg": "ogg", ".oga": "ogg", ".opus": "ogg", ".wma": "asf", ".mka": "matroska",
}
var captions = map[string]string{".vtt": "webvtt", ".srt": "srt", ".ass": "ass", ".ssa": "ass"}

func format(name string) string { return formats[strings.ToLower(filepath.Ext(name))] }

// sniffDemuxer resolves the binary container demuxer for an allowlisted media
// extension. It only ever returns a safe container demuxer from the allowlist
// (never playlist/concat formats) and does not alter file's seek offset.
func sniffDemuxer(file *os.File, name string) string {
	extFmt := format(name)
	if extFmt == "" || file == nil {
		return extFmt
	}
	switch extFmt {
	case "jpeg_pipe", "png_pipe", "gif", "bmp_pipe", "webp_pipe":
		return extFmt
	}
	var hdr [564]byte
	n, _ := file.ReadAt(hdr[:], 0)
	b := hdr[:n]
	switch {
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		return "matroska"
	case len(b) >= 8 && bytes.Equal(b[4:8], []byte("ftyp")):
		return "mov"
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{'F', 'L', 'V', 0x01}):
		return "flv"
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("AVI ")):
		return "avi"
	case len(b) >= 4 && bytes.Equal(b[:4], []byte("OggS")):
		return "ogg"
	case len(b) >= 8 && bytes.Equal(b[:8], []byte{0x30, 0x26, 0xb2, 0x75, 0x8e, 0x66, 0xcf, 0x11}):
		return "asf"
	case len(b) >= 377 && b[0] == 0x47 && b[188] == 0x47 && b[376] == 0x47:
		return "mpegts"
	case len(b) >= 389 && b[4] == 0x47 && b[196] == 0x47 && b[388] == 0x47:
		return "mpegts"
	default:
		return extFmt
	}
}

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
	pool := slots
	if tool == "ffprobe" {
		pool = probeSlots
	}
	return runWithPool(parent, pool, file, demuxer, tool, limit, args...)
}

func runWithPool(parent context.Context, pool chan struct{}, file *os.File, demuxer, tool string, limit int, args ...string) ([]byte, error) {
	if file == nil || demuxer == "" {
		return nil, errMedia
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	select {
	case pool <- struct{}{}:
		defer func() { <-pool }()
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
	data, err := runWithPool(ctx, probeSlots, file, sniffDemuxer(file, name), "ffprobe", 256<<10, "-of", "json", "-show_entries",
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

type thumbFlight struct {
	mu      sync.Mutex
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	data    []byte
	err     error
}

var (
	thumbFlightMu sync.Mutex
	thumbFlights  = make(map[string]*thumbFlight)
)

func renderThumbnail(ctx context.Context, file *os.File, name string) ([]byte, error) {
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case ext == ".pdf":
		return pdfThumbnail(ctx, file)
	case ext == ".epub" || ext == ".mobi" || ext == ".azw3" || ext == ".kf8" || ext == ".fb2":
		return bookThumbnail(ctx, file, ext)
	case isRAW(name):
		return rawThumbnail(ctx, file)
	default:
		return runWithPool(ctx, slots, file, sniffDemuxer(file, name), "ffmpeg", 2<<20, "-map", "0:v:0", "-frames:v", "1",
			"-vf", "scale=384:384:force_original_aspect_ratio=decrease", "-pix_fmt", "rgb24", "-threads", "1", "-c:v", "png", "-f", "image2pipe", "pipe:1")
	}
}

func Thumbnail(ctx context.Context, file *os.File, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, cacheable := cacheKey(file, name)
	if !cacheable {
		return renderThumbnail(ctx, file, name)
	}

	// Skip redundant second disk Lstat when caller (e.g. file_api.go) just
	// missed on ReadThumbCache for this exact key moments ago.
	if !consumeRecentMiss(key) {
		if cached, ok := readThumbCache(key); ok {
			return cached, nil
		}
	}

	// Per-cacheKey ref-counted singleflight so concurrent misses never run
	// duplicate ffmpeg/pdftoppm/RAW decodes while remaining safe when individual
	// callers cancel and close their *os.File.
	thumbFlightMu.Lock()
	flight, joining := thumbFlights[key]
	if joining {
		flight.mu.Lock()
		flight.waiters++
		flight.mu.Unlock()
		thumbFlightMu.Unlock()
	} else {
		// Open an independent open-file description so the background flight
		// stays valid even if caller 1 cancels and closes file while caller 2 waits.
		ownFile, openErr := os.Open("/proc/self/fd/" + strconv.FormatUint(uint64(file.Fd()), 10))
		runtime.KeepAlive(file)
		if openErr != nil {
			thumbFlightMu.Unlock()
			data, err := renderThumbnail(ctx, file, name)
			if err == nil {
				writeThumbCache(key, data)
			}
			return data, err
		}
		workCtx, cancel := context.WithCancel(context.Background())
		flight = &thumbFlight{
			waiters: 1,
			cancel:  cancel,
			done:    make(chan struct{}),
		}
		thumbFlights[key] = flight
		thumbFlightMu.Unlock()

		go func() {
			defer ownFile.Close()
			defer cancel()
			data, err := renderThumbnail(workCtx, ownFile, name)
			if err == nil {
				writeThumbCache(key, data)
			}
			flight.data = data
			flight.err = err
			thumbFlightMu.Lock()
			if thumbFlights[key] == flight {
				delete(thumbFlights, key)
			}
			thumbFlightMu.Unlock()
			close(flight.done)
		}()
	}

	select {
	case <-flight.done:
		if flight.err != nil {
			if errors.Is(flight.err, context.Canceled) && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, flight.err
		}
		return flight.data, nil
	case <-ctx.Done():
		flight.mu.Lock()
		flight.waiters--
		shouldCancel := flight.waiters == 0
		flight.mu.Unlock()
		if shouldCancel {
			flight.cancel()
		}
		return nil, ctx.Err()
	}
}

// Subtitle selects a global stream index. Only -1 accepts a standalone subtitle.
func Subtitle(ctx context.Context, file *os.File, name string, track int) ([]byte, error) {
	demuxer := sniffDemuxer(file, name)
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
	data, err := runWithPool(ctx, probeSlots, file, demuxer, "ffmpeg", 4<<20, "-map", "0:"+strconv.Itoa(track), "-vn", "-an", "-dn", "-c:s", "webvtt", "-f", "webvtt", "pipe:1")
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, []byte("WEBVTT")) || !bytes.Contains(data, []byte(" --> ")) || !utf8.Valid(data) {
		return nil, errMedia
	}
	return data, nil
}

// Transcode streams browser-compatible H.264/AAC fragmented MP4 for videos
// whose native container or codec cannot be decoded directly by the browser.
func Transcode(parent context.Context, file *os.File, name string, startSec float64, w io.Writer) error {
	demuxer := sniffDemuxer(file, name)
	switch demuxer {
	case "mov", "matroska", "mpegts", "flv", "avi", "mpeg", "ogg", "asf":
	default:
		return errMedia
	}
	if file == nil || startSec < 0 || startSec > 86400 || math.IsNaN(startSec) || math.IsInf(startSec, 0) {
		return errMedia
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Hour)
	defer cancel()
	select {
	case transcodeSlots <- struct{}{}:
		defer func() { <-transcodeSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return errMedia
	}
	input, err := os.Open("/proc/self/fd/" + strconv.FormatUint(uint64(file.Fd()), 10))
	runtime.KeepAlive(file)
	if err != nil {
		return errMedia
	}
	defer input.Close()
	args := []string{"-nostdin", "-v", "error", "-max_alloc", "134217728", "-threads", "2", "-filter_threads", "2", "-protocol_whitelist", "fd"}
	if startSec > 0 {
		args = append(args, "-ss", strconv.FormatFloat(startSec, 'f', 3, 64))
	}
	args = append(args,
		"-f", demuxer, "-i", "fd:",
		"-map", "0:v:0?", "-map", "0:a:0?", "-sn", "-dn",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
		"-vf", "scale=min(1920\\,iw):-2",
		"-c:a", "aac", "-b:a", "128k", "-ac", "2",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1",
	)
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = input
	cmd.Stdout = w
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if parent.Err() != nil {
			return parent.Err()
		}
		return errMedia
	}
	return nil
}
