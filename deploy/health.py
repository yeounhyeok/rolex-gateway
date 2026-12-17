from pathlib import Path
import subprocess, time,sys
root=Path.home()/'.rolex'
for name,file in [('rolex','poll.ok'),('hermes-gateway','shared.ok')]:
    if name!='rolex' and '--legacy' not in sys.argv:continue
    pid=subprocess.check_output(['systemctl','--user','show',name+'.service','-p','MainPID','--value'],text=True).strip()
    marker=root/file
    if pid=='0' or not marker.is_file() or marker.read_text()!=pid or time.time()-marker.stat().st_mtime>55:
        raise SystemExit(name+' heartbeat stale or starting')
    print(name,'heartbeat OK')
