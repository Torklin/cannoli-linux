#!/usr/bin/env python3
"""Minimal Hands-Free unit for cannoli (Echo Dot 5).

Stages 1-3: register the Hands-Free profile, run the HFP service level connection, and take the
synchronous link over with the Enhanced Accept command (data path PCM, mSBC), starting the PCM1
bridge for the duration of the call. See docs/hfp-hf-plan.md.

Run:
    PYTHONPATH=/tmp/pylibs DBUS_SYSTEM_BUS_ADDRESS=unix:path=/tmp/dbus/system_bus_socket \
        python3 hfp-hf.py
"""
import os
import re
import socket
import struct
import subprocess
import sys
import time

import dbus
import dbus.service
import dbus.mainloop.glib
from gi.repository import GLib

HF_UUID = "0000111e-0000-1000-8000-00805f9b34fb"
SERVICE_PATH = "/org/cannoli/hfp"
HF_FEATURES = (1 << 0) | (1 << 1) | (1 << 2) | (1 << 3) | (1 << 4) | (1 << 5)  # incl. wideband

SOL_HCI, HCI_FILTER = 0, 2
EVT_CONN_REQUEST = 0x04


def connected_phone():
    """The phone holding the ACL link, from hcitool."""
    try:
        out = subprocess.run(["hcitool", "con"], capture_output=True, text=True, timeout=10).stdout
    except Exception:
        return None
    for line in out.splitlines():
        m = re.search(r">\s+ACL\s+([0-9A-F:]{17})", line)
        if m:
            return m.group(1)
    return None


def saved_phone():
    """A phone we bonded with before: remembered here, or taken from BlueZ's store."""
    try:
        with open("/tmp/hfp_phone") as fh:
            addr = fh.read().strip()
        if addr:
            return addr
    except OSError:
        pass
    root = "/var/lib/bluetooth"
    try:
        adapters = os.listdir(root)
    except OSError:
        return None
    for adapter in adapters:
        for entry in os.listdir(os.path.join(root, adapter)):
            if re.fullmatch(r"([0-9A-F]{2}:){5}[0-9A-F]{2}", entry):
                return entry
    return None


def remember_phone(addr):
    try:
        with open("/tmp/hfp_phone", "w") as fh:
            fh.write(addr + "\n")
    except OSError:
        pass


def acl_handle():
    """The ACL connection handle, needed by Enhanced Setup."""
    try:
        out = subprocess.run(["hcitool", "con"], capture_output=True, text=True, timeout=10).stdout
    except Exception:
        return 0
    m = re.search(r"handle (\d+)", out)
    return int(m.group(1)) if m else 0


def log(*a):
    print(*a)
    sys.stdout.flush()


# ---------------------------------------------------------------- HCI helpers
def open_hci():
    s = socket.socket(socket.AF_BLUETOOTH, socket.SOCK_RAW, socket.BTPROTO_HCI)
    s.bind((0,))
    # struct hci_filter { u32 type_mask; u32 event_mask[2]; u16 opcode; } - all packet types,
    # all events, any opcode.
    flt = struct.pack("<I8sH", 0xFFFFFFFF, b"\xff" * 8, 0)
    flt += b"\x00" * (16 - len(flt))
    s.setsockopt(SOL_HCI, HCI_FILTER, flt)
    s.setblocking(False)
    return s


