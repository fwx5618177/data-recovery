#!/usr/bin/env python3
"""Exercise the packaged CLI and stdio MCP with temporary synthetic images only."""

import argparse
import hashlib
import json
import queue
import subprocess
import tempfile
import threading
import time
from contextlib import contextmanager
from pathlib import Path


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def read_json(path):
    return json.loads(path.read_bytes())


@contextmanager
def session(cli, root, images=()):
    command = [cli, 'mcp', '--root', str(root)]
    for image in images:
        command.extend(['--source', str(image)])
    proc = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    lines = queue.Queue()

    # Windows cannot select() on a pipe. A single reader bounds every RPC wait.
    def read_stdout():
        try:
            for line in proc.stdout:
                lines.put(line)
        finally:
            lines.put(None)

    reader = threading.Thread(target=read_stdout, daemon=True)
    reader.start()
    sequence = 0

    def request(method, params, notify=False):
        nonlocal sequence
        message = {'jsonrpc': '2.0', 'method': method, 'params': params}
        if not notify:
            sequence += 1
            message['id'] = sequence
        proc.stdin.write(json.dumps(message).encode() + b'\n')
        proc.stdin.flush()
        if notify:
            return
        label = params.get('name', method)
        try:
            line = lines.get(timeout=210 if params.get('arguments', {}).get('pdf') else 45)
        except queue.Empty as exc:
            raise TimeoutError(f'MCP timed out during {label}') from exc
        check(line, f'MCP closed stdout during {label}')
        reply = json.loads(line)
        check(reply.get('id') == sequence and reply.get('jsonrpc') == '2.0'
              and 'error' not in reply, f'{label}: {reply}')
        return reply['result']

    def call(name, **arguments):
        result = request('tools/call', {'name': name, 'arguments': arguments})
        body = result['structuredContent']
        check(not result['isError'] and 'error' not in body, f'{name}: {body}')
        check(json.loads(result['content'][0]['text']) == body, f'{name}: inconsistent outputs')
        return body['data']

    try:
        version = '2025-06-18'
        hello = request('initialize', {
            'protocolVersion': version, 'capabilities': {},
            'clientInfo': {'name': 'verify-surface', 'version': '1'},
        })
        check(hello['protocolVersion'] == version and 'tools' in hello['capabilities'], hello)
        request('notifications/initialized', {}, notify=True)
        tools = {t['name'] for t in request('tools/list', {})['tools']}
        required = {'sources', 'surface_start', 'task_status', 'grade', 'surface_report', 'surface_import'}
        check(required <= tools, f'Missing MCP tools: {required - tools}')
        yield call
        proc.stdin.close()
        check(proc.wait(timeout=10) == 0, f'MCP exited with {proc.returncode}')
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()
        reader.join(timeout=5)
        proc.stdout.close()
        proc.stdin.close()


def check_report(base, pdf):
    html = base.with_suffix('.html').read_text(encoding='utf-8').lower()
    check('<html' in html and '</html>' in html, f'Incomplete HTML: {base}')
    if pdf:
        data = base.with_suffix('.pdf').read_bytes()
        check(data.startswith(b'%PDF-') and data.rstrip().endswith(b'%%EOF'), f'Invalid PDF: {base}')


def check_batch(directory, items, pdf):
    index = read_json(directory / 'index.json')
    check(index['status'] == 'complete' and index['items'] == items, f'Invalid index: {index}')
    check_report(directory / 'summary', pdf)


def check_logs(directory, size):
    result = read_json(directory / 'result.json')
    progress = read_json(directory / 'progress.json')
    for row in (progress, result):
        check(row['status'] == 'complete' and not row['isDevice'] and row['errorBlocks'] == 0
              and row['sizeBytes'] == row['attemptedBytes'] == row['readBytes'] == size, row)
    check(result['options']['mode'] == 'deep' and result['grade']['level'] == 'UNKNOWN', result)
    blocks = [json.loads(line) for line in (directory / 'blocks.jsonl').read_bytes().splitlines()]
    offset = 0
    for block in blocks:
        check(block['offset'] == offset and block['requested'] == block['readBytes'] > 0
              and block['latencyNs'] >= 0 and not block.get('error'), block)
        offset += block['readBytes']
    check(offset == size and len(blocks) == result['blocks'] > 1, f'Incomplete log: {directory}')
    alerts = [json.loads(line) for line in (directory / 'anomalies.jsonl').read_bytes().splitlines()]
    check(alerts == [b for b in blocks if b['latencyNs'] >= 10**9], f'Bad alerts: {directory}')
    return result


def scan(call, root, images, pdf):
    sources = call('sources')
    check([s['id'] for s in sources] == [1, 2] and all(not s['isDevice'] for s in sources), sources)
    start = call('surface_start', batch='scan', sources=[1, 2], jobs=2, mode='deep', pdf=pdf)
    deadline = time.monotonic() + (210 if pdf else 45)
    while True:
        task = call('task_wait', batch='scan', taskId=start['id'], seconds=2)
        check(task['id'] == start['id'] and task['requested'] == 2, task)
        if task['status'] == 'complete':
            break
        check(task['status'] == 'running' and time.monotonic() < deadline, task)
        time.sleep(0.1)
    directory = root / 'scan'
    saved = read_json(directory / 'task.json')
    check(saved['id'] == start['id'] and saved['status'] == 'complete', saved)
    check(len(task['items']) == len(task['progress']) == 2, task)
    check_batch(directory, task['items'], pdf)
    audit = call('surface_audit', batch='scan')
    check(audit['intact'] and not audit['pinned'] and audit['fileCount'] > 5, audit)
    pinned = call('surface_audit', batch='scan', sha256=audit['digest'])
    check(pinned['pinned'] and pinned['intact'], pinned)
    results = []
    for n, (image, item) in enumerate(zip(images, task['items']), 1):
        folder = directory / f'{n:03d}'
        check(item['fullRead'] and Path(item['source']).samefile(image), item)
        results.append(check_logs(folder, image.stat().st_size))
        check_report(folder / 'report', pdf)
    return results


