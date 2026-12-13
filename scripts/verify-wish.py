#!/usr/bin/env python3
"""Exercise wish CLI and stdio MCP using only synthetic files in a temporary tree."""

import argparse
import hashlib
import json
import os
import secrets
import struct
import subprocess
import tempfile
import time
import zlib
from datetime import datetime, timezone
from pathlib import Path


def check(ok, message):
    if not ok:
        raise AssertionError(message)


def run(command, payload=b'', success=True):
    proc = subprocess.run(command, input=payload, capture_output=True, timeout=120, check=False)
    if '--password-stdin' in command:
        check(payload.strip() not in proc.stdout + proc.stderr, 'CLI echoed the archive password')
    check((proc.returncode == 0) == success,
          f'{command[1:3]} returned {proc.returncode}, expected success={success}')
    return proc.stdout


def png():
    # A small opaque checkerboard. No third-party tool UI or certification claim.
    def chunk(name, data):
        return struct.pack('>I', len(data)) + name + data + struct.pack('>I', zlib.crc32(name + data))
    header = struct.pack('>IIBBBBB', 2, 2, 8, 2, 0, 0, 0)
    blue, white = b'\x13\x42\xa2', b'\xff\xff\xff'
    pixels = b'\x00' + blue + white + b'\x00' + white + blue
    return (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', header)
            + chunk(b'IDAT', zlib.compress(pixels)) + chunk(b'IEND', b''))


def mcp(cli, root, source, calls):
    # communicate() bounds the entire exchange and works on Windows pipes.
    version = '2025-06-18'
    hello = {'protocolVersion': version, 'capabilities': {},
             'clientInfo': {'name': 'verify-wish', 'version': '1'}}
    messages = [{'id': 1, 'method': 'initialize', 'params': hello},
                {'method': 'notifications/initialized'},
                {'id': 2, 'method': 'tools/list', 'params': {}}]
    for i, (name, args, _) in enumerate(calls, 3):
        messages.append({'id': i, 'method': 'tools/call', 'params': {'name': name, 'arguments': args}})
    payload = b''.join(json.dumps({'jsonrpc': '2.0', **msg}).encode() + b'\n' for msg in messages)
    offers = root.parent / 'offers.json'
    observed = datetime.now(timezone.utc).isoformat()
    rows = [{'product': 'DEMO', 'bytes': 10**9, 'priceCents': cents, 'currency': 'CNY',
             'url': 'https://example.invalid/item', 'observed': observed} for cents in [200, 100]]
    rows.append(dict(rows[0], observed='2001-01-01T00:00:00Z'))
    offers.write_text(json.dumps(rows), encoding='utf-8')
    raw = run([cli, 'mcp', '--root', root, '--inventory', source, '--offers', offers], payload)
    replies = [json.loads(line) for line in raw.splitlines()]
    check(len(replies) == len(calls) + 2, 'Unexpected number of MCP responses')
    for i, reply in enumerate(replies, 1):
        check(reply.get('id') == i and reply.get('jsonrpc') == '2.0' and 'result' in reply,
              f'Invalid MCP response {i}')
    check(replies[0]['result']['protocolVersion'] == version, 'MCP handshake failed')
    tools = replies[1]['result']['tools']
    allowed = {'sources', 'smart', 'surface_start', 'surface_report', 'surface_import', 'surface_verify', 'surface_audit',
               'task_list', 'task_status', 'task_wait', 'task_cancel', 'task_pause', 'task_resume', 'compare', 'grade',
               'grade_calibrate', 'wish_plan', 'wish_candidates', 'storage_summary'}
    check({t['name'] for t in tools} == allowed, 'Review MCP tool boundary before changing allowlist')
    for tool in tools:
        schema = tool['inputSchema']
        check(schema.get('additionalProperties') is False and
              not any(k in json.dumps(schema).lower() for k in ('password', 'passphrase', 'secret')),
              f'Unexpected credentials or open schema for {tool["name"]}')
    results = []
    for (name, _, success), reply in zip(calls, replies[2:]):
        result = reply['result']
        body = result['structuredContent']
        check(result['isError'] == (not success) and ('error' in body) != success,
              f'MCP {name} expected success={success}')
        check(json.loads(result['content'][0]['text']) == body, f'MCP {name} output disagreement')
        results.append(body.get('data'))
    return results


