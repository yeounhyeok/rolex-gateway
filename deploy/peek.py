#!/usr/bin/python3 -I
"""Bound a read-only command's first preview. Never store or execute the input."""
import re
import sys

HEAD, TAIL = 900, 900
PROBLEM = re.compile(r'(?i)\b(error|fatal|panic|failed|exception|traceback|denied|timeout|oom|warn(?:ing)?)\b|오류|실패|경고')


def preview(stream):
    # Bounded even for single-line JSON or an arbitrarily long log.
    first, last, alerts = '', '', []
    short = ''
    count = 0
    while True:
        data = stream.readline(4096)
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
        return short
    notes = ''.join(f'\n[진단 후보] {s}' for pos,s in alerts if pos < count-TAIL)
    return f'{first}\n[… 중간 {count-HEAD-TAIL:,}자 생략 · 필요하면 원본에서 범위 조회]{notes}\n[끝부분]\n{last}'


if __name__ == '__main__':
    sys.stdin.reconfigure(encoding='utf-8',errors='replace')
    sys.stdout.write(preview(sys.stdin))