def esco_params(coding=0x05, frame=60, tx_bw=8000, rx_bw=8000,
                in_bw=32000, out_bw=32000, unit=16, latency=13,
                pkt=0x0388, retrans=2):
    """The parameter block shared by Enhanced Setup (0x043d) and Enhanced Accept (0x043e)."""
    p = bytearray()
    p += struct.pack("<I", tx_bw)        # transmit_bandwidth
    p += struct.pack("<I", rx_bw)        # receive_bandwidth
    p += bytes([coding, 0, 0, 0, 0])     # transmit_coding_format
    p += bytes([coding, 0, 0, 0, 0])     # receive_coding_format
    p += struct.pack("<H", frame)        # transmit_codec_frame_size
    p += struct.pack("<H", frame)        # receive_codec_frame_size
    p += struct.pack("<I", in_bw)        # input_bandwidth
    p += struct.pack("<I", out_bw)       # output_bandwidth
    p += bytes([0x04, 0, 0, 0, 0])       # input_coding_format: linear PCM
    p += bytes([0x04, 0, 0, 0, 0])       # output_coding_format: linear PCM
    p += struct.pack("<H", 16)           # input_coded_data_size
    p += struct.pack("<H", 16)           # output_coded_data_size
    p += bytes([0x02, 0x02])             # input/output_pcm_data_format: 2's complement
    p += bytes([0x00, 0x00])             # input/output_pcm_payload_msb_position
    p += bytes([0x01, 0x01])             # input/output_data_path: PCM
    p += bytes([unit, unit])             # input/output_transport_unit_size
    p += struct.pack("<H", latency)      # max_latency
    p += struct.pack("<H", pkt)          # packet_types
    p += bytes([retrans])                # retransmission_effort
    return bytes(p)


def hci_cmd(opcode, payload):
    return bytes([0x01]) + struct.pack("<H", opcode) + bytes([len(payload)]) + payload


def enhanced_accept(bdaddr, **kw):
    """Enhanced Accept Synchronous Connection (0x043e)."""
    bd = bytes(reversed(bytes.fromhex(bdaddr.replace(":", ""))))
    return hci_cmd(0x043E, bd + esco_params(**kw))


def enhanced_setup(handle, **kw):
    """Enhanced Setup Synchronous Connection (0x043d) - the initiator's side."""
    return hci_cmd(0x043D, struct.pack("<H", handle) + esco_params(**kw))


def hci_disconnect(handle, reason=0x16):
    """Disconnect (0x0406); 0x16 is "connection terminated by local host"."""
    return hci_cmd(0x0406, struct.pack("<H", handle) + bytes([reason]))


def vendor_audio(payload_hex):
    """Vendor 0xfc72: the PCM side of the controller.

    The vendor driver sends it once at open: `49 00 80 00` with mode 0x13 for the MT7663,
    `03 10 00 4a` with mode 0x18 for the MT7668, mode 0x20 for anything else. Overriding the
    payload here is how a mode borrowed from a relative chip can be tried.
    """
    return hci_cmd(0xFC72, bytes.fromhex(payload_hex))


