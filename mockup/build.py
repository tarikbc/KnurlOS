#!/usr/bin/env python3
"""Puts the mockup in one file: build/mockup/index.html. It needs only Python 3. Run: python3 mockup/build.py"""
import base64
import pathlib
import urllib.parse

HERE = pathlib.Path(__file__).resolve().parent
SRC = HERE / "src"
OUT = HERE.parent / "build" / "mockup"
SCRIPTS = ("icons", "ui", "data", "files", "hermes", "manage", "setup", "signin", "app")
FONTS = (("Regular", 400), ("Medium", 500), ("SemiBold", 600))
# The grain of the metal: two layers of noise.
GRAIN = (
    "<svg xmlns='http://www.w3.org/2000/svg' width='180' height='180'>"
    "<filter id='n'><feTurbulence type='fractalNoise' baseFrequency='.92' numOctaves='2' stitchTiles='stitch'/>"
    "<feColorMatrix values='0 0 0 0 .5 0 0 0 0 .5 0 0 0 0 .5 0 0 0 1.5 -.32'/></filter>"
    "<filter id='m'><feTurbulence type='fractalNoise' baseFrequency='.92' numOctaves='2' stitchTiles='stitch'/>"
    "<feColorMatrix type='saturate' values='0'/></filter>"
    "<rect width='180' height='180' filter='url(#m)' opacity='.55'/></svg>"
)


def data(path, kind):
    return f"data:{kind};base64,{base64.b64encode(path.read_bytes()).decode()}"


def main():
    css = "".join(
        f'@font-face{{font-family:"Barlow";font-weight:{weight};font-display:block;'
        f'src:url({data(SRC / "fonts" / f"barlow-{name}.woff2", "font/woff2")}) format("woff2")}}\n'
        for name, weight in FONTS
    )
    css += f':root{{--grain:url("data:image/svg+xml,{urllib.parse.quote(GRAIN)}")}}\n'
    css += (SRC / "ui.css").read_text() + (SRC / "screens.css").read_text()

    js = "\n".join((SRC / f"{name}.js").read_text() for name in SCRIPTS)
    for logo in (SRC / "hermes").glob("*.webp"):
        js = js.replace("{{" + logo.stem + "}}", data(logo, "image/webp"))

    icon = "data:image/svg+xml," + urllib.parse.quote((SRC / "icon.svg").read_text().strip())
    page = (SRC / "index.html").read_text()
    page = page.replace("{{icon}}", icon).replace("/*CSS*/", css).replace("/*JS*/", js)

    OUT.mkdir(parents=True, exist_ok=True)
    (OUT / "index.html").write_text(page)
    print(f"{OUT / 'index.html'}: {len(page.encode()) // 1024} KB")


if __name__ == "__main__":
    main()
