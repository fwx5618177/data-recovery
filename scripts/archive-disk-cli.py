"""Archive the release CLI after platform signing, preserving its signature and paths."""

import sys
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile


def archive(binary: Path, output: Path) -> None:
    manifest = Path(__file__).with_name("disk-cli-files.txt")
    guides = [Path(line) for line in manifest.read_text(encoding="utf-8").splitlines()]
    if Path("LICENSE").is_file():
        guides.append(Path("LICENSE"))
    for path in [binary, *guides]:
        if not path.is_file():
            raise SystemExit(f"Missing CLI package file: {path}")
    with ZipFile(output, "x", compression=ZIP_DEFLATED) as package:
        package.write(binary, binary.name)
        for path in guides:
            package.write(path, path.as_posix())
    with ZipFile(output) as package:
        if package.testzip() is not None:
            raise SystemExit("Invalid CLI archive")


if __name__ == "__main__":
    archive(Path(sys.argv[1]), Path(sys.argv[2]))
