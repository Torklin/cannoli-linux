// beamtest - does delay-and-sum across the three UL9 microphones actually help the model?
//
// The channels are not in phase (summing them raw cancels the voice), so the delays between
// them have to be estimated and applied before summing. This runs that on a recording and
// compares the model's score against a single channel, before any of it goes on the device.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"math"
	"os"

	mww "github.com/zserge/microwakeword"
)

const channels = 6

func main() {
	model := flag.String("model", "", "alexa.tflite")
	raw := flag.String("raw", "", "raw S32_LE 6-channel capture")
	rate := flag.Float64("rate", 96000, "capture rate")
	maxLag := flag.Int("maxlag", 40, "largest inter-channel delay, at 24 kHz")
	ch3 := flag.Bool("ch3", false, "the file is three int16 channels at 24 kHz, already decimated")
	flag.Parse()

	if *model == "" || *raw == "" {
		fmt.Fprintln(os.Stderr, "usage: beamtest -model alexa.tflite -raw mic.raw")
		os.Exit(2)
	}

	b, err := os.ReadFile(*raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ch := make([][]int16, 3)
	var frames int
	if *ch3 {
		frames = len(b) / 6
		for c := range ch {
			ch[c] = make([]int16, frames)
		}
		for i := 0; i < frames; i++ {
			for c := 0; c < 3; c++ {
				off := (i*3 + c) * 2
				ch[c][i] = int16(uint16(b[off]) | uint16(b[off+1])<<8)
			}
		}
	} else {
		frames = len(b) / (channels * 4)
		for c := range ch {
			ch[c] = make([]int16, frames)
		}
		for i := 0; i < frames; i++ {
			for c := 0; c < 3; c++ {
				off := (i*channels + c) * 4
				v := int32(uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24)
				ch[c][i] = int16(v >> 16)
			}
		}
	}
	fmt.Printf("%d frames, %.1fs at %.0f Hz\n", frames, float64(frames) / *rate, *rate)

	// work at 24 kHz: enough for the array's short delays and a quarter of the work
	low := ch
	if !*ch3 {
		const dec = 4
		low = make([][]int16, 3)
		for c := range ch {
			low[c] = decimate(ch[c], dec)
		}
	}

	d1 := estimateLag(low[0], low[1], *maxLag)
	d2 := estimateLag(low[0], low[2], *maxLag)
	fmt.Printf("estimated delays: ch1 vs ch0 = %d, ch2 vs ch0 = %d (samples at 24 kHz)\n", d1, d2)

	beam := make([]int16, len(low[0]))
	for i := range beam {
		v := float64(low[0][i])
		if j := i - d1; j >= 0 && j < len(low[1]) {
			v += float64(low[1][j])
		}
		if j := i - d2; j >= 0 && j < len(low[2]) {
			v += float64(low[2][j])
		}
		beam[i] = clamp(v / 3)
	}

	rate24 := *rate
	if !*ch3 {
		rate24 = *rate / 4
	}
	for name, src := range map[string][]int16{
		"ch0 alone":  low[0],
		"delay+sum":  beam,
		"raw sum":    rawSum(low),
	} {
		best, hits := score(*model, src, rate24)
		fmt.Printf("%-11s best avg %.2f, hits %d\n", name, best, hits)
	}
}

func decimate(src []int16, n int) []int16 {
	out := make([]int16, 0, len(src)/n)
	for i := 0; i+n <= len(src); i += n {
		sum := 0
		for k := 0; k < n; k++ {
			sum += int(src[i+k])
		}
		out = append(out, int16(sum/n))
	}
	return out
}

// estimateLag finds the delay that lines b up with a, over the loudest window: silence has
// no correlation peak to find.
func estimateLag(a, b []int16, maxLag int) int {
	const win = 4800 // 200 ms at 24 kHz
	best, bestAt := 0.0, 0
	for start := 0; start+win <= len(a); start += win {
		e := 0.0
		for i := start; i < start+win; i++ {
			e += float64(a[i]) * float64(a[i])
		}
		if e > best {
			best, bestAt = e, start
		}
	}
	if best == 0 {
		return 0
	}
	peak, lag := math.Inf(-1), 0
	for d := -maxLag; d <= maxLag; d++ {
		sum := 0.0
		for i := bestAt; i < bestAt+win; i++ {
			j := i + d
			if j < 0 || j >= len(b) {
				continue
			}
			sum += float64(a[i]) * float64(b[j])
		}
		if sum > peak {
			peak, lag = sum, d
		}
	}
	return lag
}

func rawSum(src [][]int16) []int16 {
	out := make([]int16, len(src[0]))
	for i := range out {
		out[i] = clamp(float64(src[0][i]) + float64(src[1][i]) + float64(src[2][i]))
	}
	return out
}

func clamp(v float64) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(v)
}

func score(modelPath string, samples []int16, rate float64) (float64, int) {
	det, err := mww.NewDetector(mww.Config{
		ModelPath:         modelPath,
		ProbabilityCutoff: 0.9,
		SlidingWindowSize: 5,
		FeaturesStepMs:    10,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	y := resample(samples, rate, 18000)
	best, hits := 0.0, 0
	for i := 0; i+180 <= len(y); i += 180 {
		if det.ProcessAudio(y[i : i+180]) {
			hits++
		}
		if a := det.SlidingAverage(); a > best {
			best = a
		}
	}
	return best, hits
}

func resample(src []int16, from, to float64) []int16 {
	n := int(float64(len(src)) * to / from)
	out := make([]int16, n)
	ratio := from / to
	for i := 0; i < n; i++ {
		pos := float64(i) * ratio
		j := int(pos)
		if j+1 >= len(src) {
			break
		}
		f := pos - float64(j)
		out[i] = int16(float64(src[j])*(1-f) + float64(src[j+1])*f)
	}
	return out
}

var _ = binary.LittleEndian
