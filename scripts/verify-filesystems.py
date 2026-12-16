#!/usr/bin/env python3
"""Exercise CLI recovery on freshly formatted regular files. No mounts or devices."""

import argparse
import base64
import hashlib
import json
import os
import struct
import subprocess
import tempfile
import zlib
from pathlib import Path


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def run(directory, *args, expected=0):
    proc = subprocess.run(args, cwd=directory, stdin=subprocess.DEVNULL,
                          capture_output=True, timeout=120, env=dict(os.environ, LC_ALL="C"))
    check(proc.returncode == expected,
          f"{args[0]} failed ({proc.returncode}): {proc.stderr[-1200:]!r} {proc.stdout[-300:]!r}")
    return proc.stdout


def sha(data):
    return hashlib.sha256(data).hexdigest()


def mark_ntfs_deleted(image):
    # ntfscp creates an allocated file. Model a deleted MFT entry by clearing
    # its in-use flag only. This does not model cluster reuse or a full unlink.
    raw = image.read_bytes()
    check(raw[3:11] == b"NTFS    ", "unexpected NTFS boot record")
    unit = struct.unpack_from("<b", raw, 64)[0]
    cluster = struct.unpack_from("<H", raw, 11)[0] * raw[13]
    size = 1 << -unit if unit < 0 else unit * cluster
    check(512 <= size <= 65536, "invalid MFT record size")
    name = "REPORT.CSV".encode("utf-16le")
    matches = [i for i in range(0, len(raw), size)
               if raw[i:i+4] == b"FILE" and raw[i+22] == 1 and name in raw[i:i+size]]
    check(len(matches) == 1, f"expected one allocated MFT record, found {len(matches)}")
    with image.open("r+b") as f:
        f.seek(matches[0] + 22)
        f.write(b"\0")


def photo_payload():
    # Lossless RGB noise larger than the former two-MiB preview prefix.
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    header = struct.pack(">IIBBBBB", 1024, 1024, 8, 2, 0, 0, 0)
    rows = b"".join(b"\0" + hashlib.shake_256(struct.pack(">I", i)).digest(3072) for i in range(1024))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header)
            + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def verify_photo(cli, d, image, payload):
    before = sha(image.read_bytes())
    report, output = d / "scan.json", d / "recovered"
    try:
        run(d, cli, "scan", image, "--mode", "quick", "--output", report)
        view = json.loads(run(d, cli, "files", "report", "--report", report))
        photos = [f for f in view["files"] if f["source"] == "fat" and f.get("isDeleted")
                  and f["extension"].lower() == "png"]
        check(len(photos) == 1, "expected a single deleted FAT photo")
        preview = json.loads(run(d, cli, "files", "preview", "--report", report, "--source", image,
                                 "--id", photos[0]["id"], "--thumbnail"))
        jpg = base64.b64decode(preview["base64"], validate=True)
        check(jpg.startswith(b"\xff\xd8") and jpg.endswith(b"\xff\xd9") and not preview["embedded"],
              "missing full-image preview")
        # The deleted chain was released. Even a fully decodable candidate
        # must retain the provenance warning and return partial status.
        result = json.loads(run(d, cli, "recover", report, "--output", output, expected=1))
        check(result["status"] == "partial" and result["summary"]["partial"] == 1, "lost FAT warning")
        records = json.loads((output / "manifest.json").read_bytes())["files"]
        check(len(records) == 1 and records[0]["image"]["status"] == "decoded", "wrong decode status")
        rec = records[0]
        dest = Path(rec["outputPath"]).resolve()
        check(dest.is_relative_to(output) and dest.read_bytes() == payload
              and rec["sha256"] == sha(payload), "photo did not match original")
    finally:
        check(sha(image.read_bytes()) == before, "photo recovery modified source")
    return {"imageSHA256": before, "sourceUnchanged": True, "payloadSHA256": sha(payload),
            "bytes": len(payload), "previewBytes": len(jpg), "state": rec["state"]}


