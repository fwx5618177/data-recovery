"""Read a JPEG corpus without modifying or uploading it. Use an isolated scratch volume."""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
from PIL import Image

def digest(data):
    return hashlib.sha256(data).hexdigest()

def file_digest(path):
    with path.open("rb") as fp:
        return hashlib.file_digest(fp,"sha256").digest()

def pixel(data):
    with Image.open(io.BytesIO(data)) as img:
        if img.width * img.height > 32000000:
            raise ValueError("Image exceeds test budget")
        return digest(img.convert("RGB").tobytes())

def transform(raw, mode):
    if mode == "clean":
        return raw
    if mode == "missing":
        return raw[:-2]
    if mode == "half":
        return raw[:len(raw)//2]
    if mode == "quarter":
        return raw[:len(raw)//4]
    if mode == "mixedFill":
        a=len(raw)//3
        return raw[:a] + bytes(4096) + raw[a:2*a] + bytes([255])*8192 + raw[2*a:]
    if mode == "nonuniform":
        a = len(raw)//2
        return raw[:a] + hashlib.shake_256(raw[:a]).digest(4096) + raw[a:]
    if mode == "gaps":
        a = len(raw)//3
        return raw[:a] + bytes(4096) + raw[a:2*a] + bytes(8192) + raw[2*a:]
    raise ValueError(mode)

def run(cli, paths, mode):
    stats = dict(inputs=len(paths), candidates=0, originals=0, exact=0, pixel=0,
                 partial=0, decoded=0, partialDecode=0, wrongSuccess=0, rejected=0)
    hashes = hashlib.sha256()
    for i in range(0, len(paths), 50):
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp).resolve()
            image = d / "test.img"
            truth = {}
            with image.open("wb") as fp:
                for p in paths[i:i+50]:
                    if p.stat().st_size > 16 << 20:
                        raise ValueError("Use JPEGs up to 16 MiB")
                    raw = p.read_bytes()
                    if not raw.startswith(b"\xff\xd8") or not raw.endswith(b"\xff\xd9"):
                        raise ValueError("Expected complete JPEG inputs")
                    src = transform(raw, mode)
                    hashes.update(hashlib.sha256(raw).digest())
                    fp.write(bytes(65573))
                    truth["carve_"+str(fp.tell())] = (digest(raw), digest(src), pixel(raw))
                    fp.write(src)
                fp.write(bytes(65536))
            before = file_digest(image)
            res = subprocess.run([cli, "scan-and-recover", image, "--mode", "deep", "--output", d/"out", "--filter", "*.jpg"],
                                 capture_output=True, cwd=d, timeout=300, env=dict(os.environ, HOME=tmp, DATA_RECOVERY_NO_AUTO_UPDATE="1"))
            if res.returncode not in (0, 1):
                raise RuntimeError(res.stderr[-240:])
            data = json.loads(res.stdout)
            records = json.loads(Path(data["manifest"]).read_text())["files"]
            if before != file_digest(image):
                raise RuntimeError("Source bytes changed")
            for rec in records:
                key = rec["fileId"]
                if key not in truth:
                    stats["rejected"] += 1
                    continue
                stats["candidates"] += 1
                target, original, pixels = truth.pop(key)
                if not rec.get("outputPath"):
                    continue
                raw = Path(rec["outputPath"]).read_bytes()
                stats["originals"] += int(digest(raw) == original)
                meta = rec.get("image") or {}
                out = Path(meta["copyPath"]).read_bytes() if meta.get("copyPath") else raw
                stats["exact"] += int(digest(out) == target)
                stats["partial"] += int(rec["state"] == "partial")
                stats["partialDecode"] += int(meta.get("method") == "partial-decode")
                stats["wrongSuccess"] += int(rec["state"] == "success" and digest(raw) != target)
                try:
                    stats["pixel"] += int(pixel(out) == pixels)
                    stats["decoded"] += 1
                except (OSError, ValueError):
                    pass
    return dict(mode=mode, sourceSet=hashes.hexdigest(), **stats)

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli",type=Path)
    parser.add_argument("corpus",type=Path)
    parser.add_argument("--modes",nargs="+",default=["clean","missing","half","gaps"])
    args=parser.parse_args()
    paths=sorted(p for p in args.corpus.rglob("*") if p.suffix.lower() in (".jpg",".jpeg") and p.is_file() and not p.is_symlink())
    if not paths:
        parser.error("Empty corpus")
    for mode in args.modes:
        row=run(args.cli.resolve(strict=True),paths,mode)
        print(json.dumps(row),flush=True)
        if row["wrongSuccess"] or (mode=="clean" and row["exact"]!=len(paths)):
            raise SystemExit("Unexpected result. See the measurements above.")
