"""Real bridge + isolated SQLite + simulated CLIs. No model use or user configuration."""
import itertools
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

exe = str(Path(sys.argv[1]).resolve())
stub = str(Path(__file__).with_name('callback_agent.py').resolve())
sid = '10101010-1111-2222-3333-123456789012'
names = {'codex':'CODEX_THREAD_ID','agy':'ANTIGRAVITY_CONVERSATION_ID','claude':'CLAUDE_CODE_SESSION_ID'}


def env_for(directory, who=None):
    env = dict(HOME=str(directory), PATH='/usr/bin:/bin:/usr/sbin:/sbin', BRIDGE_HOME=str(directory/'data'),
               BRIDGE_CODEX=stub, BRIDGE_CLAUDE=stub, BRIDGE_AGY=stub, BRIDGE_TEST_BIN=exe)
    if who:
        env[names[who]] = sid
    return env


def cli(*args, who=None, stdin=None):
    return subprocess.check_output([exe,*args], cwd=root, env=env_for(root,who),
                                   text=True, input=stdin, timeout=15).strip()


def until(fn):
    end = time.monotonic()+20
    while time.monotonic()<end:
        if r:=fn():
            return r
        time.sleep(.06)
    raise AssertionError('timed out waiting for callback')


def status(tid):
    return json.loads(cli('status',tid))


def delivered(tid):
    t = status(tid)
    return t if t.get('delivery') not in ('pending','sending','ready','retrying','') else None


def mcp(who):
    return subprocess.Popen([exe,'mcp','--agent',who,'--allow-write'], cwd=root, env=env_for(root),
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)


def rpc(p, tool, **params):
    print(json.dumps(dict(id=next(ids), jsonrpc='2.0',method='tools/call',
                          params=dict(name=tool, arguments=params))),file=p.stdin,flush=True)
    data=json.loads(p.stdout.readline())['result']
    assert not data.get('isError'),data
    return json.loads(data['content'][0]['text'])


def close(p):
    p.stdin.close()
    assert p.wait(timeout=4)==0


def test_roundtrip(who, target, kind):
    (root/'price.py').write_text('def total(n, p): return n + p\n')
    # No session in MCP environment. Bind via the real originating shell.
    token=json.loads(cli('bind',who=who))['callback_key']
    p=mcp(who)
    try:
        submit=rpc(p,'delegate',agent=target,cwd=str(root),prompt='simulate-repair KEEP-PRIVATE',
                   auto_fix=True,callback_key=token,**{kind:True})
    finally:
        close(p)
    first=until(lambda:delivered(submit['task_id']))
    assert first['verdict']=='FAIL' and first['delivery']==('queued' if who=='codex' else 'resumed'),first
    tid=until(lambda:status(first['task_id']).get('next_task'))
    after=until(lambda:delivered(tid))
    assert after['verdict']=='PASS' and after['delivery']=='silent',after
    assert first['session_id']==after['session_id'] and first['spec']['prompt']==after['spec']['prompt']
    assert after['spec'][kind] and after['spec']['round']==2 and after['spec']['max_rounds']==3
    assert after['spec']['root_task']==first['task_id'] and after['spec']['previous_task']==first['task_id']
    assert after['spec']['check_note']=='fixed multiplication' and after['cycle_state']=='passed'
    assert len((root/'wakes').read_text().splitlines())==1
    assert (root/'price.py').read_text()=='def total(n, p): return n * p\n'
    assert not first['write'] and not after['write']
    print('✓',who,'→',target,kind,'→ owner wake → agent repair → same-session PASS, silent')


