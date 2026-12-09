#!/usr/bin/env python3
"""A Wyoming STT server in front of a GigaAM gateway.

Home Assistant's own recogniser is faster-whisper running on the small model with eight-bit
quantisation, and on the Dot's quiet microphone it invents words: "выключи весь свет" comes
back as "вет". GigaAM is a Russian model and gets the same audio right, which is the whole
reason this bridge exists.

The gateway speaks the OpenAI transcription API, so this is a thin adapter: collect the audio
Wyoming sends, wrap it in a WAV, post it, return the text.
"""
import asyncio
import io
import json
import os
import urllib.request
import uuid
import wave

from wyoming.asr import Transcribe, Transcript
from wyoming.audio import AudioChunk, AudioStart, AudioStop
from wyoming.info import AsrModel, AsrProgram, Attribution, Describe, Info
from wyoming.server import AsyncEventHandler, AsyncServer

GATEWAY = os.environ.get("GIGAAM_URL", "http://192.168.100.32:9000/v1/audio/transcriptions")
MODEL = os.environ.get("GIGAAM_MODEL", "gigaam-rnnt")
URI = os.environ.get("WYOMING_URI", "tcp://0.0.0.0:10301")
LANGUAGE = os.environ.get("GIGAAM_LANGUAGE", "ru")
TIMEOUT = float(os.environ.get("GIGAAM_TIMEOUT", "30"))


def to_wav(pcm: bytes, rate: int, width: int, channels: int) -> bytes:
    buf = io.BytesIO()
    with wave.open(buf, "wb") as f:
        f.setnchannels(channels)
        f.setsampwidth(width)
        f.setframerate(rate)
        f.writeframes(pcm)
    return buf.getvalue()


def recognize(pcm: bytes, rate: int, width: int, channels: int) -> str:
    """Post the utterance to the gateway and return its text."""
    if not pcm:
        return ""
    wav = to_wav(pcm, rate, width, channels)
    boundary = "----" + uuid.uuid4().hex
    body = io.BytesIO()
    for name, value in (("model", MODEL), ("language", LANGUAGE), ("response_format", "json")):
        body.write(("--%s\r\nContent-Disposition: form-data; name=\"%s\"\r\n\r\n%s\r\n" % (boundary, name, value)).encode())
    body.write(("--%s\r\nContent-Disposition: form-data; name=\"file\"; filename=\"utterance.wav\"\r\n"
                "Content-Type: audio/wav\r\n\r\n" % boundary).encode())
    body.write(wav)
    body.write(("\r\n--%s--\r\n" % boundary).encode())

    req = urllib.request.Request(
        GATEWAY,
        data=body.getvalue(),
        headers={"Content-Type": "multipart/form-data; boundary=" + boundary},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=TIMEOUT) as resp:
        payload = json.loads(resp.read().decode("utf-8", "ignore") or "{}")
    return (payload.get("text") or "").strip()


class Handler(AsyncEventHandler):
    def __init__(self, reader, writer):
        super().__init__(reader, writer)
        self.pcm = bytearray()
        self.rate = 16000
        self.width = 2
        self.channels = 1

    async def handle_event(self, event):
        if Describe.is_type(event.type):
            info = Info(
                asr=[
                    AsrProgram(
                        name="gigaam",
                        description="GigaAM (Russian)",
                        attribution=Attribution(name="SberDevices", url="https://github.com/salute-developers/GigaAM"),
                        installed=True,
                        version=None,
                        models=[
                            AsrModel(
                                name=MODEL,
                                description="GigaAM RNNT",
                                attribution=Attribution(name="SberDevices", url="https://github.com/salute-developers/GigaAM"),
                                installed=True,
                                version=None,
                                languages=["ru"],
                            )
                        ],
                    )
                ]
            )
            await self.write_event(info.event())
            return True

        if Transcribe.is_type(event.type):
            self.pcm.clear()
            return True

        if AudioStart.is_type(event.type):
            start = AudioStart.from_event(event)
            self.rate, self.width, self.channels = start.rate, start.width, start.channels
            self.pcm.clear()
            return True

        if AudioChunk.is_type(event.type):
            self.pcm.extend(AudioChunk.from_event(event).audio)
            return True

        if AudioStop.is_type(event.type):
            try:
                text = await asyncio.to_thread(recognize, bytes(self.pcm), self.rate, self.width, self.channels)
            except Exception as err:
                print("recognize failed:", err, flush=True)
                text = ""
            print("heard: %r" % text, flush=True)
            await self.write_event(Transcript(text=text).event())
            self.pcm.clear()
            return True

        return True


async def main():
    server = AsyncServer.from_uri(URI)
    print("gigaam-stt listening on %s -> %s" % (URI, GATEWAY), flush=True)
    await server.run(lambda r, w: Handler(r, w))


if __name__ == "__main__":
    asyncio.run(main())
