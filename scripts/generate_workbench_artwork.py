#!/usr/bin/env python3
"""Build a deterministic workbench artwork pack from a local DST installation.

The generated archive has the same layout consumed by the panel workbench:

    workbench/catalog.json
    workbench/README.txt
    workbench/images/<24 hex sha256 prefix>.webp

Input is a Don't Starve Together dedicated server or client data directory
(``--dst-root``) containing ``version.txt``, ``data/databundles/scripts.zip``,
``data/databundles/images.zip`` and optionally ``data/minimap``. Only official
game data is read; no game process is started and no save is touched.

Requires Python 3.10+ and Pillow (``pip install pillow``).
"""

from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import json
import os
import re
import struct
import sys
import tarfile
import zipfile
from dataclasses import dataclass, field
from pathlib import Path

try:
    from PIL import Image
except ImportError:
    print("error: Pillow is required (pip install pillow)", file=sys.stderr)
    raise SystemExit(2)

MAX_ARCHIVE_BYTES = 20 << 20
MAX_INSTALLED_BYTES = 32 << 20
MAX_IMAGE_BYTES = 256 << 10
MAX_ENTITIES = 10000

IMAGE_NAME_RE = re.compile(r"^images/[a-f0-9]{24}\.webp$")
PREFAB_RE = re.compile(r"^[A-Za-z0-9_][A-Za-z0-9_-]{0,79}$")
SCRAPBOOK_KEY_RE = re.compile(r"^    ([A-Za-z0-9_][A-Za-z0-9_-]*)\s*=\s*\{(.*)$")
ATLAS_XML_RE = re.compile(r"^(?:images/)?(inventoryimages\d*|scrapbook_icons\d*)\.xml$")
MINIMAP_XML_RE = re.compile(r"^minimap_data\d*\.xml$")
PREFAB_CALL_RE = re.compile(
    r"(?<![\w.])Prefab\s*\(\s*[\"']([A-Za-z0-9_][A-Za-z0-9_-]{0,79})[\"']\s*[,)]"
)


class PackError(Exception):
    pass


def unescape_po(value: str) -> str:
    mapping = {
        '"': '"',
        "'": "'",
        "\\": "\\",
        "n": "\n",
        "r": "\r",
        "t": "\t",
    }
    return re.sub(r"\\(.)", lambda m: mapping.get(m.group(1), m.group(1)), value)


def parse_po_names(text: str) -> dict[str, tuple[str, str]]:
    """Return STRINGS.NAMES keys mapped to (English, Chinese)."""
    names: dict[str, tuple[str, str]] = {}
    ctx = msgid = msgstr = ""
    field_name = ""

    def flush() -> None:
        nonlocal ctx, msgid, msgstr, field_name
        if ctx.startswith("STRINGS.NAMES."):
            key = ctx[len("STRINGS.NAMES.") :].strip().upper()
            if key:
                names[key] = (msgid, msgstr or msgid)
        ctx = msgid = msgstr = ""
        field_name = ""

    for raw in text.splitlines():
        line = raw.strip()
        if not line:
            flush()
            continue
        if line.startswith("#"):
            continue
        m = re.match(r'^(msgctxt|msgid|msgstr)\s+"(.*)"$', line)
        if m:
            key, value = m.group(1), unescape_po(m.group(2))
            if key == "msgctxt":
                flush()
                ctx = value
            elif key == "msgid":
                msgid = value
            else:
                msgstr = value
            field_name = key
        elif line.startswith('"') and line.endswith('"'):
            value = unescape_po(line[1:-1])
            if field_name == "msgid":
                msgid += value
            elif field_name == "msgstr":
                msgstr += value
            elif field_name == "msgctxt":
                ctx += value
    flush()
    return names


