package transcoder

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var toolsOK bool

func TestMain(m *testing.M) {
	_, errFFmpeg := exec.LookPath("ffmpeg")
	_, errProbe := exec.LookPath("ffprobe")
	toolsOK = errFFmpeg == nil && errProbe == nil
	os.Exit(m.Run())
}

func needTools(t *testing.T) {
	t.Helper()
	if !toolsOK {
		t.Skip("ffmpeg/ffprobe not installed")
	}
}

// makeClip builds a deterministic 6s 1280x720 clip with audio. Generating it
// beats committing a binary fixture, and keeps the test self-contained.
func makeClip(t *testing.T, withAudio bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clip.mp4")
	args := []string{
		"-hide_banner", "-nostdin", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30",
	}
	if withAudio {
		args = append(args, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000")
	}
	args = append(args,
		"-t", "6",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
	)
	if withAudio {
		args = append(args, "-c:a", "aac", "-shortest")
	}
	args = append(args, path)

	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("make clip: %v: %s", err, out)
	}
	return path
}

func TestProbeClip(t *testing.T) {
	needTools(t)
	m, err := Probe(context.Background(), makeClip(t, true))
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if m.Width != 1280 || m.Height != 720 {
		t.Errorf("dims = %dx%d, want 1280x720", m.Width, m.Height)
	}
	if math.Abs(m.DurationSec-6) > 0.3 {
		t.Errorf("duration = %.3f, want ~6", m.DurationSec)
	}
	if !strings.Contains(m.Container, "mp4") {
		t.Errorf("container = %q, want to contain mp4", m.Container)
	}
	if !m.HasAudio {
		t.Error("HasAudio = false, want true")
	}
	if m.Bytes <= 0 {
		t.Errorf("bytes = %d, want > 0", m.Bytes)
	}
}

func TestProbeRejectsGarbage(t *testing.T) {
	needTools(t)
	path := filepath.Join(t.TempDir(), "bad.mp4")
	if err := os.WriteFile(path, []byte("this is definitely not a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Probe(context.Background(), path); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("Probe error = %v, want ErrInvalidMedia", err)
	}
}

func TestProbeRejectsMissingFile(t *testing.T) {
	needTools(t)
	if _, err := Probe(context.Background(), "/nonexistent/clip.mp4"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("Probe error = %v, want ErrInvalidMedia", err)
	}
}

func TestProcess(t *testing.T) {
	needTools(t)
	input := makeClip(t, true)
	out := t.TempDir()

	res, err := Process(context.Background(), input, out)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	if res.Width != 1280 || res.Height != 720 {
		t.Errorf("source dims = %dx%d, want 1280x720", res.Width, res.Height)
	}
	if math.Abs(res.DurationSec-6) > 0.3 {
		t.Errorf("duration = %.3f, want ~6", res.DurationSec)
	}
	if res.OutputBytes <= 0 {
		t.Errorf("output bytes = %d, want > 0", res.OutputBytes)
	}
	if res.TranscodeMs <= 0 {
		t.Errorf("transcode ms = %d, want > 0", res.TranscodeMs)
	}
	if len(res.Renditions) != 2 {
		t.Errorf("renditions = %v, want two", res.Renditions)
	}

	for _, name := range []string{
		"master.m3u8",
		"720p/index.m3u8", "720p/seg_000.ts",
		"480p/index.m3u8", "480p/seg_000.ts",
		"thumb_poster.webp", "thumb_sm.webp", "storyboard.webp",
	} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Errorf("missing %s: %v", name, err)
		}
	}

	for _, want := range []struct {
		path string
		w, h int
	}{
		{"720p/index.m3u8", 1280, 720},
		{"480p/index.m3u8", 854, 480},
		{"thumb_poster.webp", 1280, 720},
		{"thumb_sm.webp", 320, 180},
		{"storyboard.webp", 960, 540},
	} {
		w, h, err := videoDims(context.Background(), filepath.Join(out, want.path))
		if err != nil {
			t.Errorf("%s: %v", want.path, err)
			continue
		}
		if w != want.w || h != want.h {
			t.Errorf("%s = %dx%d, want %dx%d", want.path, w, h, want.w, want.h)
		}
	}

	master, err := os.ReadFile(filepath.Join(out, "master.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(master)
	for _, want := range []string{
		"#EXTM3U",
		"RESOLUTION=1280x720",
		"RESOLUTION=854x480",
		"720p/index.m3u8",
		"480p/index.m3u8",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("master.m3u8 missing %q", want)
		}
	}

	// Each rendition playlist must be a finished VOD stream.
	for _, name := range []string{"720p/index.m3u8", "480p/index.m3u8"} {
		b, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "#EXT-X-ENDLIST") {
			t.Errorf("%s missing #EXT-X-ENDLIST", name)
		}
	}
}

func TestProcessSilentVideo(t *testing.T) {
	needTools(t)
	input := makeClip(t, false)
	out := t.TempDir()
	if _, err := Process(context.Background(), input, out); err != nil {
		t.Fatalf("Process on silent video: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "master.m3u8")); err != nil {
		t.Error(err)
	}
}

func TestProcessRejectsGarbage(t *testing.T) {
	needTools(t)
	path := filepath.Join(t.TempDir(), "bad.mp4")
	if err := os.WriteFile(path, []byte("not a video at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Process(context.Background(), path, t.TempDir()); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("Process error = %v, want ErrInvalidMedia", err)
	}
}
