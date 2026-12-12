// micd - one capture for the whole device: the wake word, the voice-reactive ring, and taps.
//
// The microphone array is exclusive, so everything that listens shares one process. It is Go
// for a measured reason: the same loop in Python could not keep up with the capture, which
// then fell behind real time and starved the wake word.
//
// The wake word is scored here, with microWakeWord's model through TECHO5's Go port of it -
// no host in the loop. The capture runs faster than the 48 kHz it is asked for, so what the
// model gets is resampled; the ratio was found by running a recording of the word through
// the model at several rates and keeping the one that scored it (12 kHz, 1.00).
package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	mww "github.com/zserge/microwakeword"
)

const (
	rateSample = 16000
	channels   = 6
	frameSize  = 2 // S16_LE: the AFE converts to this rate itself, as TECHO5 does
	blockBytes = rateSample / 100 * channels * frameSize
	blockFrame = rateSample / 100

	windowFile = "/tmp/wake-until"
	ledPath    = "/sys/class/leds/lp5036:ledmod_%d/%s"
	segments   = 12
)

var (
	dev        = env("MIC_DEV", "hw:0,9")
	modelPath  = env("MIC_MODEL", "/usr/share/mww/alexa.tflite")
	modelRate  = envFloat("MIC_MODEL_RATE", 18000)
	wakeScript = env("MIC_WAKE", "/usr/local/bin/wake.sh")
	vuOn       = env("TAP_VU", "1") != "0"
	vuGate     = envFloat("TAP_VU_GATE", 60)
	vuMax      = envFloat("TAP_VU_MAX", 900)
	windowSecs = envFloat("MIC_WINDOW", 3)
	// a hard cap on one listening turn: nothing should keep the ring awake for minutes
	maxListen = time.Duration(envFloat("MIC_MAX_LISTEN", 12) * float64(time.Second))
	debugEvery = int(envFloat("MIC_DEBUG", 0))
	cutoff     = envFloat("MIC_CUTOFF", 0.75)

	// The acoustic "tap" gesture is off by default: this port has no stock equivalent, and
	// the detector fired on other transients, which at one point left the unit silent.
	tapPeakMin = int(envFloat("TAP_PEAK", 0))
	tapAction  = env("TAP_ACTION", "")
	spkNumid   = env("TAP_SPK_NUMID", "74")
	spkOn      = env("TAP_SPK_ON", "176")
)

// highPass is a one-pole high-pass on the microphone signal. Rooms bring fan and mains
// rumble below a couple of hundred hertz, and both the end pointer and the recogniser work
// on what is left: OpenCapsule does exactly this, and without it quiet speech sits a few
// decibels above the rumble and never counts as speech.
type highPass struct {
	a      float64
	x1, y1 float64
}

func newHighPass(cutoffHz, sampleRate float64) *highPass {
	if cutoffHz <= 0 || sampleRate <= 0 || cutoffHz >= sampleRate/2 {
		return &highPass{a: 1}
	}
	return &highPass{a: 1 / (1 + 2*math.Pi*cutoffHz/sampleRate)}
}

func (h *highPass) process(pcm []int16) {
	if h == nil {
		return
	}
	for i, x := range pcm {
		y := h.a * (h.y1 + float64(x) - h.x1)
		h.x1, h.y1 = float64(x), y
		switch {
		case y > math.MaxInt16:
			y = math.MaxInt16
		case y < math.MinInt16:
			y = math.MinInt16
		}
		pcm[i] = int16(math.Round(y))
	}
}

// sample32 reads one S32_LE sample and keeps its top half: the converter's samples are
// left-aligned, so the model wants exactly these 16 bits.
func sample32(b []byte, off int) int16 {
	if off+1 >= len(b) {
		return 0
	}
	return int16(uint16(b[off]) | uint16(b[off+1])<<8)
}
func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v := os.Getenv(k); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func logf(format string, a ...interface{}) {
	fmt.Printf("micd: "+format+"\n", a...)
}

var (
	level   float64
	painted = -1
	muted   bool
	lastHit    time.Time
	ducked     bool
	assistCmd  *exec.Cmd
	assistIn   io.WriteCloser
	satCarry   []int16
	satPos     float64
	lastWake   time.Time
	prevRms    = 0.0
	micCh      = 0
	micEnergy  = 0.0
	agcPeak    = 200.0
	agcGain    = 1.0
	dbgCounter int
)

func windowOpen() bool {
	b, err := os.ReadFile(windowFile)
	if err != nil {
		return false
	}
	until, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil {
		return false
	}
	return float64(time.Now().UnixNano())/1e9 < until
}

func openWindow() {
	until := float64(time.Now().UnixNano())/1e9 + windowSecs
	os.WriteFile(windowFile, []byte(strconv.FormatFloat(until, 'f', 6, 64)), 0o644)
}

func paint(n int) {
	if n == painted {
		return
	}
	painted = n
	for i := 0; i < segments; i++ {
		colour, bright := "0 0 0", "0"
		if i < n {
			colour, bright = "0 140 255", "255"
		}
		os.WriteFile(fmt.Sprintf(ledPath, i, "color"), []byte(colour), 0o644)
		os.WriteFile(fmt.Sprintf(ledPath, i, "brightness"), []byte(bright), 0o644)
	}
}

// stepFrames holds the stock "listening" frames: ca-active-start_step-0..20 are the ring
// the stock unit shows while it listens, one frame per voice level. Painting them is what
// makes the ring look like stock while it answers you.
type stepFrame [36]byte