def parse_scrapbook(text: str) -> dict[str, dict[str, str]]:
    """Parse top-level entries from scripts/screens/redux/scrapbookdata.lua."""
    entries: dict[str, dict[str, str]] = {}
    current_id: str | None = None
    current_body: list[str] = []

    field_re = re.compile(r'\b(name|tex|type|subcat|prefab|speechname)="([^"]*)"')

    def finish() -> None:
        nonlocal current_id, current_body
        if current_id is None:
            return
        body = " ".join(current_body)
        fields = {}
        for key, value in field_re.findall(body):
            fields.setdefault(key, value)
        entries[current_id] = fields
        current_id = None
        current_body = []

    for line in text.splitlines():
        m = SCRAPBOOK_KEY_RE.match(line)
        if m:
            finish()
            current_id = m.group(1)
            current_body = [m.group(2)]
        elif current_id is not None:
            # The generated table is one entry per line, but tolerate wraps.
            if line.startswith("}"):
                finish()
            else:
                current_body.append(line)
    finish()
    return entries


def iter_scripts(zf: zipfile.ZipFile):
    for name in zf.namelist():
        if name.endswith(".lua"):
            yield name, zf.read(name).decode("utf-8", "replace")


def parse_prefab_literals(zf: zipfile.ZipFile) -> set[str]:
    prefabs: set[str] = set()
    for _, text in iter_scripts(zf):
        prefabs.update(PREFAB_CALL_RE.findall(text))
    return prefabs


@dataclass
class AtlasSource:
    atlas_id: str
    xml_name: str
    texture_name: str
    priority: int
    elements: dict[str, tuple[float, float, float, float]]
    zip_tex: str | None = None
    disk_tex: Path | None = None


@dataclass
class FrameChoice:
    key: str
    atlas_id: str
    priority: int


def parse_atlas_xml(text: str) -> tuple[str, dict[str, tuple[float, float, float, float]]]:
    texture_match = re.search(r'<Texture\s+filename="([^"]+)"', text)
    if not texture_match:
        raise PackError("atlas XML is missing Texture filename")
    elements: dict[str, tuple[float, float, float, float]] = {}
    for m in re.finditer(
        r'<Element\s+name="([^"]+)"\s+u1="([^"]+)"\s+u2="([^"]+)"\s+v1="([^"]+)"\s+v2="([^"]+)"',
        text,
    ):
        name = re.sub(r"\.(?:tex|png)$", "", m.group(1))
        elements[name] = (float(m.group(2)), float(m.group(3)), float(m.group(4)), float(m.group(5)))
    return texture_match.group(1), elements


def collect_atlases(root: Path, images_zip: zipfile.ZipFile | None) -> list[AtlasSource]:
    atlases: list[AtlasSource] = []
    seen_xml: set[str] = set()

    def add_atlas(
        atlas_id: str,
        xml_name: str,
        texture_name: str,
        xml_text: str,
        priority: int,
        zip_tex: str | None = None,
        disk_tex: Path | None = None,
    ) -> None:
        if atlas_id in seen_xml:
            return
        tex, elements = parse_atlas_xml(xml_text)
        if texture_name and tex:
            texture_name = tex
        if not elements:
            return
        seen_xml.add(atlas_id)
        atlases.append(
            AtlasSource(
                atlas_id=atlas_id,
                xml_name=xml_name,
                texture_name=texture_name,
                priority=priority,
                elements=elements,
                zip_tex=zip_tex,
                disk_tex=disk_tex,
            )
        )

    if images_zip is not None:
        names = set(images_zip.namelist())
        for xml_name in sorted(names):
            base = xml_name.split("/")[-1]
            if not ATLAS_XML_RE.match(xml_name):
                continue
            xml_text = images_zip.read(xml_name).decode("utf-8", "replace")
            tex_name, _ = parse_atlas_xml(xml_text)
            tex_member = "images/" + tex_name
            if tex_member in names:
                priority = 0 if base.startswith("scrapbook_icons") else 1
                add_atlas(
                    base,
                    xml_name,
                    tex_name,
                    xml_text,
                    priority,
                    zip_tex=tex_member,
                )
            else:
                disk_tex = root / "data" / "images" / tex_name
                if disk_tex.is_file():
                    add_atlas(
                        base,
                        xml_name,
                        tex_name,
                        xml_text,
                        0 if base.startswith("scrapbook_icons") else 1,
                        disk_tex=disk_tex,
                    )

    inline_images = root / "data" / "images"
    if inline_images.is_dir():
        for xml_path in sorted(inline_images.glob("*.xml")):
            base = xml_path.name
            if not ATLAS_XML_RE.match(base):
                continue
            xml_text = xml_path.read_text(encoding="utf-8", errors="replace")
            tex_name, _ = parse_atlas_xml(xml_text)
            disk_tex = inline_images / tex_name
            if disk_tex.is_file():
                add_atlas(
                    base,
                    str(xml_path),
                    tex_name,
                    xml_text,
                    0 if base.startswith("scrapbook_icons") else 1,
                    disk_tex=disk_tex,
                )

    minimap_dir = root / "data" / "minimap"
    if minimap_dir.is_dir():
        for xml_path in sorted(minimap_dir.glob("minimap_data*.xml")):
            if not MINIMAP_XML_RE.match(xml_path.name):
                continue
            xml_text = xml_path.read_text(encoding="utf-8", errors="replace")
            tex_name, _ = parse_atlas_xml(xml_text)
            disk_tex = minimap_dir / tex_name
            if disk_tex.is_file():
                add_atlas(xml_path.name, str(xml_path), tex_name, xml_text, 2, disk_tex=disk_tex)
    return atlases


