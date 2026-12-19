"""Test and queue a single-consumer update outside the current gateway unit."""
from pathlib import Path
import fcntl
import hashlib
import os
import json
import shutil
import re
import subprocess
import sys
import tempfile
import time
import activate

repo = Path(__file__).resolve().parent.parent
binary = repo/'bin/direct'
play = repo/'deploy/install.yml'
go = Path.home()/'.local/share/rolex/go1275/go/bin/go'


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def wait_ready(digest):
    while True:
        if sha(binary) != digest or 'digest: '+digest not in play.read_text():
            raise SystemExit('superseded update')
        try:
            activate.db_idle()
            activate.workers_idle()
            return
        except SystemExit as exc:
            if str(exc) != 'live requests in progress' and not str(exc).startswith('active child process'):
                raise
            time.sleep(5)


def apply(digest):
    wait_ready(digest)
    # activate.apply checks the digest, makes a backup, repeats the idle tests
    # and verifies the heartbeat. Never restart the unit from its own worker.
    while True:
        try:
            activate.apply(digest)
            return
        except SystemExit as exc:
            if str(exc) != 'live requests in progress' and not str(exc).startswith('active child process'):
                raise
            time.sleep(5)
            wait_ready(digest)


inputs = ('cmd', 'internal', 'go.mod', 'go.sum', 'deploy')
receipt = binary.parent/'tested-release.json'


def git(*args):
    return subprocess.check_output(['git', *args], cwd=repo)


def sources():
    # Include new files during preparation. No prompts, credentials or mutable runtime data.
    names = git('ls-files','-co','--exclude-standard','-z','--',*inputs).split(b'\0')
    result = {}
    for name in sorted(filter(None, names)):
        path = repo/os.fsdecode(name)
        if path.is_symlink():
            raise SystemExit('unexpected source symlink')
        if path.is_file():
            result[os.fsdecode(name)] = sha(path)
    return result


def prepare():
    binary.parent.mkdir(exist_ok=True)
    original = sources()
    # Strip opt-in flags for live calls, even when inherited from a developer shell.
    env = {k:v for k,v in os.environ.items() if not k.startswith('ROLEX_')}
    env.update(ROLEX_UNIT_TEST='yes', ROLEX_SKILLS_TEST='yes', PYTHONDONTWRITEBYTECODE='1')
    env['PATH'] = str(go.parent) + os.pathsep + env.get('PATH', os.defpath)
    with tempfile.TemporaryDirectory(dir=binary.parent) as tmp:
        output = Path(tmp)/'direct'
        for args in ([go,'vet','./...'], [go,'test','-count=1','./...'],
                     [sys.executable,'-B','-m','unittest','discover','-s','deploy'],
                     [go,'build','-trimpath','-buildvcs=false','-o',output,'./cmd/rolex']):
            subprocess.run(args,check=True,cwd=repo,env=env)
        digest=sha(output)
        new,n = re.subn(r'(?m)^    digest: [a-f0-9]{64}$', '    digest: '+digest, play.read_text())
        if n!=1 or sources()!=original:
            raise SystemExit('source changed during tests or unexpected playbook')
        stage_play=Path(tmp)/'install.yml'
        stage_play.write_text(new)
        original['deploy/install.yml']=sha(stage_play)
        proof=Path(tmp)/'receipt'
        proof.write_text(json.dumps(dict(digest=digest, files=original)))
        output.replace(binary)
        stage_play.replace(play)
        proof.replace(receipt)
    print('ROLEX tested',digest,flush=True)
    return digest


def checked_release(rev):
    if not re.fullmatch('[0-9a-f]{40}',rev) or git('rev-parse','HEAD').decode().strip()!=rev:
        raise SystemExit('release revision changed')
    if git('status','--porcelain','--untracked-files=all','--',*inputs):
        raise SystemExit('uncommitted release inputs')
    proof=json.loads(receipt.read_text())
    if (proof['digest']!=sha(binary) or 'digest: '+proof['digest'] not in play.read_text()
            or proof['files']!=sources()):
        raise SystemExit('run --prepare again, release inputs changed')
    return proof


