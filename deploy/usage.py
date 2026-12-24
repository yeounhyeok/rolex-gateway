#!/usr/bin/python3 -I
"""Compare two Telegram windows using verified per-request counters only."""
import argparse
from collections import defaultdict
from contextlib import closing
from pathlib import Path
import json
import sqlite3
from statistics import median
import time


def counters(slot, raw):
    try:
        data = json.loads(raw)
        if slot == 'codex':
            data = data['turn']
            total, read, out = (data[k] for k in ('inputTokens', 'cachedInputTokens', 'outputTokens'))
            fields = (total, read, out)
        else:
            if slot == 'agy' and data.get('agy_version') != 2:
                return
            fields = tuple(data[k] for k in ('input_tokens','cache_creation_input_tokens',
                                            'cache_read_input_tokens','output_tokens'))
            base, write, read, out = fields
            total = base + write + read
        if any(type(x) is not int or not 0 <= x <= 1<<50 for x in fields):
            return
        if total > 0 and out > 0 and total >= read:
            return total-read, read, out
    except (KeyError, TypeError, AttributeError, ValueError):
        return


def report(db, hours, now, by_mode=False):
    # No prompts, replies, chat identifiers, model requests or transcript scans.
    period = hours * 3600
    cohorts = defaultdict(lambda: [[], []])
    skipped = [0,0]
    partial = [[0,0],[0,0]]
    has_new = db.execute("SELECT 1 FROM sqlite_master WHERE type='table' AND name='turn_metrics'").fetchone()
    fields = 'm.tools,m.elapsed_ms,m.mode,m.corrected' if has_new else 'NULL,NULL,NULL,NULL'
    join = 'LEFT JOIN turn_metrics m USING(seq)' if has_new else ''
    sql = f"""SELECT i.created,(i.job<>0 OR i.cmd='/job'),t.slot,a.label,u.stats,{fields}
        FROM inbox i JOIN turn_account t USING(seq) JOIN outbox o USING(seq)
        LEFT JOIN answer_models a USING(seq) LEFT JOIN usage u USING(seq) {join}
        WHERE i.created>=? AND i.created<? AND i.state='done' AND o.state='sent'"""
    bounds = (now-2*period,now)
    for at,job,slot,label,raw,tools,elapsed,mode,corrected in db.execute(sql,bounds):
        idx = int(at >= now-period)
        count = counters(slot,raw)
        if not count:
            skipped[idx] += 1
            continue
        sample = (*count,tools,elapsed,mode,corrected)
        cohorts['all'][idx].append(sample)
        model = label or ('Claude' if slot.startswith('Claude-') else slot)+' (unverified)'
        group = model + (' / job' if job else ' / chat')
        if by_mode:
            group += ' / ' + (mode or 'unmeasured')
        cohorts[group][idx].append(sample)
        if slot in ('Claude-1-new', 'Claude-2-new'):
            cohorts['subscription ' + slot.split('-')[1]][idx].append(sample)
    for at, fresh in db.execute("""SELECT i.created,p.fresh FROM partial_usage p
          JOIN inbox i USING(seq) WHERE i.created>=? AND i.created<?""",bounds):
        window = partial[int(at>=now-period)]
        window[0] += 1
        window[1] += fresh
    return cohorts, skipped, partial


def summarize(data):
    if not data:
        return {}
    fresh = sorted(row[0] for row in data)
    read = sum(r[1] for r in data)
    total = sum(fresh)+read
    n = len(data)
    result = dict(n=n, fresh=sum(fresh), input=total, output=sum(r[2] for r in data),
                  hit=round(100*read/total,2), avg=round(sum(fresh)/n),
                  p50=round(median(fresh)), p90=fresh[(9*n-1)//10])
    measured = [r for r in data if r[3] is not None]
    if measured:
        result.update(observed=len(measured), tools=round(sum(r[3] for r in measured)/len(measured),1),
                      seconds=round(median(r[4] for r in measured)/1000,1),
                      handoffs=sum(r[5] in ('idle','pressure') for r in measured),
                      corrected=sum(r[6] for r in measured))
    return result


def regressions(a,b):
    # A warning is an investigation prompt. Never change a provider or job here.
    if min(a.get('n',0),b.get('n',0)) < 12:
        return []
    alerts = []
    if b['p50'] > max(a['p50']*1.25,a['p50']+2000):
        alerts.append('fresh')
    if b['hit'] < a['hit']-5:
        alerts.append('cache')
    if min(a.get('observed',0),b.get('observed',0)) >= 12:
        if b['tools'] > max(a['tools']*1.3,a['tools']+2):
            alerts.append('tools')
        if b['seconds'] > max(a['seconds']*1.5,a['seconds']+10):
            alerts.append('time')
        if b['corrected']/b['observed'] > a['corrected']/a['observed']+0.1:
            alerts.append('corrections')
    return alerts


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--hours',type=int,default=24)
    p.add_argument('--watch',action='store_true',help='totals and changes worth checking only')
    p.add_argument('--by-mode',action='store_true',help='split model totals by resume and handoff mode')
    args = p.parse_args()
    if not 1<=args.hours<=24*90:
        p.error('hours must be between 1 and 2160')
    uri = (Path.home()/'.rolex/rolex.db').as_uri()+'?mode=ro'
    now = int(time.time())
    with closing(sqlite3.connect(uri,uri=True,timeout=3)) as db:
        db.execute('PRAGMA query_only=ON')
        db.execute('BEGIN')
        cohorts, skipped, partial = report(db,args.hours,now,args.by_mode)
    print(f'ROLEX previous/current {args.hours}h · received before {now} · unmetered {skipped} · interrupted [n,fresh] {partial}')
    for key,(previous,current) in sorted(cohorts.items(),key=lambda r:r[0]!='all'):
        a,b = summarize(previous),summarize(current)
        aggregate = key == 'all' or key.startswith('subscription ')
        warnings = [] if aggregate else regressions(a,b)
        if args.watch and not aggregate and not warnings:
            continue
        print(key, ('CHECK '+','.join(warnings)) if warnings else '')
        for when,values in [('before',a),('recent',b)]:
            if values:
                print(when,' '.join(f'{k}={v}' for k,v in values.items()))


if __name__=='__main__':
    main()
