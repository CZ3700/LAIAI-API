"""Preregistered synthetic request vectors and bounded, deterministic media."""
import base64
from dataclasses import dataclass
from email import policy
from email.parser import BytesParser
from functools import lru_cache
from hashlib import sha256
import io
import json
import re
import struct
import subprocess
import wave
import zlib

CASES = (
    "image.ok", "edit.ok", "image.partial", "image.empty", "image.invalid", "image.business",
    "image.rejected", "image.unauthorized", "image.unsupported",
    "speech.ok", "transcribe.ok", "speech.empty", "speech.invalid", "speech.business",
    "speech.rejected", "speech.unauthorized", "speech.unsupported",
    "transcribe.business",
    "video.ok", "video.seek", "video.upload", "video.remix", "video.failed", "video.cancelled",
    "video.invalid", "video.rejected", "video.unauthorized", "video.unsupported",
    "video.unkeyed", "video.idempotent", "video.lost",
)
PATHS = {"image": "/v1/images/generations", "edit": "/v1/images/edits", "speech": "/v1/audio/speech",
         "transcribe": "/v1/audio/transcriptions", "video": "/v1/videos"}
JSON = "application/json"
TEXT = "合成转写样本 · 01"
UPSTREAM = "synthetic-media-origin"
LIMIT = 2 << 20
INTERVAL = "bytes=100-199"
POSTS = {"submit", "repeat", "conflict", "remix"}
POLL = {"poll", "poll_running", "poll_remix"}
READS = {"file", "denied_file", "range", "head"}
BAD = {"unauthorized", "unsupported", "rejected"}


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def sha(data):
    return sha256(data).hexdigest()


def encode(value):
    return json.dumps(value, sort_keys=True, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode()


def unique(items):
    result = dict(items)
    require(len(result) == len(items), "duplicate JSON field")
    return result


def parse(raw):
    return json.loads(raw, object_pairs_hook=unique)


def port(url):
    match = re.fullmatch(r"http://127\.0\.0\.1:([1-9][0-9]{3,4})", url)
    require(match and 1024 <= int(match[1]) <= 65535, "expected a private loopback endpoint")
    return int(match[1])


@lru_cache(None)
def png(value, width=1024, height=1024, mask=False):
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data))
    header = struct.pack(">2I5B", width, height, 8, 4 if mask else 0, 0, 0, 0)
    row = bytes([value, 0] if mask else [value]) * width
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) +
            chunk(b"IDAT", zlib.compress((b"\0" + row) * height)) + chunk(b"IEND", b""))


def decode_png(data):
    """Validate the precise grayscale PNG subset emitted by these two fixtures."""
    require(data.startswith(b"\x89PNG\r\n\x1a\n"), "bad PNG signature")
    offset = 8
    chunks = []
    for expected in (b"IHDR", b"IDAT", b"IEND"):
        require(offset + 12 <= len(data), "short PNG header")
        size, tag = struct.unpack_from(">I4s", data, offset)
        end = offset + size + 8
        require(end + 4 <= len(data) and tag == expected, "bad PNG chunk")
        require(zlib.crc32(data[offset+4:end]) == struct.unpack_from(">I", data, end)[0], "bad PNG CRC")
        chunks.append(data[offset+8:end])
        offset = end + 4
    require(offset == len(data) and not chunks[2] and
            chunks[0] == struct.pack(">2I5B", 1024, 1024, 8, 0, 0, 0, 0), "unexpected PNG shape")
    decoder = zlib.decompressobj()
    pixels = decoder.decompress(chunks[1], 1025 * 1024 + 1)
    require(decoder.eof and not decoder.unused_data and len(pixels) == 1025 * 1024 and
            pixels == (b"\0" + pixels[1:2] * 1024) * 1024, "invalid synthetic raster")
    return pixels[1]


def image_hashes(items):
    out = []
    for item in items:
        try:
            data = base64.b64decode(item["b64_json"], validate=True)
            decode_png(data)
            out.append(sha(data))
        except (KeyError, TypeError, ValueError, zlib.error):
            out.append("invalid")
    return out


def silence():
    out = io.BytesIO()
    with wave.open(out, "wb") as stream:
        stream.setparams((1, 2, 24000, 0, "NONE", "not compressed"))
        stream.writeframes(b"\0" * 48000)
    return out.getvalue()


WAVE = silence()
IMAGES = (png(19), png(210))


def make_clip(ffmpeg):
    """Single-threaded, four-second silent MP4. No file or URL inputs."""
    def run(args, data=b""):
        cmd = [ffmpeg, "-nostdin", "-v", "error", "-xerror", "-threads", "1", *args, "pipe:1"]
        return subprocess.run(cmd, input=data, check=True, stdout=subprocess.PIPE, timeout=20,
                              env={"PATH": "/usr/bin:/bin", "LANG": "C"}).stdout

    clip = run(["-f", "lavfi", "-i", "color=black:s=1280x720:r=1:d=4", "-an", "-threads", "1",
                "-c:v", "mpeg4", "-g", "1", "-flags", "+bitexact", "-fflags", "+bitexact",
                "-movflags", "empty_moov+frag_keyframe", "-f", "mp4"])
    frames = run(["-protocol_whitelist", "pipe", "-i", "pipe:0", "-map", "0:v:0",
                  "-threads", "1", "-f", "framemd5"], clip).decode()
    require(200 < len(clip) < LIMIT and "#dimensions 0: 1280x720" in frames and
            "#tb 0: 1/1" in frames and len([x for x in frames.splitlines() if not x.startswith("#")]) == 4,
            "MP4 failed the independent decode control")
    return clip


