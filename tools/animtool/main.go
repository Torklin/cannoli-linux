Warning: Permanently added '192.168.88.238' (ED25519) to the list of known hosts.
// animtool plays a stock .animation_bin on the Echo Dot 5th gen ring, using TECHO5's
// led package for the writes: one process, their frame diffing, no Python.
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

type frame struct {
	dur  time.Duration
	rgb  [36]byte
	loop bool
}

func parse(path string) ([]frame, bool, error) {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	if len(d) < 16 || string(d[:12]) != "animagictotl" {
		return nil, false, fmt.Errorf("not an animation: %s", path)
	}
	i := 16 // magic + frame count
	var out []frame
	loop := false
	for i+4 <= len(d) {
		tag := string(d[i : i+4])
		i += 4
		switch tag {
		case "fram":
			if i+40 > len(d) {
				return out, loop, nil
			}
			dur := binary.BigEndian.Uint32(d[i : i+4])
			var f frame
			copy(f.rgb[:], d[i+4:i+40])
			f.dur = time.Duration(dur) * time.Millisecond
			out = append(out, f)
			i += 40
		case "loop":
			loop = true
		default:
			return out, loop, nil
		}
	}
	return out, loop, nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: animtool FILE [--once]")
		os.Exit(2)
	}
	frames, loops, err := parse(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Flags may come in any order (ringplay passes --profile first).
	once := false
	for _, a := range os.Args[2:] {
		if a == "--once" {
			once = true
		}
	}

	// One player at a time: a second instance must not repaint the ring behind this
	// one. Stale players accumulating was exactly what made playback stutter.
	lock, err := os.OpenFile("/tmp/ring.lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		fmt.Fprintln(os.Stderr, "another player is already running")
		os.Exit(3)
	}
	r := led.New()
	if !r.Present() {
		fmt.Fprintln(os.Stderr, "ring not found")
		os.Exit(1)
	}
	fmt.Printf("frames %d\n", len(frames))
	for {
		start := time.Now()
		for _, f := range frames {
			if f.loop {
				continue
			}
			if err := r.SetFrame(f.rgb[:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			// absolute pacing, so one slow write does not shift every later frame
			due := start.Add(f.dur)
			if d := time.Until(due); d > 0 {
				time.Sleep(d)
			}
			start = start.Add(f.dur)
		}
		if once || !loops {
			// A one-shot (volume, mute, notifications): show it once, then blank the
			// ring, the way the stock unit does.
			_ = r.Off()
			break
		}
	}
}