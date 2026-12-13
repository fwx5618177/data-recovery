"""Black-box CLI checks with two disposable disk images, no devices or services."""

import base64
import hashlib
import threading
import io
import json
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path


def check(ok, message):
    if not ok:
        raise RuntimeError(message)


def verify_session(binary, sources, root, payload):
    dest = root / 'raid-recovery'
    with subprocess.Popen([str(binary.resolve()), 'local', 'raid-scan', '--level', 'raid1',
                           '--sources', sources, '--mode', 'deep', '--stripe', '65536', '--session'],
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        deadline = threading.Timer(60, proc.kill)
        deadline.start()
        try:
            def exchange(status, **request):
                if request:
                    proc.stdin.write((json.dumps(request) + '\n').encode())
                    proc.stdin.flush()
                row = json.loads(proc.stdout.readline())
                check(row['status'] == status and not row['scanPartial'], status)
                return row

            ready = exchange('ready')
            file_id = ready['result']['scan']['files'][0]['id']
            data = exchange('preview', op='preview', id=file_id, maxBytes=4)
            check(base64.b64decode(data['base64']) == payload[:4], 'wrong RAID preview')
            plan = exchange('plan', op='plan', ids=[file_id], output=str(dest))
            check(not dest.exists() and plan['session'] == ready['session'], 'plan wrote to disk')
            done = exchange('complete', op='recover', approval=plan['approval'])
            check(proc.wait(timeout=5) == 0, 'recovery failed')
            check(hashlib.sha256(Path(done['manifest']).read_bytes()).hexdigest() ==
                  done['manifestSHA256'], 'manifest digest')
            check(any(p.is_file() and p.read_bytes() == payload for p in dest.rglob('*')),
                  'no exact RAID copy')
        finally:
            deadline.cancel()
            if proc.poll() is None:
                proc.kill()


def verify(binary):
    def run(*args, fail=False):
        result = subprocess.run(
            [str(binary.resolve()), *map(str, args)],
            stdin=subprocess.DEVNULL, capture_output=True, timeout=90,
        )
        check((result.returncode != 0) == fail, (args[0:2], result.stderr[-512:]))
        return json.loads(result.stdout)

    caps = run('capabilities')
    for verb in ['files', 'local', 'surface-capture']:
        check(verb in caps['commands'], verb)
    check('raid-scan' in caps['localSessions'], 'session not advertised')
    check('smb-scan' in caps['localRequiresApproval'], 'missing remote approval')
    check('local' not in caps['mcpToolNames'], 'expected restricted MCP')
    check(run('local', 'system')['status'] == 'complete', 'system')
    with tempfile.TemporaryDirectory(prefix='dr-local-') as base:
        root = Path(base)
        dest = root / '诊断 output'
        preview = run('local', 'diagnostics', '--output', dest)
        check(preview['status'] == 'preview' and not dest.exists(), 'preview wrote to disk')
        other = root / 'changed'
        run('local', 'diagnostics', '--output', other, '--approve', preview['approval'], fail=True)
        check(not other.exists(), 'approval replay')
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, 'w') as z:
            z.writestr('example.txt', 'SYNTHETIC DATA')
        data = buf.getvalue().ljust(4 << 20, b'\0')
        sha = hashlib.sha256(data).digest()
        paths = [root / 'A test.img', root / 'B 测试.img']
        for path in paths:
            path.write_bytes(data)
        sources = json.dumps(list(map(str, paths)))
        verify_session(binary, sources, root, buf.getvalue())
        out = root / 'reports'
        args = ['local', 'parallel-scan', '--sources', sources, '--output', out,
                '--jobs', '2', '--mode', 'deep']
        batch = run(*args)
        check(batch['status'] == 'complete' and len(batch['result']) == 2, 'incomplete batch')
        run(*args, fail=True)
        for n, path in enumerate(paths, 1):
            report = out / f'scan-{n:03d}.json'
            view = run('files', 'report', '--report', report, '--limit', 1)
            check(view['total'] == 1, 'expected one archive')
            image_id = view['files'][0]['id']
            preview = run('files', 'preview', '--source', path, '--id', image_id,
                          '--report', report, '--max-bytes', 4)
            check(preview['prefixSHA256'] == hashlib.sha256(data[:4]).hexdigest(), 'preview')
            for kind in ['timeline', 'dfxml']:
                export = root / f'{n}-{kind}'
                run('files', kind, '--report', report, '--output', export)
                check(export.stat().st_size > 0, kind)
            check(hashlib.sha256(path.read_bytes()).digest() == sha, 'image changed')
    print('PASS local: preview, approval rejection, two parallel images, pagination, file preview, timeline, DFXML, RAID session recovery')


if __name__ == '__main__':
    verify(Path(sys.argv[1]))
