// Package transcoder turns an input video into an ABR HLS ladder plus WebP
// thumbnails. It shells out to ffmpeg/ffprobe and has no AWS dependency, which
// is what makes it testable without credentials.
package transcoder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// ErrInvalidMedia means ffprobe found no usable video stream. Wrapped so the
// consumer can tell "bad file" from "ffmpeg failed".
var ErrInvalidMedia = errors.New("invalid media")

// Media is the subset of ffprobe output the pipeline needs.
type Media struct {
	DurationSec float64
	Width       int
	Height      int
	Container   string // ffprobe format_name, e.g. "mov,mp4,m4a,3gp,3g2,mj2"
	Bytes       int64
	HasAudio    bool
}

type probeDoc struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
	Format struct {
		Duration   string `json:"duration"`
		FormatName string `json:"format_name"`
		Size       string `json:"size"`
	} `json:"format"`
}

// Probe reads container and stream metadata and rejects anything that is not a
// playable video in an accepted container.
func Probe(ctx context.Context, path string) (Media, error) {
	out, err := runOutput(ctx, "ffprobe",
		"-v", "error", "-print_format", "json", "-show_format", "-show_streams", path)
	if err != nil {
		return Media{}, fmt.Errorf("%w: %v", ErrInvalidMedia, err)
	}

	var doc probeDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		return Media{}, fmt.Errorf("%w: unreadable probe output: %v", ErrInvalidMedia, err)
	}

	m := Media{Container: doc.Format.FormatName}
	for _, s := range doc.Streams {
		switch s.CodecType {
		case "video":
			if m.Width == 0 {
				m.Width, m.Height = s.Width, s.Height
			}
		case "audio":
			m.HasAudio = true
		}
	}

	if m.Width == 0 || m.Height == 0 {
		return Media{}, fmt.Errorf("%w: no video stream", ErrInvalidMedia)
	}
	if !containerOK(m.Container) {
		return Media{}, fmt.Errorf("%w: container %q", ErrInvalidMedia, m.Container)
	}

	m.DurationSec, err = strconv.ParseFloat(doc.Format.Duration, 64)
	if err != nil || m.DurationSec < 0.5 {
		return Media{}, fmt.Errorf("%w: duration %q", ErrInvalidMedia, doc.Format.Duration)
	}

	if n, err := strconv.ParseInt(doc.Format.Size, 10, 64); err == nil {
		m.Bytes = n
	} else if st, err := os.Stat(path); err == nil {
		m.Bytes = st.Size()
	}

	return m, nil
}

// containerOK accepts the four formats the pipeline promises to support.
func containerOK(name string) bool {
	for _, part := range strings.Split(name, ",") {
		switch strings.TrimSpace(part) {
		case "mp4", "mov", "matroska", "webm":
			return true
		}
	}
	return false
}

// videoDims reads the decoded frame size. Works on playlists and images too,
// which is how the master playlist gets exact RESOLUTION values.
func videoDims(ctx context.Context, path string) (int, int, error) {
	out, err := runOutput(ctx, "ffprobe",
		"-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height", "-of", "csv=p=0", path)
	if err != nil {
		return 0, 0, err
	}
	// A playlist can report the stream once per segment, so take the first
	// well-formed line.
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Split(strings.TrimSpace(line), ",")
		if len(fields) != 2 {
			continue
		}
		w, err1 := strconv.Atoi(fields[0])
		h, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		return w, h, nil
	}
	return 0, 0, fmt.Errorf("unexpected ffprobe dimensions %q for %s", out, path)
}

// run executes a command and returns the last 4 KB of stderr on failure, which
// is enough to see the real ffmpeg error without storing megabytes of logs.
func run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	var tail tailBuffer
	cmd.Stdout = io.Discard
	cmd.Stderr = &tail
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, tail.String())
	}
	return nil
}

// runOutput executes a command and returns stdout.
func runOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var tail tailBuffer
	cmd.Stderr = &tail
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", name, err, tail.String())
	}
	return out, nil
}

type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = append(t.b[:0], t.b[len(t.b)-4096:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