def check_import(call, root, paths, pdf):
    files = {
        'hdtune.txt': b'HD Tune Pro: DEMO Error Scan\nSerial Number: DEMO-A\nDamaged Blocks: 0.0 %\n',
        'victoria.json': b'{"tool":"Victoria","serial":"DEMO-B","errors":1,"warnings":2}',
    }
    for name, blob in files.items():
        (root / name).write_bytes(blob)
    imported = call('surface_import', batch='history', files=list(files), results=paths, pdf=pdf)
    directory = root / 'history'
    items = imported['items']
    check(imported['status'] == 'complete' and len(items) == 2, imported)
    check_batch(directory, items, pdf)
    for n, (item, blob) in enumerate(zip(items, files.values()), 1):
        folder = directory / f'{n:03d}'
        check((folder / 'original.bin').read_bytes() == blob, f'Archive mismatch: {folder}')
        check(item['sha256'] == hashlib.sha256(blob).hexdigest() and not item.get('nativeMatches')
              and 'grade' not in item and read_json(folder / 'external.json') == item, item)
    hd, victoria = [item['external'] for item in items]
    check(hd['tool'] == 'HD Tune' and hd['serial'] == 'DEMO-A' and hd['damagedPercent'] == 0, hd)
    check(victoria['tool'] == 'Victoria' and victoria['serial'] == 'DEMO-B'
          and victoria['errors'] == 1 and victoria['warnings'] == 2, victoria)


def verify(cli, workspace, pdf):
    root = workspace / 'reports'
    root.mkdir()
    images = [workspace / f'image {i}.img' for i in (1, 2)]
    for n, image in enumerate(images, 1):
        image.write_bytes(bytes([n]) * ((n << 20) + 17))
    hashes = [hashlib.sha256(image.read_bytes()).digest() for image in images]
    with session(cli, root, images) as call:
        results = scan(call, root, images, pdf)
    for image, digest in zip(images, hashes):
        check(hashlib.sha256(image.read_bytes()).digest() == digest, f'Image changed: {image}')
        image.rename(image.with_suffix('.removed'))

    # Restart without any source permissions so offline tools cannot rely on live state.
    paths = ['scan/001/result.json', 'scan/002/result.json']
    with session(cli, root) as call:
        check(not call('sources'), 'Unexpected permissions in offline session')
        state = read_json(root / 'scan' / 'task.json')
        waited = subprocess.check_output([cli, 'task-wait', '--id', state['id'], '--timeout', '3s',
                                          str(root / 'scan')], timeout=15)
        check(json.loads(waited)['status'] == 'complete', 'CLI wait lost the task')
        grades = call('grade', results=paths)
        check([g['grade'] for g in grades] == [r['grade'] for r in results], grades)
        command = [cli, 'grade', *(str(root / path) for path in paths)]
        check(json.loads(subprocess.check_output(command, timeout=30)) == grades,
              'CLI and MCP grades differ')
        (root / 'labels.csv').write_text('result,expected\n' + ''.join(
            f'{path},UNKNOWN\n' for path in paths), encoding='utf-8')
        (root / 'policy.json').write_text('{"reviewSlow":2}', encoding='utf-8')
        scores = call('grade_calibrate', labels='labels.csv', candidates=['policy.json'])
        check(scores['samples'] == 2 and scores['distinctDevices'] == 0
              and len(scores['scores']) == 2 and all(score['matches'] == 2
              and score['unknown'] == 2 and score['falsePass'] == 0 for score in scores['scores']), scores)
        report = call('surface_report', batch='offline', results=paths, pdf=pdf)
        check(report['status'] == 'complete' and len(report['items']) == 2, report)
        check_batch(root / 'offline', report['items'], pdf)
        for n, result in enumerate(results, 1):
            folder = root / 'offline' / f'{n:03d}'
            check(read_json(folder / 'result.json') == result, f'Offline result changed: {folder}')
            check_report(folder / 'report', pdf)
        check_import(call, root, paths, pdf)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path, help='path to data-recovery-cli executable')
    parser.add_argument('--seconds', type=int, default=0, help='minimum repeat duration (default: one run)')
    parser.add_argument('--pdf', action='store_true', help='also require PDF exports via Chrome/Chromium/Edge')
    args = parser.parse_args()
    if args.seconds < 0 or not args.binary.is_file():
        parser.error('provide an existing binary and a nonnegative --seconds value')
    cli = str(args.binary.resolve())
    capabilities = json.loads(subprocess.check_output([cli, 'capabilities'], timeout=30))
    check({'mcp', 'surface', 'surface-report', 'surface-import', 'grade', 'grade-calibrate'} <= set(capabilities['commands']),
          capabilities)
    start = time.monotonic()
    runs = 0
    while True:
        with tempfile.TemporaryDirectory(prefix='surface check ') as temp:
            verify(cli, Path(temp).resolve(), args.pdf)
        runs += 1
        elapsed = time.monotonic() - start
        if elapsed >= args.seconds:
            break
    print(f'PASS surface MCP: rounds={runs}, images={runs * 2}, pdf={args.pdf}, {elapsed:.2f}s')


if __name__ == '__main__':
    main()
