#!/usr/bin/env python3
"""Package files from a matching Next build and build-preview HTTP origin."""
import argparse
import json
from pathlib import Path
import re
import shutil
import tempfile
import urllib.request


LANGUAGES = {"en": "en", "ru": "ru", "cn": "zh-CN"}
CHUNK = re.compile(rb'/_next/static/([A-Za-z0-9._/-]+)')


def files(build, preview, output):
    app = build / ".next/server/app"
    static = build / ".next/static"
    manifest = json.loads((build / ".next/prerender-manifest.json").read_text())
    pages = sorted(route for route in manifest["routes"] if route.split("/")[1] in LANGUAGES)
    if not {f"/{loc}{suffix}" for loc in LANGUAGES for suffix in ("", "/docs")}.issubset(pages):
        raise ValueError("missing localized home or documentation")
    shutil.copytree(build / "public", output / "public")
    shutil.copytree(static, output / "_next/static")
    shutil.copyfile(app / "_not-found.html", output / "404.html")
    shutil.copyfile(app / "sitemap.xml.body", output / "sitemap.xml")
    for route in pages:
        name = route[1:]
        if not re.fullmatch(r"[a-z]{2}(?:/[A-Za-z0-9_-]+)*", name):
            raise ValueError(f"unsupported route: {route}")
        dest = output / "pages" / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        for suffix in (".html", ".rsc"):
            shutil.copyfile(app / (name + suffix), dest.with_suffix(suffix))
        shutil.copytree(app / (name + ".segments"), dest.with_suffix(".segments"),
                        ignore=shutil.ignore_patterns("*.meta"))

    entry = output / "entry"
    entry.mkdir()
    for locale, lang in LANGUAGES.items():
        for suffix, typ in (("html", "text/html"), ("rsc", "text/x-component")):
            headers = {"Accept-Language": lang}
            url = preview + "/"
            if suffix == "rsc":
                headers["RSC"] = "1"
                url += "?_rsc=static-build"
            req = urllib.request.Request(url, headers=headers)
            with urllib.request.urlopen(req, timeout=15) as result:
                if result.headers.get_content_type() != typ:
                    raise ValueError(f"preview returned wrong {locale} {suffix} type")
                body = result.read()
            if suffix == "html" and f'<html lang="{lang}"'.encode() not in body:
                raise ValueError(f"preview returned wrong {locale} language")
            chunks = CHUNK.findall(body)
            if not chunks or any(not (static / chunk.decode()).is_file() for chunk in chunks):
                raise ValueError(f"{locale} {suffix} is not from this build")
            (entry / f"{locale}.{suffix}").write_bytes(body)
    print(f"Packaged {len(pages)} localized pages and three entry variants")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("build", type=Path, help="directory with public and built .next")
    parser.add_argument("preview", help="origin previewing the same build")
    parser.add_argument("output", type=Path, help="new directory, outside Git")
    args = parser.parse_args()
    if args.output.exists():
        parser.error("output already exists; choose a fresh directory")
    with tempfile.TemporaryDirectory(dir=args.output.parent) as tmp:
        result = Path(tmp) / "site"
        result.mkdir()
        files(args.build, args.preview.rstrip("/"), result)
        result.rename(args.output)


if __name__ == "__main__":
    main()