def test_live(who, target):
    hooks=Path(__file__).resolve().parents[1]/'integrations'/'hooks'
    config=json.loads((hooks/(who+'.json')).read_text())
    hook=(config['hooks']['Stop'][0]['hooks'][0] if who=='claude' else config['agent-bridge']['Stop'][0])
    assert hook['type']=='command' and hook['timeout']==1800
    local=root/'.local/bin'
    local.mkdir(parents=True)
    (local/'agent-bridge').symlink_to(exe)
    p=mcp(who)
    key=json.loads(cli('bind',who=who))['callback_key']
    ev={'session_id':sid} if who=='claude' else {'conversationId':sid,'terminationReason':'NO_TOOL_CALL'}
    try:
        task=rpc(p,'delegate',agent=target,cwd=str(root),prompt='fixture-wait',notify=True,callback_key=key)
        proc=subprocess.Popen(['/bin/sh','-c',hook['command']],cwd=root,env=env_for(root),stdin=subprocess.PIPE,
                              stdout=subprocess.PIPE,text=True)
        print(json.dumps(ev),file=proc.stdin,flush=True)
        proc.stdin.close()
        (root/'release').touch()
        assert proc.wait(timeout=10)==0
        reply=json.loads(proc.stdout.read())
        assert reply['decision']==('block' if who=='claude' else 'continue')
        assert task['task_id'] in reply['reason'] and 'KEEP-PRIVATE' not in reply['reason']
        assert not cli('hook',who,stdin=json.dumps(ev))
        assert status(task['task_id'])['delivery']=='hook'
        assert not (root/'wakes').exists()
        # An open client chooses to fix, then calls the MCP recheck tool.
        (root/'price.py').write_text('broken')
        job=rpc(p,'delegate',agent=target,cwd=str(root),prompt='simulate-repair',review=True,
                auto_fix=True,max_rounds=5,callback_key=key)
        reply=json.loads(cli('hook',who,stdin=json.dumps(ev)))
        assert 'recheck' in reply['reason'] and job['task_id'] in reply['reason']
        assert status(job['task_id'])['verdict']=='FAIL'
        (root/'price.py').write_text('def total(n, p): return n * p\n')
        nxt=rpc(p,'recheck',task_id=job['task_id'],prompt='fixed',callback_key=key)
        assert not cli('hook',who,stdin=json.dumps(ev))
        result=until(lambda:delivered(nxt['task_id']))
        assert result['verdict']=='PASS' and result['spec']['max_rounds']==5
        assert result['spec']['round']==2 and result['delivery']=='silent'
        assert not (root/'wakes').exists()
    finally:
        close(p)
    print('✓ live',who,'Stop hook, no duplicate resumption')


def test_limits():
    for text,expected in [('bad-result','limit'),('ambiguous','blocked')]:
        j=json.loads(cli('ask','agy','--review','--async','--auto-fix','--max-rounds','1',text,who='codex'))
        x=until(lambda:delivered(j['task_id']))
        assert x['cycle_state']==expected and not x.get('next_task')
    lines=(root/'wakes').read_text().splitlines()
    assert len(lines)==2 and all('recheck' not in l for l in lines)
    j=json.loads(cli('ask','agy','--review','--async','bad-result',who='codex'))
    t=until(lambda:status(j['task_id'])['state']=='completed' and status(j['task_id']))
    assert t['verdict']=='FAIL' and not t.get('delivery') and not t.get('cycle_state')
    print('✓ custom limit, conflicting verdicts and explicit-only activation')


def run(fn,*args):
    global root,ids
    ids=itertools.count(1)
    with tempfile.TemporaryDirectory(prefix='agent-bridge-check-') as tmp:
        root=Path(tmp).resolve()
        (root/'.bridge-callback-fixture').touch()
        fn(*args)
        # Wait for all temporary processes to relinquish the scheduler lock.
        import fcntl
        def stopped():
            with (root/'data/worker.lock').open('a') as f:
                try: fcntl.flock(f,fcntl.LOCK_EX|fcntl.LOCK_NB)
                except BlockingIOError: return False
            return True
        until(stopped)


def test_batch_and_cancel():
    jobs=json.loads(cli('ask-group','--agents','agy,claude,agy,claude,agy,claude','--notify','--async','hello',who='codex'))
    for task in jobs:
        assert until(lambda:delivered(task['task_id']))['delivery']=='queued'
    assert len((root/'wakes').read_text().splitlines())==len(jobs)
    held=json.loads(cli('ask','claude','--hold','--auto-fix','bad-result',who='codex'))
    follow=json.loads(cli('ask','agy','--async','--depends',held['task_id'],'--auto-fix','bad-result',who='codex'))
    cli('cancel',held['task_id'])
    assert until(lambda:delivered(held['task_id']))['delivery']=='silent'
    blocked=until(lambda:delivered(follow['task_id']))
    assert blocked['cycle_state']=='blocked' and blocked['delivery']=='queued'
    assert len((root/'wakes').read_text().splitlines())==len(jobs)+1
    print('✓ batch callbacks, silent cancellation and blocked dependencies')


if __name__=='__main__':
    for who,target in itertools.permutations(names,2):
        for kind in ('review','retest'):
            run(test_roundtrip,who,target,kind)
    for who in ('agy','claude'):
        run(test_live,who,'codex')
    run(test_limits)
    run(test_batch_and_cancel)
