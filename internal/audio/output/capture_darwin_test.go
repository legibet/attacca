//go:build loopback && darwin

package output

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The loopback tests play through the virtual device BlackHole 2ch and
// capture what it hears from its input side, in a C helper built with cc:
// its input IOProc runs on a realtime thread, where Go must not run. The
// helper sets BlackHole's volume to unity and unmutes it while it runs, and
// puts both back as it exits, also when the test dies and its stdin closes.

const blackHoleUID = "BlackHole2ch_UID"

const captureSource = `
#include <CoreAudio/CoreAudio.h>
#include <CoreFoundation/CoreFoundation.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define GLOBAL kAudioObjectPropertyScopeGlobal
static AudioObjectID dev;
static float *got;
static long cap, filled;
static struct { long frame; double sample; UInt64 host; } *times;
static long ntimes, captimes;
static float volume[2]; static UInt32 mute[2]; static int hasVolume[2], hasMute[2], touched;

static OSStatus get(AudioObjectID d, AudioObjectPropertySelector s, AudioObjectPropertyScope sc, void *v, UInt32 n) {
	AudioObjectPropertyAddress a = {s, sc, 0}; return AudioObjectGetPropertyData(d, &a, 0, NULL, &n, v);
}
static OSStatus set(AudioObjectPropertySelector s, AudioObjectPropertyScope sc, void *v, UInt32 n) {
	AudioObjectPropertyAddress a = {s, sc, 0}; return AudioObjectSetPropertyData(dev, &a, 0, NULL, n, v);
}
static AudioObjectPropertyScope scope(int i) { return i ? kAudioDevicePropertyScopeOutput : kAudioDevicePropertyScopeInput; }
// settle sets the volume of scope i to v and returns once it has held for
// 600 ms. A change of BlackHole's rate makes coreaudiod apply the volume it
// saved for the device some 40 ms later, and the saved volume may be one set
// before the last.
static int settle(int i, float v) {
	if (!hasVolume[i]) return 1;
	set(kAudioDevicePropertyVolumeScalar, scope(i), &v, 4);
	for (int k = 0, held = 0; k < 100; k++) {
		usleep(30000);
		float now = -1; get(dev, kAudioDevicePropertyVolumeScalar, scope(i), &now, 4);
		if (now != v) { held = 0; set(kAudioDevicePropertyVolumeScalar, scope(i), &v, 4); }
		else if (++held == 20) return 1;
	}
	return 0;
}
static void restore(void) {
	if (!touched) return;
	touched = 0;
	for (int i = 0; i < 2; i++) {
		settle(i, volume[i]);
		if (hasMute[i]) set(kAudioDevicePropertyMute, scope(i), &mute[i], 4);
	}
	for (int i = 0; i < 2; i++) {
		float v = -1; UInt32 m = 9;
		get(dev, kAudioDevicePropertyVolumeScalar, scope(i), &v, 4); get(dev, kAudioDevicePropertyMute, scope(i), &m, 4);
		fprintf(stderr, "restored %s volume %g mute %u\n", i ? "output" : "input", v, m);
	}
}
static void quit(int sig) { restore(); _exit(1); }
static OSStatus input(AudioObjectID d, const AudioTimeStamp *now, const AudioBufferList *in, const AudioTimeStamp *t,
		AudioBufferList *out, const AudioTimeStamp *outTime, void *user) {
	if (!in || in->mNumberBuffers != 1 || in->mBuffers[0].mNumberChannels != 2) return 0;
	long n = in->mBuffers[0].mDataByteSize / 8;
	if (ntimes < captimes) { times[ntimes].frame = filled; times[ntimes].sample = t->mSampleTime; times[ntimes].host = t->mHostTime; ntimes++; }
	if (filled + n > cap) n = cap - filled;
	if (n > 0) { memcpy(got + 2 * filled, in->mBuffers[0].mData, n * 8); filled += n; }
	return 0;
}
int main(int argc, char **argv) {
	if (argc != 4) return 2;
	double seconds = atof(argv[3]);
	AudioObjectID devs[256]; UInt32 bytes = sizeof(devs);
	AudioObjectPropertyAddress list = {kAudioHardwarePropertyDevices, GLOBAL, 0};
	if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &list, 0, NULL, &bytes, devs)) return 2;
	CFStringRef want = CFStringCreateWithCString(NULL, argv[1], kCFStringEncodingUTF8);
	for (int i = 0; i < bytes / sizeof(*devs); i++) {
		CFStringRef uid = NULL;
		if (!get(devs[i], kAudioDevicePropertyDeviceUID, GLOBAL, &uid, sizeof(uid)) && uid) {
			if (CFEqual(uid, want)) dev = devs[i];
			CFRelease(uid);
		}
	}
	if (!dev) { printf("skip: no BlackHole 2ch\n"); return 3; }
	AudioObjectPropertySelector defaults[] = {kAudioHardwarePropertyDefaultOutputDevice, kAudioHardwarePropertyDefaultSystemOutputDevice, kAudioHardwarePropertyDefaultInputDevice};
	for (int i = 0; i < 3; i++) {
		AudioObjectID def = 0; get(kAudioObjectSystemObject, defaults[i], GLOBAL, &def, sizeof(def));
		if (def == dev) { printf("skip: BlackHole is a system default device\n"); return 3; }
	}
	UInt32 running = 0; get(dev, kAudioDevicePropertyDeviceIsRunningSomewhere, GLOBAL, &running, sizeof(running));
	if (running) { printf("skip: BlackHole is in use\n"); return 3; }
	double rate = 0; get(dev, kAudioDevicePropertyNominalSampleRate, GLOBAL, &rate, sizeof(rate));
	cap = (long)(rate * seconds); got = calloc(cap * 2, sizeof(float));
	captimes = cap / 16 + 16; times = calloc(captimes, sizeof(*times));
	for (long p = 0; p < cap * 2; p += 1024) got[p] = 0;
	for (int i = 0; i < 2; i++) {
		hasVolume[i] = !get(dev, kAudioDevicePropertyVolumeScalar, scope(i), &volume[i], 4);
		hasMute[i] = !get(dev, kAudioDevicePropertyMute, scope(i), &mute[i], 4);
	}
	touched = 1; atexit(restore); signal(SIGTERM, quit); signal(SIGINT, quit); signal(SIGPIPE, quit);
	UInt32 off = 0;
	for (int i = 0; i < 2; i++) {
		if (!settle(i, 1)) return 2;
		if (hasMute[i] && set(kAudioDevicePropertyMute, scope(i), &off, 4)) return 2;
	}
	int unity = 1;
	AudioDeviceIOProcID proc;
	if (AudioDeviceCreateIOProcID(dev, input, NULL, &proc) || AudioDeviceStart(dev, proc)) return 2;
	usleep(100000);
	printf("ready %.0f\n", rate); fflush(stdout);
	char buf[256]; while (read(0, buf, sizeof(buf)) > 0) {}
	AudioDeviceStop(dev, proc); AudioDeviceDestroyIOProcID(dev, proc);
	for (int i = 0; i < 2; i++) {
		float v = 0; get(dev, kAudioDevicePropertyVolumeScalar, scope(i), &v, 4);
		if (hasVolume[i] && v != 1) unity = 0;
	}
	restore();
	FILE *f = fopen(argv[2], "wb"); fwrite(got, 8, filled, f); fclose(f);
	char tp[4096]; snprintf(tp, sizeof(tp), "%s.times", argv[2]);
	f = fopen(tp, "wb"); fwrite(times, sizeof(*times), ntimes, f); fclose(f);
	if (!unity) { printf("BlackHole's volume changed while capturing\n"); return 4; }
	printf("captured %ld\n", filled); fflush(stdout);
	return 0;
}
`