var (
	steps    []stepFrame
	lastStep = -1
	endAnims []stepFrame
	endDurs  []time.Duration

	// The ring has three states, and only one of them paints at a time - overlaying them
	// was why the ring looked like several animations at once.
	//   idle      dark, waiting for the wake word
	//   listening the whole ring lit, the stock level frames while you speak
	//   fading    the stock cascade out when the command window closes
	ringState   = 0
	listenStart time.Time
	windowTill time.Time
	fadeStart  time.Time
)

func loadFrame(path string) (stepFrame, bool) {
	var out stepFrame
	d, err := os.ReadFile(path)
	if err != nil || len(d) < 16 || string(d[:12]) != "animagictotl" {
		return out, false
	}
	for i := 16; i+4 <= len(d); {
		tag := string(d[i : i+4])
		i += 4
		if tag != "fram" || i+40 > len(d) {
			break
		}
		copy(out[:], d[i+4:i+40])
		return out, true
	}
	return out, false
}

func loadGraphics() {
	entries, err := os.ReadDir("/usr/share/led-resources")
	if err != nil {
		return
	}
	byStep := map[int]stepFrame{}
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(name, "ca-active-start_step-") {
			var n int
			if _, err := fmt.Sscanf(name[strings.Index(name, "step-")+5:], "%d", &n); err == nil {
				if f, ok := loadFrame("/usr/share/led-resources/" + name); ok {
					byStep[n] = f
				}
			}
		}
	}
	if len(byStep) == 0 {
		return
	}
	max := 0
	for n := range byStep {
		if n > max {
			max = n
		}
	}
	for n := 0; n <= max; n++ {
		if f, ok := byStep[n]; ok {
			steps = append(steps, f)
		} else if len(steps) > 0 {
			steps = append(steps, steps[len(steps)-1])
		} else {
			steps = append(steps, stepFrame{})
		}
	}
	endAnims, endDurs = loadFrames(firstMatch(entries, "ca-active-end.animation_bin"))
	for n := 1; n <= 30; n++ {
		name := fmt.Sprintf("volume_step-%02d.animation_bin", n)
		if f := firstMatch(entries, name); f != "" {
			if fr, _ := loadFrames(f); len(fr) > 0 {
				volStep[n] = fr[0]
			}
		}
	}
	thinkFrames, thinkDurs = loadFrames(firstMatch(entries, "active-thinking.animation_bin"))
	talkFrames, talkDurs = loadFrames(firstMatch(entries, "active-talking.animation_bin"))
	logf("loaded %d listening frames, %d cascade frames, %d volume steps, %d thinking, %d talking", len(steps), len(endAnims), len(volStep), len(thinkFrames), len(talkFrames))
}

func firstMatch(entries []os.DirEntry, suffix string) string {
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), suffix) {
			return "/usr/share/led-resources/" + e.Name()
		}
	}
	return ""
}

// loadFrames reads a whole animation: the frames and how long each is shown.
func loadFrames(path string) ([]stepFrame, []time.Duration) {
	d, err := os.ReadFile(path)
	if err != nil || len(d) < 16 || string(d[:12]) != "animagictotl" {
		return nil, nil
	}
	var frames []stepFrame
	var durs []time.Duration
	for i := 16; i+4 <= len(d); {
		tag := string(d[i : i+4])
		i += 4
		if tag != "fram" || i+40 > len(d) {
			break
		}
		dur := binary.BigEndian.Uint32(d[i : i+4])
		var f stepFrame
		copy(f[:], d[i+4:i+40])
		frames = append(frames, f)
		durs = append(durs, time.Duration(dur)*time.Millisecond)
		i += 40
	}
	return frames, durs
}

// paintCascade plays the stock cascade-out once the command window closed: the ring does
// not simply go dark, it wipes out. Returns false once the animation has finished.
func paintCascade() bool {
	if len(endAnims) == 0 || len(endDurs) != len(endAnims) {
		return false
	}
	elapsed := time.Since(fadeStart)
	acc := time.Duration(0)
	for i, d := range endDurs {
		acc += d
		if elapsed < acc {
			if lastStep != -1000-i {
				lastStep = -1000 - i
				paintFrame(endAnims[i])
			}
			return true
		}
	}
	return false
}

func paintFrame(f stepFrame) {
	for i := 0; i < segments; i++ {
		colour := fmt.Sprintf("%d %d %d", f[i*3], f[i*3+1], f[i*3+2])
		os.WriteFile(fmt.Sprintf(ledPath, i, "color"), []byte(colour), 0o644)
		os.WriteFile(fmt.Sprintf(ledPath, i, "brightness"), []byte("255"), 0o644)
	}
}

func paintStep(n int) {
	if len(steps) == 0 {
		return
	}
	if n < 0 {
		n = 0
	}
	if n >= len(steps) {
		n = len(steps) - 1
	}
	if n == lastStep {
		return
	}
	lastStep = n
	paintFrame(steps[n])
}

func blackout() {
	if lastStep == -1 {
		return
	}
	lastStep = -1
	paintFrame(stepFrame{})
}
func animtoolRunning() bool {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil {
			continue
		}
		if strings.Contains(strings.ReplaceAll(string(b), "\x00", " "), "/animtool ") {
			return true
		}
	}
	return false
}

func amixer(value string) {
	exec.Command("amixer", "-c", "0", "cset", "numid="+spkNumid, value).Run()
}

func onWake() {
	logf("WAKE")
	if ringState == 1 {
		// already listening: keep the window open, but do not repaint the whole ring
		// over the level frames that are on it
		windowTill = time.Now().Add(time.Duration(windowSecs * float64(time.Second)))
		openWindow()
		return
	}
	listenStart = time.Now()
	ringState = 1 // listening
	// the stock unit ducks what is playing while it listens, but only after its chime, which
	// otherwise plays at a quarter volume and sounds like the unit is fading away
	go func() {
		time.Sleep(350 * time.Millisecond)
		if !ducked {
			ducked = true
			setVolume(readLevel() / 4)
		}
	}()
	windowTill = time.Now().Add(time.Duration(windowSecs * float64(time.Second)))
	openWindow()
	startAssist()
	// the whole ring lights up, the way the stock unit does while it waits for a command
	if len(steps) > 0 {
		lastStep = -5
		paintFrame(steps[len(steps)-1])
	}
	exec.Command("/bin/sh", wakeScript).Start()
}

