"""End-to-end collaboration tests, using only private local fixtures."""
import json
from pathlib import Path
import subprocess
import callbacks as c


def call(*args, **kwargs):
    return json.loads(c.cli(*args, **kwargs))


def finish(job):
    return call("wait", job["task_id"])


def test_sessions(target):
    source = "claude" if target == "codex" else "codex"
    bound = call("session", "bind", who=target)
    assert bound["native"] and bound["session_id"] == c.sid
    if target == "codex":
        (c.root/"fail-once").touch()
    for who in c.names:
        if who == target:
            continue
        msg = call("send", "--to", target, "--to-session", c.sid, "--notify", "KEEP-PRIVATE", who=who)
        mid = str(msg["message_id"])
        delivery = "queued" if target == "codex" else "resumed"
        c.until(lambda: call("delivery", mid) == delivery)
        body = call("inbox", "--message-id", mid, who=target)
        assert len(body)==1 and body[0]["content"]=="KEEP-PRIVATE"
    assert len((c.root/"wakes").read_text().splitlines())==2
    run = finish(call("ask", target, "--async", "--target-session", c.sid, "resume", who=source))
    assert run["session_id"]==c.sid and run["state"]=="completed", run
    if target == "codex":
        (c.root/"fail-once").touch()
        job = call("ask", "agy", "--async", "--notify", "hello", who=target)
        assert c.until(lambda:c.delivered(job["task_id"]))["delivery"]=="queued"
        assert len((c.root/"wakes").read_text().splitlines())==3
        (c.root/"fail-always").touch()
        mid=str(call("send","--to-session",c.sid,"--notify","KEEP-PRIVATE",who=source)["message_id"])
        c.until(lambda:call("delivery",mid)=="failed")
        assert (c.root/"attempts").read_text()=="xxx"
        assert call("inbox","--message-id",mid,who=target)[0]["content"]=="KEEP-PRIVATE"
    print("✓",target,"native session, both senders, private wake and directed resume")


def test_progress():
    run = call("ask", "codex", "--async", "--idle-seconds", "1", "fixture-wait")
    tid = run["task_id"]
    c.until(lambda:c.status(tid).get("progress",{}).get("stalled"))
    p=call("progress","--task-id",tid,"--stage","testing","waiting on mock service")
    assert p["stage"]=="testing" and not p["stalled"]
    (c.root/"release").touch()
    assert finish(run)["state"]=="completed"
    (c.root/"release").unlink()
    failed=finish(call("ask","claude","--async","--idle-seconds","1","--on-stall","fail","fixture-wait"))
    assert failed["state"]=="failed" and "no task progress" in failed["error"],failed
    handed=finish(call("ask","codex","--read-only","--async","--quota-fallback","claude",
                      "--retries","3","quota-branch"))
    assert handed["state"]=="completed" and handed["agent"]=="claude" and handed["attempt"]==2,handed
    assert not handed["write"] and handed["result"]=="handoff OK"
    for agent in ("agy","claude"):
        alt=finish(call("ask",agent,"--async","--quota-fallback","codex","quota-non-codex"))
        assert alt["state"]=="completed" and alt["agent"]=="codex" and alt["attempt"]==2,alt
    ordinary=finish(call("ask","codex","--async","--quota-fallback","claude","ordinary-error"))
    assert ordinary["state"]=="failed" and ordinary["agent"]=="codex"
    print("✓ warn and resume, explicit stall failure, quota-only handoff with progress and permissions")


def test_reviews():
    p=c.mcp("agy")
    try:
        jobs=c.rpc(p,"delegate",agents=["claude","codex"],review=True,cwd=str(c.root),prompt="split-review")
        for job in jobs:
            assert finish(job)["state"]=="completed"
        group=jobs[0]["group_id"]
        info=c.rpc(p,"group_review",group_id=group,quorum=1)
        assert info["verdict"]=="CONFLICT" and len(info["reviews"])==2 and "judge_task" not in info,info
        judged=c.rpc(p,"group_review",group_id=group,judge="agy")
        reply=finish(judged["judge_task"])
        assert reply["verdict"]=="PASS" and not reply["write"] and "trace" in reply["spec"]["prompt"]
    finally:
        c.close(p)
    print("✓ MCP group review preserves dissent, optional third reviewer")


def test_git():
    repo=c.root/"repo"
    repo.mkdir()
    def git(*args):
        return subprocess.check_output(["git","-c","user.name=test","-c","user.email=test@example.com",
            "-c","core.hooksPath=/dev/null",*args],cwd=repo,env=c.env_for(c.root),text=True).strip()
    git("init")
    (repo/".bridge-callback-fixture").touch()
    (repo/".gitignore").write_text("secret\n")
    sample=repo/"sample"
    sample.write_text("base")
    git("add",".")
    git("commit","-m","base")
    initial=git("rev-parse","HEAD")
    task=finish(call("ask","codex","--cwd",str(repo),"--async","test"))
    tid=task["task_id"]
    sample.write_text("staged")
    git("add","sample")
    sample.write_text("edited")
    (repo/"extra").write_text("extra")
    (repo/"secret").write_text("secret")
    state=git("status","--porcelain")
    cp=call("checkpoint",tid)
    all_files=call("checkpoint","--include-untracked",tid)
    assert git("status","--porcelain")==state and git("show",":sample")=="staged"
    assert git("rev-parse","HEAD")==initial
    sample.write_text("new work")
    restored=[]
    for point,extra in ((cp,False),(all_files,True)):
        job=finish(call("restore-checkpoint",tid,point["checkpoint_id"]))
        path=Path(job["cwd"])
        assert job["state"]=="completed" and path!=repo and (path/"sample").read_text()=="edited",job
        assert (path/"extra").exists()==extra and not (path/"secret").exists()
        restored.append(job["task_id"])
    assert sample.read_text()=="new work" and git("show",":sample")=="staged"
    assert all(x["state"]=="removed" for x in call("cleanup-worktrees","--apply",*restored))
    jobs=call("ask-group","--cwd",str(repo),"--agents","agy,claude,codex","--worktree","HEAD","--async","test")
    paths=[Path(finish(j)["cwd"]) for j in jobs]
    (paths[0]/"dirty").touch()
    for apply,expected in (([], "eligible"),(["--apply"],"removed")):
        result=call("cleanup-worktrees","--group",jobs[0]["group_id"],*apply)
        assert sorted(x["state"] for x in result)==sorted(["skipped",expected,expected]),result
        assert paths[0].exists() and paths[1].exists()==(not apply)
    print("✓ Git working-copy snapshots, private index, clean restore, group preview, dirty checkout protected")


if __name__=="__main__":
    c.run(test_git)
    c.run(test_reviews)
    c.run(test_progress)
    for name in c.names:
        c.run(test_sessions,name)
