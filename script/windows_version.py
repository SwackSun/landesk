"""Map a LANDesk release tag to the three fields compared by MSI and CPZ Store."""
from pathlib import Path
import re


VERSION = Path(__file__).resolve().parents[1] / "app/landesk/internal/release/VERSION"


def package_version(tag):
    number = r"(0|[1-9][0-9]*)"
    match = re.fullmatch(rf"v{number}\.{number}\.{number}(?:\.rc([1-9][0-9]*))?", tag)
    if not match:
        raise ValueError(f"Invalid release tag: {tag}")
    major, minor, patch = map(int, match.groups()[:3])
    rc = match.group(4)
    slot = int(rc) if rc else 99
    if major > 255 or minor > 255 or patch > 654 or (rc and slot >= 99):
        raise ValueError(f"Release tag exceeds Windows package limits: {tag}")
    return f"{major}.{minor}.{patch * 100 + slot}"


if __name__ == "__main__":
    print(package_version(VERSION.read_text(encoding="utf-8").strip()))