// stream keeps a second copy of the audio going to a host that wants to score it elsewhere.
func stream(conn net.Conn, pcm []byte) {
	if conn == nil {
		return
	}
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := conn.Write(pcm); err != nil {
		logf("stream write: %v", err)
	}
}

// oneInstance keeps a second copy from fighting this one for the microphone, and
// killStaleCapture clears a capture left behind by a copy that died: either way the
// device is busy and the daemon ends up in a retry loop that never captures anything.
func oneInstance() bool {
	f, err := os.OpenFile("/tmp/micd.lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return false
	}
	return true
}

func killStaleCapture() {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil {
			continue
		}
		cmd := strings.ReplaceAll(string(b), "\x00", " ")
		if strings.Contains(cmd, "arecord") && strings.Contains(cmd, "hw:0,8") {
			if pid, err := strconv.Atoi(e.Name()); err == nil {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}
}
// Volume keys. micd is the only process that touches the ring and the inputs, so the keys
// live here too: the Python daemon that used to own them was a second painter, and two
// painters on one ring is exactly what made the animations overlap and freeze.
// The mute switch. The privacy button (event2, key 113) flips a switch the kernel reports
// on event1 as EV_SW code 14; the stock unit answers with a red ring, and so did the Python
// daemon this replaced - the bit that got lost when the ring changed hands.
func muteSwitch() {
	for {
		if err := readMuteEvents(); err != nil {
			logf("mute button: %v (reopening)", err)
			time.Sleep(time.Second)
		}
	}
}

func readMuteEvents() error {
	f, err := os.Open("/dev/input/event2")
	if err != nil {
		return err
	}
	defer f.Close()
	var ev [16]byte
	for {
		if _, err := io.ReadFull(f, ev[:]); err != nil {
			return err
		}
		etype := uint16(ev[8]) | uint16(ev[9])<<8
		code := uint16(ev[10]) | uint16(ev[11])<<8
		value := int32(uint32(ev[12]) | uint32(ev[13])<<8 | uint32(ev[14])<<16 | uint32(ev[15])<<24)
		// The button is momentary: one press sends the switch to 1 and back to 0. Treating
		// those as states turned a press into "red then dark", so a press toggles instead.
		if etype != 1 || code != 113 || value != 1 {
			continue
		}
		muted = !muted
		if muted {
			paintSolid(255, 0, 0)
		} else {
			lastStep = -9
			blackout()
		}
		logf("mute %v", muted)
	}
}

// paintSolid fills the ring with one colour, the way the stock unit shows mute.
func paintSolid(r, g, b byte) {
	var f stepFrame
	for i := 0; i < segments; i++ {
		f[i*3], f[i*3+1], f[i*3+2] = r, g, b
	}
	lastStep = -8
	paintFrame(f)
}
// Echo cancellation. The reference channel carries exactly what the speaker plays, so an
// NLMS filter can learn the path from the speaker to the microphone and subtract it. Without
// this the unit cannot hear its name over its own music, which is the one case it must handle.
const (
	refChannel = 4   // UL9 gives the microphones 0..2 and the playback loopback 4 and 5
	aecTaps    = 256 // 14 ms at 18 kHz: the path inside the box is a couple of milliseconds
)

var (
	aecRef = make([]float64, aecTaps)
	aecW   = make([]float64, aecTaps)
	aecOn  = env("MIC_AEC", "1") != "0"
)

func canceller(mic, ref float64) float64 {
	if !aecOn {
		return mic
	}
	copy(aecRef[1:], aecRef[:aecTaps-1])
	aecRef[0] = ref
	y, norm := 0.0, 0.0
	for i := 0; i < aecTaps; i++ {
		y += aecW[i] * aecRef[i]
		norm += aecRef[i] * aecRef[i]
	}
	e := mic - y
	if norm > 1e-3 {
		g := 0.01 * e / (norm + 1e-3)
		for i := 0; i < aecTaps; i++ {
			aecW[i] += g * aecRef[i]
		}
	}
	return e
}
// The satellite. micd only hands over the utterance; what happens to it - speech recognition,
// the model, the voice - is Home Assistant's business.
//
// The timings follow OpenCapsule (yawaflua/OpenCapsule, internal/vad/endpointer.go), which was
// tuned on a speaker like this one: speech is 12 dB over the rolling noise floor and louder than
// -50 dBFS, an utterance starts after 100 ms of it, ends after 900 ms of silence, is abandoned
// after 6 s of nothing and is cut at 20 s. The last couple of seconds before the wake word are
// kept and sent too, because people start talking before the detector has finished deciding.
const (
	satRate        = 16000
	satPrerollMs   = 2000
	vadThresholdDB = 8.0
	vadMinDBFS     = -70.0
	vadStartMs     = 100
	vadSilenceMs   = 2000
	vadNoSpeechMs  = 8000
	vadMaxMs       = 20000
)

var (
	satPre        [][]byte
	satPreBytes   int
	satStreaming  bool
	vadLogSec     int
	vadFloor      = -60.0
	vadSamples    int
	vadSpeech     bool
	vadSpeakMs    int
	vadSilenceMS  int
	vadElapsedMs  int
	volStep       = map[int]stepFrame{}
	thinkFrames   []stepFrame
	thinkDurs     []time.Duration
	talkFrames    []stepFrame
	talkDurs      []time.Duration
	animStart     time.Time
	paintHold     time.Time
	refLevel      float64
	refQuietSince time.Time
	lastThinkSec  int
	refDebug      bool
	satMuteUntil  time.Time
	satGain       float64
	satGainSet    bool
	followUntil   time.Time
	followWindow  time.Duration
	idleFloor     float64
	followMs      int
	followOpened  bool
	followMute    time.Time
	followStart   bool
	chimeEnd      time.Time
	cueDone       time.Time
)

func startAssist() {
	if assistIn != nil || os.Getenv("HA_TOKEN") == "" {
		return
	}
	if assistCmd != nil {
		// the previous answer is still playing: one turn at a time
		return
	}
	cmd := exec.Command("/usr/local/bin/assist")
	if f, err := os.OpenFile("/tmp/assist.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		cmd.Stdout, cmd.Stderr = f, f
	}
	pw, err := cmd.StdinPipe()
	if err != nil {
		logf("assist: %v", err)
		return
	}
	if err := cmd.Start(); err != nil {
		logf("assist: %v", err)
		return
	}
	assistCmd, assistIn = cmd, pw
	go func(c *exec.Cmd) {
		c.Wait()
		// the turn may already have been closed by the end pointer, in which case the handle is
		// gone but the answer is still being spoken; the follow-up window belongs to the moment
		// the child really exits, not to whoever cleared the handle first
		if assistCmd == c {
			assistIn, assistCmd = nil, nil
			satStreaming = false
			satPre, satPreBytes = nil, 0
		}
		idleFloor = -60
		followMs = 0
		// the stock unit chimes when it is ready for the next sentence, and without it there is
		// no way to know when to speak
		// the same chime as the wake word: after the wake chime the user speaks immediately and
		// is understood, so the follow-up should sound and behave identically
		exec.Command("aplay", "-q", "-D", "speaker", "/usr/share/sounds/chime.wav").Run()
		// nothing captured while our own cue sounds may enter the buffer at all: clearing it
		// afterwards is a race, and losing that race sends the recogniser a beep and nothing else
		cueDone = time.Now()
		logf("cue: playing at %s", cueDone.Format("15:04:05.000"))
		// exactly the wake timing: the chime is 220 ms, and the wake path keeps the microphone
		// out of the turn for 300 ms after it
		// the stock unit keeps listening after an answer, so the next sentence needs no wake word
		followStart = true
		logf("assist: exited, listening for a follow-up")
	}(cmd)
	// our own wake chime is a clean tone right at the start of the stream; the recogniser
	// transcribes it as words, which is why the transcript was nonsense
	vadLogSec = 0
	// the wake chime has to be kept out of the turn, but a follow-up has no chime: muting there
	// would cut the first three hundred milliseconds of what the user is already saying
	if !followOpened {
		satMuteUntil = time.Now().Add(300 * time.Millisecond) // chime is 220 ms + 80 ms of slack
	} else {
		satMuteUntil = time.Time{}
	}
	logf("assist: pid %d", cmd.Process.Pid)
	satCarry, satPos = satCarry[:0], 0
	satGainSet = false // start fresh: the chime must not decide the gain for this turn
	satStreaming = false
	vadSpeech, vadSpeakMs, vadSilenceMS, vadElapsedMs = false, 0, 0, 0
	logf("assist: started, preroll %.1fs", float64(satPreBytes)/2/satRate)
}

// voicePresent is a coarse energy gate for the follow-up window, where there is no turn yet
// and therefore no end pointer running.
func voicePresent(buf []byte) bool {
	if len(buf) < 2 {
		return false
	}
	sum := 0.0
	n := 0
	for i := 0; i+1 < len(buf); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(buf[i:])))
		sum += v * v
		n++
	}
	if n == 0 {
		return false
	}
	db := 10 * math.Log10(sum/float64(n)/32768/32768+1e-12)
	if assistCmd != nil {
		return false // a turn is running: whatever the microphone hears is the unit's own voice
	}
	if time.Now().Before(followMute) {
		return false // our own ready-chime, not the user
	}
	if db > idleFloor+8 {
		return true
	}
	if db < idleFloor {
		idleFloor = idleFloor*0.9 + db*0.1
	} else {
		idleFloor = idleFloor*0.99 + db*0.01
	}
	if idleFloor < -70 {
		idleFloor = -70
	}
	if idleFloor > -30 {
		idleFloor = -30
	}
	return false
}

