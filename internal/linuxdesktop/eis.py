"""Drive libei with the EIS fd granted to this portal session (fd 3).

fd 0 is a private SOCK_SEQPACKET socket to the Go parent. No desktop bus,
input device, network listener or additional permission is opened here.
"""
import ctypes as C
import select
import socket
import sys


P, U32, U64, I = C.c_void_p, C.c_uint32, C.c_uint64, C.c_int
DOUBLE, BOOL, STR = C.c_double, C.c_bool, C.c_char_p
ABSOLUTE, KEYBOARD, SCROLL, BUTTON = 2, 4, 16, 32
CAPS = (ABSOLUTE, KEYBOARD, SCROLL, BUTTON)
DISCONNECT, SEAT_ADDED = 2, 3
DEVICE_REMOVED, DEVICE_PAUSED, DEVICE_RESUMED = 6, 7, 8


def load_libei():
    lib = C.CDLL("libei.so.1")
    # The same declarations are checked before requesting the one-shot EIS fd.
    signatures = {
        "new_sender": (P, P), "unref": (P, P),
        "configure_name": (None, P, STR), "setup_backend_fd": (I, P, I),
        "get_fd": (I, P), "dispatch": (None, P), "get_event": (P, P),
        "event_get_type": (I, P), "event_get_seat": (P, P),
        "event_get_device": (P, P), "event_unref": (P, P),
        "seat_has_capability": (BOOL, P, I), "seat_bind_capabilities": (None, P),
        "device_ref": (P, P), "device_unref": (P, P),
        "device_get_seat": (P, P), "device_has_capability": (BOOL, P, I),
        "device_get_region": (P, P, C.c_size_t), "region_get_mapping_id": (STR, P),
        "region_get_x": (U32, P), "region_get_y": (U32, P),
        "region_get_width": (U32, P), "region_get_height": (U32, P),
        "device_start_emulating": (None, P, U32), "device_stop_emulating": (None, P),
        "device_keyboard_key": (None, P, U32, BOOL),
        "device_button_button": (None, P, U32, BOOL),
        "device_scroll_delta": (None, P, DOUBLE, DOUBLE),
        "device_pointer_motion_absolute": (None, P, DOUBLE, DOUBLE),
        "device_frame": (None, P, U64), "now": (U64, P),
    }
    for name, (result, *args) in signatures.items():
        function = getattr(lib, "ei_" + name)
        function.restype, function.argtypes = result, args
    return lib


def matched_region(lib, device, mapping):
    index = 0
    while True:
        region = lib.ei_device_get_region(device, index)
        if not region:
            return None
        index += 1
        if lib.ei_region_get_mapping_id(region) == mapping:
            width = lib.ei_region_get_width(region)
            height = lib.ei_region_get_height(region)
            if width and height:
                return (lib.ei_region_get_x(region), lib.ei_region_get_y(region),
                        width, height)


def select_devices(lib, active, mapping):
    for pointer in active:
        if not lib.ei_device_has_capability(pointer, ABSOLUTE):
            continue
        region = matched_region(lib, pointer, mapping)
        if not region:
            continue
        seat = lib.ei_device_get_seat(pointer)
        same_seat = [d for d in active if lib.ei_device_get_seat(d) == seat
                     and (not lib.ei_device_has_capability(d, ABSOLUTE)
                          or matched_region(lib, d, mapping))]
        devices = {ABSOLUTE: pointer}
        # Prefer the mapped pointer's buttons and wheels where available.
        for cap in (KEYBOARD, BUTTON, SCROLL):
            for device in [pointer] + same_seat:
                if lib.ei_device_has_capability(device, cap):
                    devices[cap] = device
                    break
        if KEYBOARD in devices and BUTTON in devices:
            return devices, region
    return None, None


