# The voice stack

The unit hears a word and the ring answers, but the voice itself lives on the server. This is
how that half is put together, and what bit us while building it.

## Where things run

| Piece | Where | Port |
|---|---|---|
| STT - faster-whisper, model `small`, language ru | container 106 `speech2text` (192.168.100.30) | 10300 |
| TTS - Wyoming bridge | container 106 | 10200 (piper) / 10202 (silero) |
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

## The voice: Silero, local

`tools/silero-tts/main.py` is a Wyoming TTS server over Silero's `v3_1_ru` model, which lives in
the torch hub cache on the container that runs it (106). It is started once, loads the model
before the first request, and runs the vocoder per request in a thread so the server keeps
answering.

Voices: `baya`, `aidar`, `kseniya`, `xenia`, `eugene`; the pipeline uses `baya`. Output is 48 kHz
16-bit mono.

A Wyoming bridge means HA keeps seeing a normal TTS engine, so the pipeline only changes
`tts_engine` - here, to `tts.silero`.

Silero was chosen over a cloud engine (a Yandex SpeechKit bridge was built and worked, voice
`alena`) because it needs no key, no account and no network: the house keeps working when the
internet does not.

Engines run as separate systemd units in 106, one port each: `wyoming-stt` 10300,
`wyoming-tts` (piper) 10200, `wyoming-silero` 10202.

## The satellite

`tools/assist` is the unit's half: it streams PCM into `assist_pipeline/run`, waits for the
answer, decodes the mp3 with `go-mp3` (so the image needs no mp3 player) and plays it through
`aplay -D speaker`. Not built yet - the first attempt hung on `go get` for the websocket and mp3
modules.

## Распознавание: GigaAM вместо локального Whisper

faster-whisper `small` в int8 на тихом микрофоне Echo Dot придумывает слова: «выключи весь
свет» превращается в «вет», «Алекса, обзор». GigaAM (Sber) на том же аудио даёт точный текст,
поэтому пайплайн «Голос» использует `stt.gigaam`.

```
Echo Dot --wyoming 16 кГц--> HA pipeline --wyoming--> wyoming-gigaam (CT 106, :10301)
                                                        |
                                                        v
                                        GigaAM gateway (192.168.100.32:9000)
                                        POST /v1/audio/transcriptions
```

Мост — `tools/gigaam-stt/main.py`: собирает присланное Wyoming-аудио в WAV, отправляет
multipart-запрос на OpenAI-совместимый эндпоинт шлюза и возвращает `transcript`.

Установка (CT 106):

```sh
cp tools/gigaam-stt/main.py /opt/wyoming-gigaam.py
# /etc/systemd/system/wyoming-gigaam.service: ExecStart=/usr/bin/python3 /opt/wyoming-gigaam.py
systemctl enable --now wyoming-gigaam
```

В HA интеграция Wyoming добавляется вручную (host 192.168.100.30, port 10301), после чего
сущность `stt.gigaam` выбирается в пайплайне. Пайплайн хранится в
`/config/.storage/assist_pipeline.pipelines`; после правки контейнер `homeassistant`
перезапускается через `docker restart homeassistant` в CT 109.