func stopAssist() {
	if assistIn == nil {
		return
	}
	assistIn.Close()
	assistIn, assistCmd = nil, nil
	satStreaming = false
	satPre, satPreBytes = nil, 0
	logf("assist: utterance closed")
}

func pushPreroll(buf []byte) {
	satPre = append(satPre, buf)
	satPreBytes += len(buf)
	limit := satRate * 2 * satPrerollMs / 1000
	for satPreBytes > limit && len(satPre) > 1 {
		satPreBytes -= len(satPre[0])
		satPre = satPre[1:]
	}
}

// feedAssist resamples to the 16 kHz the pipeline expects, keeps a preroll while idle and
// endpoints the utterance with the timings above.
func feedAssist(mono []int16) {
	// the cue and the few milliseconds around it are ours, not the user's
	skipBuffer := time.Now().Before(chimeEnd)
	buf := resample16(mono)
	if assistIn == nil {
		if followStart {
			followStart = false
			// the buffered seconds are the tail of the answer itself; sending them would give the
			// recogniser its own voice to interpret
			satPre, satPreBytes = nil, 0
			ringState = 1 // lit and listening, the way the stock unit shows it
			startAssist()
		}
		if !skipBuffer {
			pushPreroll(buf)
		}
		if false {
			followUntil = time.Time{}
			followMs = 0
			if ringState == 1 {
				ringState = 0
				logf("follow-up ended, back to idle")
			}
		}
		if false {
			if voicePresent(buf) {
				followMs += 10
				if followMs >= 15 {
					logf("follow-up: speech %v after the cue, opening a turn", time.Since(cueDone).Round(time.Millisecond))
					followMs = 0
					followUntil = time.Time{}
					followOpened = true
					startAssist()
				}
			} else {
				followMs = 0
			}
		}
		return
	}
	if time.Now().Before(satMuteUntil) {
		return // the chime is playing: nothing here is the user
	}
	// the end pointer must judge the raw signal: gain normalises silence up to speech level,
	// and then nothing looks like speech any more
	raw := make([]byte, len(buf))
	copy(raw, buf)
	finished := vadStep(raw)
	if !satStreaming {
		// The command often arrives before the detector has finished deciding, so these
		// buffered seconds are the utterance itself. They have to go through the end pointer
		// and through the gain exactly like live audio, or the turn looks empty.
		for _, p := range satPre {
			q := make([]byte, len(p))
			copy(q, p)
			vadStep(q)
			scale(q)
			assistIn.Write(q)
		}
		satStreaming = true
		// After a wake the buffered seconds are the wake word, and the countdown for the command
		// has to start from live audio. A turn opened by the follow-up gate is the opposite
		// case: the buffered seconds are the command itself, so its end pointer state stands.
		if !followOpened {
			vadSpeech, vadSpeakMs, vadSilenceMS, vadElapsedMs = false, 0, 0, 0
		}
		followOpened = false
		satGainSet = false
	}
	if assistIn != nil {
		scale(buf)
		assistIn.Write(buf)
	}
	if finished {
		stopAssist()
	}
}

