import sys
from pathlib import Path
import re

sys.path.insert(0, str(Path(__file__).resolve().parent))
from topology_fixture import execute


def test_execute_accepts_structured_stdout_and_checks_durable_file(tmp_path):
    class Worker:
        target = "shell:worker"
        path = tmp_path

    class Entry:
        def api(self, _path, body, *_args, **_kwargs):
            marker = re.search(r"printf ([a-f0-9]+)", body["args"]["cmd"]).group(1)
            (tmp_path / marker).write_text(marker)
            return {"status": "completed", "response": {
                "structuredContent": {"result": {"returncode": 0, "stdout": marker}}}}

    assert execute(Entry(), Entry(), Worker()) == "shell:worker"
