#!/usr/bin/env python3
"""A Wyoming TTS server over Silero's Russian model.

Silero runs locally, so nothing leaves the house and there is no key to rotate. The model is
loaded once at start-up; each request only runs the vocoder, which is what keeps replies quick
enough to feel like an answer rather than a wait.
"""
import asyncio
import os

import torch
from wyoming.audio import AudioChunk, AudioStart, AudioStop
from wyoming.info import Attribution, Describe, Info, TtsProgram, TtsVoice
from wyoming.server import AsyncServer, AsyncEventHandler
from wyoming.tts import Synthesize

VOICES = ["baya", "aidar", "kseniya", "xenia", "eugene"]
DEFAULT_VOICE = os.environ.get("SILERO_VOICE", "baya")
RATE = 48000
URI = os.environ.get("WYOMING_URI", "tcp://0.0.0.0:10202")
LANGUAGE = os.environ.get("SILERO_LANGUAGE", "v3_1_ru")

_model = None


def load_model():
    global _model
    if _model is None:
        _model, _ = torch.hub.load(
            repo_or_dir="snakers4/silero-models",
            model="silero_tts",
            language="ru",
            speaker=LANGUAGE,
            trust_repo=True,
        )
    return _model


def synthesize(text: str, voice: str) -> bytes:
    model = load_model()
    if voice not in VOICES:
        voice = DEFAULT_VOICE
    audio = model.apply_tts(text=text, speaker=voice, sample_rate=RATE)
    pcm = (audio.clamp(-1, 1) * 32767).short().numpy().tobytes()
    return pcm


class Handler(AsyncEventHandler):
    async def handle_event(self, event):
        if Describe.is_type(event.type):
            voices = [
                TtsVoice(
                    name=v,
                    description=v,
                    attribution=Attribution(name="Silero", url="https://silero.ai"),
                    installed=True,
                    version=None,
                    languages=["ru_RU"],
                )
                for v in VOICES
            ]
            info = Info(
                tts=[
                    TtsProgram(
                        name="silero",
                        description="Silero TTS",
                        attribution=Attribution(name="Silero", url="https://silero.ai"),
                        installed=True,
                        version=None,
                        voices=voices,
                    )
                ]
            )
            await self.write_event(info.event())
            return True

        if Synthesize.is_type(event.type):
            request = Synthesize.from_event(event)
            voice = (request.voice and request.voice.name) or DEFAULT_VOICE
            try:
                pcm = await asyncio.to_thread(synthesize, request.text, voice)
            except Exception as err:
                print("synthesize failed:", err, flush=True)
                return True
            await self.write_event(AudioStart(rate=RATE, width=2, channels=1).event())
            step = 4096
            for i in range(0, len(pcm), step):
                await self.write_event(
                    AudioChunk(rate=RATE, width=2, channels=1, audio=pcm[i : i + step]).event()
                )
            await self.write_event(AudioStop().event())
            return True

        return True


async def main():
    load_model()  # pay the load cost once, before the first request arrives
    server = AsyncServer.from_uri(URI)
    await server.run(lambda r, w: Handler(r, w))


if __name__ == "__main__":
    asyncio.run(main())