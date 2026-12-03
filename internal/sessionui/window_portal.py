"""One user-selected Wayland window through the desktop's existing portal."""

import os
import sys
import threading
from pathlib import Path
from uuid import uuid4

try:
    from gi.repository import Gio, GLib
except ImportError:
    sys.exit(3)

def watch_client():
    sys.stdin.buffer.read(1)
    os._exit(2)  # The client's lifetime pipe closed, including on abrupt client exit.


threading.Thread(target=watch_client, daemon=True).start()
bus = Gio.bus_get_sync(Gio.BusType.SESSION)
service = "org.freedesktop.portal.Desktop"
desktop = "/org/freedesktop/portal/desktop"
screenshot = "org.freedesktop.portal.Screenshot"
screencast = "org.freedesktop.portal.ScreenCast"


def call(interface, method, arguments, path=desktop):
    return bus.call_sync(service, path, interface, method, arguments, None, Gio.DBusCallFlags.NONE, 5000)


def supports(interface, key):
    try:
        caps = call("org.freedesktop.DBus.Properties", "Get", GLib.Variant("(ss)", (interface, key)))
        return bool(caps.unpack()[0] & 2)  # Window, never a screen or an area.
    except GLib.Error:
        return False


def request(interface, method, signature, args, options):
    token = "skid" + uuid4().hex
    owner = bus.get_unique_name().lstrip(":").replace(".", "_")
    path = f"{desktop}/request/{owner}/{token}"
    loop, result = GLib.MainLoop(), []

    def receive(_bus, _sender, _path, _iface, _signal, value):
        result.extend(value.unpack())
        loop.quit()

    listener = bus.signal_subscribe(service, "org.freedesktop.portal.Request", "Response", path,
                                    None, Gio.DBusSignalFlags.NONE, receive)
    try:
        options["handle_token"] = GLib.Variant("s", token)
        returned = call(interface, method, GLib.Variant(signature, (*args, options))).unpack()[0]
        if returned != path:
            raise ValueError("portal returned an unrelated request")
        if not result:
            loop.run()
    finally:
        bus.signal_unsubscribe(listener)
    if result[0]:
        sys.exit(2 if result[0] == 1 else 1)
    return result[1]


def stream_png(output):
    import gi

    gi.require_version("Gst", "1.0")
    from gi.repository import Gst

    Gst.init(None)
    pipeline = Gst.parse_launch("pipewiresrc name=source num-buffers=1 ! videoconvert ! pngenc ! filesink name=output")
    session = request(screencast, "CreateSession", "(a{sv})", (), {
        "session_handle_token": GLib.Variant("s", "window" + uuid4().hex),
    })["session_handle"]
    fd = None
    try:
        request(screencast, "SelectSources", "(oa{sv})", (session,), {
            "types": GLib.Variant("u", 2), "multiple": GLib.Variant("b", False),
        })
        streams = request(screencast, "Start", "(osa{sv})", (session, ""), {})["streams"]
        if len(streams) != 1 or streams[0][1].get("source_type", 2) != 2:
            raise ValueError("the selected source was not one window")
        reply, fds = bus.call_with_unix_fd_list_sync(
            service, desktop, screencast, "OpenPipeWireRemote", GLib.Variant("(oa{sv})", (session, {})),
            None, Gio.DBusCallFlags.NONE, 5000, None, None)
        fd = fds.get(reply.unpack()[0])
        source = pipeline.get_by_name("source")
        source.set_property("fd", fd)
        source.set_property("path", str(streams[0][0]))
        pipeline.get_by_name("output").set_property("location", str(output))
        pipeline.set_state(Gst.State.PLAYING)
        message = pipeline.get_bus().timed_pop_filtered(12 * Gst.SECOND, Gst.MessageType.ERROR | Gst.MessageType.EOS)
        if message is None or message.type != Gst.MessageType.EOS:
            raise ValueError("window did not supply a frame")
    finally:
        pipeline.set_state(Gst.State.NULL)
        if fd is not None:
            os.close(fd)
        try:
            call("org.freedesktop.portal.Session", "Close", None, session)
        except GLib.Error:
            pass  # The portal already destroys a canceled session. Disconnect releases it too.


def run(output):
    import gi

    gi.require_version("GdkPixbuf", "2.0")
    from gi.repository import GdkPixbuf

    streamed = False
    if supports(screenshot, "AvailableTargets"):
        result = request(screenshot, "Screenshot", "(sa{sv})", ("",), {"target": GLib.Variant("u", 2)})
        source = Gio.File.new_for_uri(result["uri"]).get_path()
        if source is None:
            raise ValueError("portal did not return a local image")
        source = Path(source)
    elif supports(screencast, "AvailableSourceTypes"):
        source = output.with_name("frame.png")
        stream_png(source)
        streamed = True
    else:
        sys.exit(3)
    if not source.is_file() or not 0 < source.stat().st_size <= 32 << 20:
        raise ValueError("invalid window frame")
    # The screenshot portal owns its URI. Decode and copy into the private draft.
    with source.open("rb") as file:
        if file.read(8) != b"\x89PNG\r\n\x1a\n":
            raise ValueError("expected PNG")
    _, width, height = GdkPixbuf.Pixbuf.get_file_info(str(source))
    if width <= 0 or height <= 0 or width * height > 64_000_000:
        raise ValueError("invalid window dimensions")
    if streamed:
        frame = GdkPixbuf.Pixbuf.new_from_file(str(source))
        if frame.get_has_alpha():
            # Mutter can return a monitor-sized transparent canvas around a small window.
            pixels, stride = frame.get_pixels(), frame.get_rowstride()
            left, top, right, bottom = width, height, 0, 0
            for y in range(height):
                start = y * stride
                alpha = pixels[start + 3:start + 4 * width:4]
                end = len(alpha.rstrip(b"\0"))
                if end:
                    left = min(left, width - len(alpha.lstrip(b"\0")))
                    right, top, bottom = max(right, end), min(top, y), y + 1
            if right <= left:
                raise ValueError("window has no visible pixels")
            width, height = right - left, bottom - top
            frame = frame.new_subpixbuf(left, top, width, height)
    scale = min(1, 2560 / width, 1600 / height)
    w, h = max(1, round(width * scale)), max(1, round(height * scale))
    if not streamed:
        frame = GdkPixbuf.Pixbuf.new_from_file_at_scale(str(source), w, h, True)
    elif scale < 1:
        frame = frame.scale_simple(w, h, GdkPixbuf.InterpType.BILINEAR)
    frame.savev(str(output), "png", [], [])
    # Both public portal replies identify the picked window only by URI/stream.
    print("{}")


try:
    run(Path(sys.argv[1]))
except (ImportError, AttributeError):
    sys.exit(3)
except (GLib.Error, OSError, ValueError, KeyError):
    sys.exit(1)
