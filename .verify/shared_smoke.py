"""T6: disposable Mac Redis + TLS MCP + isolated Codex and Claude Code clients."""
import contextlib, io, json, os, re, secrets, select, subprocess as sp, tarfile, tempfile, time
from pathlib import Path

BIN=Path("bin/redispilot").resolve()
VERIFY=Path(__file__).resolve().parent
IMAGE=os.getenv("RP_TEST_IMAGE","local/claude-code-workspace:latest")
CLAUDE=os.environ.get("RP_TEST_CLAUDE","cc")
BASE={"PATH":os.environ["PATH"]}
if os.getenv("GOCOVERDIR"):BASE["GOCOVERDIR"]=os.environ["GOCOVERDIR"]
def child(stack,cmd,**options):
    proc=sp.Popen(cmd,**options)
    def stop():
        if proc.poll() is None:
            if proc.stdin and not proc.stdin.closed:proc.stdin.close()
            proc.terminate()
            try:proc.wait(timeout=6)
            except sp.TimeoutExpired:proc.kill();proc.wait()
    stack.callback(stop)
    return proc

def issue_tls(root):
    def openssl(*opts):
        sp.run(["openssl",*opts],cwd=root,check=True,stderr=sp.DEVNULL)
    openssl("req","-x509","-newkey","rsa:2048","-nodes","-keyout","ca.key","-out","ca.pem",
            "-days","1","-subj","/CN=RedisPilot temporary CA","-addext","basicConstraints=critical,CA:TRUE")
    openssl("req","-newkey","rsa:2048","-nodes","-keyout","server.key","-out","server.csr","-subj","/CN=localhost")
    (root/"extensions").write_text("subjectAltName=IP:127.0.0.1,DNS:localhost,DNS:host.docker.internal\nextendedKeyUsage=serverAuth\n")
    openssl("x509","-req","-in","server.csr","-CA","ca.pem","-CAkey","ca.key","-CAcreateserial",
            "-days","1","-extfile","extensions","-out","server.pem")

class Codex:
    def __init__(self,stack,root,url,token):
        home=root/"codex"; home.mkdir()
        (home/"config.toml").write_text(f'''check_for_update_on_startup=false
[analytics]
enabled=false
[mcp_servers.redispilot]
url="{url}"
bearer_token_env_var="RP_CLIENT_TOKEN"
''')
        ca=str(root/"ca.pem")
        env=dict(BASE,HOME=str(root),CODEX_HOME=str(home),RP_CLIENT_TOKEN=token,
                 CODEX_CA_CERTIFICATE=ca,SSL_CERT_FILE=ca,CODEX_DISABLE_UPDATE_CHECK="1")
        self.proc=child(stack,["codex","app-server"],cwd=root,env=env,stdin=sp.PIPE,stdout=sp.PIPE,stderr=sp.DEVNULL,bufsize=0)
        self.seq=0
        self.rpc("initialize",{"clientInfo":{"name":"rp_t6","version":"0.2.0"},"capabilities":{"experimentalApi":True}})
        self.send({"method":"initialized"})
        self.thread=self.rpc("thread/start",{"cwd":str(root),"ephemeral":True,"sandbox":"read-only","approvalPolicy":"on-request"})["thread"]["id"]
        for _ in range(15):
            info=self.rpc("mcpServerStatus/list",{"threadId":self.thread,"serverName":"redispilot"})
            if "add_connection" in str(info):return
            time.sleep(.3)
        raise RuntimeError("Codex could not discover shared management tools")
    def send(self,msg):
        self.proc.stdin.write((json.dumps(msg)+"\n").encode())
    def rpc(self,method,params):
        self.seq+=1
        self.send(dict(id=self.seq,method=method,params=params))
        deadline=time.monotonic()+24
        while time.monotonic()<deadline:
            if not select.select([self.proc.stdout],[],[],1)[0]:continue
            line=self.proc.stdout.readline()
            if not line:raise RuntimeError("app-server exited")
            msg=json.loads(line)
            if msg.get("method")=="mcpServer/elicitation/request":
                self.form(msg)
                continue
            if "method" not in msg and msg.get("id")==self.seq:
                if "error" in msg:raise RuntimeError(method,msg["error"].get("code"))
                return msg["result"]
        raise TimeoutError(method)
    def call(self,tool,**args):
        res=self.rpc("mcpServer/tool/call",{"server":"redispilot","threadId":self.thread,"tool":tool,"arguments":args})
        assert not res.get("isError"),tool
        return res.get("structuredContent") or json.loads(res["content"][0]["text"])

