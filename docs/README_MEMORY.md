# Measured memory baseline

### Memory: measured container baseline

This is a **Linux container**, not a VPS measurement. On 2026-12-13 we built
Server, standalone Client and Full from source commit
`6f8c868c0a6eb151d1e20f84d3d71deb446cbd00` (`VERSION` 1246), using Go 1.26.4
on linux/amd64. These are source builds, not the published release binaries:
their embedded Server version is `go-dev`, and standalone Client reports `3`.
Published v1246 points to source `0269a245dd135c2debe2bb812ac1b2b80fa51b90`;
between that source and the measured commit, changes under the two Go modules
are tests only. A deployment may run different binaries or configuration.

Each component ran alone in a fresh Docker cgroup with one CPU, 1 GiB memory,
no swap and no network outside the container. After MCP initialization, idle
was sampled for five seconds, followed by 60 seconds of sequential, validated
real MCP calls. Server and Full executed a sandboxed JavaScript marker; Client
executed `printf benchmark_ok`. Load therefore differs across components and
does not model remote traffic or large results. The sampler reads `/proc` every
100 ms; peaks below are observed samples, not guaranteed true maxima. RSS can
double-count shared pages. MB below is decimal; 1 MiB = 1,048,576 bytes.

| Component | Startup process peak | Idle process peak | Loaded process peak | Loaded children peak | Loaded combined tree peak | Successful calls / errors |
|---|---:|---:|---:|---:|---:|---:|
| Server | 20,308,992 B (20.3 MB) | 23,629,824 B (23.6 MB) | 102,137,856 B (102.1 MB) | 0 B | 102,137,856 B (102.1 MB) | 2,469 / 0 |
| Client | 3,121,152 B (3.1 MB) | 12,992,512 B (13.0 MB) | 19,259,392 B (19.3 MB) | 3,391,488 B (3.4 MB) | 22,548,480 B (22.5 MB) | 250 / 0 |
| Full | 27,930,624 B (27.9 MB) | 31,993,856 B (32.0 MB) | 100,696,064 B (100.7 MB) | 0 B | 100,696,064 B (100.7 MB) | 2,527 / 0 |

Startup had 5/1/13 samples, idle 50/49/50, load 593/594/592 respectively;
especially the Client startup value is only one sample. Child and process
peaks can occur at different times: the tree peak is the maximum sum in the
same sample. No container reported an OOM event. Cgroup memory peak includes
the sampler and cache, and is not process RSS (Server/Client/Full respectively
98,054,144 / 22,016,000 / 86,200,320 bytes). Kernel RSS and cgroup accounting
use different accounting and sampling, so these numbers need not order alike.
Under this workload the blanket claims “Server under 30 MB” and “Full around
60 MB” do not describe the loaded peaks; they might describe other workloads.
This does not invalidate historical measurements on different VPSs.

Reproduce on Linux with Docker, Go, and a private empty output directory:
`bash scripts/run_memory_benchmark.sh /absolute/path/to/output 60`.
The runner builds with at most two Go compiler workers, then executes the
components sequentially in isolated containers. The default image is
`node:22-bookworm` (Python is only the benchmark driver, not the measured
Full); set `BENCH_IMAGE` to another image containing Python 3 and `/bin/sh`.
The results above used local image
`sha256:c94ae5a0388dcee5864a17df9141ee722ce4f1c89fa5cdef7ffc39a2caf326c6`.
The runner records image identity, compiler, source commit, binary hashes and
JSON results. It uses disposable local-only credentials and exits nonzero on
failed calls. Do not run this as a production load test.
