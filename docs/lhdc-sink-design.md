# LHDC v5 sink for bluealsa: what was gathered

Status: **implementation not written yet.** Everything needed to write it is below, verified
against the real sources on 2026-12-12.

## What already exists in bluealsa 5.0

`src/a2dp-lhdc.c` carries a complete LHDC **v5** SEP pair - `a2dp_lhdc_v5_source` and
`a2dp_lhdc_v5_sink` (lines 848 and 876) - with capabilities, `a2dp_lhdc_v5_configuration_select`,
`a2dp_lhdc_v5_configuration_check`, `a2dp_lhdc_transport_init` and the caps helpers
(`a2dp_lhdc_v5_caps_intersect`, `_foreach_sample_rate`, `_select_sample_rate`).

Two things are missing:

1. `src/a2dp.c` lists only `a2dp_lhdc_v3_source` / `a2dp_lhdc_v3_sink` in the SEP table (lines 212-213).
   The v5 SEPs are defined but never registered, so BlueZ never advertises them.
2. `a2dp_lhdc_dec_thread` refuses v5:

```c
case A2DP_CODEC_VENDOR_ID(LHDC_V5_VENDOR_ID, LHDC_V5_CODEC_ID):
    error("LHDC v5 is not supported yet");
    goto fail_open;
```

## The decoder to use

`WillyBilly06/LHDC-V5-Decoder`, from-scratch portable C. It builds for armv7 as a shared library
with three small shims for ESP-IDF headers (`esp_log.h`: only `ESP_LOGE` does something;
`esp_attr.h`: `IRAM_ATTR` empty; `esp_timer.h`: `esp_timer_get_time` from `CLOCK_MONOTONIC`; plus
`esp_heap_caps.h` mapping `heap_caps_malloc` to `malloc`).

```sh
gcc -shared -fPIC -O2 -I espshim -I decoder \
  decoder/lhdc_bit_reader.c decoder/lhdc_dec.c decoder/lhdc_diag_config.c \
  decoder/lhdc_entropy_dec.c decoder/lhdc_imdct.c decoder/lhdc_sns_synth.c decoder/lhdc_tables.c \
  -o liblhdcv5dec_real.so -lm
```

Result: 61 KB, 12 exported `lhdc_dec_*` symbols.

## Decoder API

```c
size_t lhdc_dec_get_workspace_size(uint32_t sample_rate, uint8_t frame_duration);
lhdc_decoder_t *lhdc_dec_init(void *workspace, const lhdc_dec_config_t *config);
void lhdc_dec_deinit(lhdc_decoder_t *dec);

lhdc_dec_ret_t lhdc_dec_decode_frame(
    lhdc_decoder_t *dec, const uint8_t *in_data, size_t in_bytes,
    void *out_pcm, uint32_t out_samples,
    size_t *consumed, uint32_t *generated, lhdc_dec_frame_info_t *info);

const char *lhdc_dec_strerror(lhdc_dec_ret_t ret);
```

`lhdc_dec_config_t` = `{ sample_rate, bit_depth, frame_duration, channels, max_frame_bytes,
lossless_enable }`. The workspace must be **zero-initialised** before `lhdc_dec_init`.

## Payload layout

The RTP payload after the 12-byte RTP header starts with the A2DP media payload header. In the
reference Bluedroid integration it is a bitfield byte carrying `is_fragmented`, `is_first_fragment`,
`is_last_fragment` and `frame_count`, followed by the LHDC stream. bluealsa's
`rtp_lhdc_media_header_t` (`src/rtp.h:74`) models it as `latency:2 | frame_count:6` plus a
`seq_number` byte - that is the **v3** shape, which is why v5 cannot reuse the existing decode path.

The frame stream itself is **self-delimiting**: each frame is preceded by a `uint16` length, and the
reference decoder simply loops over it and does not rely on `frame_count` (their comment notes that
the field often reads 0 at 256 kbit/s and that rejecting those packets was why audio was silent
there). Fragmented packets are reassembled into a single buffer, with `frame_count + 1` used to check
sequence continuity.

## The patch, concretely

1. `src/a2dp.c`: add `&a2dp_lhdc_v5_source` and `&a2dp_lhdc_v5_sink` to the SEP table.
2. `src/a2dp-lhdc.c`, `a2dp_lhdc_dec_thread`:
   - add a v5 branch that, instead of `error(...)`, initialises `lhdc_dec_init` with
     `{ .sample_rate = rate, .bit_depth = v5.bit_depth == LHDC_BIT_DEPTH_16 ? 16 : 24,
        .frame_duration = LHDC_DEC_FRAME_5MS (or from the config), .channels = channels,
        .max_frame_bytes = t->mtu_read }`;
   - parse the v5 media header (fragment flags + frame count) and reassemble fragments;
   - loop over `uint16`-prefixed frames calling `lhdc_dec_decode_frame`, then `io_pcm_scale` and
     `io_pcm_write` exactly like the v3 path does;
   - `lhdc_dec_deinit` in the cleanup handler.
3. Build with the library linked: `make -C src LDFLAGS="-llhdcv5dec_real"`.

## Why this may still end in silence

The bridge (`btbridge`) has never been observed carrying LHDC. If it drops LHDC media the way it
drops LDAC, the sink will negotiate, decode nothing and stay quiet - and that result will not
distinguish "decoder wrong" from "no bytes arrived". So the first test should log frames received
alongside frames decoded.
