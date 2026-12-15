package client

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAudioArgs(t *testing.T) {
	cases := []struct {
		name    string
		device  string
		channel int
		loop    bool
		want    []string
		wantErr bool
	}{
		{
			name: "all channels on the default device",
			want: []string{"--", "/s.wav"},
		},
		{
			name:    "left on a device",
			device:  "hw:1,0",
			channel: 1,
			want: []string{"--audio-device=alsa/hw:1,0", "--audio-channels=stereo",
				"--af=lavfi=[aformat=channel_layouts=mono,pan=stereo|c0=c0|c1=0*c0]", "--", "/s.wav"},
		},
		{
			name:    "right, looping",
			channel: 2,
			loop:    true,
			want: []string{"--audio-channels=stereo",
				"--af=lavfi=[aformat=channel_layouts=mono,pan=stereo|c0=0*c0|c1=c0]",
				"--loop-file=inf", "--", "/s.wav"},
		},
		{name: "channel out of range", channel: 3, wantErr: true},
		{name: "negative channel", channel: -1, wantErr: true},
	}

	common := []string{"--no-config", "--no-video", "--input-terminal=no", "--msg-level=all=error"}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := audioArgs(c.device, c.channel, "/s.wav", c.loop)
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := append(slices.Clone(common), c.want...)
			if !slices.Equal(got, want) {
				t.Fatalf("got %q\nwant %q", got, want)
			}
		})
	}
}

// fakeMpv puts an mpv on PATH that sleeps while looping, fails for a file
// named bad.wav, and otherwise exits at once.
func fakeMpv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
for a in "$@"; do
	case "$a" in
	--loop-file=inf) exec sleep 60 ;;  # a looping sound plays until stopped
	*bad.wav) echo "device busy" >&2; exit 2 ;;
	esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "mpv"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, f := range []string{"ok.wav", "bad.wav"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestAudioPlayer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script for mpv")
	}

	dir := fakeMpv(t)
	done := make(chan audioResult)
	quit := make(chan struct{})
	defer close(quit)
	ap := newAudioPlayer(done, quit)

	running := func(id string) bool {
		ap.lock.Lock()
		defer ap.lock.Unlock()
		return ap.procs[id] != nil
	}

	// a failure after start is reported with mpv's message
	if err := ap.play("a", "", 1, filepath.Join(dir, "bad.wav"), false); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.id != "a" || !strings.Contains(r.err.Error(), "device busy") {
			t.Fatalf("unexpected result %v: %v", r.id, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no error reported")
	}

	// a missing file is refused before mpv starts
	if err := ap.play("a", "", 0, filepath.Join(dir, "missing.wav"), false); err == nil {
		t.Fatal("expected an error for a missing file")
	}

	// stopLoop ends a looping sound, and the stop is not reported
	if err := ap.play("b", "", 2, filepath.Join(dir, "ok.wav"), true); err != nil {
		t.Fatal(err)
	}
	if !running("b") {
		t.Fatal("looping sound not running")
	}
	ap.stopLoop("b")
	if running("b") {
		t.Fatal("looping sound still running")
	}

	// playing an action again replaces its sound, and stopAll ends it
	if err := ap.play("c", "", 0, filepath.Join(dir, "ok.wav"), true); err != nil {
		t.Fatal(err)
	}
	first := ap.procs["c"]
	if err := ap.play("c", "", 0, filepath.Join(dir, "ok.wav"), true); err != nil {
		t.Fatal(err)
	}
	if !first.stopped {
		t.Fatal("first sound not stopped")
	}
	ap.stopAll()
	if running("c") {
		t.Fatal("sound still running after stopAll")
	}

	select {
	case r := <-done:
		t.Fatalf("unexpected result %v: %v", r.id, r.err)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestAudioMessage(t *testing.T) {
	got := audioMessage("[ao/alsa] Playback open error\n[ao] Failed to initialize\n\n")
	want := "[ao/alsa] Playback open error; [ao] Failed to initialize"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
