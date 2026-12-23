"""Run a foreground command independently of the Telegram worker.

Usage: background.py REQUEST 'handoff' [options] -- executable [args...]
  --steps N                Run N ordered steps, stopping on the first failure.
  --until N --interval S   Read-only check, at most N attempts. Exit 75 means
                           pending. Exit 0 means ready. Any other code stops.
  --interval S             Seconds between calls. Required (>0) for --until.
  --notify                 On success send just a fixed receipt, no model.
                           Failures and exhausted checks still need judgment.
  --title TEXT             Short public status label, e.g. 'GPU 재측정'.
                           Do not include private instructions or file names.
  --eta-seconds N          Estimated command duration from measured work.
                           Omit when the timing is unknown.
Each call gets ROLEX_STEP (1-based), ROLEX_STEPS and ROLEX_JOB. Use --steps
only for intended repeats, never to retry a side effect. Combine known stages
in a script. Use --until only for read-only probes. No waiting model calls.
Example: background.py 42 'Check metrics.json and summarize accuracy' -- python3 train.py
Example: background.py 42 'Verify the last result' --steps 3 -- ./step.sh
Use the current ROLEX request number. Give the next agent exact artifact paths,
the goal and when to stop. For a pipeline use bash -o pipefail -c '...'.
Use absolute paths or the current working directory. Set environment variables
in a private script. Do not put credentials in arguments. For remote training,
wait for actual completion (e.g. ssh host 'cd ... && python3 train.py').
The command receives no terminal. Output goes to ~/.rolex/background/JOB/output.log.
The same chat receives one follow-up or receipt on exit. Use /jobs and /stop JOB.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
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


def reserve(root, parent, after, args, policy=None):
    db = connect(root)
    cwd = os.getcwd()
    spec = json.dumps([cwd, args], ensure_ascii=False)
    token = hashlib.sha256(f'{parent}:{spec}'.encode()).hexdigest()[:32]
    with db:
        db.execute('BEGIN IMMEDIATE')
        cols = {row[1] for row in db.execute('PRAGMA table_info(inbox)').fetchall()}
        has_session = 'session' in cols
        sess_expr = 'i.session' if has_session else 'i.scope'
        source = db.execute(f"""SELECT bot,scope,{sess_expr},src,i.job,coalesce(b.anchor,nullif(i.job,0),i.seq)
             FROM inbox i LEFT JOIN background b ON b.seq=i.seq
             WHERE i.seq=? AND state='running' AND cmd IN ('','/job','/continue','/skill')
             AND EXISTS(SELECT 1 FROM turn_account t WHERE t.seq=i.seq)""", (parent,)).fetchone()
        if not source:
            raise SystemExit('no active ROLEX request')
        old = db.execute('SELECT seq FROM background WHERE token=?', (token,)).fetchone()
        if old:
            raise SystemExit(f'Already registered #{old[0]}. Check /jobs. Do not relaunch.')
        bot, scope, session, src, job, anchor = source
        # A second turn in the same chat may be looking at the same command.
        # BEGIN IMMEDIATE makes this check and registration indivisible.
        meta = db.execute("SELECT 1 FROM sqlite_master WHERE name='background_meta'").fetchone()
        signature = hashlib.sha256(spec.encode()).hexdigest()
        if meta:
            col = 'session' if has_session else 'scope'
            active = db.execute(f"""SELECT i.seq FROM background_meta m JOIN inbox i USING(seq)
                JOIN background b USING(seq) WHERE m.signature=? AND i.{col}=? AND b.closed IS NULL
                AND i.state='background' LIMIT 1""", (signature, session)).fetchone()
            if active:
                raise SystemExit(f'Already registered #{active[0]}. Report this job and finish. Do not relaunch.')
        seq = db.execute('SELECT max(seq)+1 FROM inbox').fetchone()[0]
        if has_session:
            db.execute("""INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
                 VALUES(?,?,?,?,?,?,'/job',?,?,'background')""",
                       (seq, bot, -seq, scope, session, job, after, src))
        else:
            db.execute("""INSERT INTO inbox(seq,bot,uid,scope,job,cmd,body,src,state)
                 VALUES(?,?,?,?,?,'/job',?,?,'background')""",
                       (seq, bot, -seq, scope, job, after, src))
        db.execute('INSERT INTO background(seq,parent,anchor,token) VALUES(?,?,?,?)',
                   (seq, parent, anchor, token))
        if meta:
            title = policy[4] if policy and len(policy)>4 else ''
            estimate = policy[5] if policy and len(policy)>5 else 0
            db.execute('INSERT INTO background_meta(seq,signature,title,estimate) VALUES(?,?,?,?)',
                       (seq, signature, title, estimate))
        if policy:
            db.execute('INSERT INTO background_policy(seq,mode,attempts,delay,notify) VALUES(?,?,?,?,?)',
                       (seq, *policy[:4]))
        work = root/'background'/str(seq)
        work.mkdir(mode=0o700, parents=True)
        with (work/'command.json').open('x') as f:
            f.write(spec)
    return seq, token


def launch(root, parent, after, args, policy=None):
    seq, token = reserve(root, parent, after, args, policy)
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
    finish = '성공 시 완료 알림' if policy and policy[3] else '종료 후 자동 후속 처리'
    print(f'#{seq} · 백그라운드 등록 · /stop {seq} · {finish}')
    print('지금 작업 번호와 현재 상태를 답하고 턴을 종료하세요. sleep·반복 조회·재등록 없이 ROLEX가 후속 처리를 맡습니다.')


def options(flags):
    parser = argparse.ArgumentParser(allow_abbrev=False)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--steps', type=int)
    mode.add_argument('--until', type=int)
    parser.add_argument('--interval', type=int, default=0)
    parser.add_argument('--notify', action='store_true')
    parser.add_argument('--title', default='')
    parser.add_argument('--eta-seconds', type=int, default=0)
    opt = parser.parse_args(flags)
    count = opt.until if opt.until is not None else opt.steps if opt.steps is not None else 1
    if not 1 <= count <= 2**31-1 or not 0 <= opt.interval <= 2**31-1:
        parser.error('invalid repeat count or interval')
    if opt.until is not None and not opt.interval:
        parser.error('--until requires a positive --interval')
    if opt.interval and opt.until is None and opt.steps is None:
        parser.error('--interval requires --steps or --until')
    if opt.title and (not re.fullmatch(r'[가-힣a-zA-Z0-9][가-힣a-zA-Z0-9 ()·.,+_-]{0,47}', opt.title)
                      or re.search(r'[a-zA-Z0-9_-]{24,}', opt.title)):
        parser.error('use a short public task title without paths or credentials')
    if not 0 <= opt.eta_seconds <= 2**31-1:
        parser.error('invalid estimate')
    if flags:
        return ('until' if opt.until is not None else 'steps', count, opt.interval, opt.notify,
                opt.title, opt.eta_seconds)


def execute(db, seq, args, cwd, env, output):
    policy = None
    if db.execute("SELECT 1 FROM sqlite_master WHERE name='background_policy'").fetchone():
        policy = db.execute('SELECT mode,attempts,delay FROM background_policy WHERE seq=?', (seq,)).fetchone()
    mode, count, delay = policy or ('steps', 1, 0)
    for step in range(1, count + 1):
        if step > 1 and delay:
            time.sleep(delay)
        if policy:
            # Stop may have arrived while a previous process finished, or
            # during the delay before systemd sends the termination signal.
            with db:
                updated = db.execute("""UPDATE background_policy SET step=? WHERE seq=?
                    AND EXISTS(SELECT 1 FROM inbox WHERE seq=? AND state='background')""",
                    (step, seq, seq)).rowcount
            if not updated:
                return None
            env.update(ROLEX_STEP=str(step), ROLEX_STEPS=str(count), ROLEX_JOB=str(seq))
        code = subprocess.run(args, cwd=cwd, stdin=subprocess.DEVNULL, stdout=output,
                              stderr=subprocess.STDOUT, env=env).returncode
        if (mode == 'until' and code != 75) or (mode == 'steps' and code != 0):
            break
    return code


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
            code = execute(db, seq, args, cwd, env, output)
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
    elif len(argv) >= 4 and argv[0].isdigit() and '--' in argv[2:-1] and 1 <= len(argv[1].strip()) <= 4000:
        sep = argv.index('--', 2)
        launch(base, int(argv[0]), argv[1], argv[sep+1:], options(argv[2:sep]))
    else:
        print(__doc__)
        sys.exit(0 if argv == ['--help'] else 2)
