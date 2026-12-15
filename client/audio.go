package client

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// A rule's play audio action plays its file with mpv, one process per
// action. A channel of 1 or 2 mixes the file down to mono and plays it on
// the left or right channel only, so one stereo output, such as a USB DAC,
// drives two sets of speakers.

// audioPlayer tracks the mpv process each play audio action started, so
// playing an action again replaces its sound and a looping sound can be
// stopped.
type audioPlayer struct {
	lock  sync.Mutex
	procs map[string]*audioProc
	// done receives an action ID and the error its process failed with,
	// unless quit is closed first
	done chan<- audioResult
	quit <-chan struct{}
}

type audioProc struct {
	cmd     *exec.Cmd
	loop    bool
	stopped bool
}

type audioResult struct {
	id  string
	err error
}

func newAudioPlayer(done chan<- audioResult, quit <-chan struct{}) *audioPlayer {
	return &audioPlayer{procs: make(map[string]*audioProc), done: done, quit: quit}
}

// audioArgs returns the mpv arguments to play a file. channel 0 plays the
// file as it is; 1 and 2 play it on the left or right channel.
func audioArgs(device string, channel int, filePath string, loop bool) ([]string, error) {
	args := []string{
		"--no-config",
		"--no-video",
		"--input-terminal=no",
		"--msg-level=all=error",
	}

	if device != "" {
		args = append(args, "--audio-device=alsa/"+device)
	}

	switch channel {
	case 0:
	case 1:
		args = append(args, "--audio-channels=stereo",
			"--af=lavfi=[aformat=channel_layouts=mono,pan=stereo|c0=c0|c1=0*c0]")
	case 2:
		args = append(args, "--audio-channels=stereo",
			"--af=lavfi=[aformat=channel_layouts=mono,pan=stereo|c0=0*c0|c1=c0]")
	default:
		return nil, fmt.Errorf("invalid audio channel %v: use 0 for all, 1 for left, or 2 for right", channel)
	}

	if loop {
		args = append(args, "--loop-file=inf")
	}

	// the path follows -- so a file name cannot be read as an option
	return append(args, "--", filePath), nil
}

// play starts playing a file for an action, replacing any sound the action
// is still playing.
func (ap *audioPlayer) play(id, device string, channel int, filePath string, loop bool) error {
	if err := safePath(filePath); err != nil {
		return fmt.Errorf("invalid audio file path: %w", err)
	}

	args, err := audioArgs(device, channel, filePath, loop)
	if err != nil {
		return err
	}

	if _, err := os.Stat(filePath); err != nil {
		return fmt.Errorf("audio file: %w", err)
	}

	mpv, err := exec.LookPath("mpv")
	if err != nil {
		return fmt.Errorf("playing audio requires mpv: %w", err)
	}

	ap.stop(id)

	var stderr bytes.Buffer
	cmd := exec.Command(mpv, args...)
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting mpv: %w", err)
	}

	p := &audioProc{cmd: cmd, loop: loop}
	ap.lock.Lock()
	ap.procs[id] = p
	ap.lock.Unlock()

	go func() {
		err := cmd.Wait()

		ap.lock.Lock()
		stopped := p.stopped
		if ap.procs[id] == p {
			delete(ap.procs, id)
		}
		ap.lock.Unlock()

		if stopped || err == nil {
			return
		}

		if msg := audioMessage(stderr.String()); msg != "" {
			err = fmt.Errorf("%w: %v", err, msg)
		}

		select {
		case ap.done <- audioResult{id: id, err: fmt.Errorf("playing audio: %w", err)}:
		case <-ap.quit:
		}
	}()

	return nil
}

// audioMessage puts mpv's error output on one line of at most 500 bytes,
// to fit on an action node.
func audioMessage(out string) string {
	var lines []string
	for l := range strings.Lines(out) {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	msg := strings.Join(lines, "; ")
	if len(msg) > 500 {
		msg = msg[:500] + "..."
	}
	return msg
}

// stop ends the sound an action is playing, if any.
func (ap *audioPlayer) stop(id string) {
	ap.lock.Lock()
	defer ap.lock.Unlock()
	ap.kill(id)
}

// stopLoop ends the sound an action is playing if it loops. A sound played
// once plays to the end.
func (ap *audioPlayer) stopLoop(id string) {
	ap.lock.Lock()
	defer ap.lock.Unlock()
	if p := ap.procs[id]; p != nil && p.loop {
		ap.kill(id)
	}
}

// stopAll ends every sound.
func (ap *audioPlayer) stopAll() {
	ap.lock.Lock()
	defer ap.lock.Unlock()
	for id := range ap.procs {
		ap.kill(id)
	}
}

// kill must be called with the lock held.
func (ap *audioPlayer) kill(id string) {
	p := ap.procs[id]
	if p == nil {
		return
	}
	p.stopped = true
	_ = p.cmd.Process.Kill()
	delete(ap.procs, id)
}