def build_frame_map(atlases: list[AtlasSource]) -> dict[str, FrameChoice]:
    frames: dict[str, FrameChoice] = {}
    for atlas in sorted(atlases, key=lambda a: (a.priority, a.atlas_id)):
        for key in atlas.elements:
            if key not in frames:
                frames[key] = FrameChoice(key=key, atlas_id=atlas.atlas_id, priority=atlas.priority)
    return frames


def make_dds_header(width: int, height: int, fourcc: bytes, linear_size: int) -> bytes:
    return (
        b"DDS "
        + struct.pack("<I", 124)
        + struct.pack("<I", 0x00081007)
        + struct.pack("<II", height, width)
        + struct.pack("<I", linear_size)
        + struct.pack("<I", 0)
        + struct.pack("<I", 1)
        + b"\0" * 44
        + struct.pack("<I", 32)
        + struct.pack("<I", 4)
        + fourcc
        + struct.pack("<I", 0)
        + struct.pack("<I", 0) * 4
        + struct.pack("<I", 0x1000)
        + struct.pack("<I", 0) * 4
    )


def decode_ktex(data: bytes) -> Image.Image:
    if len(data) < 18 or data[:4] != b"KTEX":
        raise PackError("texture is not a KTEX file")
    header = struct.unpack_from("<I", data, 4)[0]
    compression = (header >> 4) & 0x1F
    mipmap_count = (header >> 13) & 0x1F
    if mipmap_count < 1:
        raise PackError("KTEX has no mipmap")
    metas = []
    for i in range(mipmap_count):
        if 8 + i * 10 + 10 > len(data):
            raise PackError("truncated KTEX mipmap metadata")
        metas.append(struct.unpack_from("<HHHI", data, 8 + i * 10))
    width, height, _, data_size = metas[0]
    if width < 1 or height < 1 or width > 4096 or height > 4096:
        raise PackError(f"unsupported texture size {width}x{height}")
    offset = 8 + mipmap_count * 10
    payload = data[offset : offset + data_size]
    if len(payload) < data_size:
        raise PackError("truncated KTEX pixel data")

    # Rows and atlas V coordinates are bottom-up; callers flip each crop.
    if compression in (0, 1, 2):
        fourcc = {0: b"DXT1", 1: b"DXT3", 2: b"DXT5"}[compression]
        dds = make_dds_header(width, height, fourcc, data_size) + payload
        image = Image.open(io.BytesIO(dds))
        image.load()
        return image.convert("RGBA")
    if compression == 4:
        return Image.frombytes("RGBA", (width, height), payload).copy()
    if compression == 5:
        return Image.frombytes("RGB", (width, height), payload).convert("RGBA")
    raise PackError(f"unsupported KTEX compression {compression}")


