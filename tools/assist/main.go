// Command assist speaks to a Home Assistant Assist pipeline: it streams microphone audio as
// PCM, waits for the answer, and plays the synthesised reply. The unit's own daemon calls it
// after the wake word, which is why the audio comes in on stdin and the answer leaves through
// the speaker rather than a sound card API.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"flag"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hajimehoshi/go-mp3"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type wsMsg struct {
	ID      *int            `json:"id,omitempty"`
	Type    string          `json:"type"`
	Success *bool           `json:"success,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Event   *struct {
		Type string `json:"type"`
		Data struct {
			RunnerData struct {
				STTHandlerID *int `json:"stt_binary_handler_id"`
			} `json:"runner_data"`
			IntentOutput struct {
				Response struct {
					Speech struct {
						Plain struct {
							Speech string `json:"speech"`
						} `json:"plain"`
					} `json:"response"`
				} `json:"intent_output"`
			} `json:"intent_output"`
			STTOutput map[string]any `json:"stt_output"`
			TTSOutput struct {
				URL string `json:"url"`
			} `json:"tts_output"`
		} `json:"data"`
	} `json:"event,omitempty"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func main() {
	radioURL := flag.String("radio", "", "stream this URL through the speaker instead of running a turn")
	flag.Parse()
	if *radioURL != "" {
		playRadio(*radioURL)
		return
	}

	log.Printf("assist: start, token=%v pipeline=%q", os.Getenv("HA_TOKEN") != "", os.Getenv("HA_PIPELINE"))
	haURL := env("HA_URL", "http://192.168.100.29:8123")
	token := env("HA_TOKEN", "")
	pipeline := env("HA_PIPELINE", "")
	if token == "" {
		log.Fatal("HA_TOKEN is not set")
	}
	wsURL := strings.Replace(haURL, "http://", "ws://", 1) + "/api/websocket"

	// The unit wakes on the boot noise long before the network is up, so a single attempt
	// loses the turn. Retry for a few seconds instead of giving up on the first error.
	var conn *websocket.Conn
	var err error
	for attempt := 0; attempt < 12; attempt++ {
		conn, _, err = websocket.DefaultDialer.Dial(wsURL, nil)
		if err == nil {
			break
		}
		if attempt == 0 {
			log.Printf("connect: %v (retrying)", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer conn.Close()

	// auth handshake
	var hello, authed wsMsg
	if err := conn.ReadJSON(&hello); err != nil {
		log.Fatalf("hello: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{"type": "auth", "access_token": token}); err != nil {
		log.Fatalf("auth send: %v", err)
	}
	if err := conn.ReadJSON(&authed); err != nil || authed.Type != "auth_ok" {
		log.Fatalf("auth failed: %v %+v", err, authed)
	}

	// start a run with audio input from the microphone
	id := 1
	run := map[string]any{
		"id":           id,
		"type":         "assist_pipeline/run",
		"start_stage":  "stt",
		"end_stage":    "tts",
		"conversation_id": nil,
		"input": map[string]any{
			"sample_rate":            16000,
			"noise_suppression_level": 2,
			"auto_gain_dbfs":         10,
			"media_stream":           nil,
			"timeout":                10,
		},
	}
	if pipeline != "" {
		run["pipeline"] = pipeline
	}
	if err := conn.WriteJSON(run); err != nil {
		log.Fatalf("run send: %v", err)
	}

	handlerCh := make(chan int, 1)
	var speech, ttsURL string
	audio := readStdin()

	// pump the microphone into the pipeline once the runner tells us the handler id. The id
	// arrives on a channel rather than a shared variable: polling one was invisible to the
	// goroutine on the unit's ARM build, so the audio never went out and the run hung.
	go func() {
		id, ok := <-handlerCh
		if !ok {
			return
		}
		frame := []byte{byte(id)}
		for i := 0; i < len(audio); i += 3200 {
			end := i + 3200
			if end > len(audio) {
				end = len(audio)
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, append(frame, audio[i:end]...)); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond) // real-time-ish pacing keeps the runner happy
		}
		conn.WriteMessage(websocket.BinaryMessage, frame) // empty frame ends the stream
	}()

	conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	for {
		var m wsMsg
		_, raw, err := conn.ReadMessage()
		if err != nil {
			log.Printf("read: %v", err)
			break
		}
		if os.Getenv("ASSIST_DEBUG") != "" {
			log.Printf("recv: %s", string(raw))
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			log.Printf("unmarshal: %v", err)
			continue
		}
		if m.Type == "event" && m.Event != nil {
			switch m.Event.Type {
			case "run-start":
				if m.Event.Data.RunnerData.STTHandlerID != nil {
					select {
					case handlerCh <- *m.Event.Data.RunnerData.STTHandlerID:
					default:
					}
				}
			case "stt-end":
				if text, ok := m.Event.Data.STTOutput["text"].(string); ok {
					log.Printf("heard: %q", text)
				}
			case "intent-end":
				speech = m.Event.Data.IntentOutput.Response.Speech.Plain.Speech
			case "tts-end":
				ttsURL = m.Event.Data.TTSOutput.URL
			case "run-end":
				if ttsURL != "" {
					play(haURL, token, ttsURL)
				}
				fmt.Println(strings.TrimSpace(speech))
				return
			}
		}
		if m.Success != nil && !*m.Success && m.Error != nil {
			log.Fatalf("error %s: %s", m.Error.Code, m.Error.Message)
		}
	}
}

func readStdin() []byte {
	b, _ := io.ReadAll(os.Stdin)
	// keep what the daemon actually sent: without it, a hallucinated transcript from Whisper
	// looks exactly like a misheard question
	if f, err := os.Create("/tmp/utter.raw"); err == nil {
		f.Write(b)
		f.Close()
	}
	return b
}

// play fetches the synthesised file, decodes it and hands raw samples to ALSA. Doing the
// decoding here keeps the image free of an mp3 player, and the speaker chain stays the same
// one everything else uses.
// playRadio streams a radio station through the speaker. The unit has no media player of its
// own, so the same mp3 decoder that plays answers is pointed at the stream and the decoded
// samples are pushed straight into aplay; killing this process stops the station.
func playRadio(url string) {
	log.Printf("radio: %s", url)
	resp, err := http.Get(url)
	if err != nil {
		log.Printf("radio fetch: %v", err)
		return
	}
	defer resp.Body.Close()
	dec, err := mp3.NewDecoder(resp.Body)
	if err != nil {
		log.Printf("radio decode: %v", err)
		return
	}
	cmd := exec.Command("aplay", "-q", "-D", "speaker", "-f", "S16_LE",
		"-r", fmt.Sprint(dec.SampleRate()), "-c", "2", "-t", "raw")
	in, err := cmd.StdinPipe()
	if err != nil {
		log.Printf("radio pipe: %v", err)
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("radio aplay: %v", err)
		return
	}
	buf := make([]byte, 32*1024)
	for {
		n, err := dec.Read(buf)
		if n > 0 {
			if _, werr := in.Write(buf[:n]); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	in.Close()
	cmd.Wait()
	log.Printf("radio: stopped")
}

func play(base, token, url string) {
	if !strings.HasPrefix(url, "http") {
		url = base + url
	}
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Printf("fetch tts: %v", err)
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	log.Printf("tts: %d bytes", len(data))
	dec, err := mp3.NewDecoder(bytes.NewReader(data))
	if err != nil {
		log.Printf("decode: %v", err)
		return
	}
	pcm, err := io.ReadAll(dec)
	if err != nil {
		log.Printf("pcm: %v", err)
		return
	}
	log.Printf("play: %d bytes at %d Hz", len(pcm), dec.SampleRate())
	cmd := exec.Command("aplay", "-q", "-D", "speaker", "-f", "S16_LE",
		"-r", fmt.Sprint(dec.SampleRate()), "-c", "2", "-t", "raw")
	cmd.Stdin = bytes.NewReader(pcm)
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Printf("aplay: %v %s", err, strings.TrimSpace(string(out)))
	}
}