#!/usr/bin/env python3
"""Check the public website contract without importing the server."""
import argparse
import re
import urllib.error
import urllib.request


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def check(base):
    opener = urllib.request.build_opener(NoRedirect)

    def request(path, status=200, method="GET", **headers):
        query = urllib.request.Request(base + path, headers=headers, method=method)
        try:
            response = opener.open(query, timeout=30)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            assert response.status == status, (path, response.status, status)
            return response.headers, response.read()

    home_headers, home = request("/")
    assert home_headers.get("X-Powered-By", "").lower() != "next.js", "origin is still Next.js"
    assert re.search(rb'<html lang="en"', home)
    chunk = re.search(rb'/_next/static/[^" ]+\.js', home)[0].decode()
    request(chunk)
    for locale, language in (("en", "en"), ("ru", "ru"), ("cn", "zh-CN")):
        marker = f'<html lang="{language}"'.encode()
        assert marker in request("/", **{"Accept-Language": language})[1]
        assert marker in request(f"/{locale}")[1]
        assert marker in request(f"/{locale}/docs")[1]
    assert b'<html lang="ru"' in request("/", Cookie="bezhands_locale=ru", **{"Accept-Language": "en"})[1]
    assert request("/en/docs?_rsc=probe", RSC="1")[0].get_content_type() == "text/x-component"
    assert request("/api")[1].strip() == b'{"message":"Hello, world!"}'
    assert b"<urlset" in request("/sitemap.xml")[1]
    for path in ("/install.sh", "/install_win.ps1", "/codex-mcp-mac.sh"):
        assert len(request(path)[1]) > 100, path
    for path, target, status in (("/og-image.png", "/og/ru.png", 307), ("/cn/", "/cn", 308)):
        assert request(path, status)[0]["Location"].endswith(target)
    request("/not-a-page", 404)
    request("/download/macos/unknown", 404)
    print("Website HTTP contract passed: locales, docs, chunks, RSC, API, sitemap, scripts and redirects")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("site")
    check(parser.parse_args().site.rstrip("/"))
