#!/usr/bin/python3 -I
"""Bound a read-only command's first preview. Never store or execute the input."""
import argparse
import hashlib
import re
import sys

HEAD, TAIL = 900, 900
PROBLEM = re.compile(r'(?i)\b(error|fatal|panic|failed|exception|traceback|denied|timeout|oom|warn(?:ing)?)\b|오류|실패|경고')


def preview(stream, cursor=None):
    # No persisted cursor or raw log. Verify the entire normalized prefix
    # before excluding it. Rotation, rewrite and truncation reset the preview.
    if cursor is not None:
        prefix = 0
        digest = hashlib.sha256()
        if cursor:
            match = re.fullmatch(r'(\d{1,18})-([a-f0-9]{24})', cursor)
            if not match:
                raise ValueError('invalid cursor')
            prefix = int(match[1])
        def read(limit):
            part = stream.readline(limit)
            digest.update(part.encode('utf-8'))
            return part
        size = 0
        while size < prefix:
            block = stream.read(min(65536, prefix-size))
            if not block:
                break
            digest.update(block.encode('utf-8'))
            size += len(block)
        reset = cursor and (size != prefix or digest.hexdigest()[:24] != match[2])
        if reset:
            # Consume the remainder even on a failed match to preserve pipefail.
            for block in iter(lambda: stream.read(65536), ''):
                pass
            return '[이전 로그와 불일치 · --cursor로 처음부터 확인하세요]'
        text, added = _window(read)
        if not added:
            text = '[변경 없음]' if cursor else '[빈 로그]'
        return f'{text}\n[다음 조회 --since {size+added}-{digest.hexdigest()[:24]}]'
    return _window(stream.readline)[0]


def _window(read):
    # Bounded even for single-line JSON or an arbitrarily long log.
    first, last, alerts = '', '', []
    short = ''
    count = 0
    while True:
        data = read(4096)
        if not data:
            break
        pos = count
        count += len(data)
        if count <= 2600:
            short += data
        if len(first) < HEAD:
            first += data[:HEAD-len(first)]
        last = (last + data)[-TAIL:]
        if count > HEAD and len(alerts) < 3:
            found = PROBLEM.search(data, max(0, HEAD-pos))
            if found:
                start = max(0, found.start()-60)
                excerpt = data[start:start+200].strip()
                if excerpt and all(a[1]!=excerpt for a in alerts):
                    alerts.append((pos+found.start(),excerpt))
    if count <= 2600:
        return short, count
    notes = ''.join(f'\n[진단 후보] {s}' for pos,s in alerts if pos < count-TAIL)
    return f'{first}\n[… 중간 {count-HEAD-TAIL:,}자 생략 · 필요하면 원본에서 범위 조회]{notes}\n[끝부분]\n{last}', count


if __name__ == '__main__':
    sys.stdin.reconfigure(encoding='utf-8',errors='replace')
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--cursor', action='store_true', help='print a marker for an append-only log')
    mode.add_argument('--since', metavar='MARKER', help='preview only new output after a verified prefix')
    args = parser.parse_args()
    try:
        sys.stdout.write(preview(sys.stdin, '' if args.cursor else args.since))
    except ValueError as exc:
        parser.error(str(exc))
