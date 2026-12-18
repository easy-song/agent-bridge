"""Integration suite. Temporary private data and mock agents only."""
import concurrent.futures
import fcntl
import json
import os
import select
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

binpath = str(Path(sys.argv[1]).resolve())
stub = str(Path(__file__).with_name('agent.py').resolve())
temp = tempfile.TemporaryDirectory(prefix='bridge-test-')
root = Path(temp.name).resolve()
home = root / 'data'
env = dict(os.environ, BRIDGE_HOME=str(home), BRIDGE_CODEX=stub, BRIDGE_CLAUDE=stub,
           BRIDGE_AGY=stub, BRIDGE_FROM='user', BRIDGE_SESSION='')

def run(*args, ok=True, stdin=None):
    p = subprocess.run([binpath, *args], cwd=root, env=env, input=stdin, capture_output=True, text=True, timeout=10)
    assert (p.returncode == 0) == ok, (args, p.returncode, p.stdout[:300], p.stderr[:1000])
    return p.stdout.strip()

def call(*args):
    return json.loads(run(*args))

def wait_for(fn, limit=5):
    end = time.monotonic() + limit
    while not fn():
        assert time.monotonic() < end, 'condition did not become true'
        time.sleep(0.03)

def worker_idle():
    with (home / 'worker.lock').open('r+') as f:
        try:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return True
        except BlockingIOError:
            return False

def test_concurrent():
    def push(i):
        return call('ask', 'codex', '--async', f'item-{i}')['task_id']
    with concurrent.futures.ThreadPoolExecutor(max_workers=12) as pool:
        ids = list(pool.map(push, range(18)))
    for i, tid in enumerate(ids):
        assert call('wait', tid)['result'] == f'ok: item-{i}'
    messages = call('inbox')
    assert len(messages) == len(ids) and set(x['task_id'] for x in messages) == set(ids)
    wait_for(worker_idle)
    print('✓ 18 simultaneous submissions, one result each, worker exits')

def test_agents():
    jobs = call('ask-group', '--async', '--session', 'window-1', '小组测试')
    assert len(jobs) == 3 and len({t['group_id'] for t in jobs}) == 1
    for job in jobs:
        tid = job['task_id']
        t = call('wait', tid)
        assert t['session_id'] == t['agent'] + '-xyz', t
        assert t['result'].endswith('ok: 小组测试')
        ans = run('resume', tid, '--session', 'window-1', '继续')
        assert ans in ('ok: 继续', 'ACP ok: 继续')
        run('resume', tid, '--session', 'different', 'wrong owner', ok=False)
    assert not call('inbox')
    assert len(call('inbox', '--session', 'window-1', '--peek')) == 6
    assert len(call('inbox', '--session', 'window-1')) == 6
    assert run('ask-codex', '-', stdin='--flag-with-text') == 'ok: --flag-with-text'
    assert run('ask-codex', '--fallback', 'claude', 'fail-test') == 'ok: fail-test'
    run('ask-claude', 'log-flood', ok=False)
    assert len(call('status', call('status', '--limit', '1')[0]['task_id'])['error']) <= 8200
    for agent in ['codex','claude']:
        item=call('ask',agent,'--async','--ephemeral','one shot')
        assert 'session_id' not in call('wait',item['task_id'])
    run('ask-agy','--ephemeral','no',ok=False)
    print('✓ three protocols, continuation, owner routing, fallback, capped stderr')

def test_queue():
    held = call('ask-agy', '--hold', 'first')['task_id']
    child = call('ask-claude', '--async', '--depends', held, 'next')['task_id']
    assert call('status',child)['state']=='queued'
    call('approve', held)
    assert call('wait',child)['result']=='ok: next'
    slow = call('ask-codex', '--async', 'slow-test')['task_id']
    wait_for(lambda: call('status',slow).get('session_id'))
    child = call('ask-claude','--async','--depends',slow,'dependent')['task_id']
    call('cancel',slow)
    assert call('wait',slow)['state']=='canceled'
    assert call('wait',child)['state']=='blocked'
    run('ask-agy','--timeout','1s','slow-test',ok=False)
    assert call('pool')[0]['running']==0
    run('ask-claude','--write','--verify','/usr/bin/true','ok')
    run('ask-claude','--write','--verify','/usr/bin/false','fail',ok=False)
    retry = call('ask-codex','--async','--retries','1','fail-test')
    failure = call('wait',retry['task_id'])
    assert failure['state']=='failed' and failure['attempt']==2, failure
    print('✓ approvals, dependencies, cancel, timeout, local verification')

