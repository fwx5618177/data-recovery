"""Exercise the production Wails health handshake with a disposable user profile."""

import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
from threading import Event, Thread
import time


@contextmanager
def isolated_profile():
    profile = tempfile.TemporaryDirectory(prefix="desktop-update-test-")
    try:
        yield profile.name
    finally:
        # WebView2 processes can briefly keep writing cache files after the
        # Wails process exits. Retry only transient Windows filesystem errors.
        deadline = time.monotonic() + 20
        while True:
            try:
                profile.cleanup()
                break
            except OSError as exc:
                if (getattr(exc, "winerror", None) not in {2, 3, 5, 32, 33, 145}
                        or time.monotonic() >= deadline):
                    raise
                time.sleep(0.25)


def verify(binary: Path, version: str) -> None:
    challenge = secrets.token_hex(13)
    proof = {"Product": "desktop", "Version": version, "Challenge": challenge}
    response = hashlib.sha256(
        f"data-recovery/health/v2\0desktop\0{version}\0{challenge}".encode()
    ).hexdigest().encode()
    with isolated_profile() as root:
        env = os.environ.copy()
        for key in ("HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA", "USERPROFILE"):
            env[key] = root
        env.update(
            DATA_RECOVERY_NO_AUTO_UPDATE="1",
            DATA_RECOVERY_NO_AUTO_SUDO="1",
            DATA_RECOVERY_AUTO_ELEVATE="0",
            DATA_RECOVERY_DEV_MODE="1",
        )
        with subprocess.Popen(
            [str(binary.resolve(strict=True)), "--dr-update-health-v2"],
            cwd=root, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
        ) as app:
            ready = Event()

            def read_ack():
                if app.stdout.read(len(response)) == response:
                    ready.set()

            try:
                reader = Thread(target=read_ack, daemon=True)
                reader.start()
                app.stdin.write(json.dumps(proof).encode() + b"\n")
                app.stdin.close()
                if not ready.wait(45):
                    raise RuntimeError("No matching desktop startup confirmation")
                try:
                    app.wait(5)
                except subprocess.TimeoutExpired:
                    pass
                else:
                    raise RuntimeError("Unexpected exit after startup confirmation")
            finally:
                # The standard close flow asks for human confirmation. Only
                # stop the isolated child created by this smoke test.
                if app.poll() is None:
                    app.kill()
                app.wait(10)
                reader.join(2)
    print("PASS: desktop UI confirmed the installed version and stayed running")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--version", default="dev")
    args = parser.parse_args()
    verify(args.binary, args.version)
