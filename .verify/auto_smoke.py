"""T7. Run only in a private directory with a temporary Redis and real pipes."""
from release_version import VERSION
import contextlib, json, os, select, signal, subprocess as sp, tempfile, time
from pathlib import Path

binary = Path("bin/redispilot").resolve()
with tempfile.TemporaryDirectory(dir="/tmp",prefix="rpa-") as root, contextlib.ExitStack() as stack:
    state = Path(root)/"state"
    env = dict(PATH=os.environ["PATH"], HOME=root, REDISPILOT_SECRET_LAB="marker-never-print")
    if os.getenv("GOCOVERDIR"):env["GOCOVERDIR"]=os.environ["GOCOVERDIR"]
    args = [binary,"-dir",state]
    def start(argv):
        p=sp.Popen(argv,cwd=root,env=env,stdin=sp.PIPE,stdout=sp.PIPE,stderr=sp.PIPE,bufsize=0)
        def close():
            if p.poll() is None:
                p.terminate()
                try:p.wait(5)
                except sp.TimeoutExpired:p.kill();p.wait()
        stack.callback(close)
        return p
    def cli(*argv):
        result=sp.check_output([*args,*argv],env=env,timeout=6)
        assert b"marker-never-print" not in result
        return json.loads(result)
    def wait(check):
        for _ in range(80):
            if check():return
            time.sleep(.05)
        raise AssertionError("timeout")
    def send(p,method,params,id=1):
        req=dict(jsonrpc="2.0",method=method,params=params)
        if id:req["id"]=id
        p.stdin.write(json.dumps(req).encode()+b"\n")
    def response(p):
        assert select.select([p.stdout],[],[],6)[0],"no MCP response"
        raw=p.stdout.readline()
        assert raw,p.stderr.read(512)
        return json.loads(raw)["result"]
    def connect(p):
        send(p,"initialize",dict(protocolVersion="2025-11-25",capabilities={},clientInfo=dict(name="test",version="1")))
        out=response(p)
        assert out["serverInfo"]["version"]==VERSION
        send(p,"notifications/initialized",{},None)
        return out
    def read(p):
        send(p,"tools/call",dict(name="read",arguments=dict(name="test",key="d:k")),2)
        assert response(p)["structuredContent"]["value"]=="ok"
    def finish(p):
        p.stdin.close()
        assert p.wait(6)==0,p.stderr.read()
    def auto(*flags):return start([*args,"auto","-idle","1s",*flags])
    sock=root+"/r.sock"
    redis=start(["redis-server","--port","0","--appendonly","no","--save","","--unixsocket",sock])
    wait(lambda:os.path.exists(sock))
    sp.check_call(["redis-cli","-s",sock,"SET","d:k","ok","EX","120"],stdout=sp.DEVNULL)
    cli("add","-name","test","-address",sock,"-auth","none","-prefix","d:")
    a,b=auto(),auto("-no-skill")
    connect(a)
    assert "io.modelcontextprotocol/skills" not in str(connect(b))
    info=cli("doctor")
    assert info["sessions"]==2 and info["mode"]=="auto",info
    read(a);read(b)
    finish(a);time.sleep(1.2);read(b)
    assert cli("status")["pid"]==info["pid"]
    rejected=auto("-manage")
    assert rejected.wait(5)!=0
    env["REDISPILOT_SECRET_LAB"]="different"
    rejected=auto()
    assert rejected.wait(5)!=0 and b"different" not in rejected.stderr.read()
    env["REDISPILOT_SECRET_LAB"]="marker-never-print"
    meta=state/"runtime.json"
    saved=meta.read_bytes()
    meta.write_text(json.dumps({**json.loads(saved),"Version":"mismatch"}))
    assert auto().wait(5)!=0
    assert cli("status")["state"]=="unverified"
    meta.write_bytes(saved)
    # Hold a real read across proxy EOF. A one-second idle timer must not
    # expire while the Redis handler is still waiting on the socket.
    sp.check_call(["redis-cli","-s",sock,"CLIENT","PAUSE","1650","ALL"],stdout=sp.DEVNULL)
    send(b,"tools/call",dict(name="read",arguments=dict(name="test",key="d:k")),3)
    time.sleep(.15)
    finish(b)
    time.sleep(1.1)
    assert cli("status")["state"]=="ready","premature idle shutdown during read"
    wait(lambda:cli("status")["state"]=="offline")
    print("concurrent sessions, identity, permissions, environment, pure MCP, idle exit OK")
    a=auto();connect(a)
    pid=cli("status")["pid"]
    os.kill(pid,signal.SIGKILL)
    a.wait(5)
    b=auto();connect(b);read(b)
    assert cli("status")["pid"]!=pid
    finish(b)
    wait(lambda:cli("status")["state"]=="offline")
    manual=start([*args,"local"])
    wait(lambda:cli("status")["state"]=="ready")
    assert auto().wait(5)!=0
    a=auto("-manual");connect(a);read(a);finish(a)
    time.sleep(1.2)
    assert cli("doctor")["pid"]==manual.pid
    manual.terminate();assert manual.wait(6)==0
    assert auto("-manual").wait(5)!=0
    assert cli("status")["state"]=="offline"
    print("crash recovery and manual service ownership OK")