// paintAnim draws a timed animation: the stock thinking and talking clips are sequences, not
// level meters, so they advance on their own clock.
func paintAnim(frames []stepFrame, durs []time.Duration, elapsed time.Duration) {
	if len(frames) == 0 {
		return
	}
	total := time.Duration(0)
	for _, d := range durs {
		total += d
	}
	if total <= 0 {
		total = time.Duration(len(frames)) * 96 * time.Millisecond
	}
	pos := elapsed % total
	acc := time.Duration(0)
	idx := 0
	for i, d := range durs {
		acc += d
		if pos < acc {
			idx = i
			break
		}
	}
	lastStep = -200 - idx
	paintFrame(frames[idx])
}

func resample16(mono []int16) []byte {
	// the capture runs at 16 kHz already, so this only packs the samples for the wire
	buf := make([]byte, len(mono)*2)
	for i, v := range mono {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(v))
	}
	return buf
}


// radioCmd is the stream currently playing, if any.
var radioCmd *exec.Cmd

// startControl exposes the few commands Home Assistant needs to treat the unit as a media
// player: play a station, stop, set the volume, and report state. The unit has no player of
// its own, so playing a station means running the assistant binary in its radio mode.
func init() {
	followWindow = 8 * time.Second
	idleFloor = -60
}

func startControl() {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		playing := radioCmd != nil && radioCmd.Process != nil
		fmt.Fprintf(w, "{\"playing\":%v,\"volume\":%d}", playing, readLevel())
	})
	mux.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) {
		stopRadio()
		fmt.Fprint(w, "ok")
	})
	mux.HandleFunc("/volume", func(w http.ResponseWriter, r *http.Request) {
		level, _ := strconv.Atoi(r.URL.Query().Get("level"))
		if level < 0 {
			level = 0
		}
		if level > 30 {
			level = 30
		}
		writeLevel(level)
		setVolume(level)
		fmt.Fprintf(w, "volume %d", level)
	})
	mux.HandleFunc("/play", func(w http.ResponseWriter, r *http.Request) {
		url := r.URL.Query().Get("url")
		if url == "" {
			http.Error(w, "url required", 400)
			return
		}
		stopRadio()
		cmd := exec.Command("/usr/local/bin/assist", "-radio", url)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		radioCmd = cmd
		logf("radio: playing %s", url)
		fmt.Fprint(w, "ok")
	})
	go func() {
		logf("control on :8099")
		if err := http.ListenAndServe(":8099", mux); err != nil {
			logf("control: %v", err)
		}
	}()
}

func stopRadio() {
	if radioCmd != nil && radioCmd.Process != nil {
		radioCmd.Process.Kill()
		radioCmd.Wait()
		logf("radio: stopped")
	}
	radioCmd = nil
}

// scale applies the turn's gain, clipping at full scale rather than wrapping.
func scale(buf []byte) {
	if !satGainSet || satGain <= 1 {
		return
	}
	for i := 0; i+1 < len(buf); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(buf[i:]))) * satGain
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		binary.LittleEndian.PutUint16(buf[i:], uint16(int16(v)))
	}
}

