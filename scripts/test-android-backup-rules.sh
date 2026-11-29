#!/usr/bin/env bash
set -euo pipefail

python3 - <<'PY'
import xml.etree.ElementTree as ET
from pathlib import Path

root = Path("build/android/app/src/main/res/xml")

def exclusions(path, section=None):
    document = ET.parse(root / path).getroot()
    parent = document if section is None else document.find(section)
    if parent is None:
        raise SystemExit(f"{path}: missing {section}")
    return {
        (node.attrib.get("domain"), node.attrib.get("path"))
        for node in parent.findall("exclude")
    }

required = {
    ("file", "TDrive/"),
    # Current Android builds use Wails StoragePath under the files domain. Keep
    # the old Go default config path excluded as a restore-time safeguard.
    ("root", ".config/TDrive/"),
    ("sharedpref", "wails_secure.xml"),
}

backup = exclusions("backup_rules.xml")
if not required.issubset(backup):
    raise SystemExit(f"backup_rules.xml missing private-data exclusions: {required - backup}")

for section in ("cloud-backup", "device-transfer"):
    actual = exclusions("data_extraction_rules.xml", section)
    if not required.issubset(actual):
        raise SystemExit(f"data_extraction_rules.xml/{section} missing exclusions: {required - actual}")

print("Android backup and device-transfer exclusions passed")
PY