def test_callback():
    wait_for(worker_idle)
    env.update(BRIDGE_FROM='codex', BRIDGE_SESSION='11111111-2222-3333-4444-555555555555')
    try:
        for extra,verdict,delivery in [('', 'PASS','silent'),(' negative','FAIL','queued')]:
            job=call('ask-agy','--async','--retest','--notify','verdict-test'+extra)
            tid=job['task_id']
            assert call('wait',tid)['verdict']==verdict
            wait_for(lambda:call('status',tid).get('delivery')==delivery)
        assert (root/'receipts').read_text().count('agent-bridge')==1
        run('ask-agy','--session','wrong','--notify','no',ok=False)
        print('✓ retest verdicts, silent pass, scoped failure callback via mock CLI')
    finally: env.update(BRIDGE_FROM='user',BRIDGE_SESSION='')

def test_worktrees():
    repo = root / 'repo'
    repo.mkdir()
    def git(*args):
        subprocess.run(['git','-c','user.name=Test','-c','user.email=test@localhost','-c','commit.gpgsign=false',*args],cwd=repo,check=True,capture_output=True)
    git('init')
    (repo/'sample').write_text('a')
    git('add','sample')
    git('commit','-m','initial')
    tasks = call('ask-group','--cwd',str(repo),'--async','--write','--worktree','HEAD','group')
    for t in tasks:
        done = call('wait',t['task_id'])
        tree = Path(done['cwd'])
        assert done['state']=='completed' and (tree/'sample').read_text()=='a', done
        (tree/'tmp').write_text('dirty')
        run('cleanup-worktree', t['task_id'],ok=False)
        (tree/'tmp').unlink()
        run('cleanup-worktree', t['task_id'])
        assert not tree.exists()
    assert call('storage')['managed_worktrees']==0
    print('✓ isolated Git worktrees, dirty-file protection, cleanup')

    run('ask', 'codex', '--count', '21', '--async', 'too many', ok=False)
    run('pool', 'set', 'total', '21', ok=False)
    tasks = call('ask', 'codex', '--count', '20', '--cwd', str(repo), '--async',
                 '--write', '--worktree', 'HEAD', 'group of 20')
    assert len(tasks) == 20
    done = [call('wait', job['task_id']) for job in tasks]
    assert len({job['cwd'] for job in done}) == 20
    assert call('storage')['managed_worktrees'] == 20
    for job in done:
        assert job['state'] == 'completed', job
        run('cleanup-worktree', job['task_id'])
    assert call('storage')['managed_worktrees'] == 0
    print('✓ --count 20, distinct Git worktrees, explicit cleanup, 21 rejected')