// vadStep is the endpointer: it decides when the utterance has started, ended or never started.
func vadStep(buf []byte) bool {
	n := len(buf) / 2
	if n == 0 {
		return false
	}
	ms := n * 1000 / satRate
	sum := 0.0
	for i := 0; i < n; i++ {
		s := float64(int16(binary.LittleEndian.Uint16(buf[i*2:])))
		sum += s * s
	}
	rms := math.Sqrt(sum / float64(n))
	db := -100.0
	if rms > 0 {
		db = 20 * math.Log10(rms/32768.0)
	}
	if db < -100 {
		db = -100
	}
	if vadSamples < 25 {
		vadSamples++
		vadFloor += (db - vadFloor) / float64(vadSamples)
	} else if db <= vadFloor+vadThresholdDB {
		vadFloor += (db - vadFloor) * 0.02
	}
	speech := db > vadMinDBFS && db > vadFloor+vadThresholdDB

	vadElapsedMs += ms
	if vadElapsedMs/1000 != vadLogSec {
		vadLogSec = vadElapsedMs / 1000
		logf("vad: t=%dms db=%.0f floor=%.0f speech=%v", vadElapsedMs, db, vadFloor, speech)
	}
	if !vadSpeech {
		if speech {
			vadSpeakMs += ms
		} else {
			vadSpeakMs = 0
		}
		if vadSpeakMs >= vadStartMs {
			vadSpeech = true
			vadElapsedMs = vadSpeakMs
			logf("assist: speech started (%.0f dBFS, floor %.0f)", db, vadFloor)
			return false
		}
		if vadElapsedMs >= vadNoSpeechMs {
			logf("assist: no speech in %dms, giving up", vadElapsedMs)
			ringState = 2
			return true
		}
		return false
	}
	if speech {
		vadSilenceMS = 0
	} else {
		vadSilenceMS += ms
	}
	if vadSilenceMS >= vadSilenceMs || vadElapsedMs >= vadMaxMs {
		logf("assist: utterance ended (silence %dms, total %dms)", vadSilenceMS, vadElapsedMs)
		if ducked {
			ducked = false
			setVolume(readLevel())
			logf("volume restored to %d/30", readLevel())
		}
		animStart = time.Time{}
		ringState = 3 // thinking: the stock animation until the answer arrives
		return true
	}
	return false
}
func volumeKeys() {
	// The input device can be re-registered underneath us - after an init restart it was,
	// and the handler then exited for good, leaving the buttons dead with no sign why. So
	// a read error reopens it instead of ending the goroutine.
	for {
		if err := readVolumeEvents(); err != nil {
			logf("volume keys: %v (reopening)", err)
			time.Sleep(time.Second)
		}
	}
}

func readVolumeEvents() error {
	f, err := os.Open("/dev/input/event3")
	if err != nil {
		return err
	}
	defer f.Close()
	var ev [16]byte
	for {
		if _, err := io.ReadFull(f, ev[:]); err != nil {
			return err
		}
		etype := uint16(ev[8]) | uint16(ev[9])<<8
		code := uint16(ev[10]) | uint16(ev[11])<<8
		value := int32(uint32(ev[12]) | uint32(ev[13])<<8 | uint32(ev[14])<<16 | uint32(ev[15])<<24)
		if etype != 1 || value != 1 {
			continue
		}
		switch code {
		case 115:
			volumeStep(+1)
		case 114:
			volumeStep(-1)
		}
	}
}

func volumeStep(delta int) {
	lvl := readLevel() + delta
	if lvl < 0 {
		lvl = 0
	}
	if lvl > 30 {
		lvl = 30
	}
	writeLevel(lvl)
	setVolume(lvl)
	playBeep()
	if f, ok := volStep[lvl]; ok {
		lastStep = -100
		paintFrame(f)
		paintHold = time.Now().Add(1200 * time.Millisecond)
	}
	logf("volume %d/30", lvl)
}

func readLevel() int {
	b, err := os.ReadFile("/tmp/ring.level")
	if err != nil {
		return 15
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 15
	}
	return n
}

func writeLevel(n int) {
	os.WriteFile("/tmp/ring.level", []byte(strconv.Itoa(n)), 0o644)
}

// setVolume drives the codec's Speaker Volume control. The softvol plugin that used to sit
// here created its control on every PCM open and started from almost nothing, so playback was
// inaudible after a reboot no matter what had been set earlier.
func setVolume(level int) {
	// Two controls matter here. numid 74 is the codec's digital attenuator: turning it down
	// throws away resolution and dynamics, which is what made music sound flat. numid 75 is the
	// MAX98396 amplifier's own gain, and that is where volume belongs. The digital stage stays
	// at 0 dB and only the amplifier moves; level zero mutes the digital stage.
	if level <= 0 {
		exec.Command("amixer", "-c", "0", "cset", "numid=74", "0").Run()
		return
	}
	if level > 30 {
		level = 30
	}
	amp := level * 20 / 30
	if amp < 1 {
		amp = 1
	}
	exec.Command("amixer", "-c", "0", "cset", "numid=74", "201").Run()
	exec.Command("amixer", "-c", "0", "cset", "numid=75", strconv.Itoa(amp)).Run()
}

