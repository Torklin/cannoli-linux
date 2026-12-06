// mwwtest - find which resampling makes the microWakeWord model hear the recording.
//
// The capture from this unit runs faster than the 48 kHz it is asked for, so the correction
// that turns it into the 16 kHz the model wants is measured here rather than assumed.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"os"

	mww "github.com/zserge/microwakeword"
)

func main() {
	model := flag.String("model", "", "alexa.tflite")
	input := flag.String("raw", "", "raw S16_LE mono capture")
	srcRate := flag.Float64("src", 57136, "capture sample rate")
	step := flag.Int("step", 20, "feature step in ms")
	flag.Parse()

	if *model == "" || *input == "" {
		fmt.Fprintln(os.Stderr, "usage: mwwtest -model alexa.tflite -raw cap.raw [-src 57136]")
		os.Exit(2)
	}

	raw, err := os.ReadFile(*input)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	src := make([]int16, len(raw)/2)
	for i := range src {
		src[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
	}
	fmt.Printf("capture %d samples, %.1fs at %.0f Hz\n",
		len(src), float64(len(src)) / *srcRate, *srcRate)

	for _, dst := range []float64{8000, 10000, 12000, 14000, 16000, 18000, 20000, 24000} {
		y := resample(src, *srcRate, dst)
		cfg := mww.Config{
			ModelPath:         *model,
			ProbabilityCutoff: 0.66,
			SlidingWindowSize: 10,
			FeaturesStepMs:    *step,
		}
		det, err := mww.NewDetector(cfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "detector: %v\n", err)
			os.Exit(1)
		}
		hits := 0
		best := 0.0
		bestAt := 0.0
		rawMax := 0.0
		det.OnInference = func(frameIdx int, rawProb uint8, slidingAvg float64) {
			if p := float64(rawProb) / 255.0; p > rawMax {
				rawMax = p
			}
		}
		chunk := 160 // 10 ms at 16 kHz
		for i := 0; i+chunk <= len(y); i += chunk {
			if det.ProcessAudio(y[i : i+chunk]) {
				hits++
			}
			if a := det.SlidingAverage(); a > best {
				best = a
				bestAt = float64(i) / dst
			}
		}
		fmt.Printf("-> %.0f Hz: best avg %.2f at %.2fs, raw max %.2f, hits %d\n", dst, best, bestAt, rawMax, hits)
	}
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
		frac := pos - float64(j)
		out[i] = int16(float64(src[j])*(1-frac) + float64(src[j+1])*frac)
	}
	return out
}
