"""All three offline adapters must resume the same task after self-switches."""
import json
import subprocess
import urllib.request
import callbacks as c


def exercise(agent):
    env=c.env_for(c.root)
    proc=subprocess.Popen([c.exe,"serve","--addr","127.0.0.1:0"],cwd=c.root,env=env,
                          stderr=subprocess.PIPE,text=True)
    try:
        url=proc.stderr.readline().split()[0]+"settings"
        token=(c.root/"data/server.token").read_text().strip()
        body=[dict(agent=agent,default_profile="standard",profiles={
            "standard":dict(model="quick",effort="medium"),
            "lite":dict(model="small",effort="low"),
            "deep":dict(model="think",effort="high"),
            "extra":dict(model="extra",effort="xhigh")})]
        req=urllib.request.Request(url,data=json.dumps(body).encode(),headers={
            "Authorization":"Bearer "+token,"Content-Type":"application/json"})
        with urllib.request.urlopen(req,timeout=3) as response:
            assert json.load(response)["saved"]
        peer=c.mcp("agy")
        try:
            config=c.rpc(peer,"profiles",agent=agent)
            assert config[agent]["profiles"]==body[0]["profiles"]
            t=c.rpc(peer,"delegate",agent=agent,cwd=str(c.root),prompt="self-profile-fixture",write=False)
            done=c.rpc(peer,"status",task_id=t["task_id"],wait_seconds=15)
            assert done["state"]=="completed" and done["result"]=="switched twice",done
            assert done["attempt"]==3 and not done["write"]
            assert [x["profile"] for x in done["model_history"]]==["standard","deep","lite"]
            assert done["model"]=="small" and done["effort"]=="low"
            assert done["runtime"]["input_tokens"]==123 and done["runtime"]["output_tokens"]==20
            assert done["runtime"]["retries"]==0
            print("✓",agent,"self-switch standard → deep → lite, same session, actual launch flags and usage")
        finally:
            c.close(peer)
    finally:
        proc.terminate()
        proc.wait(timeout=4)


if __name__=="__main__":
    for name in c.names:
        c.run(exercise,name)