def check_mcp(cli, root, source, cold, hot):
    screenshot = png()
    (root / 'proof.png').write_bytes(screenshot)
    (root / 'scan.txt').write_text('HD Tune Pro: DEMO Error Scan\nDamaged Blocks: 0.0 %\n',
                                    encoding='utf-8')
    previous_year = datetime.now().year - 1
    plan, inventory, _, _, _, imported = mcp(cli, root, source, [
        ('wish_plan', {'request': '我的D盘误删了几份报表，大概是年报主体，在去年创建的'}, True),
        ('storage_summary', {'directories': [1], 'days': 180}, True),
        ('storage_summary', {'directories': [2], 'days': 180}, False),
        ('storage_summary', {'directories': [1], 'load': True}, False),
        ('wish_recover', {}, False),
        ('surface_import', {'batch': 'proof', 'files': ['scan.txt', 'proof.png'],
                            'attach': ['2=1']}, True),
    ])
    check(plan['kind'] == 'recover' and plan['driveHint'] == 'D:'
          and plan['createdYear'] in (previous_year, datetime.now().year - 1)
          and '年报' in plan['keywords'] and 'xlsx' in plan['extensions'], 'Incorrect annual report plan')
    check(inventory['recommendations'] and 'load' not in inventory, 'Unexpected MCP load or missing advice')
    check(inventory['files'] == 2 and inventory['coldFiles'] == 1
          and inventory['coldBytes'] == len(cold) and inventory['bytes'] == len(cold) + len(hot),
          'Incorrect MCP storage totals')
    check([q['priceCents'] for q in inventory['quotes']] == [100, 200] and inventory['ignored'] == 1,
          'MCP quote sorting or freshness error')
    encoded = json.dumps(inventory, ensure_ascii=False)
    for marker in (source.name, 'restricted-', 'file-list-marker', '"path"', '"cold"', '"identity"'):
        check(marker not in encoded, 'Storage summary exposed private inventory')
    check(imported['status'] == 'complete' and len(imported['items']) == 2, 'Screenshot import failed')
    shot = imported['items'][1]
    check(shot['screenshot']['relatedRecord'] == 1
          and shot['screenshot']['provenance'] == 'user-supplied-unverified'
          and 'grade' not in shot and 'errors' not in shot['external'] and not shot.get('nativeMatches'),
          'Screenshot association produced unverified claims')
    archived = root / 'proof' / '002' / 'original.bin'
    check(archived.read_bytes() == screenshot and shot['sha256'] == hashlib.sha256(screenshot).hexdigest(),
          'Screenshot bytes or digest changed')
    check('002/view.png' in (root / 'proof' / 'summary.html').read_text(encoding='utf-8'),
          'Missing screenshot preview')
    request = {'batch': 'proof', 'sha256': imported['indexSHA256']}
    result, = mcp(cli, root, source, [('surface_verify', request, True)])
    check(result['pinned'] and result['intact'], 'Archive did not match its independent digest')
    archived.write_bytes(screenshot + b'x')
    changed, = mcp(cli, root, source, [('surface_verify', request, False)])
    check(changed and not changed['intact'] and changed['problems'], 'Modified screenshot accepted')


