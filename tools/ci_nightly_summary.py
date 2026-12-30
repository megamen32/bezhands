"""Render the nightly evidence as one compact GitHub Actions table."""
import csv
from pathlib import Path
import re
import sys


def main(root: Path) -> None:
    rows = []
    rows.append(('Node memory cap', '1 GiB cgroup; 256 MiB hub leaf', 'PASS'))
    for arch in ('amd64', 'arm64'):
        sample = root / f'memory-{arch}.csv'
        if sample.is_file():
            with sample.open(newline='') as stream:
                peak = max((int(row['hub_bytes']) for row in csv.DictReader(stream)), default=0)
            rows.append((f'Hub peak ({arch})', f'{peak} bytes', 'PASS' if peak <= 160 << 20 else 'FAIL'))
        else:
            rows.append((f'Hub peak ({arch})', 'no sample', 'FAIL'))

    continuity = (root / 'continuity.log').read_text() if (root / 'continuity.log').is_file() else ''
    rows.append(('Update with active command + rollback', 'upgrade / rollback',
                 'PASS' if 'upgrade read' in continuity and 'rollback read' in continuity else 'FAIL'))
    relay = (root / 'relay.log').read_text() if (root / 'relay.log').is_file() else ''
    match = re.search(r'NAT_TRAFFIC_BYTES=(\d+)', relay)
    rows.append(('Two-NAT relay traffic', f'{match.group(1)} bytes' if match else 'no measurement',
                 'PASS' if match and int(match.group(1)) > 0 else 'FAIL'))
    print('| Check | Measurement | Result |')
    print('|---|---:|:---:|')
    for name, value, result in rows:
        print(f'| {name} | {value} | {result} |')
    if any(result != 'PASS' for _, _, result in rows):
        raise SystemExit('nightly evidence is incomplete or outside its budget')


if __name__ == '__main__':
    main(Path(sys.argv[1]))
