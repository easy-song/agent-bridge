"""Private bridge home, fake providers and a local webhook. No client settings touched."""
import json
import os
import plistlib
from pathlib import Path
import subprocess
import threading
from http.server import HTTPServer, BaseHTTPRequestHandler
import callbacks as c
from collaboration import call, finish


def job(agent, *args):
    return call("ask",agent,"--async",*args)


def test_gate():
    failed=finish(job("codex","--review","gate-fixture"))
    downstream=finish(job("claude","--require-pass","--depends",failed["task_id"],"work"))
    assert downstream["state"]=="blocked",downstream
    first=call("ask","agy","--async","--auto-fix","gate-fixture",who="codex")
    dependent=job("claude","--require-pass","--depends",first["task_id"],"work")
    assert finish(first)["verdict"]=="FAIL"
    assert c.status(dependent["task_id"])["state"]=="queued"
    assert c.status(dependent["task_id"])["flow"]["gate"]=="waiting"
    follow=call("recheck",first["task_id"],"--async","fixed",who="codex")
    assert finish(follow)["verdict"]=="PASS"
    assert finish(dependent)["state"]=="completed"
    print("✓ fail blocks, failing repair chain waits, recheck PASS releases dependency")


def test_controls(agent):
    t=job(agent,"switch-fixture")
    c.until(lambda:(c.root/"started").exists())
    tid=t["task_id"]
    before=c.status(tid)
    assert before.get("session_id"),before
    call("switch-model",tid,"new-model")
    done=finish(t)
    assert done["state"]=="completed" and done["result"]=="switched",done
    assert done["session_id"]==before["session_id"] and done["spec"]["model"]=="new-model"
    print("✓ running model switch",agent)


def test_flow():
    t=job("codex","fixture-wait")
    tid=t["task_id"]
    c.until(lambda:c.status(tid).get("session_id"))
    call("pause",tid)
    c.until(lambda:c.status(tid)["state"]=="held")
    assert c.status(tid)["flow"]["control"]=="paused"
    (c.root/"release").touch()
    call("continue",tid)
    assert finish(t)["attempt"]==2
    done=finish(job("agy","--done-marker","CHECK_FINISHED","marker-fixture"))
    assert done["state"]=="completed" and done["flow"]["turns"]==2,done
    fail=finish(job("claude","--done-marker","MISSING","--max-turns","2","work"))
    assert fail["state"]=="failed" and fail["flow"]["turns"]==2,fail
    alt=finish(job("codex","--quota-fallback","agy","--quota-threshold","5","early-quota"))
    assert alt["agent"]=="agy" and alt["result"]=="took over",alt
    jobs=call("ask-group","--agents","codex,claude","--takeover","--async","takeover-fixture")
    assert all(finish(j)["agent"]=="claude" for j in jobs)
    print("✓ pause/continue, completion turns, quota handoff, group takeover")


def test_dialog():
    call("session","register","--agent","codex","--session","parent-window")
    call("session","register","--agent","agy","--session","worker-window")
    call("session","register","--agent","claude","--session","review-window")
    call("heartbeat","--session","worker-window","--state","idle","--capabilities","api,go",who="agy")
    assert call("match","--capabilities","go")[0]["agent"]=="agy"
    auto=job("auto","--capabilities","api,go","work")
    assert finish(auto)["agent"]=="agy"
    t=job("agy","--idle-seconds","1","--on-stall","fail","subquestion-fixture")
    c.until(lambda:c.status(t["task_id"]).get("flow",{}).get("waiting_for_reply"))
    question=call("inbox","--session","parent-window","codex")[0]
    assert question["content"]=="what type?"
    call("send","--from","codex","--session","parent-window","--to-session","worker-window","unrelated")
    import time
    time.sleep(1.2)
    call("send","--from","codex","--session","parent-window","--reply-to",str(question["message_id"]),"string")
    assert finish(t)["result"]=="string"
    hist=call("history","--session","parent-window","--agent","codex")
    assert any(m.get("seen") and m["content"]=="what type?" for m in hist)
    poll=call("rollcall","--session","parent-window",who="codex")
    assert len(poll["members"])==2,poll
    member=next(m for m in poll["members"] if m["session_id"]=="worker-window")
    call("send","--from","agy","--session","worker-window","--reply-to",str(member["message_id"]),"done")
    status=call("rollcall","--id",poll["rollcall_id"])
    assert sorted(m["status"] for m in status["members"])==["pending","replied"],status
    print("✓ heartbeat, matching, in-task question, exact reply, history and rollcall")