def crop_frame(image: Image.Image, uv: tuple[float, float, float, float]) -> Image.Image:
    width, height = image.size
    u1, u2, v1, v2 = uv
    x1 = round(u1 * width - 0.5)
    x2 = round(u2 * width + 0.5)
    y1 = round(v1 * height - 0.5)
    y2 = round(v2 * height + 0.5)
    x1 = max(0, min(width, x1))
    x2 = max(x1 + 1, min(width, x2))
    y1 = max(0, min(height, y1))
    y2 = max(y1 + 1, min(height, y2))
    return image.crop((x1, y1, x2, y2)).transpose(Image.Transpose.FLIP_TOP_BOTTOM)


def webp_bytes(image: Image.Image, quality: int) -> bytes:
    buf = io.BytesIO()
    image.save(buf, "WEBP", quality=quality, method=4)
    data = buf.getvalue()
    if data[:4] != b"RIFF" or data[8:12] != b"WEBP":
        raise PackError("failed to encode WebP")
    if len(data) > MAX_IMAGE_BYTES:
        raise PackError(f"WebP image too large: {len(data)}")
    return data


def map_category(entry: dict[str, str] | None, inferred: str = "other") -> str:
    if not entry:
        return inferred
    kind = entry.get("type", "")
    subcat = entry.get("subcat", "")
    if kind == "food":
        return "food"
    if kind == "creature":
        return "creature"
    if kind == "giant":
        return "boss"
    if kind == "POI":
        return "structure"
    if kind == "thing":
        if subcat in {"tree", "farmplant", "plant", "bush", "rock", "mound"}:
            return "nature"
        return "structure"
    if kind == "item":
        if subcat in {"weapon", "hat", "armor", "clothing", "tool", "costume"}:
            return "equipment"
        return "item"
    return "other"