def claude(root,port,token,stage):
    # Only the public test CA, test driver, test URL, reader token and CLI are
    # transferred. No state directory mount, model credentials or Redis access.
    args=["docker","run","--pull=never","--rm","-i","--cap-drop","ALL","--entrypoint","sh",IMAGE,"-c",
          'cd "$(mktemp -d)" && tar -xf - && node shared_claude.cjs']
    cfg={"stage":stage,"url":f"https://host.docker.internal:{port}/mcp","token":token}
    with sp.Popen(args,stdin=sp.PIPE) as proc:
        with tarfile.open(mode="w|",fileobj=proc.stdin) as archive:
            archive.add(root/"ca.pem","ca.pem")
            archive.add(VERIFY/"shared_claude.cjs","shared_claude.cjs")
            data=json.dumps(cfg).encode()
            info=tarfile.TarInfo("reader.json");info.size=len(data);info.mode=0o600
            archive.addfile(info,io.BytesIO(data))
            # One writer and one tar stream. A subprocess writing directly to
            # the same descriptor could overtake buffered configuration bytes.
            source=["docker","exec",CLAUDE,"tar","-C","/home/claude/.npm-global/lib/node_modules/@anthropic-ai/claude-code/bin","-cf","-","claude.exe"]
            with sp.Popen(source,stdout=sp.PIPE) as cp:
                with tarfile.open(mode="r|",fileobj=cp.stdout) as incoming:
                    exe=incoming.next()
                    if not exe or not exe.isfile() or exe.name!="claude.exe":
                        raise RuntimeError("unexpected CLI archive")
                    item=tarfile.TarInfo("claude.exe")
                    item.size=exe.size
                    item.mode=0o700
                    archive.addfile(item,incoming.extractfile(exe))
                    if incoming.next() is not None:raise RuntimeError("unexpected extra files")
                cp.stdout.read()
                if cp.wait(timeout=45)!=0:raise RuntimeError("CLI transfer failed")
        proc.stdin.close()
        if proc.wait(timeout=75)!=0:raise RuntimeError("Claude test failed: "+stage)

def exercise(stack,root):
    issue_tls(root)
    sock=str(root/"redis.sock")
    password=secrets.token_hex(16)
    redis=child(stack,["redis-server","-"],cwd=root,env=BASE,stdin=sp.PIPE,stdout=sp.DEVNULL)
    redis.stdin.write(f'port 0\nsave ""\nappendonly no\nunixsocket {sock}\nrequirepass {password}\n'.encode());redis.stdin.close()
    for _ in range(150):
        if os.path.exists(sock):break
        time.sleep(.02)
    def command(*args):
        return sp.check_output(["redis-cli","-s",sock,"-n","1",*args],text=True,env=dict(BASE,REDISCLI_AUTH=password)).strip()
    def data_ids():
        # Exclude this one-shot CLIENT LIST probe.
        return sorted(row.split()[0] for row in command("CLIENT","LIST").splitlines() if "cmd=client|list" not in row)
    assert command("SET","demo:shared","T6-DB1","EX","300")=="OK"
    tokens=[secrets.token_hex(32) for _ in range(2)]
    clients=root/"clients"
    clients.touch(mode=0o600)
    clients.write_text("mac manager "+tokens[0]+"\ncontainer reader "+tokens[1]+"\n")
    base=[BIN,"-dir",root/"state"]
    svc=child(stack,[*base,"http","-manage","-clients",clients,"-listen","127.0.0.1:0","-host","host.docker.internal",
                    "-tls-cert",root/"server.pem","-tls-key",root/"server.key"],
              cwd=root,env=dict(BASE,HOME=str(root),REDISPILOT_SECRET_DEMO=password),stderr=sp.PIPE)
    url=svc.stderr.readline().decode().strip().split()[-1]
    assert re.fullmatch(r"https://127[.]0[.]0[.]1:[0-9]+/mcp",url)
    port=int(url.split(":")[-1].split("/")[0])
    mac=Codex(stack,root,url,tokens[0])
    assert not mac.call("list_connections")["connections"]
    pending=json.loads(sp.check_output([*base,"approve","-name","lab","-address",sock,"-db","1","-prefix","demo:",
         "-auth","env","-env","REDISPILOT_SECRET_DEMO"],env=dict(BASE,HOME=str(root))))
    saved=mac.call("add_connection",name="lab",revision=pending["revision"])
    assert mac.call("read",name="lab",key="demo:shared")["value"]=="T6-DB1"
    initial=data_ids()
    assert len(initial)==1
    print("Codex added lab, read DB1. Redis data client:",initial,flush=True)
    received=lambda: int(re.search(r"total_connections_received:(\d+)",command("INFO","stats")).group(1))
    before=received()
    if not os.getenv("RP_TEST_MAC_ONLY"):claude(root,port,tokens[1],"present")
    assert mac.call("read",name="lab",key="demo:shared")["value"]=="T6-DB1"
    # The only new connection is the second one-shot INFO probe.
    assert received()==before+1
    after=data_ids()
    assert initial==after
    print("Mac read again. Redis data client:",after,flush=True)
    mac.call("remove_connection",name="lab",revision=saved["revision"])
    if not os.getenv("RP_TEST_MAC_ONLY"):claude(root,port,tokens[1],"revoked")
    assert not mac.call("list_connections")["connections"]
    assert not data_ids() and command("GET","demo:shared")=="T6-DB1"
    print("Revocation verified. Data connections: 0. Redis key retained.",flush=True)

if __name__=="__main__":
    with tempfile.TemporaryDirectory(prefix="rp6-",dir="/tmp") as tmp,contextlib.ExitStack() as stack:
        exercise(stack,Path(tmp))