def media_manifest(clip):
    with wave.open(io.BytesIO(WAVE), "rb") as wave_in:
        require(wave_in.getparams()[:4] == (1, 2, 24000, 24000) and
                wave_in.readframes(24000) == b"\0" * 48000, "invalid silent WAV")
    require(list(map(decode_png, IMAGES)) == [19, 210], "invalid PNG fixtures")
    return {"images": list(map(sha, IMAGES)), "wave": sha(WAVE), "clip": sha(clip),
            "range": sha(clip[100:200]), "size": len(clip)}


def form(fields, files):
    boundary = "G2MediaWireControl"
    parts = []
    for key, value in fields.items():
        parts.append((f'Content-Disposition: form-data; name="{key}"\r\n\r\n{value}').encode())
    for field, name, mime, data in files:
        prefix = f'Content-Disposition: form-data; name="{field}"; filename="{name}"\r\nContent-Type: {mime}\r\n\r\n'
        parts.append(prefix.encode() + data)
    sep = b"--" + boundary.encode()
    return "multipart/form-data; boundary=" + boundary, b"".join(
        sep + b"\r\n" + p + b"\r\n" for p in parts) + sep + b"--\r\n"


def parse_form(mime, body):
    parsed = BytesParser(policy=policy.default).parsebytes(b"Content-Type: " + mime.encode() + b"\r\n\r\n" + body)
    require(parsed.is_multipart() and not parsed.defects, "bad multipart framing")
    fields, files = {}, []
    for part in parsed.iter_parts():
        key = part.get_param("name", header="content-disposition")
        filename = part.get_filename()
        payload = part.get_payload(decode=True)
        require(not part.defects and key and part.get_content_disposition() == "form-data", "bad form field")
        if filename is None:
            require(key not in fields, "duplicated form field")
            fields[key] = payload.decode()
        else:
            files.append((key, filename, part.get_content_type(), sha(payload)))
    return {"fields": fields, "files": files}


@dataclass(frozen=True)
class Request:
    method: str
    path: str
    mime: str = ""
    body: bytes = b""
    key: str = ""
    interval: str = ""


@lru_cache(None)
def request(case, step):
    family, fault = case.split(".")
    path = PATHS[family]
    if step not in POSTS:
        return Request("HEAD" if step == "head" else "GET",
                       path + "/{id}" + ("/content" if step in READS else ""),
                       interval=INTERVAL if step == "range" else "")
    text = f"静默样本 {case}" + (" changed" if step == "conflict" else "")
    key = ""
    files = []
    if family in ("image", "edit"):
        args = dict(model="gpt-image-1", prompt=text, size="1024x1024", n=2, quality="high")
        if family == "edit":
            files = [("image[]", f"{i}.png", "image/png", png(i + 1)) for i in range(2)]
            files.append(("mask", "mask.png", "image/png", png(0, mask=True)))
    elif family == "speech":
        args = dict(model="tts-1", input=text, voice="alloy", response_format="wav")
    elif family == "transcribe":
        args = dict(model="whisper-1", language="zh", response_format="json", prompt=text)
        files = [("file", "silent.wav", "audio/wav", WAVE)]
    else:
        args = dict(model="sora-2", prompt=text, size="1280x720", seconds="4")
        if fault in ("idempotent", "lost"):
            key = "g2-" + fault
        if fault == "upload":
            files = [("input_reference", "frame.png", "image/png", png(35, 1280, 720))]
        if step == "remix":
            path += "/{id}/remix"
            args = dict(model="sora-2", prompt="remix synthetic frame")
    if fault == "unsupported":
        args["model"] = "fixture-unavailable"
    mime, body = form(args, files) if files else (JSON, encode(args))
    return Request("POST", path, mime, body, key)


def validate_body(req, mime, body):
    if not req.body:
        return ["unexpected_body"] if body else []
    try:
        if mime.split(";")[0].strip().lower() != req.mime.split(";")[0]:
            return ["mime"]
        if req.mime == JSON:
            expected, actual = parse(req.body), parse(body)
            require(isinstance(actual, dict), "expected an object")
            files = []
        else:
            a, b = parse_form(req.mime, req.body), parse_form(mime, body)
            expected, actual = a["fields"], b["fields"]
            files = []
            if [x[:2] + x[3:] for x in a["files"]] != [x[:2] + x[3:] for x in b["files"]]:
                files.append("files")
            before, after = ([x[2] for x in form["files"]] for form in (a, b))
            if before != after:
                fallback = len(after) == 1 and after == ["application/octet-stream"]
                files.append("generic_file_mime" if fallback else "file_mime")
        if "seconds" in expected and actual.get("seconds") == 4:
            actual["seconds"] = "4"
        return files + sorted(k for k, v in expected.items() if actual.get(k) != v)
    except (ValueError, TypeError):
        return ["malformed"]