def verify(digest):
    pid=subprocess.check_output(['systemctl','--user','show','--property=MainPID','--value',activate.r],text=True).strip()
    if (not pid.isdigit() or int(pid)<2 or sha(Path('/proc')/pid/'exe')!=digest
            or sha(activate.root/'direct')!=digest):
        raise SystemExit('running binary differs from release')
    for src,dst in [('rolex_ops.md','SKILL.md'),('rolex_ops_runtime.md','references/runtime.md')]:
        if sha(repo/'deploy'/src)!=sha(activate.root/'skills/devops/rolex-ops'/dst):
            raise SystemExit('installed operations skill differs from release')
    for helper in ('peek','usage'):
        if sha(repo/'deploy'/(helper+'.py'))!=sha(activate.root/helper):
            raise SystemExit('installed efficiency helper differs from release')
    login=Path.home()/'rolex_login.sh'
    if login.is_symlink() or login.stat().st_mode & 0o777 != 0o700 or sha(repo/'deploy'/login.name)!=sha(login):
        raise SystemExit('installed login helper differs from release')
    subprocess.run([sys.executable,'-B',activate.root/'health.py','--cron','--history'],check=True)
    subprocess.run([activate.root/'usage','--watch'],check=True)
    print('ROLEX verified',pid,digest,flush=True)


def in_gateway():
    return any('rolex.service' in line.split('/') for line in Path('/proc/self/cgroup').read_text().splitlines())


def release(rev):
    # A Telegram worker cannot drain the queue while waiting on its own job.
    if in_gateway():
        raise SystemExit('use --queue REQUEST COMMIT from a Telegram worker')
    proof=checked_release(rev)
    digest=proof['digest']
    wait_ready(digest)
    with tempfile.TemporaryDirectory(dir=binary.parent) as tmp:
        # Ansible can outlive a local edit. Install only the tested bytes.
        root=Path(tmp)
        for name,want in dict(proof['files'],**{'bin/direct':digest}).items():
            if not (name.startswith('deploy/') or name=='bin/direct'):
                continue
            dst=root/name
            dst.parent.mkdir(exist_ok=True,parents=True)
            shutil.copy2(repo/name,dst)
            if sha(dst)!=want:
                raise SystemExit('release changed during staging')
        checked_release(rev)
        env=dict(os.environ,USER=Path.home().name)
        subprocess.run(['ansible-playbook','-i','localhost,','-e','repo='+str(root),
                        root/'deploy/install.yml'],check=True,cwd=repo,env=env)
    verify(digest)
    print('ROLEX deployed',rev,flush=True)


def queue(parent,rev):
    import background
    proof=checked_release(rev)
    after=(f'ROLEX 배포 검증. 대상 커밋 {rev}, 빌드 {proof["digest"]}. '
           '종료 코드와 마지막 검증 결과, 실행 중인 해시와 수신 상태를 확인하고 원래 요청에 답하세요. '
           '실패하면 적용된 범위부터 확인하고 같은 배포를 자동 반복하지 마세요.')
    background.launch(activate.root,parent,after,
                      ['/usr/bin/python3','-B',str(Path(__file__).resolve()),'--release',rev])


def stage():
    digest=prepare()
    subprocess.run(['systemd-run','--user','--collect','--unit=rolex-update',
                    '/usr/bin/python3','-B',str(Path(__file__).resolve()),'--apply',digest],check=True)
    print('ROLEX staged',digest,flush=True)


if __name__=='__main__':
    os.umask(0o077)
    args=sys.argv[1:]
    with (activate.root/'stage.lock').open('a') as lock:
        fcntl.flock(lock,fcntl.LOCK_EX | (0 if args[:1] in (['--apply'],['--release']) else fcntl.LOCK_NB))
        if not args:
            stage()
        elif args==['--prepare']:
            prepare()
        elif len(args)==2 and args[0]=='--release':
            release(args[1])
        elif len(args)==3 and args[0]=='--queue' and args[1].isdigit():
            queue(int(args[1]),args[2])
        elif len(args)==2 and args[0]=='--apply' and re.fullmatch('[a-f0-9]{64}',args[1]):
            apply(args[1])
        else:
            raise SystemExit('stage.py [--prepare | --queue REQUEST COMMIT | --release COMMIT]')