def build_catalog(
    root: Path,
    scripts_zip: zipfile.ZipFile,
    images_zip: zipfile.ZipFile | None,
    atlases: list[AtlasSource],
) -> tuple[str, list[dict[str, object]], dict[str, bytes]]:
    version_path = root / "version.txt"
    if not version_path.is_file():
        raise PackError(f"missing version.txt under {root}")
    game_version = version_path.read_text(encoding="utf-8", errors="replace").strip()
    if not game_version:
        raise PackError("version.txt is empty")

    scrapbook = parse_scrapbook(
        scripts_zip.read("scripts/screens/redux/scrapbookdata.lua").decode("utf-8", "replace")
    )
    try:
        po_text = scripts_zip.read("scripts/languages/chinese_s.po").decode("utf-8", "replace")
    except KeyError:
        po_text = ""
    names = parse_po_names(po_text)
    prefab_literals = parse_prefab_literals(scripts_zip)

    frames = build_frame_map(atlases)
    atlas_by_id = {a.atlas_id: a for a in atlases}

    entity_ids: set[str] = set(scrapbook)
    entity_ids.update(prefab_literals)
    entity_ids.update(key.lower() for key in names if PREFAB_RE.match(key.lower()))
    entity_ids.update(frames)
    entity_ids = {
        eid
        for eid in entity_ids
        if PREFAB_RE.match(eid) and len(eid) <= 80 and not eid.endswith("_")
    }
    if not entity_ids:
        raise PackError("no entities found")
    if len(entity_ids) > MAX_ENTITIES:
        raise PackError(f"too many entities: {len(entity_ids)}")

    def lookup_name(entry: dict[str, str] | None, eid: str) -> tuple[str, str]:
        keys = []
        if entry:
            if entry.get("name"):
                keys.append(entry["name"].upper())
            if entry.get("speechname"):
                keys.append(entry["speechname"].upper())
        keys.append(eid.upper())
        for key in keys:
            if key in names:
                en, zh = names[key]
                return (zh or en or eid), (en or eid)
        return eid, eid

    # Choose one atlas frame per entity before decoding atlases.
    entity_frame: dict[str, tuple[str, str] | None] = {}
    for eid in sorted(entity_ids):
        entry = scrapbook.get(eid)
        target = None
        if entry and entry.get("tex"):
            tex_key = re.sub(r"\.(?:tex|png)$", "", entry["tex"])
            if tex_key in frames:
                target = frames[tex_key]
        if target is None and eid in frames:
            target = frames[eid]
        if target is not None:
            entity_frame[eid] = (target.atlas_id, target.key)
        else:
            entity_frame[eid] = None

    # Group entities by atlas so each texture is decoded once.
    by_atlas: dict[str, dict[str, list[str]]] = {}
    for eid, choice in entity_frame.items():
        if choice is None:
            continue
        atlas_id, frame_key = choice
        by_atlas.setdefault(atlas_id, {}).setdefault(frame_key, []).append(eid)

    image_by_entity: dict[str, str] = {}
    images: dict[str, bytes] = {}
    digest_to_name: dict[str, str] = {}
    frame_image_cache: dict[tuple[str, str], str] = {}

    def read_atlas_texture(atlas: AtlasSource) -> bytes:
        if atlas.zip_tex and images_zip is not None:
            return images_zip.read(atlas.zip_tex)
        if atlas.disk_tex is not None:
            return atlas.disk_tex.read_bytes()
        raise PackError(f"texture {atlas.texture_name} is unavailable")

    for atlas_id in sorted(by_atlas):
        atlas = atlas_by_id[atlas_id]
        texture = decode_ktex(read_atlas_texture(atlas))
        try:
            for frame_key, eids in sorted(by_atlas[atlas_id].items()):
                uv = atlas.elements.get(frame_key)
                if uv is None:
                    continue
                cache_key = (atlas_id, frame_key)
                image_name = frame_image_cache.get(cache_key)
                if image_name is None:
                    crop = crop_frame(texture, uv)
                    data = webp_bytes(crop, quality=88)
                    digest = hashlib.sha256(data).hexdigest()
                    image_name = digest_to_name.get(digest)
                    if image_name is None:
                        image_name = f"images/{digest[:24]}.webp"
                        if image_name in images:
                            raise PackError("24-hex image name collision")
                        images[image_name] = data
                        digest_to_name[digest] = image_name
                    frame_image_cache[cache_key] = image_name
                for eid in eids:
                    image_by_entity[eid] = image_name
        finally:
            texture.close()

    items: list[dict[str, object]] = []
    for eid in sorted(entity_ids):
        entry = scrapbook.get(eid)
        zh, en = lookup_name(entry, eid)
        choice = entity_frame.get(eid)
        inferred = "other"
        if choice is not None and atlas_by_id[choice[0]].priority == 1:
            inferred = "item"
        kind = map_category(entry, inferred)
        item: dict[str, object] = {"id": eid, "nameZhCN": zh, "nameEn": en, "type": kind}
        image_name = image_by_entity.get(eid)
        if image_name:
            item["image"] = image_name
        items.append(item)

    if len(images) > 10000:
        raise PackError(f"too many images: {len(images)}")
    return game_version, items, images


def build_readme(game_version: str, version: str, item_count: int, illustrated: int, image_count: int) -> str:
    return f"""DST Admin optional vanilla artwork pack {version}

Game build: {game_version}
Catalog entries: {item_count}; illustrated entities: {illustrated}; unique images: {image_count}.
Generated locally from official Don't Starve Together installation files.
Artwork and game data originate from Don't Starve Together by Klei Entertainment.
Game website: https://www.klei.com/games/dont-starve-together

This package is display artwork for the panel workbench. It is not the game
server, a mod, a save, or the complete set of game animations and skins.
WebP images keep their source dimensions and transparency. Some registered
entities have no matching image. World/mod catalogs still reflect the running
game.

图片与数据来自 Klei Entertainment 的《饥荒联机版》。
图片包仅用于面板展示，不包含游戏服务端、存档或完整动画和皮肤。
尚未覆盖全部实体与模组图片；游戏内可用实体以目标世界实际加载内容为准。
"""


