# The voice stack

The unit hears a word and the ring answers, but the voice itself lives on the server. This is
how that half is put together, and what bit us while building it.

## Where things run

| Piece | Where | Port |
|---|---|---|
| STT - faster-whisper, model `small`, language ru | container 106 `speech2text` (192.168.100.30) | 10300 |
| TTS - Wyoming bridge | container 106 | 10200 (piper) / 10201 (yandex) |
| LLM - DeepSeek | Home Assistant (container 109) via a custom integration | - |
| Home Assistant + Assist pipeline "Голос" | container 109 (192.168.100.29) | 8123 |

The two Wyoming services are systemd units (`wyoming-stt`, `wyoming-tts`) inside 106, so they
come back on their own.

## The pipeline

`assist_pipeline/pipeline/create` with all of these, because every field is required:

```
name=Голос language=ru
conversation_engine=conversation.extended_openai_conversation conversation_language=ru
stt_engine=stt.faster_whisper stt_language=ru
tts_engine=tts.piper tts_language=ru_RU tts_voice=ru_RU-irina-medium
wake_word_entity=null wake_word_id=null
```

## Things that cost time

* **The stock OpenAI integration cannot point at DeepSeek.** Its flow only accepts `api_key` and
  validates against api.openai.com, so a DeepSeek key fails with `base: unknown`. Install
  `jekalmin/extended_openai_conversation` into `/root/ha/config/custom_components/` instead; its
  flow takes `base_url`.
* **Its default model is `gpt-5-mini`.** DeepSeek rejects that with
  `The supported API model names are deepseek-flash, deepseek-v4-pro`. The model lives in the
  conversation subentry as `chat_model`; edit `.storage/core.config_entries` and restart HA.
* **Language codes must match exactly.** Piper advertises `ru_RU`, and a pipeline asking for
  `ru` fails with "Language ru is not supported". The TTS language has to be `ru_RU` while STT
  and conversation stay `ru`.
* **A leftover process holds the port.** Starting piper by hand and then enabling the unit makes
  the unit fail with `address already in use`, and HA talks to the stale process (which was
  started before the voice finished downloading and advertises no voices).
* **Config flows are REST, not WebSocket.** `config_entries/flow` is `unknown_command` over WS in
  2026.11; `POST /api/config/config_entries/flow` works.

## Verified

`assist_pipeline/run` with `start_stage=intent, end_stage=tts` returns "Привет! У меня всё
отлично, спасибо, а у тебя как?" and an mp3 at `/api/tts_proxy/...`, so conversation and
synthesis both work end to end.

## The Alice voice (Yandex SpeechKit)

`tools/yandex-tts/main.py` is a Wyoming TTS server that calls SpeechKit, so HA keeps seeing a
normal TTS engine and only `tts_engine` changes. It takes either an API key or the service
account key (`authorized_key.json`), minting an IAM token from it for twelve hours.

SpeechKit answers with 48 kHz 16-bit mono PCM; a four-second phrase is about 396 KB, which is
fine over the LAN but worth remembering when streaming to a satellite.

## The satellite

`tools/assist` is the unit's half: it streams PCM into `assist_pipeline/run`, waits for the
answer, decodes the mp3 with `go-mp3` (so the image needs no mp3 player) and plays it through
`aplay -D speaker`. Not built yet - the first attempt hung on `go get` for the websocket and mp3
modules.
