#!/usr/bin/env python3
"""Stamp the Wails build config and Windows resources with a release version.

Usage: scripts/stamp-windows-version.py <version>

The Go binary version is injected with -ldflags; this script keeps the Wails
resource metadata (info.json / manifest / config.yml) in step with it. Windows
fixed file versions and manifest assembly versions must be left as four numeric
components, so prerelease tags use their numeric part with a zero build field.
"""
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def numeric_version(raw: str) -> str:
    match = re.match(r"^v?(\d+)\.(\d+)\.(\d+)(?:[-+].*)?$", raw.strip())
    if not match:
        raise SystemExit(f"invalid semantic version: {raw!r}")
    return ".".join(match.groups()) + ".0"


def main() -> None:
    if len(sys.argv) != 2:
        raise SystemExit("usage: stamp-windows-version.py <version>")
    raw = sys.argv[1].strip().lstrip("v")
    quad = numeric_version(raw)

    info_path = ROOT / "build/windows/info.json"
    info = json.loads(info_path.read_text(encoding="utf-8"))
    info["fixed"]["file_version"] = quad
    info["fixed"]["product_version"] = quad
    for lang in info.get("info", {}).values():
        lang["FileVersion"] = raw
        lang["ProductVersion"] = raw
    info_path.write_text(json.dumps(info, ensure_ascii=False, indent="\t") + "\n", encoding="utf-8")

    manifest_path = ROOT / "build/windows/wails.exe.manifest"
    manifest = manifest_path.read_text(encoding="utf-8")
    manifest = re.sub(
        r'(<assemblyIdentity type="win32" name="com\.zwei\.testbench" version=")[^"]+(")',
        rf"\g<1>{quad}\g<2>",
        manifest,
        count=1,
    )
    manifest_path.write_text(manifest, encoding="utf-8")

    config_path = ROOT / "build/config.yml"
    config = config_path.read_text(encoding="utf-8")
    config = re.sub(r'^(\s*version:\s*")[^"]+(")', rf"\g<1>{raw}\g<2>", config, count=1, flags=re.MULTILINE)
    config_path.write_text(config, encoding="utf-8")
    print(f"stamped Windows resources with {raw} (fixed {quad})")


if __name__ == "__main__":
    main()