def write_pack(
    output: Path,
    version: str,
    game_version: str,
    items: list[dict[str, object]],
    images: dict[str, bytes],
) -> dict[str, object]:
    illustrated = sum(1 for item in items if item.get("image"))
    catalog = {
        "gameVersion": game_version,
        "entities": len(items),
        "illustrated": illustrated,
        "items": items,
    }
    catalog_bytes = json.dumps(catalog, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")
    readme_bytes = build_readme(game_version, version, len(items), illustrated, len(images)).encode("utf-8")

    files: dict[str, bytes] = {"catalog.json": catalog_bytes, "README.txt": readme_bytes}
    files.update(images)
    installed_bytes = sum(len(value) for value in files.values())
    if installed_bytes > MAX_INSTALLED_BYTES:
        raise PackError(f"installed size exceeds limit: {installed_bytes}")

    output.parent.mkdir(parents=True, exist_ok=True)
    temp_output = output.with_name(output.name + ".tmp")
    with temp_output.open("wb") as raw_stream:
        with gzip.GzipFile(fileobj=raw_stream, filename="", mode="wb", mtime=0, compresslevel=9) as gz:
            with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as archive:
                for name, data in sorted(files.items()):
                    if name.startswith("images/") and not IMAGE_NAME_RE.match(name):
                        raise PackError(f"invalid image name: {name}")
                    info = tarfile.TarInfo("workbench/" + name)
                    info.size = len(data)
                    info.mode = 0o644
                    info.mtime = 0
                    archive.addfile(info, io.BytesIO(data))
    archive_bytes = temp_output.stat().st_size
    if archive_bytes > MAX_ARCHIVE_BYTES:
        temp_output.unlink(missing_ok=True)
        raise PackError(f"archive size exceeds limit: {archive_bytes}")
    os.replace(temp_output, output)

    digest = hashlib.sha256(output.read_bytes()).hexdigest()
    summary = {
        "version": version,
        "gameVersion": game_version,
        "entities": len(items),
        "illustrated": illustrated,
        "images": len(images),
        "installedBytes": installed_bytes,
        "archiveBytes": archive_bytes,
        "sha256": digest,
    }
    output.with_name(output.name + ".json").write_text(
        json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    output.with_name(output.name + ".sha256").write_text(
        f"{digest}  {output.name}\n", encoding="utf-8"
    )
    return summary


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dst-root", required=True, type=Path, help="DST installation data root")
    parser.add_argument("--output", required=True, type=Path, help="output .tar.gz path")
    parser.add_argument("--version", help="pack version (default: <game build>.1)")
    args = parser.parse_args(argv)

    root = args.dst_root.resolve()
    scripts_path = root / "data" / "databundles" / "scripts.zip"
    images_path = root / "data" / "databundles" / "images.zip"
    if not scripts_path.is_file():
        raise PackError(f"missing scripts archive: {scripts_path}")

    images_zip = zipfile.ZipFile(images_path) if images_path.is_file() else None
    try:
        with zipfile.ZipFile(scripts_path) as scripts_zip:
            atlases = collect_atlases(root, images_zip)
            if not atlases:
                raise PackError("no DST atlas XML/texture pairs found")
            game_version, items, images = build_catalog(root, scripts_zip, images_zip, atlases)
    finally:
        if images_zip is not None:
            images_zip.close()

    version = args.version or f"{game_version}.1"
    summary = write_pack(args.output.resolve(), version, game_version, items, images)
    print(json.dumps(summary, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except PackError as exc:
        print(f"error: {exc}", file=sys.stderr)
        raise SystemExit(1)
