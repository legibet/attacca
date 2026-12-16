//go:build loopback && linux

package output

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The loopback tests play into a null sink of their own, which pactl loads
// for each test at the rate the test plays at, so that nothing converts the
// samples, and they record its monitor with parec. They run against
// PipeWire's pulse server and against PulseAudio. Neither the sink nor the
// streams are saved in WirePlumber's state: state.restore-props=false. The
// user's sinks, their volumes and the default sink are left alone.

// testSink loads a null sink running at rate, points the device's stream to
// it through PULSE_SINK, and unloads it when the test ends. It skips the
// test when no sound server answers.
func testSink(t *testing.T, rate int) string {
	t.Helper()
	if err := load(); err != nil {
		t.Skip("libpulse: ", err)
	}
	if out, err := exec.Command("pactl", "info").CombinedOutput(); err != nil {
		t.Skipf("no PulseAudio or PipeWire server answers: %v %s", err, out)
	}
	name := fmt.Sprintf("attacca_test_%d", rate)
	out, err := exec.Command("pactl", "load-module", "module-null-sink",
		"sink_name="+name, "rate="+strconv.Itoa(rate), "format=float32le", "channels=2",
		"channel_map=front-left,front-right",
		// PulseAudio's sink, rewound as a stream starts or corks, takes
		// the first milliseconds of a run from the monitor: pacat's too.
		// PipeWire takes the argument and does not rewind.
		"norewinds=1",
		// PulseAudio takes a value with spaces only in quotes.
		fmt.Sprintf("sink_properties='node.force-rate=%d state.restore-props=false node.description=%s'", rate, name),
	).CombinedOutput()
	if err != nil {
		t.Fatalf("loading the null sink: %v %s", err, out)
	}
	module := strings.TrimSpace(string(out))
	t.Cleanup(func() {
		if out, err := exec.Command("pactl", "unload-module", module).CombinedOutput(); err != nil {
			t.Errorf("unloading the null sink: %v %s", err, out)
		}
	})
	t.Setenv("PULSE_SINK", name)
	t.Setenv("PULSE_PROP", "state.restore-props=false")
	return name
}

// A capture is parec recording a sink's monitor.
type capture struct {
	t    *testing.T
	cmd  *exec.Cmd
	mu   sync.Mutex
	out  bytes.Buffer
	done chan struct{}
}

func (c *capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.Write(p)
}

func (c *capture) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.Len()
}

// startCapture records sink's monitor at rate and returns once the
// recording runs.
func startCapture(t *testing.T, sink string, rate int) *capture {
	t.Helper()
	c := &capture{t: t, done: make(chan struct{})}
	c.cmd = exec.Command("parec", "--device="+sink+".monitor", "--raw", "--format=float32le",
		"--rate="+strconv.Itoa(rate), "--channels=2", "--latency-msec=10",
		"--property=state.restore-props=false")
	c.cmd.Stdout = c
	c.cmd.Stderr = os.Stderr
	if err := c.cmd.Start(); err != nil {
		t.Skip("parec: ", err)
	}
	go func() {
		_ = c.cmd.Wait() // killed or interrupted
		close(c.done)
	}()
	t.Cleanup(func() {
		_ = c.cmd.Process.Kill()
		<-c.done
	})
	for deadline := time.Now().Add(3 * time.Second); c.len() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("parec records nothing")
		}
	}
	return c
}

// stop ends the recording, after what was played last has reached it, and
// returns the frames recorded, interleaved.
func (c *capture) stop() []float32 {
	time.Sleep(200 * time.Millisecond)
	if err := c.cmd.Process.Signal(syscall.SIGINT); err != nil {
		c.t.Fatal(err)
	}
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.out.Bytes()
	f := make([]float32, len(b)/8*Channels)
	if err := binary.Read(bytes.NewReader(b[:len(f)*4]), binary.LittleEndian, f); err != nil {
		c.t.Fatal(err)
	}
	return f
}
