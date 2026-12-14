package job

import "testing"

func TestValidFilename(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"clip.mp4", true},
		{"CLIP.MP4", true},
		{"a b.mov", true},
		{"x.webm", true},
		{"x.mkv", true},
		{"x.avi", false},
		{"clip.mp4.exe", false},
		{"noext", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := ValidFilename(tt.name); got != tt.want {
			t.Errorf("ValidFilename(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestContentType(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"master.m3u8", "application/vnd.apple.mpegurl"},
		{"seg_001.ts", "video/mp2t"},
		{"thumb_poster.webp", "image/webp"},
		{"input.MP4", "video/mp4"},
		{"input.mkv", "video/x-matroska"},
		{"weird.bin", "application/octet-stream"},
	}
	for _, tt := range tests {
		if got := ContentType(tt.name); got != tt.want {
			t.Errorf("ContentType(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestRawKeyRoundTrip(t *testing.T) {
	key := RawKey("job-1", "my clip.mp4")
	if want := "uploads/job-1/my clip.mp4"; key != want {
		t.Fatalf("RawKey = %q, want %q", key, want)
	}
	id, ok := ParseRawKey(key)
	if !ok || id != "job-1" {
		t.Fatalf("ParseRawKey(%q) = %q, %v", key, id, ok)
	}
}

func TestCompressionPct(t *testing.T) {
	tests := []struct {
		name       string
		input, out int64
		want       float64
	}{
		{"half", 1000, 500, 50},
		{"none", 1000, 1000, 0},
		{"unknown input", 0, 100, 0},
	}
	for _, tt := range tests {
		got := Result{InputBytes: tt.input, OutputBytes: tt.out}.CompressionPct()
		if got != tt.want {
			t.Errorf("%s: CompressionPct = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestParseRawKeyRejects(t *testing.T) {
	for _, key := range []string{"", "uploads/", "uploads/job-1", "outputs/job-1/a.mp4", "jobs/a.mp4"} {
		if id, ok := ParseRawKey(key); ok {
			t.Errorf("ParseRawKey(%q) = %q, true, want false", key, id)
		}
	}
}

func TestRawKeyStripsPath(t *testing.T) {
	if got, want := RawKey("j", "../../etc/passwd"), "uploads/j/passwd"; got != want {
		t.Errorf("RawKey = %q, want %q", got, want)
	}
}