def test_mcp():
    p = subprocess.Popen([binpath,'mcp','--agent','codex'],cwd=root,env=env,stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    def send(method,seq,**params):
        obj = dict(jsonrpc='2.0',method=method,params=params)
        if seq is not None: obj['id']=seq
        p.stdin.write(json.dumps(obj)+'\n')
        p.stdin.flush()
    def read():
        return json.loads(p.stdout.readline())
    try:
        send('initialize',1,protocolVersion='2025-06-18')
        assert read()['result']['serverInfo']['name']=='agent-bridge'
        send('notifications/initialized',None)
        send('tools/list',2)
        assert 'delegate' in {t['name'] for t in read()['result']['tools']}
        send('tools/call','a',name='delegate',arguments=dict(agent='agy',prompt='mcp request',cwd=str(root)))
        job = json.loads(read()['result']['content'][0]['text'])
        send('tools/call','b',name='status',arguments=dict(task_id=job['task_id'],wait_seconds=4))
        assert json.loads(read()['result']['content'][0]['text'])['result']=='ACP ok: mcp request'
        send('tools/call','c',name='inbox',arguments=dict(agent='claude',wait_seconds=3))
        send('ping',3)
        assert read()['id']==3
        send('notifications/cancelled',None, requestId='c')
        assert read()['error']['code']==-32800
        send('tools/call',4,name='delegate',arguments=dict(agent='agy',prompt='write',write=True))
        assert read()['result']['isError']
    finally:
        p.stdin.close()
        p.wait(timeout=5)
    print('✓ MCP initialize, tool dispatch, parallel ping, cancellation, default write gate')

def test_window_mail():
    # Multiple windows per CLI share one board but have separate addresses.
    count = 12
    ids = [f'mail-window-{i}' for i in range(count)]
    agents = ['codex', 'agy', 'claude'] * (count // 3)
    clients = []
    settings = dict(env, BRIDGE_HOME=str(root / 'mail'))

    def request(i, method, seq, **params):
        client = clients[i]
        req = dict(jsonrpc='2.0', method=method, params=params)
        if seq is not None:
            req['id'] = seq
        client.stdin.write(json.dumps(req) + '\n')
        client.stdin.flush()
        if seq is None:
            return
        assert select.select([client.stdout], [], [], 10)[0], (i, method, 'timeout')
        response = json.loads(client.stdout.readline())
        assert response.get('id') == seq and 'result' in response, response
        result = response['result']
        if method == 'tools/call':
            assert not result['isError'], result
            return json.loads(result['content'][0]['text'])
        return result

    def register(i):
        request(i, 'initialize', 1, protocolVersion='2025-06-18')
        request(i, 'notifications/initialized', None)
        info = request(i, 'tools/call', 2, name='session',
                       arguments=dict(action='register', cwd=str(root), name=ids[i]))
        assert info['session_id'] == ids[i] and info['agent'] == agents[i]

    def send(i):
        dest = (i + 1) % count
        request(i, 'tools/call', 3, name='send', arguments=dict(
            to_agent=agents[dest], to_session=ids[dest], content=ids[i]))

    def receive(i):
        messages = request(i, 'tools/call', 4, name='inbox', arguments={})
        assert len(messages) == 1, (i, messages)
        msg = messages[0]
        assert msg['content'] == msg['from_session'] == ids[i - 1]
        assert msg['to_session'] == ids[i] and msg['from_agent'] == agents[i - 1]
        assert request(i, 'tools/call', 5, name='inbox', arguments={}) == []

    try:
        for agent, sid in zip(agents, ids):
            clients.append(subprocess.Popen(
                [binpath, 'mcp', '--agent', agent, '--session', sid], cwd=root,
                env=settings, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True))
        with concurrent.futures.ThreadPoolExecutor(max_workers=count) as pool:
            for stage in (register, send, receive):
                list(pool.map(stage, range(count)))
        slots = request(0, 'tools/call', 6, name='pool', arguments={})
        assert all(not s['running'] and not s['queued'] for s in slots)
        print('✓ 12 concurrent MCP windows, directed delivery without consuming task slots')
        test_parallel_tasks(request)
    finally:
        for client in clients:
            client.stdin.close()
        for client in clients:
            client.wait(timeout=5)

def test_parallel_tasks(request):
    work = root / 'parallel'
    work.mkdir()
    try:
        jobs = request(0, 'tools/call', 10, name='delegate', arguments=dict(
            agent='claude', count=20, prompt='parallel-test-group', cwd=str(work)))
        assert len(jobs) == len({j['task_id'] for j in jobs}) == 20
        assert len({j['group_id'] for j in jobs}) == 1
        wait_for(lambda: len(list(work.glob('ready-*'))) == 20, limit=10)
        extra = request(1, 'tools/call', 11, name='delegate', arguments=dict(
            agent='codex', prompt='parallel-test-extra', cwd=str(work)))
        pids = [int(m.name.split('-')[1]) for m in work.glob('ready-*')]
        assert len(pids) == 20
        for pid in pids:
            os.kill(pid, 0)
        def pool(seq):
            return {s['agent']: s for s in request(0, 'tools/call', seq, name='pool', arguments={})}
        slots = pool(12)
        assert slots['total']['running'] == slots['claude']['running'] == 20, slots
        assert slots['total']['queued'] == slots['codex']['queued'] == 1, slots
        (work / f'release-{pids[0]}').touch()
        wait_for(lambda: len(list(work.glob('ready-*'))) == 21)
        slots = pool(13)
        assert slots['total']['running'] == 20 and slots['total']['queued'] == 0, slots
        assert slots['claude']['running'] == 19 and slots['codex']['running'] == 1, slots
    finally:
        (work / 'release').touch()
    for i, job in enumerate(jobs + [extra]):
        done = request(0, 'tools/call', 21 + i, name='status',
                       arguments=dict(task_id=job['task_id'], wait_seconds=5))
        assert done['result'] == 'ok: parallel-test-' + ('extra' if job == extra else 'group'), done
    assert pool(42)['total']['running'] == 0
    for i, expected in enumerate([jobs, [extra]]):
        receipts = request(i, 'tools/call', 43, name='inbox', arguments={})
        assert {m['task_id'] for m in receipts} == {j['task_id'] for j in expected}
    print('✓ one MCP submission ran 20 live mock Claude processes, job 21 queued and took the first free slot')

def test_settings():
    def rejected(code, *args, **kwargs):
        try:
            fetch(*args, **kwargs)
        except urllib.error.HTTPError as ex:
            assert ex.code == code, ex.code
            return
        raise AssertionError('accepted invalid settings')
    def inspect(agent, *args):
        out = run('ask', agent, *args, 'inspect-settings')
        return json.loads(out[4:] if out.startswith('ACP ') else out)
    def fetch(body=None, auth=True):
        headers = {'Content-Type':'application/json'}
        if auth:
            headers['Authorization'] = 'Bearer ' + (home/'server.token').read_text().strip()
        req = urllib.request.Request(url+'settings', headers=headers,
                                     data=json.dumps(body).encode() if body is not None else None)
        return json.load(urllib.request.urlopen(req, timeout=5))
    def serve():
        proc = subprocess.Popen([binpath,'serve','--addr','127.0.0.1:0'], cwd=root,
                                env=env, stderr=subprocess.PIPE, text=True)
        return proc, proc.stderr.readline().split()[0]
    agents = ['codex', 'agy', 'claude']
    p, url = serve()
    try:
        rejected(401, auth=False)
        rejected(401, [dict(agent='agy', full_access=True)], auth=False)
        rejected(400, [dict(agent='codex', effort='invalid')])
        rejected(400, [dict(agent='agy', model='--bogus')])
        rejected(400, [dict(agent='claude', mode='full')])
        rejected(400, [dict(agent='codex', command='bogus')])
        before = fetch()['agents']
        for a in agents:
            assert before[a]['revision'] == 0 and not before[a]['full_access']
            r = inspect(a)
            assert not r['read'] and not r['options']
            assert not set(r['args']).intersection(['-s','--permission-mode','--effort','--model',
                                                    '--yolo','--dangerously-skip-permissions','-c'])
        saved = [dict(agent=a, model='sample-'+a, effort='high', full_access=True) for a in agents]
        assert fetch(saved)['saved']
        rejected(409, saved)
        p.terminate()
        p.wait(timeout=5)
        p, url = serve()
        profiles = fetch()['agents']
        assert all(x['revision'] == 1 and x['full_access'] for x in profiles.values())
        full_flag = {'codex':'--yolo','agy':'--dangerously-skip-permissions','claude':'--dangerously-skip-permissions'}
        for a in agents:
            r = inspect(a)
            assert not r['read'] and full_flag[a] in r['args'], r
            if a == 'agy':
                assert r['options'] == {'thought_level':'high','model':'sample-agy'}, r
            else:
                assert r['args'][r['args'].index('--model')+1]=='sample-'+a
                assert ('model_reasoning_effort="high"' if a=='codex' else 'high') in r['args']
            r = inspect(a, '--read-only')
            assert r['read'] and full_flag[a] not in r['args'], r
            if a == 'agy':
                assert r['options']['mode']=='plan'
            else:
                assert ('plan' if a=='claude' else 'read-only') in r['args']
        r = inspect('agy', '--model', 'custom', '--effort', 'low')
        assert r['options']=={'model':'custom','thought_level':'low'}
        r = inspect('codex','--write=false')
        assert r['read'] and '--yolo' not in r['args']
        run('ask','codex','--write','--read-only','conflict',ok=False)
        frozen = call('ask','codex','--hold','inspect-settings')['task_id']
        group = call('ask-group','--async','inspect-settings')
        for job in group:
            done = call('wait',job['task_id'])
            assert done['spec']['launch_mode']=='read' and not done['write'],done
        fallback = call('ask','codex','--async','--fallback','claude','fail-test')
        done = call('wait',fallback['task_id'])
        assert done['agent']=='claude' and done['spec']['model']=='sample-claude'
        assert fetch([dict(agent=a, mode='edit', revision=1) for a in agents])['saved']
        assert call('status',frozen)['spec']['launch_mode']=='full'
        call('cancel',frozen)
        assert 'workspace-write' in inspect('codex')['args']
        assert 'acceptEdits' in inspect('claude')['args']
        assert inspect('agy')['options']=={'mode':'accept-edits'}
        assert fetch([dict(agent=a, revision=2) for a in agents])['saved']
        assert inspect('agy')['options']=={}
    finally:
        p.terminate()
        p.wait(timeout=5)
    print('✓ persisted settings, CLI inheritance, all three full-access switches, read-only precedence, fallback and reset')

def test_http():
    p = subprocess.Popen([binpath,'serve','--addr','127.0.0.1:0'],cwd=root,env=env,stderr=subprocess.PIPE,text=True)
    try:
        url = p.stderr.readline().split()[0]
        def get(path,auth=True,data=None):
            headers = {'Authorization':'Bearer '+(home/'server.token').read_text().strip()} if auth else {}
            req=urllib.request.Request(url+path, headers=headers, data=json.dumps(data).encode() if data else None)
            return urllib.request.urlopen(req,timeout=5)
        assert json.load(get('healthz',False))['ok']
        with get('', False) as page:
            html = page.read()
            assert b'<img src="/bridge.svg"' in html and b'<image href="/bridge.svg"' in html
            assert any(b'rel="icon"' in line and b'href="/bridge.svg"' in line
                       for line in html.splitlines())
        with get('bridge.svg', False) as icon:
            assert icon.headers.get_content_type() == 'image/svg+xml'
            asset = Path(__file__).resolve().parents[1] / 'internal/web/static/bridge.svg'
            assert icon.read() == asset.read_bytes()
        try: get('monitor/snapshot',False)
        except urllib.error.HTTPError as e: assert e.code==401
        else: assert False
        snap=json.load(get('monitor/snapshot'))
        assert all('title' not in t and 'cwd' not in t for t in snap['tasks'])
        with get('events?after='+str(snap['seq'])) as event:
            task=json.load(get('a2a',data=dict(jsonrpc='2.0',id=1,method='delegate',params=dict(agent='claude',cwd=str(root),prompt='from API'))))['result']
            assert event.readline().startswith(b'data: ')
            assert call('wait',task['task_id'])['result']=='ok: from API'
    finally:
        p.terminate()
        p.wait(timeout=5)
    print('✓ HTTP auth, redaction, event stream and JSON-RPC')

for test in (test_concurrent, test_agents, test_queue, test_callback, test_worktrees, test_mcp, test_window_mail, test_http, test_settings):
    test()
wait_for(worker_idle)
print('✓ no resident worker or unbounded log files')
