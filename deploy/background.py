"""Run a foreground command independently of the Telegram worker.

Usage: background.py REQUEST 'handoff' -- executable [args...]
Example: background.py 42 'Check metrics.json and summarize accuracy' -- python3 train.py
Use the current ROLEX request number. Give the next agent exact artifact paths,
the goal and when to stop. For a pipeline use bash -o pipefail -c '...'.
Use absolute paths or the current working directory. Set environment variables
in a private script. Do not put credentials in arguments. For remote training,
wait for actual completion (e.g. ssh host 'cd ... && python3 train.py').
The command receives no terminal. Output goes to ~/.rolex/background/JOB/output.log.
The same chat receives one follow-up on exit. Use /jobs and /stop JOB.
"""
import hashlib
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import time


def connect(root):
    db = sqlite3.connect((root/'rolex.db').as_uri()+'?mode=rw', uri=True, timeout=15)
    db.execute('PRAGMA foreign_keys=ON')
    # Older versions of system Python link against SQLite before unixepoch().
    db.create_function('unixepoch', 0, lambda: int(time.time()))
    return db


def reserve(root, parent, after, args):
    db = connect(root)
    cwd = os.getcwd()
    spec = json.dumps([cwd, args], ensure_ascii=False)
    token = hashlib.sha256(f'{parent}:{spec}'.encode()).hexdigest()[:32]
    with db:
        db.execute('BEGIN IMMEDIATE')
        source = db.execute("""SELECT bot,scope,src,coalesce(b.anchor,nullif(i.job,0),i.seq)
             FROM inbox i LEFT JOIN background b ON b.seq=i.job
             WHERE i.seq=? AND state='running' AND cmd IN ('','/job','/continue','/skill')
             AND EXISTS(SELECT 1 FROM turn_account t WHERE t.seq=i.seq)""", (parent,)).fetchone()
        if not source:
            raise SystemExit('no active ROLEX request')
        old = db.execute('SELECT seq FROM background WHERE token=?', (token,)).fetchone()
        if old:
            raise SystemExit(f'Already registered #{old[0]}. Check /jobs. Do not relaunch.')
        bot, scope, src, anchor = source
        seq = db.execute('SELECT max(seq)+1 FROM inbox').fetchone()[0]
        db.execute("""INSERT INTO inbox(seq,bot,uid,scope,job,cmd,body,src,state)
             VALUES(?,?,?,?,?,'/job',?,?,'background')""",
                   (seq, bot, -seq, scope, seq, after, src))
        db.execute('INSERT INTO background(seq,parent,anchor,token) VALUES(?,?,?,?)',
                   (seq, parent, anchor, token))
        work = root/'background'/str(seq)
        work.mkdir(mode=0o700, parents=True)
        with (work/'command.json').open('x') as f:
            f.write(spec)
    return seq, token


def launch(root, parent, after, args):
    seq, token = reserve(root, parent, after, args)
    unit = f'rolex-bg-{token}'
    cmd = ['systemd-run', '--user', '--quiet', '--collect', '--unit='+unit,
           '-p', 'UMask=0077', '-p', 'NoNewPrivileges=yes', '-p', 'LimitCORE=0',
           '-p', 'KillMode=control-group', '-p', 'TimeoutStopSec=20',
           '/usr/bin/python3', '-B', str(Path(__file__).resolve()), '_run', str(seq), token]
    try:
        subprocess.run(cmd, check=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        # A timeout may race a successful launch. Only the gateway reconciles it.
        raise SystemExit(f'Launch unconfirmed #{seq}. Check /jobs. Do not relaunch.')
    print(f'#{seq} · 백그라운드 등록 · /stop {seq} · 종료 후 자동 후속 처리')


def run(root, seq, token):
    db = connect(root)
    with db:
        claimed = db.execute("""UPDATE background SET started=unixepoch()
            WHERE seq=? AND token=? AND started IS NULL AND closed IS NULL
            AND EXISTS(SELECT 1 FROM inbox WHERE seq=? AND state='background')""",
                             (seq, token, seq)).rowcount
    if claimed != 1:
        return
    work = root/'background'/str(seq)
    path = work/'command.json'
    code = 126
    try:
        cwd, args = json.loads(path.read_text())
        path.unlink()
        env = {'HOME':str(Path.home()), 'LANG':'C.UTF-8', 'PATH':str(Path.home()/'.local/bin')+
               ':/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin'}
        for k in ('XDG_RUNTIME_DIR','SSH_AUTH_SOCK'):
            if os.getenv(k):
                env[k] = os.environ[k]
        with (work/'output.log').open('xb') as output:
            code = subprocess.run(args, cwd=cwd, stdin=subprocess.DEVNULL, stdout=output,
                                  stderr=subprocess.STDOUT, env=env).returncode
    except (OSError, ValueError):
        pass
    with db:
        db.execute('UPDATE background SET result=? WHERE seq=? AND token=? AND closed IS NULL',
                   (code, seq, token))


if __name__ == '__main__':
    os.umask(0o077)
    base = Path.home()/'.rolex'
    argv = sys.argv[1:]
    if len(argv) == 3 and argv[0] == '_run':
        run(base, int(argv[1]), argv[2])
    elif len(argv) >= 4 and argv[0].isdigit() and argv[2] == '--' and 1 <= len(argv[1].strip()) <= 4000:
        launch(base, int(argv[0]), argv[1], argv[3:])
    else:
        print(__doc__)
        sys.exit(0 if argv == ['--help'] else 2)
