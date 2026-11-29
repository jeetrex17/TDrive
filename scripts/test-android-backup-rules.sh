#!/usr/bin/env bash
set -euo pipefail

python3 - <<'PY'
import xml.etree.ElementTree as ET
from pathlib import Path

ANDROID = "{http://schemas.android.com/apk/res/android}"
root = Path("build/android/app/src/main/res/xml")

def exclusions(path, section=None):
    document = ET.parse(root / path).getroot()
    parent = document if section is None else document.find(section)
    if parent is None:
        raise SystemExit(f"{path}: missing {section}")
    return {
        (node.attrib.get(ANDROID + "domain"), node.attrib.get(ANDROID + "path"))
        for node in parent.findall("exclude")
    }

required = {
    ("file", "TDrive/"),
    # MainActivity sets HOME to the app data root. Go's UserConfigDir then
    # stores Telegram sessions and API credentials under .config/TDrive.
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
