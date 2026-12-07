#!/usr/bin/env python3
"""A Wyoming TTS server that speaks with Yandex SpeechKit's Alice voice.

Home Assistant already knows how to talk Wyoming, so keeping that protocol means the
pipeline, the tts entity and the satellite carry on unchanged - only the engine behind
them is different. Two ways to authenticate: an API key, or the service account key that
is exchanged for an IAM token every twelve hours.
"""
import asyncio
import base64
import json
import os
import time

import aiohttp
from wyoming.audio import AudioChunk, AudioStart, AudioStop
from wyoming.info import Attribution, Describe, Info, TtsProgram, TtsVoice
from wyoming.server import AsyncServer, AsyncEventHandler
from wyoming.tts import Synthesize

FOLDER = os.environ.get("YANDEX_FOLDER", "")
API_KEY = os.environ.get("YANDEX_API_KEY", "")
SA_KEY_FILE = os.environ.get("YANDEX_SA_KEY_FILE", "")
VOICE = os.environ.get("YANDEX_VOICE", "alena")
LANG = os.environ.get("YANDEX_LANG", "ru-RU")
RATE = 48000
URI = os.environ.get("WYOMING_URI", "tcp://0.0.0.0:10201")

_iam = {"token": "", "until": 0.0}


def _b64u(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


async def iam_token(session: aiohttp.ClientSession) -> str:
    """Mint an IAM token from the service account key and reuse it for its lifetime."""
    if API_KEY:
        return ""
    if _iam["token"] and time.time() < _iam["until"] - 300:
        return _iam["token"]

    from cryptography.hazmat.primitives import hashes, serialization
    from cryptography.hazmat.primitives.asymmetric import padding

    key = json.load(open(SA_KEY_FILE))
    now = int(time.time())
    header = {"alg": "PS256", "typ": "JWT", "kid": key["id"]}
    payload = {
        "iss": key["service_account_id"],
        "aud": "https://iam.api.cloud.yandex.net/iam/v1/tokens",
        "iat": now,
        "exp": now + 3600,
    }
    signing_input = (_b64u(json.dumps(header).encode()) + "." + _b64u(json.dumps(payload).encode())).encode()
    private = serialization.load_pem_private_key(key["private_key"].encode(), password=None)
    signature = private.sign(
        signing_input,
        padding.PSS(mgf=padding.MGF1(hashes.SHA256()), salt_length=32),
        hashes.SHA256(),
    )
    jwt = signing_input.decode() + "." + _b64u(signature)
    async with session.post("https://iam.api.cloud.yandex.net/iam/v1/tokens", json={"jwt": jwt}) as r:
        r.raise_for_status()
        _iam["token"] = (await r.json())["iamToken"]
        _iam["until"] = time.time() + 11 * 3600
    return _iam["token"]


async def synthesize(session: aiohttp.ClientSession, text: str) -> bytes:
    headers = {}
    if API_KEY:
        headers["Authorization"] = "Api-Key " + API_KEY
    else:
        headers["Authorization"] = "Bearer " + await iam_token(session)
    body = {
        "text": text,
        "lang": LANG,
        "voice": VOICE,
        "format": "lpcm",
        "sampleRateHertz": str(RATE),
        "folderId": FOLDER,
    }
    async with session.post(
        "https://tts.api.cloud.yandex.net/speech/v1/tts:synthesize",
        headers=headers,
        data=body,
    ) as r:
        if r.status != 200:
            raise RuntimeError(f"speechkit {r.status}: {(await r.text())[:200]}")
        return await r.read()


class Handler(AsyncEventHandler):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.session = aiohttp.ClientSession()

    async def handle_event(self, event):
        if Describe.is_type(event.type):
            info = Info(
                tts=[
                    TtsProgram(
                        name="yandex",
                        description="Yandex SpeechKit",
                        attribution=Attribution(name="Yandex", url="https://yandex.ru"),
                        installed=True,
                        version=None,
                        voices=[
                            TtsVoice(
                                name=VOICE,
                                description="Alice",
                                attribution=Attribution(name="Yandex", url="https://yandex.ru"),
                                installed=True,
                                version=None,
                                languages=["ru_RU"],
                            )
                        ],
                    )
                ]
            )
            await self.write_event(info.event())
            return True

        if Synthesize.is_type(event.type):
            request = Synthesize.from_event(event)
            try:
                pcm = await synthesize(self.session, request.text)
            except Exception as err:  # keep the server alive; HA reports the empty answer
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
    if not FOLDER:
        raise SystemExit("YANDEX_FOLDER is required")
    if not API_KEY and not SA_KEY_FILE:
        raise SystemExit("set YANDEX_API_KEY or YANDEX_SA_KEY_FILE")
    server = AsyncServer.from_uri(URI)
    await server.run(lambda r, w: Handler(r, w))


if __name__ == "__main__":
    asyncio.run(main())