def check_recovery(cli, work):
    """Use the real CLI on a small FAT16 image with indistinguishable display names."""
    sector = 512
    img = bytearray(10000 * sector)
    struct.pack_into('<HBHBHHBH', img, 11, sector, 1, 1, 2, 512, 10000, 0, 40)
    struct.pack_into('<H', img, 510, 0xAA55)
    # Two deleted namesakes, one active file, another year, one missing date.
    year = datetime.now().year - 1
    for i, created in enumerate((year, year, year, year - 2, None)):
        cluster = i + 2
        for fat in (1, 41):
            struct.pack_into('<H', img, fat * sector + cluster * 2, 0xFFFF)
        longname = 81 * sector + i * 64
        name = '经营年报.csv'.encode('utf-16le')
        img[longname] = 0x41 if i == 2 else 0xE5
        img[longname + 11] = 0x0F
        img[longname + 1:longname + 11] = name[:10]
        img[longname + 14:longname + 14 + len(name) - 10] = name[10:]
        entry = longname + 32
        img[entry:entry + 11] = b'AREPORT CSV'
        if i != 2:
            img[entry] = 0xE5
        img[entry + 11] = 0x20
        if created:
            struct.pack_into('<H', img, entry + 16, (created - 1980) << 9 | 6 << 5 | 15)
        struct.pack_into('<HHI', img, entry + 24, (year - 1980) << 9 | 12 << 5 | 10, cluster, sector)
        offset = (113 + i) * sector
        img[offset:offset + sector] = bytes([65 + i]) * sector
    image, report, review = work / 'source.img', work / 'scan.json', work / 'review.json'
    image.write_bytes(img)
    request = f'我的D盘误删了几份报表，大概是年报主体，在{year}年创建的'
    raw = run([cli, 'wish', 'find', '--source', image, '--report', report, '--text', request])
    review.write_bytes(raw)
    parsed = json.loads(raw)
    check(parsed['matchCount'] == 2 and parsed['alternativeCount'] == 1,
          'Deleted file or creation date filtering failed')
    first, second = parsed['matches']
    check(first['name'] == second['name'] and first['id'] != second['id'], 'Ambiguous namesake IDs')
    out = work / 'restored-reports'
    cmd = [cli, 'wish', 'recover', '--source', image, '--report', report,
           '--review', review, '--approve', parsed['digest'], '--id', second['id'], '--output', out]
    evidence = json.loads(run([cli, 'wish', 'content', '--source', image, '--report', report,
                               '--review', review, '--approve', parsed['digest'], '--id', first['id'],
                               '--id', second['id'], '--term', 'BBBBB']))
    check(evidence['matched'] == 1 and evidence['results'][0]['id'] == second['id']
          and not out.exists(), 'Content review selected the wrong file or created output')
    parsed['matches'][1]['name'] = 'changed'
    review.write_text(json.dumps(parsed), encoding='utf-8')
    run(cmd, success=False)
    check(not out.exists(), 'A tampered review created recovery output')
    review.write_bytes(raw)
    result = json.loads(run(cmd))
    recovered = [f.read_bytes() for f in out.rglob('*.csv')]
    check(recovered == [b'B' * sector] and result['summary']['success'] == 1
          and (out / 'selection.json').is_file() and (out / 'manifest.json').is_file()
          and image.read_bytes() == img, 'Unexpected recovery result or changed source')


