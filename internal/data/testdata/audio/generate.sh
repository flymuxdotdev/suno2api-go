#!/usr/bin/env bash
# Regenerates the compressed audio fixtures and their fingerprints.
#
# The tests need nothing but Go: they read these files and golden.json.
# Regenerating needs ffmpeg (the native aac and vorbis encoders, libmp3lame
# and libopus) and ffprobe. Run it from anywhere:
#
#   bash internal/data/testdata/audio/generate.sh
#
# The signal is the sweep that wavTestSignal describes, 0.6 seconds of it,
# so that a lossless decode can be checked against the formula and a lossy
# one against what ffmpeg makes of the same file.
set -euo pipefail

cd "$(dirname "$0")"
command -v ffmpeg >/dev/null || { echo "ffmpeg is not installed" >&2; exit 1; }
command -v ffprobe >/dev/null || { echo "ffprobe is not installed" >&2; exit 1; }

# Each channel sweeps its own band, so a downmix can be told apart from
# taking one channel.
left='0.5*sin(2*PI*(180*t+75*t*t))'
right='0.5*sin(2*PI*(1100*t-175*t*t/3))'
sweep="${left}|${right}"
seconds=0.6

# The same signal as one channel: what a mono file of it holds, as
# written by the tests (sweepMono in audio_wav_test.go).
mono="(${left}+${right})/2"

# encode <file> <rate> <channels> <ffmpeg output options...>
encode() {
  local out="$1" rate="$2" channels="$3"
  shift 3
  rm -f "$out"
  ffmpeg -nostdin -hide_banner -loglevel error -y \
    -f lavfi -i "aevalsrc=${sweep}:s=${rate}:d=${seconds}" -ac "$channels" "$@" "$out"
  printf '  %-26s %7d bytes\n' "$out" "$(wc -c <"$out" | tr -d ' ')"
}

echo "fixtures:"
encode sweep-441-mono-64.mp3        44100 1 -c:a libmp3lame -b:a 64k
encode sweep-441-mono-64-noxing.mp3 44100 1 -c:a libmp3lame -b:a 64k -write_xing 0 -id3v2_version 3
encode sweep-441-stereo-64.m4a      44100 2 -c:a aac -b:a 64k
encode sweep-16-mono-32.m4a         16000 1 -c:a aac -b:a 32k
# HE-AACv2 is the one profile ffmpeg's own encoder cannot make.
encode sweep-441-stereo-he.m4a      44100 2 -c:a aac_at -profile:a 28 -b:a 32k
encode sweep-441-mono-48.adts       44100 1 -c:a aac -b:a 48k -f adts
# FLAC is the lossless fixture, so its file is the signal itself rather
# than ffmpeg's -3 dB mix of the two channels down to one.
rm -f sweep-441-mono.flac
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i "aevalsrc=${mono}:s=44100:d=${seconds}" -c:a flac sweep-441-mono.flac
printf '  %-26s %7d bytes\n' sweep-441-mono.flac "$(wc -c <sweep-441-mono.flac | tr -d ' ')"
encode sweep-441-stereo.ogg         44100 2 -c:a vorbis -strict -2 -q:a 5
encode sweep-48-stereo.opus         48000 2 -c:a libopus -b:a 48k
encode sweep-48-mono.webm           48000 1 -c:a libopus -b:a 32k -f webm -live 1
encode sweep-48-stereo.webm         48000 2 -c:a libopus -b:a 48k -f webm

# Forty seconds at the lowest bitrate, for the test that a long recording
# is not decoded past the length that is kept.
rm -f long-40s-mono.opus
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi \
  -i "aevalsrc=0.5*sin(2*PI*(180*t+11.25*t*t)):s=48000:d=40" -ac 1 -c:a libopus -b:a 16k long-40s-mono.opus
printf '  %-26s %7d bytes\n' long-40s-mono.opus "$(wc -c <long-40s-mono.opus | tr -d ' ')"

echo "fingerprints:"
python3 - <<'PY'
import json, math, os, struct, subprocess

def rms(values):
    return math.sqrt(sum(v * v for v in values) / len(values)) if values else 0.0

window = 0.05  # seconds
golden = {}
for name in sorted(os.listdir(".")):
    if not name.endswith((".mp3", ".m4a", ".adts", ".flac", ".ogg", ".opus", ".webm")) or name.startswith("long-"):
        continue
    stream = json.loads(subprocess.run(
        ["ffprobe", "-v", "error", "-select_streams", "a:0", "-show_entries",
         "stream=codec_name,profile,sample_rate,channels", "-of", "json", name],
        check=True, capture_output=True, text=True).stdout)["streams"][0]
    # What ffmpeg makes of the file as 48 kHz mono: its length and the
    # level of every window, which a decoder cannot get wrong by much.
    raw = subprocess.run(
        ["ffmpeg", "-v", "error", "-i", name, "-ac", "1", "-ar", "48000", "-f", "f32le", "-"],
        check=True, capture_output=True).stdout
    samples = [v[0] for v in struct.iter_unpack("<f", raw)]
    size = int(48000 * window)
    levels = [rms(samples[i:i + size]) for i in range(0, len(samples), size)]
    # ffmpeg mixes stereo down with both channels at -3 dB, where the
    # gateway averages them at -6 dB: the reference is scaled to match.
    gain = 2 ** (-(stream["channels"] - 1) / 2)
    golden[name] = {
        "codec": stream["codec_name"],
        "profile": stream.get("profile"),
        "rate": int(stream["sample_rate"]),
        "channels": int(stream["channels"]),
        "frames": len(samples),
        "levels": [round(v * gain, 6) for v in levels],
    }
    print(f"  {name:26s} {stream['codec_name']:5s} {stream.get('profile') or '-':8s} "
          f"{stream['sample_rate']} Hz {stream['channels']} ch  {len(samples)} frames")

with open("golden.json", "w") as f:
    json.dump(golden, f, indent=1, sort_keys=True)
    f.write("\n")
PY
printf '  %-26s %7d bytes\n' golden.json "$(wc -c <golden.json | tr -d ' ')"