def test_external():
    plan=plistlib.loads(c.cli("service","plan").encode())
    assert plan["ProgramArguments"][1]=="serve" and plan["KeepAlive"]
    received=[]
    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            received.append(json.loads(self.rfile.read(int(self.headers["Content-Length"]))))
            self.send_response(503 if len(received)==1 else 204)
            self.end_headers()
        def log_message(self,*args):
            pass
    with HTTPServer(("127.0.0.1",0),Handler) as server:
        thread=threading.Thread(target=server.serve_forever,daemon=True)
        thread.start()
        try:
            call("pool")
            cfg=c.root/"data/external.json"
            cfg.write_text(json.dumps({"webhook":"http://127.0.0.1:%s"%server.server_port}))
            cfg.chmod(0o600)
            plain=finish(job("codex","private"))
            event=finish(job("codex","--external-notify","private"))
            c.until(lambda:c.status(event["task_id"])["flow"]["external_delivery"]=="delivered")
            assert len(received)==2 and received[0]==received[1]
            assert received[0]["task_id"]!=plain["task_id"] and "private" not in str(received)
        finally:
            server.shutdown()
            thread.join()
    print("✓ launchd plan only, local webhook opt-in, retry and redaction")


def test_snapshot():
    repo=c.root/"repo"
    repo.mkdir()
    def git(*args):
        subprocess.run(["git","-c","user.name=test","-c","user.email=test@example.com",
                        "-c","core.hooksPath=/dev/null",*args],env=c.env_for(c.root),cwd=repo,check=True,capture_output=True)
    git("init")
    (repo/".bridge-callback-fixture").touch()
    p=repo/"file"
    p.write_text("original")
    git("add",".")
    git("commit","-m","sample")
    p.write_text("saved")
    t=job("codex","--cwd",str(repo),"--write","--checkpoint-seconds","1","fixture-wait")
    c.until(lambda:c.status(t["task_id"]).get("flow",{}).get("checkpoint_id")=="auto")
    (repo/"release").touch()
    assert finish(t)["state"]=="completed"
    p.write_text("new")
    restored=finish(call("restore-checkpoint",t["task_id"],"auto"))
    assert (Path(restored["cwd"])/"file").read_text()=="saved" and p.read_text()=="new"
    print("✓ periodic snapshot recovered into a separate worktree")


def test_recovery():
    import sqlite3
    import time
    temp=c.root
    env=c.env_for(temp)
    task=call("ask","codex","--hold","--auto-resume","fixture-wait")
    tid=task["task_id"]
    # Start our own worker with the private descriptor normally passed by Kick.
    with sqlite3.connect(temp/"data/bridge.db") as db:
        db.execute("UPDATE tasks SET state='queued' WHERE id=?",(tid,))
    worker=subprocess.Popen(["/bin/sh","-c",'exec 3<>data/worker.lock; exec "$1" _worker',"worker",c.exe],cwd=temp,env=env)
    server=None
    try:
        c.until(lambda:c.status(tid).get("session_id"))
        worker.kill()
        worker.wait(timeout=4)
        server=subprocess.Popen([c.exe,"serve","--addr","127.0.0.1:0"],cwd=temp,env=env,stderr=subprocess.DEVNULL)
        c.until(lambda:c.status(tid)["attempt"]==2)
        (temp/"release").touch()
        done=c.until(lambda:c.status(tid)["state"]=="completed" and c.status(tid))
        assert done["flow"]["recoveries"]==1 and done["session_id"]=="codex-remote",done
    finally:
        (temp/"release").touch()
        for proc in (server,worker):
            if proc and proc.poll() is None:
                proc.terminate()
                proc.wait(timeout=4)
    print("✓ actual private worker crash, restart via serve and native resume")


if __name__=="__main__":
    c.run(test_recovery)
    for fn in (test_gate,test_flow,test_dialog,test_snapshot,test_external):
        c.run(fn)
    for agent in c.names:
        c.run(test_controls,agent)