def check_archive(cli, work, source, cold, hot):
    targets = [work / f'local-part-{n}' for n in range(3)]
    parts = [arg for directory in targets for arg in ('--part', directory)]
    selection = ['--dir', source, '--days', '180', *parts]
    review = json.loads(run([cli, 'wish', 'storage', *selection]))
    inv = review['inventory']
    check(inv['files'] == 2 and inv['coldFiles'] == 1 and inv['coldBytes'] == len(cold)
          and len(inv['cold']) == 1 and inv['cold'][0]['sha256'] == hashlib.sha256(cold).hexdigest(),
          'Cold file selection mismatch')
    password = secrets.token_hex(32).encode() + b'\n'
    archive = [cli, 'wish', 'archive', *selection, '--password-stdin', '--approve']
    run([*archive, '0' * 64], password, success=False)
    check(not any(d.exists() for d in targets), 'Unapproved archive created output')
    result = json.loads(run([*archive, review['approval']], password))
    check(result['files'] == 1 and result['bytes'] == len(cold) and len(result['parts']) == 3,
          'Invalid encrypted archive receipt')
    for directory, part in zip(targets, result['parts']):
        encrypted = (directory / 'archive.dr3').read_bytes()
        check(hashlib.sha256(encrypted).hexdigest() == part['sha256'] and len(encrypted) == part['bytes'],
              'Encrypted part did not match receipt')
        check(b'file-list-marker' not in encrypted and b'restricted-' not in encrypted,
              'Encrypted part contains plaintext')
    verify = [cli, 'wish', 'verify', *parts, '--password-stdin']
    run(verify, secrets.token_hex(32).encode() + b'\n', success=False)
    receipt = json.loads(run(verify, password))
    check(receipt == result, 'Verification receipt changed')
    config = work / 'webdav.json'
    config.write_text(json.dumps({'targets': [
        {'url': f'https://dav{n}.example/archive/', 'authEnv': f'DR_DAV_DEMO{n}', 'createOnly': True}
        for n in range(1, 4)
    ]}), encoding='utf-8')
    publish = [cli, 'wish', 'publish', *parts, '--config', config, '--password-stdin']
    preview = json.loads(run(publish, password))
    check(preview['status'] == 'preview' and len(preview['approval']) == 64
          and [p['sha256'] for p in preview['parts']] == [p['sha256'] for p in receipt['parts']],
          'WebDAV preview does not match the verified archive')
    run([*publish, '--approve', '0' * 64], password, success=False)
    destination = work / 'restored'
    restored = json.loads(run([cli, 'wish', 'restore', *parts, '--output', destination, '--password-stdin'],
                              password))
    check(restored == result, 'Restore receipt changed')
    files = {p.relative_to(destination).as_posix(): p.read_bytes() for p in destination.rglob('*')
             if p.is_file()}
    check(files == {'source-001/reports/restricted-cold.xlsx': cold}, 'Unexpected restored file set')
    check((source / 'reports' / 'restricted-cold.xlsx').read_bytes() == cold
          and (source / 'restricted-hot.txt').read_bytes() == hot, 'Source data changed')
    alternate = [arg for n in range(3) for arg in ('--part', work / f'redundant-{n}')]
    scope = ['--dir', source, '--days', '180', *alternate]
    normal = json.loads(run([cli, 'wish', 'storage', *scope]))
    two = json.loads(run([cli, 'wish', 'storage', *scope, '--redundant']))
    check(two['approval'] != normal['approval'], 'Redundancy not bound to approval')
    write = [cli, 'wish', 'archive', *scope, '--redundant', '--password-stdin', '--approve']
    run([*write, normal['approval']], password, success=False)
    new = json.loads(run([*write, two['approval']], password))
    check(new['requiredParts'] == 2, 'Redundancy not enabled')
    run([cli, 'wish', 'verify', *parts[:4], '--password-stdin'], password, success=False)
    recovered = work / 'from-two'
    run([cli, 'wish', 'restore', *alternate[:2], *alternate[4:], '--password-stdin',
         '--output', recovered], password)
    check((recovered / 'source-001/reports/restricted-cold.xlsx').read_bytes() == cold,
          'Two-part restore did not match source')
    damaged = targets[1] / 'archive.dr3'
    data = damaged.read_bytes()
    damaged.write_bytes(data[:-1] + bytes([data[-1] ^ 1]))
    run(verify, password, success=False)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path, help='path to data-recovery-cli executable')
    cli = parser.parse_args().binary.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix='wish-check-') as tmp:
        work = Path(tmp).resolve()
        root, source = work / 'reports', work / 'private-fixture'
        root.mkdir()
        (source / 'reports').mkdir(parents=True)
        cold, hot = b'file-list-marker: annual\n' * 4096, b'file-list-marker: current'
        selected = source / 'reports' / 'restricted-cold.xlsx'
        selected.write_bytes(cold)
        old = time.time() - 365 * 86400
        os.utime(selected, (old, old))
        (source / 'restricted-hot.txt').write_bytes(hot)
        check_mcp(cli, root, source, cold, hot)
        histories = [work / 'day-1', work / 'day-2']
        for dest in histories:
            observation = json.loads(run([cli, 'wish', 'monitor', '--dir', source, '--output', dest]))
            check(observation['samples'] == 1, 'Missing observation')
        trend = json.loads(run([cli, 'wish', 'trend', '--history', histories[0], '--history', histories[1]]))
        check(trend['samples'] == 2 and not trend['projected'] and trend['changeBytes'] == 0,
              'Unexpected extrapolation from consecutive observations')
        check_recovery(cli, work)
        check_archive(cli, work, source, cold, hot)
    print('PASS wish: MCP permissions, plan, selected FAT16 recovery and content, private totals, monitoring, dated offers, screenshot evidence, encrypted 2/3 and 3/3 round trips, publish preview')


if __name__ == '__main__':
    main()
