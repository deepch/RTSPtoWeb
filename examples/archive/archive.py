"""Archive complete local HLS segments in independently playable fMP4 slices."""
import argparse
import concurrent.futures
import datetime as dt
import fcntl
import http.client
import os
from pathlib import Path
import re
import tempfile
import threading
import time


def timestamp(text):
    value = dt.datetime.fromisoformat(text.replace("Z", "+00:00"))
    if value.tzinfo is None:
        raise ValueError("include the time zone")
    return round(value.timestamp() * 1000)


def segments(text):
    start = duration = None
    for line in text.splitlines():
        if line.startswith("#EXT-X-PROGRAM-DATE-TIME:"):
            start = timestamp(line.split(":", 1)[1])
        elif line.startswith("#EXTINF:"):
            duration = round(float(line[8:].split(",")[0]) * 1000)
        elif re.fullmatch(r"seg/[0-9]+\.m4s", line) and start and duration:
            yield start, duration, line
            start = duration = None


def files(directory):
    for path in sorted(directory.glob("clip-*.mp4")):
        m = re.fullmatch(r"clip-(\d+)-(\d+)\.mp4", path.name)
        if m and not path.is_symlink() and path.is_file():
            yield int(m[1]), int(m[2]), path


def fetch(port, base, name):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=45)
    try:
        conn.request("GET", base + name)
        response = conn.getresponse()
        if response.status != 200:
            raise OSError(f"{base}{name}: HTTP {response.status}")
        data = response.read((32 << 20) + 1)
        if not data or len(data) > 32 << 20:
            raise OSError("empty or oversized media")
        return data
    finally:
        conn.close()


def record(args, camera, stop):
    directory = args.root / camera
    directory.mkdir(parents=True, exist_ok=True)
    stream, channel = camera.split("/")
    base = f"/stream/{stream}/channel/{channel}/hls/live/"

    def get(name):
        return fetch(args.port, base, name)

    with (directory / ".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        start = time.time_ns() // 1000000
        cutoff = start + args.seconds * 1000 if args.seconds else None
        last = start - 1
        while not stop.is_set():
            manifest = get("index.m3u8").decode()
            batch = list(segments(manifest))
            if not batch:
                raise ValueError("expected a classic RTSPtoWeb fMP4 playlist")
            init = None
            for stamp, length, uri in batch:
                if stamp <= last:
                    continue
                if cutoff and stamp >= cutoff:
                    return
                init = init or get("init.mp4")
                data = get(uri)
                dest = directory / f"clip-{stamp}-{length}.mp4"
                with tempfile.NamedTemporaryFile(dir=directory) as tmp:
                    tmp.write(init)
                    tmp.write(data)
                    tmp.flush()
                    os.link(tmp.name, dest)
                last = stamp
                if args.keep:
                    for old, duration, path in files(directory):
                        if old + duration <= stamp + length - args.keep * 1000 and old < stamp:
                            path.unlink()
                if cutoff and stamp + length >= cutoff:
                    return
            if "#EXT-X-ENDLIST" in manifest:
                return
            stop.wait(0.5)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("cameras", nargs="+", help="stream/channel")
    parser.add_argument("--port", type=int, default=8083)
    parser.add_argument("--seconds", type=int, default=0, help="stop after this window")
    parser.add_argument("--keep", type=int, default=0, help="rolling retention in seconds")
    parser.add_argument("--list", action="store_true", help="print matching file paths only")
    parser.add_argument("--after", type=timestamp, default=0)
    parser.add_argument("--before", type=timestamp, default=float("inf"))
    args = parser.parse_args()
    if min(args.seconds, args.keep) < 0 or not 1 <= args.port <= 65535:
        parser.error("check duration, retention and port")
    if len(set(args.cameras)) != len(args.cameras) or len(args.cameras) > 16:
        parser.error("select up to 16 distinct cameras")
    for camera in args.cameras:
        if not re.fullmatch(r"[a-zA-Z0-9_-]+/[a-zA-Z0-9_-]+", camera):
            parser.error("expected stream/channel")
    if args.list:
        for camera in args.cameras:
            for start, duration, path in files(args.root / camera):
                if start < args.before and start + duration > args.after:
                    print(path)
        return
    if args.after or args.before != float("inf"):
        parser.error("time filters require --list")
    os.umask(0o077)
    stop = threading.Event()
    with concurrent.futures.ThreadPoolExecutor(len(args.cameras)) as pool:
        jobs = [pool.submit(record, args, camera, stop) for camera in args.cameras]
        try:
            for job in concurrent.futures.as_completed(jobs):
                job.result()
        finally:
            stop.set()


if __name__ == "__main__":
    main()
