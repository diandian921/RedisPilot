"""D1. Isolated Codex app-server, test-only approval responses and real Redis."""
import contextlib, json, os, re, secrets, subprocess as sp, tempfile, time
from pathlib import Path
from shared_smoke import BIN, BASE, Codex, child, issue_tls

class Client(Codex):
    def __init__(self,stack,root,config,env,record):
        self.record=record
        self.answer=None
        self.forms=0
        home=Path(tempfile.mkdtemp(dir=root))
        (home/"config.toml").write_text("check_for_update_on_startup=false\n[analytics]\nenabled=false\n[mcp_servers.redispilot]\n"+config)
        self.proc=child(stack,["codex","app-server"],cwd=root,env=dict(env,HOME=str(home),CODEX_HOME=str(home),CODEX_DISABLE_UPDATE_CHECK="1"),
                        stdin=sp.PIPE,stdout=sp.PIPE,stderr=sp.DEVNULL,bufsize=0)
        self.seq=0
        self.rpc("initialize",{"clientInfo":{"name":"accept","version":"1.0.0"},"capabilities":{"experimentalApi":True}})
        self.send({"method":"initialized"})
        self.thread=self.rpc("thread/start",{"cwd":str(root),"ephemeral":True,"sandbox":"read-only","approvalPolicy":"on-request"})["thread"]["id"]
        for _ in range(25):
            info=self.rpc("mcpServerStatus/list",{"threadId":self.thread,"serverName":"redispilot"})
            if "delete" in str(info):break
            time.sleep(.25)
        assert "delete" in str(info) and "skill://redispilot" not in str(info)
    def form(self,msg):
        prompt=msg["params"]["message"]
        assert self.answer is not None and self.record["id"] in prompt and self.record["address"] in prompt
        assert 'key="demo:one"' in prompt and "DB=1" in prompt and "ONCE delete" in prompt
        self.forms+=1
        result={"action":"decline","content":None}
        if self.answer:
            result={"action":"accept","content":{"confirmation":re.search(r"type ([a-f0-9]{8})[.]",prompt)[1]}}
        self.answer=None
        self.send(dict(id=msg["id"],result=result))
    def decision(self,allow):
        self.answer=allow
        res=self.rpc("mcpServer/tool/call",dict(threadId=self.thread,server="redispilot",tool="delete",
            arguments=dict(name="demo",revision=self.record["revision"],key="demo:one")))
        assert self.answer is None and bool(res.get("isError"))!=allow
    def exit(self):
        self.proc.stdin.close()
        assert self.proc.wait(10)==0

def run(root,stack):
    sock=str(root/"r.sock")
    child(stack,["redis-server","--port","0","--save","","--appendonly","no","--unixsocket",sock],cwd=root,env=BASE,stdout=sp.DEVNULL)
    for _ in range(150):
        if os.path.exists(sock):break
        time.sleep(.02)
    def redis(*args):
        return sp.check_output(["redis-cli","-s",sock,"-n","1",*args],text=True,env=BASE).strip()
    cmd=[BIN,"-dir",root/"state"]
    rec=json.loads(sp.check_output([*cmd,"add","-name","demo","-address",sock,"-db","1","-prefix","demo:","-auth","none"],env=dict(BASE,HOME=str(root))))
    target=dict(name="demo",key="demo:one")
    for mode in ("serve","auto","http"):
        env=dict(BASE,HOME=str(root))
        redis("SET","demo:one","initial","EX","180")
        args=[mode,"-interactive","-allow-delete",rec["id"],"-no-skill"]
        if mode=="http":
            issue_tls(root)
            clients=root/"clients";clients.touch(mode=0o600)
            token=secrets.token_hex(32)
            clients.write_text("test operator "+token+"\n")
            srv=child(stack,[*cmd,*args,"-clients",clients,"-listen","127.0.0.1:0","-tls-cert",root/"server.pem","-tls-key",root/"server.key"],
                cwd=root,env=env,stderr=sp.PIPE)
            url=srv.stderr.readline().decode().strip().split()[-1]
            assert url.startswith("https://127.0.0.1:")
            config=f'url="{url}"\nbearer_token_env_var="RP_CLIENT_TOKEN"\n'
            env.update(RP_CLIENT_TOKEN=token,CODEX_CA_CERTIFICATE=str(root/"ca.pem"),SSL_CERT_FILE=str(root/"ca.pem"))
        else:
            if mode=="auto":args+=["-idle","6s"]
            config="command="+json.dumps(str(BIN))+"\nargs="+json.dumps(["-dir",str(root/"state"),*args])+"\n"
        first=Client(stack,root,config,env,rec)
        assert first.call("read",**target)["value"]=="initial"
        first.decision(False)
        assert redis("GET","demo:one")=="initial"
        first.decision(True)
        assert first.forms==2 and redis("EXISTS","demo:one")=="0"
        first.exit()
        redis("SET","demo:one","fresh","EX","180")
        second=Client(stack,root,config,env,rec)
        assert second.call("read",**target)["value"]=="fresh"
        second.decision(False)
        assert second.forms==1 and redis("GET","demo:one")=="fresh"
        second.exit()
        if mode=="auto":
            for _ in range(110):
                if not (root/"state/runtime.json").exists():break
                time.sleep(.1)
            assert not (root/"state/runtime.json").exists()
        if mode=="http":
            srv.terminate();assert srv.wait(10)==0
        print("Codex",mode,"pure MCP, read, decline, accept, reconnect, fresh decline, exit OK",flush=True)

with tempfile.TemporaryDirectory(dir="/tmp",prefix="rp1-") as tmp,contextlib.ExitStack() as stack:
    run(Path(tmp),stack)
