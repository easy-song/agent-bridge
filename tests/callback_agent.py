#!/usr/bin/python3
"""Offline client double. Only the simulated owner repairs our scratch fixture."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time

args = sys.argv[1:]
root = Path.cwd()
assert (root / '.bridge-callback-fixture').is_file()
session = '10101010-1111-2222-3333-123456789012'
binary = os.environ['BRIDGE_TEST_BIN']


def emit(**fields):
    print(json.dumps(fields), flush=True)


def owner(agent, sid, message):
    assert sid == session
    assert 'KEEP-PRIVATE' not in message
    if 'message_id=' in message:
        tid = re.search(r'message_id=(\d+)', message)[1]
    else:
        tid = re.search(r'task-[a-f0-9]+', message)[0]
    with (root / 'wakes').open('a') as f:
        print(json.dumps([agent, sid, tid, message]), file=f)
    if 'recheck' not in message:
        return
    env = dict(os.environ, BRIDGE_FROM=agent, BRIDGE_SESSION=sid)
    task = json.loads(subprocess.check_output([binary, 'status', tid], env=env))
    assert task['verdict'] == 'FAIL'
    if 'simulate-repair' in task['spec']['prompt']:
        # The bridge never edits this file or supplies a repair command.
        (root / 'price.py').write_text('def total(n, p): return n * p\n')
        out = subprocess.check_output([binary, 'recheck', tid, '--async', 'fixed multiplication'], env=env)
        (root / 'next').write_bytes(out)


def check(prompt, resumed=False):
    if 'self-profile-fixture' in prompt:
        current = json.loads(subprocess.check_output([binary, 'profiles']))['current_task']
        assert current['task_id'] == os.environ['BRIDGE_TASK_ID']
        choice = current['selection']
        stage = (root / 'moves')
        count = len(stage.read_text()) if stage.exists() else 0
        assert count <= 2
        assert resumed == (count > 0)
        assert choice['profile'] == ('deep' if count == 1 else 'fast')
        model, effort = choice['model'], choice['effort']
        if 'exec' in args:
            assert model in args and 'model_reasoning_effort="' + effort + '"' in args
        elif '-p' in args:
            assert model in args and args[args.index('--effort') + 1] == effort
        else:
            assert opts['model'] == model and opts['thought_level'] == effort
        if count == 2:
            return 'switched twice'
        stage.write_text('x' * (count+1))
        subprocess.run([binary,'switch-profile','deep' if count==0 else 'fast','--reason','self decision'],stdout=subprocess.DEVNULL)
        time.sleep(5)
        raise AssertionError('worker did not interrupt previous turn')
    if 'switch-fixture' in prompt:
        if resumed:
            assert 'new-model' in args or (root/'agy-model').exists()
            return 'switched'
        (root/'started').touch()
        time.sleep(8)
    if 'marker-fixture' in prompt or 'CHECK_FINISHED' in prompt:
        return 'done\nCHECK_FINISHED' if resumed else 'unfinished'
    if 'early-quota' in prompt:
        if 'exec' in args:
            emit(type='rate_limits',rate_limits={'primary':{'used_percent':96}})
            time.sleep(8)
        return 'took over'
    if 'takeover-fixture' in prompt and 'exec' in args:
        emit(type='turn.failed',error={'message':'executor lost'})
        sys.exit(1)
    if 'gate-fixture' in prompt:
        return 'VERDICT: PASS' if resumed else 'VERDICT: FAIL'
    if 'subquestion-fixture' in prompt:
        env=dict(os.environ,BRIDGE_FROM='agy',BRIDGE_SESSION='worker-window')
        raw=subprocess.check_output([binary,'question','--to-session','parent-window','--wait','10','what type?'],env=env)
        return json.loads(raw)['reply']['content']
    if 'quota-non-codex' in prompt and 'exec' not in args:
        if '-p' in args:
            emit(type='result',session_id='claude-remote',is_error=True,result='rate_limit_error')
        else:
            emit(id=r['id'], error={'code':429,'message':'RESOURCE_EXHAUSTED'})
        sys.exit(1 if '-p' in args else 0)
    if 'quota-branch' in prompt:
        if 'exec' in args:
            subprocess.check_output([binary, 'progress', 'finished phase one'])
            emit(type='turn.failed', error={'message':'usage limit reached'})
            sys.exit(1)
        assert 'finished phase one' in prompt
        return 'handoff OK'
    if 'ordinary-error' in prompt:
        emit(type='turn.failed', error={'message':'unrelated error'})
        sys.exit(1)
    if 'split-review' in prompt:
        return 'trace\nVERDICT: ' + ('FAIL' if 'exec' in args else 'PASS')
    if 'fixture-wait' in prompt:
        if '执行中断' in prompt:
            assert resumed
        for _ in range(300):
            if (root / 'release').exists():
                break
            time.sleep(.02)
    if 'simulate-repair' in prompt:
        assert prompt.startswith('只读分析')
        assert ('独立复测' in prompt) != ('Code Review' in prompt)
        passed = (root / 'price.py').read_text() == 'def total(n, p): return n * p\n'
        assert resumed == passed, 'only the repaired version must use the original checker session'
        return 'KEEP-PRIVATE\nVERDICT: ' + ('PASS' if passed else 'FAIL')
    if 'ambiguous' in prompt:
        return 'VERDICT: FAIL\nVERDICT: PASS'
    if 'bad-result' in prompt:
        return 'KEEP-PRIVATE\nVERDICT: FAIL'
    return 'test only KEEP-PRIVATE'


if args[0] == 'queue':
    assert args[1:4] == ['--thread', session, '--resume']
    if (root/'fail-always').exists():
        with (root/'attempts').open('a') as f:
            f.write('x')
        sys.exit(1)
    if (root/'fail-once').exists():
        (root/'fail-once').unlink()
        sys.exit(1)
    owner('codex', args[2], args[-1])
elif args[0] == 'conversations':
    assert args[1] == 'list'
    print(session, '1 MB 2026-01-01 10:11 idle')
elif '--conversation' in args:
    owner('agy', args[args.index('--conversation')+1], args[-1])
    emit(conversation_id=session, status='SUCCESS', response='done')
elif '--resume' in args and 'exec' not in args and 'stream-json' not in args and args[args.index('--resume')+1] == session:
    owner('claude', session, args[-1])
    emit(session_id=session, result='done', is_error=False)
elif 'exec' in args:
    emit(type='thread.started', thread_id=session if session in args else 'codex-remote')
    emit(type='item.completed', item={'type':'agent_message','text':check(sys.stdin.read(), 'resume' in args and 'codex-remote' in args)})
    emit(type='turn.completed',usage={'input_tokens':123,'output_tokens':20})
elif '-p' in args:
    emit(type='system',session_id=session if session in args else 'claude-remote')
    emit(type='tool_progress',session_id=session if session in args else 'claude-remote')
    emit(type='result', usage={'input_tokens':123,'output_tokens':20},session_id=session if session in args else 'claude-remote', result=check(sys.stdin.read(), '--resume' in args and args[args.index('--resume')+1]=='claude-remote'), is_error=False)
else:
    assert args[0] == 'acp'
    opts = {}
    resumed = False
    for line in sys.stdin:
        r = json.loads(line)
        method = r['method']
        result = {}
        if method == 'initialize':
            result = {'protocolVersion':1}
        elif method in ('session/new','session/load'):
            resumed = method == 'session/load' and r['params']['sessionId'] == 'agy-remote'
            result = {'sessionId':r['params'].get('sessionId','agy-remote')}
        elif method == 'session/set_config_option':
            opts[r['params']['configId']]=r['params']['value']
            if r['params'].get('value')=='new-model':
                (root/'agy-model').touch()
        elif method == 'session/prompt':
            emit(method='session/update', params={'update':{'sessionUpdate':'agent_message_chunk',
                 'content':{'type':'text','text':check(r['params']['prompt'][0]['text'], resumed)}}})
            result = {'stopReason':'end_turn','usage':{'inputTokens':123,'outputTokens':20}}
        emit(id=r['id'], result=result)