var (
	helperOnce sync.Once
	helperPath string
	helperErr  string
)

// buildHelper compiles the capture helper once per test binary.
func buildHelper(t *testing.T) string {
	t.Helper()
	helperOnce.Do(func() {
		dir, err := os.MkdirTemp("", "attacca-capture")
		if err != nil {
			helperErr = err.Error()
			return
		}
		src := filepath.Join(dir, "capture.c")
		if err := os.WriteFile(src, []byte(captureSource), 0o600); err != nil {
			helperErr = err.Error()
			return
		}
		helperPath = filepath.Join(dir, "capture")
		out, err := exec.Command("cc", "-O2", "-o", helperPath, src, "-framework", "CoreAudio", "-framework", "CoreFoundation").CombinedOutput()
		if err != nil {
			helperErr = "cc: " + err.Error() + "\n" + string(out)
		}
	})
	if helperErr != "" {
		t.Skip("building the capture helper: " + helperErr)
	}
	return helperPath
}

// A capture is BlackHole's input recorded while it runs.
type capture struct {
	t     *testing.T
	cmd   *exec.Cmd
	stdin io.WriteCloser
	out   *bufio.Reader
	path  string
	rate  int
}

// startCapture records BlackHole's input at the rate it has now, for up to
// seconds, and returns once the recording runs. It skips the test when
// BlackHole is absent, is a system default or is in use.
func startCapture(t *testing.T, seconds float64) *capture {
	t.Helper()
	bin := buildHelper(t)
	c := &capture{t: t, path: filepath.Join(t.TempDir(), "captured.f32")}
	c.cmd = exec.Command(bin, blackHoleUID, c.path, strconv.FormatFloat(seconds, 'f', -1, 64))
	c.cmd.Stderr = os.Stderr
	var err error
	if c.stdin, err = c.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	stdout, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.out = bufio.NewReader(stdout)
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := c.out.ReadString('\n')
	if strings.HasPrefix(line, "skip:") {
		_ = c.cmd.Wait() // it said why
		t.Skip(strings.TrimSpace(line))
	}
	var rate float64
	if _, err := fmt.Sscanf(line, "ready %g", &rate); err != nil {
		c.stdin.Close()
		_ = c.cmd.Wait() // its stderr says why
		t.Fatalf("capture helper: %q", line)
	}
	c.rate = int(rate)
	t.Cleanup(func() {
		if c.cmd.ProcessState == nil {
			c.stdin.Close()
			_ = c.cmd.Wait() // the test failed already
		}
	})
	return c
}

// stop ends the recording and returns the frames heard, interleaved.
func (c *capture) stop() []float32 {
	c.t.Helper()
	c.stdin.Close()
	out, _ := io.ReadAll(c.out)
	if err := c.cmd.Wait(); err != nil {
		c.t.Fatalf("capture helper: %v: %s", err, out)
	}
	b, err := os.ReadFile(c.path)
	if err != nil {
		c.t.Fatal(err)
	}
	s := make([]float32, len(b)/4)
	for i := range s {
		s[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return s
}