# ---------------------------------------------------------------- PCM bridge
class Downlink:
    """arecord hw:0,7 -> speaker, with a level meter that tells voice from filler.

    A real call has syllables: the level moves by more than 20 % between tenths of a second. The
    chip's filler is a flat level, so a few seconds of flatness is the cue to rebuild the link.
    """

    def __init__(self, on_filler):
        self.cap = None
        self.play = None
        self.on_filler = on_filler
        self.levels = []
        self.flat = 0.0
        self.rate = 8000

    def start(self, rate=8000):
        self.rate = rate
        self.cap = subprocess.Popen(
            ["arecord", "-D", "hw:0,7", "-f", "S16_LE", "-c2", "-r%d" % rate,
             "-B", "4000000", "-t", "raw"],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        self.play = subprocess.Popen(
            ["aplay", "-q", "-D", "speaker", "-f", "S16_LE", "-c2", "-r%d" % rate,
             "-B", "200000", "-t", "raw"],
            stdin=subprocess.PIPE, stderr=subprocess.DEVNULL)
        os.set_blocking(self.cap.stdout.fileno(), False)
        GLib.io_add_watch(self.cap.stdout.fileno(), GLib.IO_IN | GLib.IO_HUP, self._readable)
        log("downlink: hw:0,7 -> speaker at %d Hz" % rate)

    def _readable(self, fd, cond):
        if cond & GLib.IO_HUP:
            return False
        try:
            data = os.read(fd, self.rate // 10 * 4)     # 0.1 s of stereo 16 bit
        except BlockingIOError:
            return True
        except OSError:
            return False
        if not data:
            return False
        try:
            self.play.stdin.write(data)
            self.play.stdin.flush()
        except (BrokenPipeError, ValueError):
            pass
        n = len(data) // 2
        if n >= 2:
            vals = struct.unpack("<%dh" % n, data[:n * 2])[0::2]
            self._meter((sum(v * v for v in vals) / len(vals)) ** 0.5)
        return True

    def _meter(self, rms):
        self.levels.append(rms)
        if len(self.levels) > 20:
            self.levels.pop(0)
        if len(self.levels) < 20:
            return
        lo, hi = min(self.levels), max(self.levels)
        if hi > 500 and hi - lo <= 0.2 * hi:            # flat and audible: filler
            self.flat += 0.1
            if self.flat >= 10.0:                       # give the phone time to route the audio
                self.flat = 0.0
                self.levels = []
                self.on_filler()
        else:
            self.flat = 0.0

    def alive(self):
        return (self.cap is not None and self.cap.poll() is None
                and self.play is not None and self.play.poll() is None)

    def stop(self):
        for p in (self.cap, self.play):
            if p is not None:
                try:
                    p.kill()
                except OSError:
                    pass
        self.cap = self.play = None
        self.levels = []
        self.flat = 0.0


class Bridge:
    def __init__(self, on_filler=None):
        self.up = None
        self.active = False
        self.dead = 0
        self.cap = None
        self.down = Downlink(on_filler or (lambda: None))

    def start(self):
        if self.alive():
            return
        # A2DP playback and the tap detector both hold devices a call needs
        subprocess.run("pkill -f btplay.sh ; pkill -f tapd.py", shell=True)
        # the speaker sits at -12 dB by default; a call wants it open
        subprocess.run("amixer -c 0 cset numid=74 201", shell=True,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        time.sleep(1)
        # DL6 first: it is what clocks PCM1, and UL5 delivers nothing without it
        if os.path.exists("/tmp/hfp_up.sh"):
            self.up = subprocess.Popen(["/tmp/hfp_up.sh"], stdout=subprocess.DEVNULL,
                                       stderr=subprocess.DEVNULL)
            time.sleep(1.5)
        # a capture-only consumer keeps hw:0,7's pace exactly; a pipe into the speaker does not
        if os.path.exists("/tmp/hfp_cap.sh"):
            self.cap = subprocess.Popen(["/tmp/hfp_cap.sh"], stdout=subprocess.DEVNULL,
                                        stderr=subprocess.DEVNULL)
        else:
            self.down.start()
        self.active = True
        self.dead = 0
        log("PCM1 bridge started")

    def alive(self):
        if self.cap is not None:
            return (self.up is not None and self.up.poll() is None and self.cap.poll() is None)
        return (self.up is not None and self.up.poll() is None and self.down.alive())

    def supervise(self):
        """Restart the bridge only when a call is up and it has been dead for three checks."""
        if not self.active:
            return True
        if self.alive():
            self.dead = 0
            return True
        self.dead += 1
        if self.dead >= 3:
            log("bridge died; restarting")
            self.dead = 0
            self.stop()
            self.start()
        return True

    def stop(self):
        self.active = False
        if self.up is not None:
            try:
                self.up.kill()
            except OSError:
                pass
            self.up = None
        if self.cap is not None:
            try:
                self.cap.kill()
            except OSError:
                pass
            self.cap = None
        self.down.stop()
        subprocess.run("pkill -f 'hw:0,7' ; pkill -f 'hw:0,3'", shell=True)
        subprocess.run("amixer -c 0 cset numid=74 176", shell=True,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        log("PCM1 bridge stopped")


# ---------------------------------------------------------------- HF profile
class HandsFree(dbus.service.Object):
    def __init__(self, bus, bridge):
        dbus.service.Object.__init__(self, bus, SERVICE_PATH)
        self.bridge = bridge
        self.sock = None
        self.buf = b""
        self.state = "idle"
        self.queue = []
        self.phone = None
        self.sco_handle = 0
        self.hci = open_hci()
        GLib.io_add_watch(self.hci.fileno(), GLib.IO_IN, self._hci_readable)

    # BlueZ profile API
    @dbus.service.method("org.bluez.Profile1", in_signature="oha{sv}", out_signature="")
    def NewConnection(self, device, fd, props):
        self.close()
        self.sock = socket.socket(fileno=fd.take())
        self.sock.setblocking(False)
        self.buf = b""
        self.state = "slc"
        self.queue = []
        self.phone = str(device).rsplit("/", 1)[-1].replace("dev_", "").replace("_", ":")
        log("NewConnection from %s (%s)" % (device, self.phone))
        GLib.io_add_watch(self.sock.fileno(), GLib.IO_IN | GLib.IO_HUP, self._readable)
        self.send("AT+BRSF=%d" % HF_FEATURES)

    @dbus.service.method("org.bluez.Profile1", in_signature="o", out_signature="")
    def RequestDisconnection(self, device):
        log("RequestDisconnection %s" % device)
        self.close()

    @dbus.service.method("org.bluez.Profile1", out_signature="")
    def Release(self):
        log("Release")
        self.close()

    # RFCOMM side
    def close(self):
        if self.sock is not None:
            try:
                self.sock.close()
            except OSError:
                pass
        self.sock = None
        self.state = "idle"

    def send(self, line):
        log("AT> %s" % line)
        try:
            self.sock.send((line + "\r").encode())
        except OSError as e:
            log("send failed: %s" % e)
            self.close()

    def _readable(self, fd, cond):
        if cond & GLib.IO_HUP:
            log("hangup")
            self.close()
            return False
        try:
            data = self.sock.recv(4096)
        except BlockingIOError:
            return True
        except OSError:
            self.close()
            return False
        if not data:
            log("eof")
            self.close()
            return False
        self.buf += data
        while b"\r" in self.buf or b"\n" in self.buf:
            i = min(x for x in (self.buf.find(b"\r"), self.buf.find(b"\n")) if x >= 0)
            line, self.buf = self.buf[:i].decode("utf-8", "replace"), self.buf[i + 1:]
            if line.strip():
                log("AT< %s" % line.strip())
                self.on_line(line.strip())
        return True

    # Outbound side: the HF connects to the phone's AG channel (channel 3 on the Pixel 7).
    def connect_to_ag(self):
        if self.sock is not None:
            return True
        phone = self.phone or connected_phone()
        if not phone:
            return False
        self.phone = phone
        for channel in range(1, 11):
            try:
                s = socket.socket(socket.AF_BLUETOOTH, socket.SOCK_STREAM, socket.BTPROTO_RFCOMM)
                s.settimeout(5)
                s.connect((phone, channel))
            except OSError:
                try:
                    s.close()
                except OSError:
                    pass
                continue
            s.settimeout(2)
            try:
                s.send(("AT+BRSF=%d\r" % HF_FEATURES).encode())
                first = s.recv(256).decode("utf-8", "replace")
            except OSError:
                s.close()
                continue
            if "+BRSF" in first:
                log("connected to %s on channel %d" % (phone, channel))
                remember_phone(phone)
                self.sock = s
                s.setblocking(False)
                self.buf = first.replace("\r", "\n").encode()
                self.state = "brsf"
                GLib.io_add_watch(self.sock.fileno(), GLib.IO_IN | GLib.IO_HUP, self._readable)
                # feed the answer we already read through the normal path
                for line in first.replace("\r", "\n").splitlines():
                    if line.strip():
                        log("AT< %s" % line.strip())
                        self.on_line(line.strip())
                return True
            log("channel %d is not the AG" % channel)
            s.close()
        return False

    def retry_connect(self):
        """Keep the hands-free link up: the connect itself brings the ACL up, like a headset does."""
        if self.sock is None:
            if not self.phone:
                self.phone = connected_phone() or saved_phone()
            if self.phone:
                try:
                    self.connect_to_ag()
                except Exception as e:      # never let a retry kill the daemon
                    log("connect retry: %s" % e)
        return True

    def start_voice_link(self):
        """Call became active: set the synchronous link up ourselves, as the initiator.

        CVSD first (the reference measured cannoli delivering 8 kHz linear PCM on this path);
        Android's CVSD S3 parameters.
        """
        handle = acl_handle()
        if not handle:
            log("no ACL handle; cannot set up the voice link")
            return
        cmd = enhanced_setup(handle, coding=0x02, frame=60, tx_bw=8000, rx_bw=8000,
                             in_bw=16000, out_bw=16000, unit=0, latency=10,
                             pkt=0x030F, retrans=2)
        try:
            self.hci.send(cmd)
            log("sent Enhanced Setup (0x043d) handle 0x%04x, %d bytes" % (handle, len(cmd)))
        except OSError as e:
            log("Enhanced Setup failed: %s" % e)
        self.push_vendor_audio()
        self.bridge.start()

    def push_vendor_audio(self):
        """Optionally re-send 0xfc72 with a payload borrowed from a relative chip."""
        try:
            with open("/tmp/hfp_fc72") as fh:
                payload = fh.read().strip()
        except OSError:
            return
        if not payload:
            return
        try:
            self.hci.send(vendor_audio(payload))
            log("sent vendor 0xfc72 with payload %s" % payload)
        except OSError as e:
            log("vendor 0xfc72 failed: %s" % e)

    def _answer(self):
        """Answer the ringing call here: the phone then has to route the audio to this link."""
        if self.sco_handle == 0 and os.path.exists("/tmp/hfp_answer"):
            log("answering the call here (ATA)")
            self.send("ATA")
        return False

    def reroute(self):
        """The link carries filler: ask the phone to route the call audio, without touching the link.

        Dropping the eSCO link here ends the call on some phones, so the link is left alone.
        """
        now = time.time()
        if now - getattr(self, "last_reroute", 0) < 20:
            return
        self.last_reroute = now
        log("filler on PCM1 for 10 s: asking the phone to route the call audio")
        if self.sock is not None:
            self.send("AT+BCC")

    # HFP state machine
    def on_line(self, line):
        if line.startswith("+BRSF:"):
            self.state = "brsf"
            log("  AG features: %s" % line.split(":", 1)[1].strip())
        elif line == "OK":
            if self.state == "brsf":
                self.state = "bac"
                self.send("AT+BAC=1,2")
            elif self.state == "bac":
                self.state = "cind_test"
                self.send("AT+CIND=?")
            elif self.state == "cind_test":
                self.state = "cind"
                self.send("AT+CIND?")
            elif self.state == "cind":
                self.state = "cmer"
                self.send("AT+CMER=3,0,0,1")
            elif self.state == "cmer":
                # the rest of the SLC, as a hands-free sends it
                self.state = "slc-tail"
                self.queue = ["AT+CLIP=1", "AT+CCWA=1", "AT+CHLD=?", "AT+CMEE=1", "AT+VGS=15"]
                self._next()
            elif self.state == "slc-tail":
                self._next()
            elif self.state == "bcs":
                self.state = "ready"
        elif line.startswith("+CIND:"):
            pass
        elif line.startswith("+BCS:"):
            codec = line.split(":", 1)[1].strip()
            log("  codec requested: %s (2 = mSBC)" % codec)
            self.send("AT+BCS=%s" % codec)
            self.state = "bcs"
            self.bridge.start()
        elif line == "RING":
            log("  ringing")
            if os.path.exists("/tmp/hfp_answer"):
                GLib.timeout_add_seconds(3, self._answer)
        elif line.startswith("+CIEV:"):
            log("  indicator %s" % line)
            if line.replace(" ", "") == "+CIEV:1,1":
                self.start_voice_link()
            elif line.replace(" ", "") == "+CIEV:1,0":
                self.sco_handle = 0
                self.bridge.stop()
        elif line.startswith("+CLIP:") or line.startswith("+CCWA:"):
            log("  %s" % line)
        elif line.startswith("ERROR"):
            log("  AG said ERROR for %s" % line)
            self._next()

    def _next(self):
        if self.queue:
            self.send(self.queue.pop(0))
        elif self.state == "slc-tail":
            self.state = "ready"
            log("SLC ready")

    # HCI side: the phone asks for the voice link; answer with Enhanced Accept
    def _hci_readable(self, fd, cond):
        try:
            pkt = self.hci.recv(300)
        except BlockingIOError:
            return True
        except OSError as e:
            log("hci read: %s" % e)
            return False
        if not pkt or pkt[0] != 0x04 or len(pkt) < 3:
            return True
        evt, ln = pkt[1], pkt[2]
        data = pkt[3:3 + ln]
        if evt == EVT_CONN_REQUEST and len(data) >= 10:
            bd = ":".join("%02X" % b for b in reversed(data[0:6]))
            link_type = data[9]
            log("Connect Request from %s, link type 0x%02x" % (bd, link_type))
            if link_type in (0x02, 0x03):     # SCO/eSCO: take it over with our parameters
                cmd = enhanced_accept(bd)
                try:
                    self.hci.send(cmd)
                    log("sent Enhanced Accept (0x043e) for %s, %d bytes" % (bd, len(cmd)))
                except OSError as e:
                    log("Enhanced Accept failed: %s" % e)
                self.bridge.start()
        elif evt == 0x0F and len(data) >= 4:      # Command Status
            opcode = struct.unpack("<H", data[1:3])[0]
            if opcode == 0x043E:
                log("Enhanced Accept status 0x%02x" % data[0])
        elif evt == 0x0E and len(data) >= 4:      # Command Complete
            opcode = struct.unpack("<H", data[1:3])[0]
            if opcode == 0x043E:
                log("Enhanced Accept complete: %s" % data.hex())
        elif evt == 0x2C and len(data) >= 11:     # Synchronous Connect Complete
            status = data[0]
            handle = struct.unpack("<H", data[1:3])[0]
            bd = ":".join("%02X" % b for b in reversed(data[3:9]))
            link_type = data[9]
            air_mode = data[10]
            log("Sync Conn Complete: status 0x%02x handle 0x%04x %s type 0x%02x air mode 0x%02x  [%s]"
                % (status, handle, bd, link_type, air_mode, data.hex()))
            if status == 0:
                self.sco_handle = handle
                self.push_vendor_audio()
                self.bridge.start()
            else:
                log("the voice link was refused (0x%02x)" % status)
        return True


def main():
    dbus.mainloop.glib.DBusGMainLoop(set_as_default=True)
    bus = dbus.SystemBus()
    try:
        bus.release_name("org.cannoli.hfp")
    except dbus.DBusException:
        pass
    dbus.service.BusName("org.cannoli.hfp", bus)

    bridge = Bridge()
    hf = HandsFree(bus, bridge)
    bridge.down.on_filler = hf.reroute
    hf.phone = connected_phone() or saved_phone()
    pm = dbus.Interface(bus.get_object("org.bluez", "/org/bluez"),
                        "org.bluez.ProfileManager1")
    options = {
        "Name": dbus.String("Cannoli Hands-Free"),
        "Role": dbus.String("hf"),
        "Channel": dbus.UInt16(0),
        "AutoConnect": dbus.Boolean(False),
    }
    try:
        pm.RegisterProfile(SERVICE_PATH, HF_UUID, options)
    except dbus.DBusException as e:
        log("RegisterProfile failed: %s" % e)
        return 1
    log("registered as Hands-Free (features 0x%02x), raw HCI ready" % HF_FEATURES)
    GLib.timeout_add_seconds(5, hf.retry_connect)
    GLib.timeout_add_seconds(3, bridge.supervise)
    GLib.MainLoop().run()
    return 0


if __name__ == "__main__":
    sys.exit(main())
