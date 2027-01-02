"""The Node keeps its admin entry point but no longer hosts a separate desktop."""
from contextlib import ExitStack
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from urllib.error import HTTPError
from urllib.request import build_opener, HTTPRedirectHandler, Request

from topology_fixture import Hub, secret


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def main(binary):
    with TemporaryDirectory(prefix="desktop-cutover-") as tmp, ExitStack() as stack:
        hub = Hub(stack, Path(tmp), "desktop-cutover", binary)
        hub.env["ADMIN_PASSWORD"] = secret()
        hub.start()
        opener = build_opener(NoRedirect())

        def expect(method, path, status, location=None, authenticated=False):
            headers = {"Authorization": f"Bearer {hub.owner}"} if authenticated else {}
            request = Request(hub.origin + path, method=method, headers=headers)
            try:
                response = opener.open(request, timeout=5)
            except HTTPError as exc:
                response = exc
            with response:
                assert response.status == status, f"{method} {path}: expected {status}, got {response.status}"
                assert response.headers.get("Location") == location, path

        expect("GET", "/", 307, "/admin/")
        expect("GET", "/admin/login", 200)
        expect("GET", "/cloudos/", 404)
        expect("GET", "/cloudos", 404)
        expect("GET", "/api/v1/cloud-os/computers", 404, authenticated=True)
        expect("POST", "/api/v1/cloud-os/browser/tabs", 404, authenticated=True)
        print("Node redirects to admin, serves the login page, and returns 404 for the old desktop and API.")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
