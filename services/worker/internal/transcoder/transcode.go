package transcoder

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sakkshm/prism/internal/job"
)

// rendition is one rung of the HLS ladder. BANDWIDTH is the value advertised in
// master.m3u8 (video maxrate plus audio plus container overhead).
type rendition struct {
	dir       string
	height    int
	crf       string
	maxrate   string
	bufsize   string
	bandwidth int
}

var ladder = []rendition{
	{dir: "720p", height: 720, crf: "21", maxrate: "2800k", bufsize: "5600k", bandwidth: 3000000},
	{dir: "480p", height: 480, crf: "22", maxrate: "1400k", bufsize: "2800k", bandwidth: 1500000},
}

// Process transcodes input into outDir. outDir is expected to be empty; the
// caller owns it (a temp dir per job in the worker).
func Process(ctx context.Context, input, outDir string) (job.Result, error) {
	started := time.Now()

	if err := requireTools(); err != nil {
		return job.Result{}, err
	}
	m, err := Probe(ctx, input)
	if err != nil {
		return job.Result{}, err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return job.Result{}, err
	}

	res := job.Result{
		DurationSec: m.DurationSec,
		Width:       m.Width,
		Height:      m.Height,
		InputBytes:  m.Bytes,
		Renditions:  []string{"720p", "480p"},
	}

	for _, r := range ladder {
		dir := filepath.Join(outDir, r.dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return job.Result{}, err
		}
		if err := run(ctx, "ffmpeg", hlsArgs(input, dir, r)...); err != nil {
			return job.Result{}, fmt.Errorf("transcode %s: %w", r.dir, err)
		}
	}

	at := m.DurationSec * 0.2
	for _, img := range []struct {
		name string
		w, h int
		q    int
	}{
		{"thumb_poster.webp", 1280, 720, 85},
		{"thumb_sm.webp", 320, 180, 80},
	} {
		if err := run(ctx, "ffmpeg", imageArgs(input, filepath.Join(outDir, img.name), img.w, img.h, at, img.q)...); err != nil {
			return job.Result{}, fmt.Errorf("thumbnail %s: %w", img.name, err)
		}
	}

	if err := run(ctx, "ffmpeg", storyboardArgs(input, filepath.Join(outDir, "storyboard.webp"), m.DurationSec)...); err != nil {
		return job.Result{}, fmt.Errorf("storyboard: %w", err)
	}

	if err := writeMaster(ctx, outDir); err != nil {
		return job.Result{}, err
	}

	res.OutputBytes, err = dirSize(outDir)
	if err != nil {
		return job.Result{}, err
	}
	res.TranscodeMs = time.Since(started).Milliseconds()
	return res, nil
}

func requireTools() error {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			return fmt.Errorf("%s not found in PATH: %w", name, err)
		}
	}
	return nil
}

func hlsArgs(input, dir string, r rendition) []string {
	// force_key_frames makes every segment start on a keyframe regardless of
	// source frame rate, which -g alone cannot guarantee.
	return []string{
		"-hide_banner", "-nostdin", "-y",
		"-i", input,
		"-vf", "scale=-2:" + strconv.Itoa(r.height),
		"-c:v", "libx264", "-preset", "veryfast", "-profile:v", "main",
		"-crf", r.crf, "-maxrate", r.maxrate, "-bufsize", r.bufsize,
		"-force_key_frames", "expr:gte(t,n_forced*6)",
		"-sc_threshold", "0",
		"-c:a", "aac", "-b:a", "128k", "-ac", "2",
		"-f", "hls", "-hls_time", "6", "-hls_playlist_type", "vod",
		"-hls_flags", "independent_segments",
		"-hls_segment_filename", filepath.Join(dir, "seg_%03d.ts"),
		filepath.Join(dir, "index.m3u8"),
	}
}

func imageArgs(input, out string, w, h int, at float64, quality int) []string {
	vf := fmt.Sprintf(
		"scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black",
		w, h, w, h)
	return []string{
		"-hide_banner", "-nostdin", "-y",
		"-ss", strconv.FormatFloat(at, 'f', 3, 64),
		"-i", input,
		"-frames:v", "1",
		"-vf", vf,
		"-c:v", "libwebp", "-quality", strconv.Itoa(quality),
		out,
	}
}

func storyboardArgs(input, out string, duration float64) []string {
	// Nine evenly spaced frames across the timeline, tiled in one decode pass.
	rate := 9 / duration
	vf := fmt.Sprintf("fps=%.6f,scale=320:180,tile=3x3", rate)
	return []string{
		"-hide_banner", "-nostdin", "-y",
		"-i", input,
		"-vf", vf,
		"-frames:v", "1",
		"-c:v", "libwebp", "-quality", "80",
		out,
	}
}

// writeMaster writes master.m3u8 with exact dimensions read back from each
// rendered playlist. CODECS is intentionally omitted: a declared codec string
// that disagrees with the encoded stream makes some players refuse the stream.
func writeMaster(ctx context.Context, outDir string) error {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")
	for _, r := range ladder {
		path := filepath.Join(r.dir, "index.m3u8")
		w, h, err := videoDims(ctx, filepath.Join(outDir, path))
		if err != nil {
			return fmt.Errorf("master: %w", err)
		}
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d\n%s\n", r.bandwidth, w, h, path)
	}
	return os.WriteFile(filepath.Join(outDir, "master.m3u8"), []byte(b.String()), 0o644)
}

func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}
