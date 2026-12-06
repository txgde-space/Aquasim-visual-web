#!/usr/bin/env python3
"""Emit a stationary Danjiangkou GPS fix on a Linux pseudoterminal at 1 Hz."""
from datetime import datetime, timezone
import os
from pathlib import Path
import pty
import termios
import time
import tty


def sentence(body):
    checksum = 0
    for byte in body.encode("ascii"):
        checksum ^= byte
    return f"${body}*{checksum:02X}\r\n".encode("ascii")


def main():
    master, slave = pty.openpty()
    tty.setraw(slave)
    settings = termios.tcgetattr(slave)
    settings[4] = settings[5] = termios.B9600
    termios.tcsetattr(slave, termios.TCSANOW, settings)
    os.set_blocking(master, False)
    port = os.ttyname(slave)
    if directory := os.environ.get("RUNTIME_DIRECTORY"):
        alias = Path(directory) / "port"
        alias.with_name("port.next").symlink_to(port)
        alias.with_name("port.next").replace(alias)
    print(f"Virtual GPS on {port}: 32.744391 N, 111.583063 E (9600 8N1)", flush=True)
    deadline = time.monotonic()
    while True:
        now = datetime.now(timezone.utc)
        utc = now.strftime("%H%M%S.00")
        # NMEA uses degrees and decimal minutes. Altitude and satellite data are unknown.
        pos = "3244.66346,N,11134.98378,E"
        data = sentence(f"GPRMC,{utc},A,{pos},0.0,,{now:%d%m%y},,,A")
        data += sentence(f"GPGGA,{utc},{pos},1,,,,M,,M,,")
        # A reader connecting later should immediately see a current fix.
        termios.tcflush(slave, termios.TCIFLUSH)
        try:
            os.write(master, data)
        except BlockingIOError:
            pass
        deadline += 1
        if deadline < time.monotonic():
            deadline = time.monotonic() + 1
        time.sleep(max(0, deadline - time.monotonic()))


if __name__ == "__main__":
    main()
