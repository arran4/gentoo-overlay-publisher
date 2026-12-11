#!/usr/bin/env python3
"""Render and validate the documentation for the Pages Actions artifact."""

import argparse
from html import escape
from pathlib import Path
import re
from urllib.parse import urlsplit, urlunsplit

from markdown_it import MarkdownIt


def read_pages(source):
    markdown = MarkdownIt("commonmark", {"html": False}).enable("table")
    pages = {}
    for path in sorted(source.glob("*.md")):
        tokens = markdown.parse(path.read_text(encoding="utf-8"))
        if len(tokens) < 3 or tokens[0].type != "heading_open" or tokens[0].tag != "h1":
            raise ValueError(f"{path} must start with a level-one heading")
        title = tokens[1].content
        ids, links = set(), []
        for i, token in enumerate(tokens):
            if token.type == "heading_open":
                slug = re.sub(r"[^a-z0-9 _-]", "", tokens[i + 1].content.lower()).replace(" ", "-")
                anchor, suffix = slug, 2
                while anchor in ids:
                    anchor = f"{slug}-{suffix}"
                    suffix += 1
                token.attrSet("id", anchor)
                ids.add(anchor)
            for inline in token.children or []:
                if inline.type != "link_open":
                    continue
                url = urlsplit(inline.attrGet("href"))
                if url.scheme or url.netloc:
                    continue
                if url.path.endswith(".md"):
                    url = url._replace(path=url.path[:-3] + ".html")
                    inline.attrSet("href", urlunsplit(url))
                links.append(url)
        pages[path.stem + ".html"] = (title, markdown.renderer.render(tokens, markdown.options, {}), ids, links)

    if "index.html" not in pages:
        raise ValueError("docs/index.md is required")
    return {"index.html": pages.pop("index.html"), **pages}


def build(source, output):
    pages = read_pages(source)
    for filename, (_, _, _, links) in pages.items():
        for link in links:
            destination = link.path or filename
            if destination not in pages or link.fragment and link.fragment not in pages[destination][2]:
                raise ValueError(f"{filename} has a broken link to {urlunsplit(link)}")

    output.mkdir(parents=True, exist_ok=True)
    (output / "style.css").write_bytes((source / "style.css").read_bytes())
    for filename, (title, content, _, _) in pages.items():
        navigation = []
        for name, (label, _, _, _) in pages.items():
            current = ' aria-current="page"' if name == filename else ""
            label = "Home" if name == "index.html" else label
            navigation.append(f'<a href="{escape(name)}"{current}>{escape(label)}</a>')
        window_title = title if filename == "index.html" else f"{title} | Gentoo Overlay Publisher"
        html = f"""<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="color-scheme" content="light dark">
  <title>{escape(window_title)}</title>
  <link rel="stylesheet" href="style.css">
</head>
<body>
  <nav aria-label="Documentation">{" ".join(navigation)}</nav>
  <main>{content}</main>
  <footer><a href="https://github.com/arran4/gentoo-overlay-publisher">Source repository</a></footer>
</body>
</html>
"""
        (output / filename).write_text(html, encoding="utf-8")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    parser.add_argument("output", type=Path)
    options = parser.parse_args()
    build(options.source, options.output)
