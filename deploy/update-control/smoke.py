#!/usr/bin/env python3
"""Exercise a local build on an ephemeral loopback port with disposable keys."""
import argparse
import base64
import datetime
import hashlib
import http.client
import json
import os
import secrets
import selectors
import subprocess
import tempfile
from pathlib import Path


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def smoke(binary, root):
    env = os.environ.copy()
    env.pop("DR_CONTROL_KEY", None)

    def run(*args):
        return subprocess.run(args, check=True, cwd=root, env=env, timeout=15,
                              stdin=subprocess.DEVNULL, stdout=subprocess.PIPE).stdout

    def manage(command, *args):
        return json.loads(run(binary, command, "--state", "store", *args))

    def fetch(method, path, body=None):
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
        try:
            conn.request(method, path, body, {"Content-Type": "application/json"})
            response = conn.getresponse()
            return response.status, response.headers, response.read()
        finally:
            conn.close()

    run("openssl", "genpkey", "-algorithm", "ED25519", "-out", "offline.key")
    run("openssl", "pkey", "-in", "offline.key", "-pubout", "-out", "release.pub")
    run(binary, "keygen", "--out", "control.key", "--pub", "control.pub")
    manage("init", "--release-pub", "release.pub", "--control-pub", "control.pub")
    now = datetime.datetime.now(datetime.timezone.utc)
    release = {
        "schema": 1, "channel": "stable", "version": "v1.0.0", "sequence": 1,
        "publishedAt": now.isoformat(), "expiresAt": (now + datetime.timedelta(hours=1)).isoformat(),
        "rollout": 100, "paused": False,
        "assets": [{"product": "cli", "os": "linux", "arch": "amd64", "name": "fixture",
                    "url": "https://example.invalid/fixture", "sizeBytes": 3,
                    "sha256": hashlib.sha256(b"abc").hexdigest()}],
    }
    raw = json.dumps(release, separators=(",", ":")).encode()
    (root / "release.json").write_bytes(raw)
    run("openssl", "pkeyutl", "-sign", "-rawin", "-inkey", "offline.key",
        "-in", "release.json", "-out", "release.sig")
    channel = ["--channel", "stable"]
    manage("publish", *channel, "--release", "release.json", "--signature", "release.sig")
    proc = subprocess.Popen([binary, "serve", "--state", "store", "--key", "control.key",
                             "--listen", "127.0.0.1:0"], cwd=root, env=env, stdin=subprocess.DEVNULL,
                            stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    try:
        with selectors.DefaultSelector() as selector:
            selector.register(proc.stderr, selectors.EVENT_READ)
            require(selector.select(timeout=10), "startup timed out")
        line = proc.stderr.readline().decode().strip()
        prefix = "update-control listening on 127.0.0.1:"
        require(line.startswith(prefix), "service did not bind to loopback")
        port = int(line[len(prefix):])
        status, headers, body = fetch("GET", "/v1/manifest/stable")
        require(status == 200 and headers["Cache-Control"] == "no-store", "bad manifest response")
        manifest = json.loads(body)
        require(manifest["release"].encode() == raw and
                base64.b64decode(manifest["releaseSignature"], validate=True) ==
                (root / "release.sig").read_bytes(), "embedded release mismatch")
        # SubjectPublicKeyInfo prefix for a raw Ed25519 public key.
        control = base64.b64decode((root / "control.pub").read_text().strip(), validate=True)
        (root / "public.der").write_bytes(bytes.fromhex("302a300506032b6570032100") + control)
        (root / "body").write_bytes(body)
        (root / "sig").write_bytes(base64.b64decode(headers["X-Update-Signature"], validate=True))
        run("openssl", "pkeyutl", "-verify", "-rawin", "-pubin", "-inkey", "public.der",
            "-keyform", "DER", "-in", "body", "-sigfile", "sig")
        event = json.dumps(dict(id=secrets.token_hex(16), product="cli", channel="stable",
                                version="v1.0.0", sequence=1, status="installed",
                                ticket=headers["X-Update-Ticket"]))
        for _ in range(2):
            require(fetch("POST", "/v1/events", event)[0] == 204, "event rejected")
        require(manage("status", *channel)["total"]["reports"] == 1, "retry double counted")
        manage("pause", *channel, "--expect", "1")
        status, headers, body = fetch("GET", "/v1/manifest/stable")
        require(status == 200 and json.loads(body)["paused"] and
                "X-Update-Ticket" not in headers, "pause not applied")
        require(fetch("POST", "/v1/publish")[0] == 404, "unexpected management endpoint")
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=25)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
    require(proc.returncode == 0, "service shutdown failed")
    print("PASS  signed feed, event deduplication, pause, no remote publishing, shutdown")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    executable = parser.parse_args().binary.resolve(strict=True)
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="update-smoke-") as tmp:
        smoke(executable, Path(tmp).resolve())
