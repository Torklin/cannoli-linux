#!/usr/bin/env python3
"""cartridj-web - status and control for the cannoli speaker, served on port 8080.

Everything it does, it does by running one command on the board over SSH (the board
is on the tailnet as 100.101.95.10). No agent on the board, nothing to install there.
"""
import html
import json
import os
import subprocess
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

BOARD = os.environ.get("BOARD", "100.101.95.10")
KEY = os.environ.get("BOARD_KEY", "/etc/cartridj/boardkey")
PORT = int(os.environ.get("PORT", "8080"))

SSH = [
    "ssh", "-i", KEY,
    "-o", "StrictHostKeyChecking=no",
    "-o", "UserKnownHostsFile=/dev/null",
    "-o", "BatchMode=yes",
    "-o", "ConnectTimeout=6",
    "root@" + BOARD,
]


def run(cmd, timeout=25):
    try:
        r = subprocess.run(SSH + [cmd], capture_output=True, text=True, timeout=timeout)
    except subprocess.TimeoutExpired:
        return 1, "", "timeout"
    return r.returncode, r.stdout.strip(), r.stderr.strip()


STATUS = r"""
export DBUS_SYSTEM_BUS_ADDRESS=unix:path=/tmp/dbus/system_bus_socket
echo "uptime=$(cut -d. -f1 /proc/uptime)"
echo "kernel=$(uname -r)"
echo "wlan=$(ip -4 addr show wlan0 2>/dev/null | grep -o 'inet [0-9.]*' | head -1)"
echo "ssid=$(iw dev wlan0 link 2>/dev/null | sed -n 's/^\s*SSID: //p' | head -1)"
echo "signal=$(iw dev wlan0 link 2>/dev/null | sed -n 's/^\s*signal: //p' | head -1)"
echo "bt=$(hciconfig hci0 2>/dev/null | grep -c RUNNING)"
echo "phone=$(bluetoothctl devices Connected 2>/dev/null | head -1)"
echo "ring=$(grep -o '\[.*\]' /sys/class/leds/lp5036:ledmod_0/trigger)"
echo "amp=$(amixer -c 0 cget numid=76 2>/dev/null | grep -o 'values=[a-z0-9]*' | head -1)"
echo "playing=$(pgrep -f 'animagic.py' | wc -l)"
"""

ANIMS = r"""
ls /usr/share/led-resources 2>/dev/null | sed 's/\.animation_bin$//' | sort
"""


def status():
    rc, out, err = run(STATUS)
    if rc != 0:
        return {"online": False, "error": err or out}
    d = {"online": True}
    for line in out.splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            d[k.strip()] = v.strip()
    return d


def animations():
    rc, out, err = run(ANIMS)
    return out.splitlines() if rc == 0 else []


STOP = ("[ -f /tmp/ring.pid ] && kill $(cat /tmp/ring.pid) 2>/dev/null; "
        "rm -f /tmp/ring.pid")


def ring_action(qs):
    anim = (qs.get("anim", [""])[0] or "").strip()
    profile = (qs.get("profile", ["stock"])[0] or "stock").strip()
    if not anim:
        return {"ok": False, "error": "no animation"}
    if not all(c.isalnum() or c in "._- " for c in anim + profile):
        return {"ok": False, "error": "bad name"}
    cmd = (STOP + "; sleep 0.3; "
           "nohup setsid ringplay '%s' --profile %s >/tmp/ringplay.log 2>&1 < /dev/null & "
           "echo $! > /tmp/ring.pid; sleep 1; "
           "if kill -0 $(cat /tmp/ring.pid) 2>/dev/null; then echo started; "
           "else echo failed; tail -2 /tmp/ringplay.log; fi; exit 0"
           % (anim, profile))
    rc, out, err = run(cmd)
    return {"ok": "started" in out, "anim": anim, "profile": profile,
            "detail": out.strip()}


def ring_off():
    cmd = (STOP + "; "
           "for i in 0 1 2 3 4 5 6 7 8 9 10 11; do "
           "echo 0 > /sys/class/leds/lp5036:ledmod_$i/brightness 2>/dev/null; done; "
           "echo offed")
    rc, out, err = run(cmd)
    return {"ok": rc == 0, "detail": out.strip()}


