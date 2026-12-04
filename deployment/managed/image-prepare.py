"""Prepare one bounded still with the private Linux release codecs."""

import io
import json
import math
import os
import resource
import stat
import struct
import sys
import tempfile
import zlib
from contextlib import ExitStack, contextmanager
from importlib import import_module
from pathlib import Path

from PIL import Image, ImageCms, ImageOps, features
from pillow_heif import register_heif_opener


MEDIA = {"JPEG": "image/jpeg", "PNG": "image/png", "WEBP": "image/webp", "GIF": "image/gif", "HEIF": "image/heif"}
MAX_PIXELS = 64_000_000


class DataRefusal(Exception):
    """Only an input refusal permits the caller to downgrade this attachment."""


@contextmanager
def decoding_input():
    try:
        yield
    except OSError as error:
        if error.errno is not None:
            raise
        # Pillow reports damaged encoded data with an OSError without an OS errno.
        raise DataRefusal(str(error)) from error
    except (ValueError, EOFError, SyntaxError, struct.error, Image.DecompressionBombError) as error:
        raise DataRefusal(str(error)) from error


def has_movie_box(stream, length):
    # libheif enumerates image items. A separate movie track can have a single cover item.
    offset = 0
    while offset + 8 <= length:
        stream.seek(offset)
        size = int.from_bytes(stream.read(4), "big")
        if stream.read(4) == b"moov":
            return True
        if size == 0:
            return False
        header = 8
        if size == 1:
            size = int.from_bytes(stream.read(8), "big")
            header = 16
        if not header <= size <= length - offset:
            return True
        offset += size
    return offset != length


def check_container(source, image, length):
    fmt = image.format
    with source.open("rb") as stream:
        if fmt == "PNG":
            # Pillow can display a truncated PNG and ignores the cICP chunk.
            stream.seek(8)
            while stream.tell() + 12 <= length:
                size, kind = struct.unpack(">I4s", stream.read(8))
                if size > length - stream.tell() - 4:
                    break
                data = stream.read(size)
                if zlib.crc32(data, zlib.crc32(kind)) != int.from_bytes(stream.read(4), "big"):
                    break
                if kind == b"cICP" and len(data) == 4:
                    image.info["cicp"] = tuple(data)
                if kind == b"IEND" and size == 0 and stream.tell() == length:
                    return
            valid = False
        elif fmt == "JPEG":
            stream.seek(-2, 2)
            valid = stream.read() == b"\xff\xd9"
        elif fmt == "GIF":
            stream.seek(-1, 2)
            valid = stream.read() == b";"
        elif fmt == "WEBP":
            stream.seek(4)
            valid = int.from_bytes(stream.read(4), "little") == length - 8
        else:
            valid = not has_movie_box(stream, length)
        if not valid:
            raise DataRefusal("incomplete or unsupported container")


def srgb(image):
    info = image.info
    profile = None
    if "icc_profile" in info and "cicp" not in info:
        try:
            profile = ImageCms.getOpenProfile(io.BytesIO(info["icc_profile"]))
        except ImageCms.PyCMSError as error:
            raise DataRefusal("invalid embedded colour profile") from error
    elif "nclx_profile" in info or "cicp" in info:
        if "cicp" in info:
            primaries, transfer, matrix, full_range = info["cicp"]
            if (matrix, full_range) != (0, 1):
                raise DataRefusal("unsupported PNG colour coding")
            color = primaries, transfer
        else:
            nclx = info["nclx_profile"]
            color = nclx["color_primaries"], nclx["transfer_characteristics"]
        # libheif handles YCbCr -> RGB. Primaries and transfer still describe those RGB values.
        if color in ((12, 13), (1, 1)):
            path = Path(__file__).with_name("DisplayP3-v4.icc" if color[0] == 12 else "Rec709-v4.icc")
            profile = ImageCms.getOpenProfile(str(path))
        elif color not in ((1, 13), (2, 2)):
            raise DataRefusal("unsupported colour space")
    elif "srgb" not in info:
        if abs(info.get("gamma", 0.45455) - 0.45455) > 0.001:
            raise DataRefusal("unsupported PNG transfer function")
        standard = (0.3127, 0.3290, 0.64, 0.33, 0.30, 0.60, 0.15, 0.06)
        if any(abs(a - b) > 0.001 for a, b in zip(info.get("chromaticity", standard), standard, strict=True)):
            raise DataRefusal("unsupported PNG primaries")

    alpha = None
    if image.has_transparency_data:
        alpha = image.convert("RGBA").getchannel("A")
        if alpha.getextrema()[0] == 255:
            alpha = None
    if image.mode.startswith("I;16"):
        # A direct Pillow conversion clips grayscale samples above 255.
        image = image.convert("I").point(lambda sample: sample / 257).convert("L")
    if profile:
        mode = profile.profile.xcolor_space.strip()
        if mode == "GRAY":
            image = image.convert("L")
        elif mode == "RGB":
            image = image.convert("RGB")
        elif not (mode == "CMYK" and image.mode == "CMYK"):
            raise DataRefusal("unsupported ICC colour space")
        image = ImageCms.profileToProfile(image, profile, ImageCms.createProfile("sRGB"), outputMode="RGB")
    else:
        image = image.convert("RGB")
    if alpha is not None:
        image.putalpha(alpha)
    image.info.clear()  # sRGB pixels, no source EXIF, stale profile or transparency key
    return image