def send_input(lib, ctx, devices, region, pressed, packet):
    kind, a, b = packet.split()
    if kind == b"M":
        device = devices[ABSOLUTE]
        x, y, width, height = region
        lib.ei_device_pointer_motion_absolute(device, x + float(a) * (width - 1),
                                              y + float(b) * (height - 1))
    elif kind in (b"K", b"B"):
        key = kind == b"K"
        device = devices[KEYBOARD if key else BUTTON]
        code, down = int(a), bool(int(b))
        emit = lib.ei_device_keyboard_key if key else lib.ei_device_button_button
        emit(device, code, down)
        if down:
            pressed[(kind, code)] = device
        else:
            pressed.pop((kind, code), None)
    elif kind == b"S":
        device = devices.get(SCROLL)
        if not device:
            return  # An absolute pointer need not advertise scroll axes.
        lib.ei_device_scroll_delta(device, float(a), float(b))
    else:
        raise ValueError("invalid input command")
    lib.ei_device_frame(device, lib.ei_now(ctx))


def run(lib, ctx, channel, mapping):
    lib.ei_configure_name(ctx, b"Linzhuo")
    if lib.ei_setup_backend_fd(ctx, 3) < 0:
        raise RuntimeError("cannot attach the authorized EIS connection")
    fd = lib.ei_get_fd(ctx)
    active = {}
    pressed = {}
    devices = region = None
    try:
        while True:
            lib.ei_dispatch(ctx)
            while True:
                event = lib.ei_get_event(ctx)
                if not event:
                    break
                try:
                    kind = lib.ei_event_get_type(event)
                    if kind == DISCONNECT:
                        devices = None
                        raise RuntimeError("desktop input authorization ended")
                    if kind == SEAT_ADDED:
                        seat = lib.ei_event_get_seat(event)
                        caps = [I(c) for c in CAPS if lib.ei_seat_has_capability(seat, c)]
                        if caps:
                            lib.ei_seat_bind_capabilities(seat, *caps, P())
                    if kind in (DEVICE_RESUMED, DEVICE_PAUSED, DEVICE_REMOVED):
                        device = lib.ei_event_get_device(event)
                        if kind == DEVICE_RESUMED and device not in active:
                            active[device] = lib.ei_device_ref(device)
                        elif kind != DEVICE_RESUMED and device in active:
                            # Do not send a release or click to a replacement device.
                            if devices and device in devices.values():
                                devices = None
                                raise RuntimeError("desktop input device was suspended")
                            lib.ei_device_unref(active.pop(device))
                finally:
                    lib.ei_event_unref(event)
            if not devices:
                devices, region = select_devices(lib, active, mapping)
                if devices:
                    for device in set(devices.values()):
                        lib.ei_device_start_emulating(device, 0)
                    channel.sendall(b"READY")
            readable, _, _ = select.select([fd, channel], [], [])
            if fd in readable:
                # Process revocation/pause before any simultaneous user event.
                continue
            packet = channel.recv(128)
            if not packet:
                return
            send_input(lib, ctx, devices, region, pressed, packet)
            channel.sendall(b"OK")
    finally:
        if devices:
            for (kind, code), device in pressed.items():
                emit = lib.ei_device_keyboard_key if kind == b"K" else lib.ei_device_button_button
                emit(device, code, False)
                lib.ei_device_frame(device, lib.ei_now(ctx))
        for device in active:
            if devices and device in devices.values():
                lib.ei_device_stop_emulating(device)
            lib.ei_device_unref(device)


if __name__ == "__main__":
    library = load_libei()
    if sys.argv[1] != "--probe":
        with socket.socket(fileno=0) as channel:
            context = library.ei_new_sender(None)
            try:
                if not context:
                    raise RuntimeError("cannot initialize libei")
                run(library, context, channel, sys.argv[2].encode())
            except (OSError, ValueError, RuntimeError) as err:
                try:
                    channel.sendall(str(err).encode()[:256])
                except OSError:
                    pass
                sys.exit(1)
            finally:
                if context:
                    library.ei_unref(context)
