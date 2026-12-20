"""Exercise the installed app-server over stdio with synthetic data, no model turn."""
import json, os, re, select, subprocess as sp, tempfile, time, shutil
from pathlib import Path

binary=Path("bin/redispilot").resolve()
with tempfile.TemporaryDirectory(prefix="rpcx-",dir="/tmp") as tmp:
    root=Path(tmp)
    home=root/"codex"
    home.mkdir()
    env=dict(PATH=str(binary.parent)+":"+os.environ["PATH"],HOME=tmp,CODEX_HOME=str(home),CODEX_DISABLE_UPDATE_CHECK="1")
    sock=tmp+"/r.sock"
    redis=sp.Popen(["redis-server","--port","0","--save","","--appendonly","no","--unixsocket",sock],cwd=tmp,stdout=sp.DEVNULL)
    app=None
    try:
        for _ in range(150):
            if os.path.exists(sock):break
            time.sleep(.02)
        def redis_cmd(*args):
            return sp.check_output(["redis-cli","-s",sock,*args],env=env,text=True).strip()
        def cli(*args):
            return sp.check_output([binary,"-dir",tmp+"/state",*args],env=env,text=True)
        redis_cmd("SET","demo:one","sample","EX","300")
        rec=json.loads(cli("add","-name","demo","-address",sock,"-prefix","demo:","-auth","none"))
        pure=os.getenv("RP_TEST_SETUP")=="1"
        if pure:
            args=("setup","-client","codex","-config",str(home/"config.toml"),"-no-skill","-apply")
            assert json.loads(cli(*args))["applied"]
            assert json.loads(cli(*args))["change"]=="unchanged"
        else:
            cli("skill","-out",str(home/"skills"))
            (home/"config.toml").write_text(f'''check_for_update_on_startup = false
[analytics]
enabled = false
[mcp_servers.redispilot]
command = "{binary}"
args = ["-dir","{tmp}/state","serve","-allow-delete","{rec['id']}","-interactive"]
''')
        app=sp.Popen(["codex","app-server"],cwd=tmp,env=env,stdin=sp.PIPE,stdout=sp.PIPE,stderr=sp.DEVNULL,bufsize=0)
        seq=0
        def send(msg):
            app.stdin.write((json.dumps(msg)+"\n").encode())
        asks=[]
        allow_fixture=False
        def rpc(method,params):
            global seq
            seq+=1
            send(dict(id=seq,method=method,params=params))
            until=time.monotonic()+24
            while time.monotonic()<until:
                if not select.select([app.stdout],[],[],2)[0]:continue
                line=app.stdout.readline()
                if not line:raise RuntimeError("client exited")
                msg=json.loads(line)
                if msg.get("method")=="mcpServer/elicitation/request":
                    prompt=msg["params"]["message"]
                    assert 'key="demo:one"' in prompt and "DB=0" in prompt
                    asks.append(prompt)
                    # This test responder is bound to the disposable Redis created above.
                    assert rec["id"] in prompt and sock in prompt
                    answer={"action":"decline","content":None}
                    if allow_fixture:
                        code=re.search(r"type ([a-f0-9]{8})[.]",prompt)[1]
                        answer={"action":"accept","content":{"confirmation":code}}
                    send(dict(id=msg["id"],result=answer))
                elif "method" not in msg and msg.get("id")==seq:
                    if "error" in msg:raise RuntimeError(method,str(msg["error"])[:280])
                    return msg["result"]
            raise TimeoutError(method)
        rpc("initialize",{"clientInfo":{"name":"redispilot_test","version":"0.1.0"},"capabilities":{"experimentalApi":True}})
        send({"method":"initialized"})
        if not pure:
            skills=rpc("skills/list",{"cwds":[tmp],"forceReload":True})
            assert any(s["name"]=="redispilot" for group in skills["data"] for s in group["skills"])
            print("Codex local skill discovered",flush=True)
        thread=rpc("thread/start",{"cwd":tmp,"ephemeral":True,"sandbox":"read-only","approvalPolicy":"on-request"})["thread"]["id"]
        params={"threadId":thread,"serverName":"redispilot"}
        for _ in range(12):
            info=rpc("mcpServerStatus/list",params)
            if info["data"] and info["data"][0].get("tools"):break
            time.sleep(.25)
        assert "read" in str(info["data"]), str(info["data"])[:350]
        print("Codex MCP connected",flush=True)
        if not pure:
            res=rpc("mcpServer/resource/read",{"threadId":thread,"server":"redispilot","uri":"skill://redispilot/SKILL.md"})
            assert "name: redispilot" in str(res)
            print("Codex resource read",flush=True)
        def tool(name,args):
            return rpc("mcpServer/tool/call",{"threadId":thread,"server":"redispilot","tool":name,"arguments":args})
        args={"name":"demo","key":"demo:one"}
        read=tool("read",args)
        assert "sample" in str(read),str(read)[:300]
        print("Codex read synthetic value",flush=True)
        if pure:
            assert "skill://redispilot" not in str(info["data"])
            print("Codex setup and pure MCP read OK")
            raise SystemExit(0)
        result=tool("delete",dict(args,revision=rec["revision"]))
        assert redis_cmd("GET","demo:one")=="sample"
        assert result.get("isError"),str(result)[:300]
        print("Codex denied, data unchanged. Native form events:",len(asks))
        assert len(asks)==1
        allow_fixture=True
        result=tool("delete",dict(args,revision=rec["revision"]))
        assert len(asks)==2 and not result.get("isError") and redis_cmd("EXISTS","demo:one")=="0",str(result)[:230]
        print("Codex simulated form acceptance removed exactly the synthetic key",flush=True)
        market=root/".agents/plugins/marketplace.json"
        market.parent.mkdir(parents=True,exist_ok=True)
        plugin=root/"plugins/redispilot"
        shutil.copytree("packaging/compat",plugin)
        shutil.copytree("skills/redispilot",plugin/"skills/redispilot")
        market.write_text(json.dumps({"name":"rp-test","plugins":[{"name":"redispilot","source":{"source":"local","path":"./plugins/redispilot"},"policy":{"installation":"AVAILABLE","authentication":"ON_USE"},"category":"Developer Tools"}]}))
        desc=rpc("plugin/read",{"pluginName":"redispilot","marketplacePath":str(market.resolve())})
        assert len(desc["plugin"]["skills"])==1 and "redispilot" in str(desc["plugin"]["mcpServers"]), str(desc["plugin"]["mcpServers"])[:160]
        print("Codex parsed local plugin manifest",flush=True)
        shutil.copytree("packaging/portable",plugin,dirs_exist_ok=True)
        desc=rpc("plugin/read",{"pluginName":"redispilot","marketplacePath":str(market.resolve())})
        assert len(desc["plugin"]["skills"])==1 and "redispilot" in str(desc["plugin"]["mcpServers"])
        print("Codex parsed combined package",flush=True)
    finally:
        if app:
            app.stdin.close()
            try:app.wait(timeout=4)
            except sp.TimeoutExpired:app.kill();app.wait()
        redis.terminate()
        try:redis.wait(timeout=2)
        except sp.TimeoutExpired:redis.kill();redis.wait()
