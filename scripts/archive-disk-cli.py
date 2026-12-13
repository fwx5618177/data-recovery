"""Archive the release CLI after platform signing, preserving its signature and paths."""

import sys
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile


def archive(binary: Path, output: Path) -> None:
    guides = [
        Path("UPDATES.md"),
        Path("UPDATER-INSTALL.md"),
        Path("UPDATER-CONTROL.md"),
        Path("UPDATER-PAYLOAD.md"),
        Path("SIGNING.md"),
        Path("WISH.md"),
        Path("NATIVE-AUDIT.md"),
        Path("CONTENT-SEARCH.md"),
        Path("STORAGE-ARCHIVE.md"),
        Path("CLOUD-PUBLISH.md"),
        Path("DISK-CAPTURE.md"),
        Path("scripts/capture-disk-window.ps1"),
        Path("scripts/test-capture-disk-window.ps1"),
        Path("scripts/verify-local.py"),
        Path("scripts/verify-filesystems.py"),
        Path(".agents/skills/storage-wish/SKILL.md"),
        Path(".agents/skills/storage-wish/agents/openai.yaml"),
        Path("DISK-SURFACE.md"),
        Path("DISK-IMPORT.md"),
        Path("CLI-RECOVERY.md"),
        Path("CLI-COVERAGE.md"),
        Path("RECOVERY-EVIDENCE.md"),
        Path(".agents/skills/disk-surface/SKILL.md"),
        Path(".agents/skills/disk-surface/agents/openai.yaml"),
    ]
    if Path("LICENSE").is_file():
        guides.append(Path("LICENSE"))
    if not binary.is_file() or not all(path.is_file() for path in guides):
        raise SystemExit("Missing disk CLI, documentation or skill")
    with ZipFile(output, "x", compression=ZIP_DEFLATED) as package:
        package.write(binary, binary.name)
        for path in guides:
            package.write(path, path.as_posix())
    with ZipFile(output) as package:
        if package.testzip() is not None:
            raise SystemExit("Invalid CLI archive")


if __name__ == "__main__":
    archive(Path(sys.argv[1]), Path(sys.argv[2]))