PAGE = """<!doctype html>
<html lang="ru"><head><meta charset="utf-8">
<title>cannoli</title>
<meta name="viewport" content="width=device-width,initial-scale=1">
<style>
:root{color-scheme:dark}
body{font:15px/1.45 system-ui,sans-serif;background:#12141a;color:#e7e9ee;margin:0;padding:24px}
h1{font-size:20px;margin:0 0 16px}
h2{font-size:15px;margin:24px 0 8px;color:#9aa4b2;font-weight:600}
.card{background:#1a1d26;border:1px solid #262b36;border-radius:10px;padding:14px 16px}
table{border-collapse:collapse;width:100%}
td{padding:3px 0}
td:first-child{color:#8b94a3;width:150px}
select,input{background:#12141a;color:#e7e9ee;border:1px solid #2c3340;border-radius:7px;padding:7px 9px;font:inherit}
button{background:#2b6cff;color:#fff;border:0;border-radius:7px;padding:8px 14px;font:inherit;cursor:pointer}
button.ghost{background:#262b36}
.prof{display:flex;gap:8px;flex-wrap:wrap;margin:10px 0}
.prof button{background:#262b36;padding:7px 12px}
.prof button.on{background:#2b6cff}
.row{display:flex;gap:10px;align-items:center;flex-wrap:wrap}
.ok{color:#48d18a}.bad{color:#ef5b6b}
</style></head><body>
<h1>cannoli В· Echo Dot 5 РЅР° Linux</h1>
<div class="card" style="margin-bottom:14px">
<table id="st"><tr><td>СЃРѕСЃС‚РѕСЏРЅРёРµ</td><td>вЂ¦</td></tr></table>
</div>
<div class="card">
<h2 style="margin-top:0">РљРѕР»СЊС†Рѕ</h2>
<div class="row" style="margin-bottom:10px">
<select id="anim" style="min-width:280px"></select>
<button onclick="play()">РРіСЂР°С‚СЊ</button>
<button class="ghost" onclick="off()">РџРѕРіР°СЃРёС‚СЊ</button>
</div>
<div class="prof" id="prof"></div>
<div style="color:#8b94a3;font-size:13px">РџСЂРѕС„РёР»СЊ вЂ” СЃРґРІРёРі РѕС‚С‚РµРЅРєР° СЃС‚РѕРєРѕРІРѕР№ РїР°Р»РёС‚СЂС‹: Р±РµР»С‹Р№ РѕСЃС‚Р°С‘С‚СЃСЏ Р±РµР»С‹Рј, СЃРёРЅРёР№ СЃС‚Р°РЅРѕРІРёС‚СЃСЏ РІС‹Р±СЂР°РЅРЅС‹Рј С†РІРµС‚РѕРј.</div>
</div>
<script>
const profiles = [["stock","СЃС‚РѕРє"],["red","РєСЂР°СЃРЅС‹Р№"],["green","Р·РµР»С‘РЅС‹Р№"],["yellow","Р¶С‘Р»С‚С‹Р№"],["purple","С„РёРѕР»РµС‚РѕРІС‹Р№"],["cyan","С†РёР°РЅ"]];
let cur = "stock";
const pf = document.getElementById("prof");
profiles.forEach(([k,label])=>{const b=document.createElement("button");b.textContent=label;b.dataset.k=k;b.className=k===cur?"on":"";b.onclick=()=>{cur=k;[...pf.children].forEach(x=>x.classList.toggle("on",x.dataset.k===k))};pf.appendChild(b)});
async function loadStatus(){
  const r = await fetch("/api/status"); const s = await r.json();
  const t = document.getElementById("st");
  if(!s.online){ t.innerHTML = '<tr><td>СЃРѕСЃС‚РѕСЏРЅРёРµ</td><td class="bad">РЅРµС‚ СЃРІСЏР·Рё СЃ РїР»Р°С‚РѕР№</td></tr>'; return; }
  const rows = [["uptime", Math.floor(s.uptime/60)+" РјРёРЅ"],["СЏРґСЂРѕ", s.kernel],["wlan", s.wlan],
    ["СЃРµС‚СЊ", (s.ssid||"")+" "+(s.signal||"")],["bluetooth", s.bt==="1"?"РІРєР»СЋС‡С‘РЅ":"РЅРµС‚"],
    ["С‚РµР»РµС„РѕРЅ", s.phone||"вЂ”"],["РєРѕР»СЊС†Рѕ", s.ring],["СѓСЃРёР»РёС‚РµР»СЊ", s.amp],["Р°РЅРёРјР°С†РёСЏ", s.playing!=="0"?"РёРіСЂР°РµС‚":"РЅРµС‚"]];
  t.innerHTML = rows.map(([k,v])=>`<tr><td>${k}</td><td>${v||"вЂ”"}</td></tr>`).join("");
}
async function loadAnims(){
  const r = await fetch("/api/anim"); const a = await r.json();
  const sel = document.getElementById("anim");
  sel.innerHTML = a.map(n=>`<option>${n}</option>`).join("");
}
async function play(){
  const anim = document.getElementById("anim").value;
  await fetch(`/api/ring?anim=${encodeURIComponent(anim)}&profile=${cur}`);
  setTimeout(loadStatus, 400);
}
async function off(){ await fetch("/api/ring/off"); setTimeout(loadStatus, 400); }
loadAnims(); loadStatus(); setInterval(loadStatus, 5000);
</script></body></html>
"""


class Handler(BaseHTTPRequestHandler):
    def _send(self, code, body, ctype="application/json"):
        data = body if isinstance(body, bytes) else body.encode()
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        u = urllib.parse.urlsplit(self.path)
        qs = urllib.parse.parse_qs(u.query)
        if u.path == "/":
            return self._send(200, PAGE, "text/html; charset=utf-8")
        if u.path == "/api/status":
            return self._send(200, json.dumps(status()))
        if u.path == "/api/anim":
            return self._send(200, json.dumps(animations()))
        if u.path == "/api/ring":
            return self._send(200, json.dumps(ring_action(qs)))
        if u.path == "/api/ring/off":
            return self._send(200, json.dumps(ring_off()))
        self._send(404, json.dumps({"error": "not found"}))

    def log_message(self, fmt, *args):
        pass


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", PORT), Handler).serve_forever()