def verify(cli, root, fs):
    d = root / fs
    d.mkdir()
    image, report, output = d / "source.img", d / "scan.json", d / "recovered"
    payload = b"year,amount\n" + b"2025,12345678\n" * 1024
    (d / "REPORT.CSV").write_bytes(payload)
    with image.open("xb") as f:
        f.truncate(32 << 20)
    check(image.is_file() and not image.is_symlink(), "expected a disposable regular image")
    if fs == "fat-photo":
        photo = photo_payload()
        (d / "PHOTO.PNG").write_bytes(photo)
        run(d, "mkfs.fat", "-F", "16", image)
        run(d, "mcopy", "-i", image, "PHOTO.PNG", "::PHOTO.PNG")
        run(d, "mdel", "-i", image, "::PHOTO.PNG")
        return verify_photo(cli, d, image, photo)
    if fs == "fat":
        run(d, "mkfs.fat", "-F", "16", image)
        run(d, "mcopy", "-i", image, "REPORT.CSV", "::REPORT.CSV")
        run(d, "mdel", "-i", image, "::REPORT.CSV")
        scenario = "FAT16 deleted by mdel"
    elif fs == "ntfs":
        run(d, "mkntfs", "-F", "-Q", "-s", "512", image)
        run(d, "ntfscp", "-f", image, "REPORT.CSV", "/REPORT.CSV")
        mark_ntfs_deleted(image)
        scenario = "NTFS synthetic deleted MFT flag"
    else:
        run(d, "mkfs.ext4", "-q", "-F", "-b", "4096", image)
        run(d, "debugfs", "-w", "-R", "write REPORT.CSV /REPORT.CSV", image)
        scenario = "ext4 allocated file"
    before = sha(image.read_bytes())

    def command(*args):
        return json.loads(run(d, cli, *args))

    try:
        command("scan", image, "--mode", "full", "--output", report)
        view = command("files", "report", "--report", report, "--limit", "1000")
        matches = [f for f in view["files"] if f["source"] == fs and f["size"] == len(payload)
                   and f["extension"].lower() == "csv"]
        check(len(matches) == 1, f"{scenario}: missing or ambiguous entry among {view['total']} results")
        item = matches[0]
        check(bool(item.get("isDeleted")) == (fs != "ext"), f"{scenario}: wrong deletion state")
        preview = command("files", "preview", "--report", report, "--source", image,
                          "--id", item["id"], "--max-bytes", "4096")
        check(base64.b64decode(preview["base64"], validate=True) == payload[:4096],
              f"{scenario}: preview mismatch")
        state = "partial" if fs == "fat" else "success"
        result = json.loads(run(d, cli, "recover", report, "--output", output, "--filter", "*.[Cc][Ss][Vv]",
                                expected=1 if fs == "fat" else 0))
        records = json.loads((output / "manifest.json").read_bytes())["files"]
        check(result["summary"][state] == 1 and len(records) == 1, "wrong recovery total")
        rec = records[0]
        check(rec["fileId"] == item["id"] and rec["sha256"] == sha(payload)
              and rec["state"] == state, "wrong recovery record")
        dest = Path(rec["outputPath"]).resolve()
        check(dest.is_relative_to(output) and dest.read_bytes() == payload, "wrong recovered bytes")
    finally:
        check(sha(image.read_bytes()) == before, f"{scenario}: source image changed")
    return {"scenario": scenario, "imageSHA256": before, "sourceUnchanged": True,
            "payloadSHA256": sha(payload), "bytes": len(payload), "previewBytes": 4096}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", required=True, type=Path)
    parser.add_argument("--report", type=Path)
    args = parser.parse_args()
    cli = args.cli.resolve(strict=True)
    tests = {}
    with tempfile.TemporaryDirectory(prefix="dr-fs-") as tmp:
        for fs in ("fat", "fat-photo", "ntfs", "ext"):
            try:
                tests[fs] = {"status": "passed", **verify(cli, Path(tmp).resolve(), fs)}
            except (RuntimeError, OSError, subprocess.TimeoutExpired, KeyError, ValueError) as err:
                tests[fs] = {"status": "failed", "error": str(err)}
            print(fs, json.dumps(tests[fs]), flush=True)
    if args.report:
        with args.report.open("x", encoding="utf-8") as out:
            json.dump(tests, out, indent=2)
    if any(t["status"] != "passed" for t in tests.values()):
        raise SystemExit(1)


if __name__ == "__main__":
    main()