// playBeep is the sound the stock unit makes while it changes volume: the same tone at the
// level just chosen, because it goes through the same softvol.
func playBeep() {
	exec.Command("aplay", "-q", "-D", "speaker", "/usr/share/sounds/volume.wav").Run()
}
func main() {
	if !oneInstance() {
		logf("another micd is running, exiting")
		return
	}
	killStaleCapture()

	det, err := mww.NewDetector(mww.Config{
		ModelPath:         modelPath,
		ProbabilityCutoff: cutoff,
		SlidingWindowSize: 5,
		FeaturesStepMs:    10,
	})
	if err != nil {
		logf("model %s: %v (wake word disabled)", modelPath, err)
	}

	loadGraphics()
	// the ring keeps whatever it showed across a reboot; start dark like the stock unit
	lastStep = -5
	paintFrame(stepFrame{})

	wwHost := env("MIC_WW_HOST", "")
	var conn net.Conn
	if wwHost != "" {
		go func() {
			port := env("MIC_WW_PORT", "9999")
			for {
				c, err := net.DialTimeout("tcp", net.JoinHostPort(wwHost, port), 5*time.Second)
				if err != nil {
					time.Sleep(5 * time.Second)
					continue
				}
				conn = c
				logf("mirror stream to %s:%s", wwHost, port)
				buf := make([]byte, 64)
				for {
					n, err := c.Read(buf)
					if err != nil {
						conn = nil
						break
					}
					if strings.Contains(string(buf[:n]), "WAKE") {
						onWake()
					}
				}
				time.Sleep(5 * time.Second)
			}
		}()
	}

	go volumeKeys()
	go muteSwitch()

	logf("listening on %s, model %s at %.0f Hz", dev, modelPath, modelRate)

	// A ring that stays lit with no turn behind it looks like a unit that never finishes
	// booting, and that is what a stuck listening animation looks like from outside.
	go func() {
		for range time.Tick(time.Second) {
			if ringState == 1 && assistIn == nil && followUntil.IsZero() {
				ringState = 0
			}
		}
	}()

	// The softvol control does not exist until the PCM has been opened once, and it comes
	// back at a whisper after every boot. Opening it with a fifth of a second of silence
	// creates the control, and only then can the saved level be applied.
	setVolume(readLevel())
	logf("volume set to %d/30", readLevel())
	startControl()
	for {
		cmd := exec.Command("arecord", "-D", dev, "-f", "S16_LE",
			"-c", strconv.Itoa(channels), "-r", strconv.Itoa(rateSample), "-t", "raw")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			logf("arecord: %v", err)
			time.Sleep(2 * time.Second)
			continue
		}
		if err := cmd.Start(); err != nil {
			logf("arecord start: %v", err)
			time.Sleep(2 * time.Second)
			continue
		}

		reader := bufio.NewReaderSize(stdout, blockBytes)
		block := make([]byte, blockBytes)
		pending := make([]byte, 0, 1920)

		// resampler state: the capture rate over the rate the model wants
		ratio := rateSample / modelRate
		carry := make([]int16, 0, 16)
		refCarry := make([]int16, 0, 16)
		pos := 0.0
		hp := newHighPass(200, float64(rateSample))
		chunkSize := int(modelRate / 100) // 10 ms at the rate the model is fed
		chunk := make([]int16, 0, chunkSize)

		for {
			if _, err := io.ReadFull(reader, block); err != nil {
				break
			}

			// The three microphone channels are not in phase, so summing them cancels the
			// voice; picking the loudest one adaptively is what helps instead. A channel
			// has to be clearly louder to take over, so it does not flip mid-word.
			// UL9 hands out S32 samples, left-aligned: the top 16 bits are the sample.
			mono := make([]int16, blockFrame)
			satMono := make([]int16, blockFrame)
			refMono := make([]int16, blockFrame)
			bestCh, bestE := micCh, 0.0
			for c := 0; c < 3; c++ {
				e := 0.0
				for i := 0; i < blockFrame; i += 4 {
					off := (i*channels + c) * 4
					s := float64(sample32(block, off))
					e += s * s
				}
				if e > bestE {
					bestE, bestCh = e, c
				}
			}
			if bestE > micEnergy*2 && bestCh != micCh {
				micCh = bestCh
			}
			micEnergy = micEnergy*0.9 + bestE*0.1
			for i := 0; i < blockFrame; i++ {
				off := (i*channels + micCh) * 2
				mono[i] = sample32(block, off)
				refMono[i] = sample32(block, (i*channels+refChannel)*2)
				m0 := int32(sample32(block, (i*channels+0)*2))
				m1 := int32(sample32(block, (i*channels+1)*2))
				m2 := int32(sample32(block, (i*channels+2)*2))
				satMono[i] = int16((m0 + m1 + m2) / 3)
				lo := byte(uint16(mono[i]))
				pending = append(pending, lo, byte(uint16(mono[i])>>8))
			}
			hp.process(mono)
			for len(pending) >= 1920 {
				stream(conn, pending[:1920])
				pending = pending[1920:]
			}

			// resample for the model and feed it in 10 ms pieces. The reference channel is
			// resampled in lockstep so the canceller sees the two at the same instant.
			carry = append(carry, mono...)
			refCarry = append(refCarry, refMono...)
			for {
				i := int(pos)
				if i+1 >= len(carry) || i+1 >= len(refCarry) {
					break
				}
				frac := pos - float64(i)
				s := float64(carry[i])*(1-frac) + float64(carry[i+1])*frac
				r := float64(refCarry[i])*(1-frac) + float64(refCarry[i+1])*frac
				s = canceller(s, r)
				// AGC: the model was trained on normal speech, and at the far end of the
				// room the signal arrives far quieter than that.
				agcPeak = math.Max(agcPeak*0.995, math.Abs(s))
				target := 6000.0 / math.Max(agcPeak, 200)
				if target < 1 {
					target = 1
				}
				if target > 8 {
					target = 8
				}
				agcGain = agcGain*0.98 + target*0.02
				v := s * agcGain
				if v > 32767 {
					v = 32767
				} else if v < -32768 {
					v = -32768
				}
				chunk = append(chunk, int16(v))
				pos += ratio
				if len(chunk) >= chunkSize {
					if det != nil && det.ProcessAudio(chunk) {
						// The model can keep scoring a sound as the word; without this the ring
						// is repainted by a wake every few frames and stops following the voice.
						if time.Since(lastWake) > 1500*time.Millisecond {
							lastWake = time.Now()
							det.Reset()
							onWake()
						}
					}
					chunk = chunk[:0]
				}
			}
			advance := int(pos)
			if advance > 0 {
				carry = append(carry[:0], carry[advance:]...)
				refCarry = append(refCarry[:0], refCarry[advance:]...)
				pos -= float64(advance)
			}

			feedAssist(mono)

			// the reference channel is what we are playing, so its level is the voice the ring
			// should follow while the unit speaks
			if !refDebug && len(block) >= (0*channels+refChannel+1)*4 {
				refDebug = true
				r0 := int32(uint32(block[refChannel*4]) | uint32(block[refChannel*4+1])<<8 | uint32(block[refChannel*4+2])<<16 | uint32(block[refChannel*4+3])<<24)
				logf("ref sample0=%d blocklen=%d channels=%d micCh=%d", r0, len(block), channels, micCh)
			}
			refLevel = 0
			refCount := 0
			for i := 0; i < blockFrame; i += 4 {
				v := float64(refMono[i])
				refLevel += v * v
				refCount++
			}
			if refCount > 0 {
				refLevel = math.Sqrt(refLevel / float64(refCount))
			}

			// level, on every fourth sample
			peak, energy, count := 0.0, 0.0, 0
			for i := 0; i < blockFrame; i += 4 {
				s := float64(mono[i])
				if s < 0 {
					s = -s
				}
				if s > peak {
					peak = s
				}
				energy += s * s
				count++
			}
			rms := math.Sqrt(energy / float64(count))

			// How broadband the block is: a knock or a machine is noisy, a voice is
			// harmonic. The tap detector wants the first, the ring wants the second.
			hfEnergy, prevS := 0.0, 0.0
			for i := 0; i < blockFrame; i += 4 {
				s := float64(mono[i])
				d := s - prevS
				hfEnergy += d * d
				prevS = s
			}
			hfRatio := 0.0
			if energy > 0 {
				hfRatio = hfEnergy / energy
			}

			if vuOn && !muted && !animtoolRunning() && time.Now().After(paintHold) {
				now := time.Now()
				switch ringState {
				case 1: // listening: whole ring lit, level frames while you speak
					// Only speech keeps the window open. A washing machine sits above the
					// gate for minutes, and the ring used to follow it forever; speech is
					// harmonic (a slow-moving signal), so the high-frequency ratio tells
					// it apart from the noise a machine makes.
					speech := rms >= vuGate && hfRatio < 0.5
					if now.Sub(listenStart) > maxListen {
						speech = false
					}
					if speech {
						lv := math.Pow(math.Min(1, (rms-vuGate)/(vuMax-vuGate)), 0.6)
						if lv > level {
							level = lv
						} else {
							level *= 0.82
						}
						n := 0
						if len(steps) > 0 {
							n = int(math.Round(level * float64(len(steps)-1)))
						}
						paintStep(n)
						windowTill = now.Add(time.Duration(windowSecs * float64(time.Second)))
						openWindow()
					} else if now.After(windowTill) && assistIn == nil {
						ringState = 2 // fading
						fadeStart = now
						if ducked {
							ducked = false
							setVolume(readLevel())
						}
						if !paintCascade() {
							ringState = 0
							blackout()
						}
					}
				case 3: // thinking: the answer is on its way
					if animStart.IsZero() {
						animStart = now
					}
					if now.Sub(animStart) > 30*time.Second {
						// no answer arrived: do not sit in thinking forever
						logf("thinking timed out")
						animStart = time.Time{}
						ringState = 2
						fadeStart = now
						break
					}
					paintAnim(thinkFrames, thinkDurs, now.Sub(animStart))
					if int(now.Sub(animStart).Seconds()) != lastThinkSec {
						lastThinkSec = int(now.Sub(animStart).Seconds())
						logf("thinking: ref=%.0f gate=%.0f", refLevel, vuGate*2)
					}
					if refLevel > vuGate*2 {
						animStart = time.Time{}
						ringState = 4
						refQuietSince = time.Time{}
						logf("speaking")
					}
				case 4: // speaking: the stock talking animation, driven by our own voice
					if animStart.IsZero() {
						animStart = now
					}
					paintAnim(talkFrames, talkDurs, now.Sub(animStart))
					if refLevel <= vuGate {
						if refQuietSince.IsZero() {
							refQuietSince = now
						} else if now.Sub(refQuietSince) > time.Second {
							// the answer finished: open the window that waits for a follow-up
							refQuietSince = time.Time{}
							animStart = time.Time{}
							ringState = 1
							listenStart = now
							windowTill = now.Add(6 * time.Second)
							openWindow()
							logf("follow-up window")
						}
					} else {
						refQuietSince = time.Time{}
					}
				case 2: // the stock cascade out
					if !paintCascade() {
						ringState = 0
						blackout()
					}
				case 0:
					if painted != 0 {
						blackout()
					}
				}
			}

			// taps: a knock is loud and broadband, speech is harmonic
			if tapPeakMin > 0 && peak > float64(tapPeakMin) && rms > math.Max(400, prevRms*5) &&
				time.Since(lastHit) > 400*time.Millisecond {
				hf, prev := 0.0, 0.0
				for i := 0; i < blockFrame; i += 4 {
					s := float64(mono[i])
					d := s - prev
					hf += d * d
					prev = s
				}
				if hf/energy > 0.25 {
					lastHit = time.Now()
					// A knock no longer mutes the speaker by default: the detector fires on
					// other transients too, and a false one left the unit silent with no
					// obvious way back. It logs, and does something only if asked to.
					if tapAction != "" {
						exec.Command("/bin/sh", "-c", tapAction).Start()
						logf("tap peak=%.0f -> action", peak)
					} else {
						logf("tap peak=%.0f (no action bound)", peak)
					}
				}
			}
			prevRms = rms
			if debugEvery > 0 {
				dbgCounter++
				if dbgCounter >= debugEvery {
					dbgCounter = 0
					if det != nil {
						logf("level rms=%.0f avg=%.2f", rms, det.SlidingAverage())
					}
				}
			}
		}
		cmd.Wait()
		logf("capture ended, retrying")
		time.Sleep(2 * time.Second)
	}
}
