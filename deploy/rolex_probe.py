#!/usr/bin/env python3
"""Run selected, fixed Linux status checks in one shell per explicit host."""
import argparse
import concurrent.futures
from pathlib import Path
import re
import shlex
import subprocess
import sys

# Do not collect command lines, environment, file contents or log bodies.
CHECKS = {
    "load": "cut -d' ' -f1-3 /proc/loadavg && awk '/^(MemTotal|MemAvailable|SwapFree):/{printf \"%s%.0fMiB\\n\", $1,$2/1024}' /proc/meminfo",
    "disk": "df -hP /",
    "gpu": "nvidia-smi --query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu --format=csv,noheader",
    "top": "ps -eo pid,comm,pcpu,rss --sort=-pcpu",
    "docker": "docker ps -a --format '{{.Names}} {{.Status}}'",
    "failed": "systemctl --failed --plain --no-legend --no-pager --no-ask-password",
}


def aliases():
    names = set()
    try:
        lines = (Path.home()/'.ssh/config').read_text().splitlines()
    except OSError:
        return names
    for line in lines:
        parts = shlex.split(line, comments=True)
        if parts and parts[0].lower() == 'host':
            names.update(v for v in parts[1:] if re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]{0,79}', v))
    return names


def script(checks, limit):
    parts = ['export LC_ALL=C', 'failed=0']
    for key in checks:
        # Save individual exit codes before shortening output. Avoid temporary
        # files and pipelines that would hide a failed docker or GPU query.
        lines = min(limit, 7) if key == "top" else limit
        parts.append(f"""printf '[{key}]\\n'
out=$({CHECKS[key]} 2>/dev/null)
rc=$?
if [ "$rc" != 0 ]; then
    echo "unavailable rc=$rc"
    failed=1
elif [ -z "$out" ]; then
    echo "(empty)"
else
    printf '%s\\n' "$out" | awk 'NR<={lines} {{print substr($0,1,180) (length($0)>180?"…":"")}} END {{if(NR>{lines}) print "+" NR-{lines} " more"}}'
fi""")
    return '\n'.join(parts + ['exit "$failed"\n'])


def probe(host, body):
    cmd = ['/bin/sh', '-s']
    if host != 'local':
        cmd = ['ssh', '-T', '-oBatchMode=yes', '-oStrictHostKeyChecking=yes',
               '-oClearAllForwardings=yes', '-oConnectTimeout=5', '--', host, 'sh -s']
    try:
        result = subprocess.run(cmd, input=body, capture_output=True, text=True,
                                errors='replace', timeout=15)
    except subprocess.TimeoutExpired:
        return 'timeout', False
    except OSError:
        return 'client unavailable', False
    text = ''.join(c for c in result.stdout if c == '\n' or c.isprintable()).strip()
    if result.returncode:
        text += f'\nfailed rc={result.returncode}'
    return text.strip(), result.returncode == 0


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('hosts', nargs='+', help='local or explicit ~/.ssh/config aliases')
    p.add_argument('-c', '--checks', default='load,disk', help=','.join(CHECKS))
    p.add_argument('--limit', type=int, default=8)
    args = p.parse_args(argv)
    hosts = list(dict.fromkeys(args.hosts))
    checks = list(dict.fromkeys(args.checks.split(',')))
    if len(hosts) > 8 or any(k not in CHECKS for k in checks) or not 1 <= args.limit <= 100:
        p.error('choose 1-8 hosts, named checks and a line limit of 1-100')
    if hosts != ['local'] and not set(hosts) <= aliases() | {'local'}:
        p.error('unknown SSH alias')
    body = script(checks, args.limit)
    success = True
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        for host, (out, ok) in zip(hosts, pool.map(lambda h: probe(h, body), hosts)):
            print(f'## {host}\n{out}')
            success &= ok
    return int(not success)


if __name__ == '__main__':
    sys.exit(main())
