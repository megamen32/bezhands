#!/usr/bin/env python3
"""Exercise a real standalone site container and report its cgroup v2 memory."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import http.client
from pathlib import Path
import statistics
import subprocess
import threading
import time


MIB = 1024 * 1024
LIMIT_MIB = 512
ROUTES = tuple(
    (path, mime, marker)
    for locale, language in (("ru", "ru"), ("en", "en"), ("cn", "zh-CN"))
    for path, mime, marker in (
        (f"/{locale}", "text/html", f'<html lang="{language}"'.encode()),
        (f"/{locale}/docs/FAQ", "text/html", f'<html lang="{language}"'.encode()),
        (f"/og/{locale}.png", "image/png", b"\x89PNG\r\n\x1a\n"),
    )
)


def positive_int(value):
    number = int(value)
    if number <= 0:
        raise argparse.ArgumentTypeError("must be positive")
    return number


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=30).strip()


@contextmanager
def site(image, container_port):
    container = docker(
        "create", "--memory", f"{LIMIT_MIB}m", "--memory-swap", f"{LIMIT_MIB}m",
        "--cpus", "1", "--env", f"PORT={container_port}",
        "--publish", f"127.0.0.1::{container_port}", image,
    )
    try:
        docker("start", container)
        address = docker("port", container, f"{container_port}/tcp")
        host, port = address.rsplit(":", 1)
        if host != "127.0.0.1":
            raise RuntimeError("expected a loopback-only container port")
        pid = docker("inspect", "--format", "{{.State.Pid}}", container)
        if int(pid) <= 0:
            raise RuntimeError("standalone process exited on launch")
        mount = Path("/sys/fs/cgroup")
        cgroup = next(
            line.removeprefix("0::") for line in Path(f"/proc/{pid}/cgroup").read_text().splitlines()
            if line.startswith("0::/")
        )
        memory = mount / cgroup.lstrip("/")
        if int((memory / "memory.max").read_text()) != LIMIT_MIB * MIB:
            raise RuntimeError("container does not have the 512 MiB memory limit")
        yield int(port), memory
    finally:
        docker("rm", "--force", container)


def request(port, route):
    path, mime, marker = route
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    try:
        conn.request("GET", path)
        response = conn.getresponse()
        if response.status != 200 or response.headers.get_content_type() != mime:
            raise RuntimeError(f"{path}: HTTP {response.status}, {response.headers.get_content_type()}")
        if marker not in response.read(64 * 1024):
            raise RuntimeError(f"{path}: expected body marker not found")
        while response.read(64 * 1024):
            pass
    finally:
        conn.close()


def wait_for_start(port, seconds):
    deadline = time.monotonic() + seconds
    while True:
        try:
            request(port, ROUTES[0])
            return
        except (OSError, http.client.HTTPException, RuntimeError) as error:
            if time.monotonic() >= deadline:
                raise RuntimeError(f"standalone startup: {error}") from error
            time.sleep(1)


def load(port, stop, offset, interval):
    counts = [0] * len(ROUTES)
    index = offset
    while not stop.is_set():
        request(port, ROUTES[index])
        counts[index] += 1
        index = (index + 1) % len(ROUTES)
        stop.wait(interval)
    return counts


def fields(path):
    return dict((key, int(value)) for key, value in map(str.split, path.read_text().splitlines()))


def sample(memory):
    stats = fields(memory / "memory.stat")
    return int((memory / "memory.current").read_text()), stats["anon"], stats["file"]


def measure(port, memory, args):
    wait_for_start(port, args.startup_seconds)
    idle = sample(memory)
    stop = threading.Event()
    with ThreadPoolExecutor(max_workers=args.workers) as pool:
        workers = [
            pool.submit(load, port, stop, index % len(ROUTES), args.interval_ms / 1000)
            for index in range(args.workers)
        ]
        samples = []
        start = time.monotonic()
        try:
            for second in range(1, args.seconds + 1):
                stop.wait(max(0, start + second - time.monotonic()))
                for worker in workers:
                    if worker.done():
                        worker.result()  # Propagate real HTTP failures immediately.
                point = sample(memory)
                samples.append(point)
                if second % 15 == 0:
                    total, anon, file = (value / MIB for value in point)
                    print(f"t={second}s: total={total:.1f} anon={anon:.1f} file={file:.1f} MiB")
        finally:
            stop.set()
        counts = [sum(route) for route in zip(*(worker.result() for worker in workers))]
    for (path, _, _), count in zip(ROUTES, counts):
        print(f"{path}: {count} successful requests")
    if min(counts) < args.min_requests_per_route:
        raise RuntimeError("insufficient load; increase workers or duration")
    peak = int((memory / "memory.peak").read_text()) / MIB
    events = fields(memory / "memory.events")
    if events["oom"] or events["oom_kill"]:
        raise RuntimeError(f"cgroup OOM during the run, peak {peak:.1f} MiB")
    return idle, samples, peak


def median(window):
    return tuple(statistics.median(metric) / MIB for metric in zip(*window))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image", help="already built standalone image, using its default entrypoint")
    parser.add_argument("--port", type=positive_int, default=30255)
    parser.add_argument("--seconds", type=positive_int, default=180)
    parser.add_argument("--startup-seconds", type=positive_int, default=180)
    parser.add_argument("--workers", type=positive_int, default=6)
    parser.add_argument("--interval-ms", type=positive_int, default=250)
    parser.add_argument("--min-requests-per-route", type=positive_int, default=100)
    parser.add_argument("--max-peak-mib", type=positive_int, default=384)
    parser.add_argument("--max-growth-mib", type=positive_int, default=24)
    parser.add_argument("--observe", action="store_true", help="baseline: report rather than gate on the thresholds")
    args = parser.parse_args()
    if args.seconds < 90 or not args.max_growth_mib < args.max_peak_mib < LIMIT_MIB:
        parser.error("require at least 90 seconds and growth < peak < 512 MiB")
    with site(args.image, args.port) as (port, memory):
        idle, samples, peak = measure(port, memory, args)
    early = median(samples[30:60])
    late = median(samples[-30:])
    for name, point in (("idle", median([idle])), ("early loaded", early), ("late loaded", late)):
        print(f"{name}: total={point[0]:.1f} anon={point[1]:.1f} file={point[2]:.1f} MiB")
    growth = late[0] - early[0]
    print(f"cgroup peak={peak:.1f} MiB; late minus early median={growth:+.1f} MiB")
    if not args.observe and (peak > args.max_peak_mib or growth > args.max_growth_mib):
        parser.exit(1, "website memory budget exceeded\n")


if __name__ == "__main__":
    main()
