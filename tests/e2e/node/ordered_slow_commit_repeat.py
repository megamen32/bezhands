"""Run the frozen-coordinator acceptance 40 times, four isolated stands at once."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import subprocess
import sys


def run(binary, mesh, number):
    result = subprocess.run(
        ["sudo", "unshare", "-n", sys.executable, "-B", "tests/e2e/node/ordered_slow_commit.py",
         binary, mesh, "--freeze", "40"],
        text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
    )
    return number, result.returncode, result.stdout


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary")
    parser.add_argument("mesh")
    args = parser.parse_args()
    for batch in range(10):
        with ThreadPoolExecutor(max_workers=4) as pool:
            results = sorted(pool.map(lambda n: run(args.binary, args.mesh, n), range(batch * 4 + 1, batch * 4 + 5)))
        for number, status, output in results:
            print(f"--- freeze run {number}: exit {status} ---", flush=True)
            print(output, flush=True)
        failures = [number for number, status, _ in results if status]
        if failures:
            raise SystemExit(f"freeze runs failed: {failures}")
    print("all 40 freeze runs passed in 10 batches of four", flush=True)


if __name__ == "__main__":
    main()
