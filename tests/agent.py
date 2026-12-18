#!/usr/bin/python3
"""Offline test double for all three process protocols. Never calls a model."""
import json
import os
import sys
import time

args = sys.argv[1:]
options = {}
def emit(**data):
    print(json.dumps(data), flush=True)

def reply(text):
    if 'inspect-settings' in text:
        return json.dumps(dict(args=args, options=options, read=text.startswith('只读分析')))
    if 'parallel-test-' in text:
        # Keep every process alive until the test has observed all the PIDs.
        with open(f'ready-{os.getpid()}', 'x') as marker:
            marker.write(text.splitlines()[-1])
        end = time.monotonic() + 15
        while not os.path.exists('release') and not os.path.exists(f'release-{os.getpid()}'):
            assert time.monotonic() < end, 'parallel run did not complete'
            time.sleep(0.03)
    if "verdict-test" in text:
        return "Checked\nVERDICT: " + ("FAIL" if "negative" in text else "PASS")
    if "slow-test" in text:
        time.sleep(12)
    if "fail-test" in text and "exec" in args:
        emit(type="turn.failed", error={"message": "sample failure"})
        sys.exit(1)
    if "log-flood" in text:
        sys.stderr.write("z" * 800000)
        sys.exit(2)
    return "ok: " + text.splitlines()[-1]

if args[0] == "queue":
    assert args[1:4] == ["--thread","11111111-2222-3333-4444-555555555555","--resume"]
    assert "verdict-test" not in args[-1]
    with open("receipts", "a") as f: f.write(args[-1]+"\n")
elif "exec" in args:
    if '-s' in args:
        assert args[args.index('-s') + 1] in ('read-only', 'workspace-write')
        assert '--yolo' not in args
    assert args[-1] == "-" and "--json" in args
    if "resume" in args:
        assert args[-2] == "codex-xyz"
    emit(type="thread.started", thread_id="codex-xyz")
    emit(type="item.completed", item={"type": "agent_message", "text": "draft"})
    emit(type="item.completed", item={"type": "agent_message", "text": reply(sys.stdin.read())})
    emit(type="turn.completed")
elif "-p" in args:
    if '--permission-mode' in args:
        assert args[args.index("--permission-mode")+1] in ("plan", "acceptEdits")
        assert '--dangerously-skip-permissions' not in args
    if "--resume" in args:
        assert args[args.index("--resume")+1] == "claude-xyz"
    emit(type="result", subtype="success", is_error=False, session_id="claude-xyz", result=reply(sys.stdin.read()))
else:
    assert args[0] == "acp"
    for line in sys.stdin:
        req = json.loads(line)
        method, params = req["method"], req["params"]
        result = {}
        if method == "initialize":
            result = {"protocolVersion": 1, "agentCapabilities": {"loadSession": True}}
        elif method == "session/new":
            result = {"sessionId": "agy-xyz"}
        elif method == "session/load":
            assert params["sessionId"] == "agy-xyz"
            emit(method="session/update",params={"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"history!"}}})
        elif method == "session/set_mode":
            assert params["modeId"] in ("plan", "accept-edits")
            options['mode'] = params['modeId']
        elif method == "session/set_config_option":
            assert params['configId'] in ('model','thought_level')
            options[params['configId']] = params['value']
        elif method == "session/prompt":
            emit(method="session/request_permission",id=str(req["id"]),params={})
            response = json.loads(sys.stdin.readline())
            assert response["id"] == str(req["id"])
            assert response["result"]["outcome"]["outcome"] == "cancelled"
            for chunk in ("ACP ", reply(params["prompt"][0]["text"])):
                emit(method="session/update", params={"sessionId":"agy-xyz","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":chunk}}})
            result = {"stopReason": "end_turn"}
        emit(jsonrpc="2.0", id=req["id"], result=result)