def prepare(args):
    inspect = len(args) == 2 and args[0] in ("--inspect", "--metadata")
    metadata_only = inspect and args[0] == "--metadata"
    if not inspect and len(args) != 4:
        sys.exit("expected SOURCE DEST JPEG_ROOM PNG_ROOM or {--inspect|--metadata} SOURCE")
    if not inspect:
        destination = Path(args[1])
        jpeg_room, png_room = int(args[2]), int(args[3])
        if jpeg_room < 0 or png_room < 0:
            sys.exit("image byte rooms must be nonnegative")
        if jpeg_room == png_room == 0:
            raise DataRefusal("no output format offered")
    source = Path(args[1] if inspect else args[0])
    metadata = source.stat()
    if not stat.S_ISREG(metadata.st_mode) or not 0 < metadata.st_size <= 50 << 20:
        raise DataRefusal("input outside file limits")
    Image.MAX_IMAGE_PIXELS = None if metadata_only else MAX_PIXELS
    # Pillow normally skips unavailable plugins and may report an unidentified image instead.
    for plugin in ("GifImagePlugin", "JpegImagePlugin", "PngImagePlugin", "WebPImagePlugin"):
        import_module("PIL." + plugin)
    if not all(features.check(codec) for codec in ("jpg", "zlib", "webp", "littlecms2")):
        raise RuntimeError("a packaged image codec is unavailable")
    register_heif_opener(decode_threads=1, thumbnails=False, depth_images=False, aux_images=False)
    with ExitStack() as files:
        with decoding_input():
            image = files.enter_context(Image.open(source, formats=list(MEDIA)))
            if not metadata_only and image.width * image.height > MAX_PIXELS:
                raise DataRefusal("image outside pixel limit")
            check_container(source, image, metadata.st_size)
            if inspect:
                # Bound validation work across all exposed frames, including composited animation canvases.
                width, height = image.size
                # PNG eXIf precedes IDAT. Read opened header metadata without triggering PNG.getexif()'s pixel load.
                orientation = Image.Image.getexif(image).get(274, 1)
                count = getattr(image, "n_frames", 1)
                if orientation not in range(1, 9) or count < 1:
                    raise DataRefusal("invalid image metadata")
                media = MEDIA[image.format]
                if image.format == "HEIF":
                    media = image.custom_mimetype
                    orientation = 1  # libheif has already applied the container's spatial transforms
                info = {"mediaType": media, "width": width, "height": height, "frames": count, "orientation": orientation}
                if metadata_only:
                    return info
                if count > 1024 or width * height * count > MAX_PIXELS:
                    raise DataRefusal("image outside inspection limits")
                remaining = MAX_PIXELS
                for frame in range(count):
                    image.seek(frame)
                    if image.width * image.height > remaining:
                        raise DataRefusal("frame outside pixel limit")
                    image.load()
                    remaining -= image.width * image.height
                    if remaining < 0:
                        raise DataRefusal("decoded frame outside pixel limit")
                return info
            if getattr(image, "is_animated", False):
                raise DataRefusal("not a still")
            image.load()
            if image.width * image.height > MAX_PIXELS:
                raise DataRefusal("decoded image outside limits")
            ImageOps.exif_transpose(image, in_place=True)
        upright = srgb(image)

    original_edge = max(upright.size)
    for fmt, budget in (("JPEG", jpeg_room), ("PNG", png_room)):
        if budget == 0 or (fmt == "JPEG" and upright.mode == "RGBA"):
            continue
        edge = min(original_edge, 65500) if fmt == "JPEG" else original_edge
        while True:
            size = tuple(max(1, round(n * edge / original_edge)) for n in upright.size)
            candidate = upright if size == upright.size else upright.resize(size, Image.Resampling.LANCZOS)
            with tempfile.NamedTemporaryFile(dir=destination.parent, delete=False) as output:
                pending = Path(output.name)
            try:
                candidate.save(pending, format=fmt, quality=85)
                length = pending.stat().st_size
                if length <= budget:
                    pending.replace(destination)
                    return {"mediaType": MEDIA[fmt]}
            finally:
                pending.unlink(missing_ok=True)
            if edge == 1:
                break
            edge = max(1, int(edge * min(0.8, 0.95 * math.sqrt(budget / length))))
    raise DataRefusal("cannot fit offered byte rooms")


if __name__ == "__main__":
    try:
        # Also bound allocations inside native codecs before dimensions are visible to Pillow.
        soft, hard = resource.getrlimit(resource.RLIMIT_AS)
        ceiling = min(limit for limit in (2 << 30, soft, hard) if limit != resource.RLIM_INFINITY)
        resource.setrlimit(resource.RLIMIT_AS, (ceiling, hard))
        print(json.dumps(prepare(sys.argv[1:]), separators=(",", ":")))
    except DataRefusal as error:
        print(f"cannot prepare this still image: {error}", file=sys.stderr)
        sys.exit(os.EX_DATAERR)
