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
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	mww "github.com/zserge/microwakeword"
)

const (
	rateSample = 96000
	channels   = 6
	frameSize  = 4 // S32_LE: the converter's samples are left-aligned in 32 bits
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

// sample32 reads one S32_LE sample and keeps its top half: the converter's samples are
// left-aligned, so the model wants exactly these 16 bits.
func sample32(b []byte, off int) int16 {
	v := int32(uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24)
	return int16(v >> 16)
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
	logf("loaded %d listening frames, %d cascade frames", len(steps), len(endAnims))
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
	// the stock unit ducks what is playing while it listens, so it can hear the command
	if !ducked {
		ducked = true
		setSoftvol(readLevel() / 4)
	}
	windowTill = time.Now().Add(time.Duration(windowSecs * float64(time.Second)))
	openWindow()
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
	setSoftvol(lvl)
	playBeep()
	exec.Command("/usr/local/bin/ringplay", fmt.Sprintf("volume_step-%02d", lvl), "--once").Start()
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

// setSoftvol turns the ALSA softvol control, resolved by name because ALSA renumbers
// controls across boots.
func setSoftvol(level int) {
	out, err := exec.Command("amixer", "-c", "0", "controls").Output()
	if err != nil {
		return
	}
	numid := ""
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "name='Softvol'") {
			if i := strings.Index(line, "numid="); i >= 0 {
				numid = strings.TrimSuffix(strings.Fields(line[i+6:])[0], ",")
			}
			break
		}
	}
	if numid == "" {
		return
	}
	raw := level * 99 / 30
	exec.Command("amixer", "-c", "0", "cset", "numid="+numid, strconv.Itoa(raw)).Run()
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
	for {
		cmd := exec.Command("arecord", "-D", dev, "-f", "S32_LE",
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
				off := (i*channels + micCh) * 4
				mono[i] = sample32(block, off)
				refMono[i] = sample32(block, (i*channels+refChannel)*4)
				lo := byte(uint16(mono[i]))
				pending = append(pending, lo, byte(uint16(mono[i])>>8))
			}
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

			if vuOn && !muted && !animtoolRunning() {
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
					} else if now.After(windowTill) {
						ringState = 2 // fading
						fadeStart = now
						if ducked {
							ducked = false
							setSoftvol(readLevel())
						}
						if !paintCascade() {
							ringState = 0
							blackout()
						}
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
