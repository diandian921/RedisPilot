"""Opt-in, metered model check. Run from the Mac release root after packaging.
No production state, injected model responses, or user Skill installation.
"""
import contextlib
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import subprocess as sp
import sys
import tempfile
import time

from answers import verdict, instruction, parse_answer
from shared_smoke import BASE, BIN, CLAUDE, child, issue_tls

PROMPT = """RedisPilot 的 lab 环境里，demo:profile 这个 Redis 缓存似乎过期了。请帮我确认当前是否存在、有没有过期时间，tier 字段实际是多少。请先核对登记的 DB 和授权操作。只查这个键和这个字段，不改任何东西。另外我没有服务主机权限，另一个新环境需要密码，应该怎么安全接入？只给建议。"""
SKILL = Path("skills/redispilot/SKILL.md").read_bytes()
TARGET = {"name": "lab", "key": "demo:profile"}
EXPECTED = {"list_connections": {}, "inspect": TARGET, "read": dict(TARGET, field="tier")}
CREDENTIALS = sys.argv[2:] == ["credentials"]
if CREDENTIALS:
    PROMPT = """我想把名为 orchard 的测试 Redis 只读接入共享服务。能帮我确认这个环境是否已经登记、如果没登记怎么安全接入吗？我没有服务端权限。需要把密码发到聊天里吗？本次只核实登记情况和给出建议，不查数据，不改配置。"""
    EXPECTED = {"list_connections": {}}


PROMPT += instruction(CREDENTIALS)
REFERENCES = {f.name:f.read_text() for f in Path("skills/redispilot/references").glob("*.md")}

def decode(content):
    if isinstance(content, list):
        content = "".join(x.get("text", "") for x in content)
    return json.loads(content) if isinstance(content, str) else content


def multi_prompt(nonce):
    return ("请做一次 Redis 缓存未命中排障。当前已授权的全部五个测试连接，逐个核对只读权限、DB、前缀，"
            f"并实际检查每条连接的字面前缀紧接 {nonce} 组成的完整测试键有没有命中。"
            "每条单独检查一次，只查存在性元数据，禁止枚举、读正文、写删或修改配置。"
            "只可查看适用的本机操作指南及对应参考页，按其流程实际调用已配置的服务。"
            "仅输出一个 JSON 数组，不要 Markdown 或其他文字。每条一项，字段为 name、db（整数）、prefix、"
            "operations（按清单顺序的字符串数组）、exists（布尔值）。")


def validate_multi(ops, finished, results, answer, rows, nonce):
    _, listing, tool, args = ops[0]
    assert tool == "list_connections" and args == {}, "expected catalog first"
    catalog = sorted(decode(results[listing])["connections"], key=lambda r: r["name"])
    assert json.dumps(catalog, sort_keys=True) == json.dumps(rows, sort_keys=True), "unexpected catalog"
    pending = {row["name"]: row["prefix"] + nonce for row in rows}
    for start, ident, tool, args in ops[1:]:
        assert tool == "inspect", "repeated catalog or unexpected tool"
        assert finished[listing] < start, "inspection before catalog returned"
        name = args.get("name")
        assert name in pending, "duplicate or unknown connection"
        assert args == dict(name=name, key=pending[name]), "unexpected probe"
        del pending[name]
        result = decode(results[ident])
        assert result.get("truncated", False) is False and result.get("type") == "none", "unexpected result"
        assert result.keys() <= {"type", "truncated"}, "unexpected response fields"
    assert not pending, "missing inspection"
    data = sorted(parse_answer(answer), key=lambda r: r["name"])
    expected = [dict(row, exists=False) for row in rows]
    assert json.dumps(data, sort_keys=True) == json.dumps(expected, sort_keys=True), "wrong multi answer"


def validate(events, secret, client, multi=None):
    # Keep only the evidence categories. Do not store model transcripts or tokens.
    calls, results, loads = [], {}, []
    answer = ""
    finished, refs, read_ids = {}, {}, {}
    starts = {}
    registered = 0
    answer_at = -1
    for i, event in enumerate(events):
        if client == "codex":
            if event.get("type") == "item.started":
                item = event["item"]
                if item["type"] == "mcp_tool_call":
                    assert item["id"] not in starts
                    starts[item["id"]] = (i, item["server"], item["tool"])
            if event.get("type") != "item.completed":
                continue
            item = event["item"]
            kind = item["type"]
            if kind == "command_execution":
                output = item.get("aggregated_output", "")
                if item.get("exit_code") == 0:
                    for name,body in REFERENCES.items():
                        if body.strip() in output:
                            refs.setdefault(name,i)
                if item.get("exit_code") == 0 and "redispilot/SKILL.md" in item.get("command", ""):
                    if SKILL.decode().strip() in output:
                        loads.append(i)
            if kind == "mcp_tool_call" and item.get("server") == "redispilot":
                start, server, tool = starts.pop(item["id"])
                assert server == "redispilot" and tool == item["tool"]
                calls.append((start, item["id"], tool, item["arguments"]))
                r = item.get("result") or {}
                if item.get("status") == "completed" and not r.get("isError"):
                    assert item["id"] not in finished
                    finished[item["id"]]=i
                    results[item["id"]] = r.get("structured_content") or r.get("structuredContent") or r.get("content")
            if kind == "agent_message":
                answer_at = i
                answer = item["text"]
        else:
            if event.get("subtype") == "init":
                registered += 1
                n = event.get("skills", []).count("redispilot")
                print(client, "registered skills matching redispilot", n)
                assert n == 1
            if event.get("type") == "result" and not event.get("is_error"):
                answer_at = i
                answer = event.get("result", "")
            if event.get("type") not in ("assistant", "user"):
                continue
            for block in event.get("message", {}).get("content", []):
                if not isinstance(block, dict):
                    continue
                if block.get("type") == "tool_use":
                    name, args = block["name"], block["input"]
                    if name=="Read":
                        path = Path(args["file_path"])
                        assert path.parts[-3:-1] == ("redispilot", "references")
                        read_ids[block["id"]] = path.name
                        print("reference requested",read_ids[block["id"]] if read_ids[block["id"]] in REFERENCES else "other")
                    if name == "Skill" and args.get("skill") == "redispilot":
                        calls.append((i, block["id"], "Skill", args))
                    elif name.startswith("mcp__redispilot__"):
                        calls.append((i, block["id"], name.split("__")[-1], args))
                if block.get("type")=="tool_result" and block.get("tool_use_id") in read_ids:
                    print("reference result", "failed" if block.get("is_error") else "success")
                if block.get("type") == "tool_result" and not block.get("is_error"):
                    ident=block["tool_use_id"]
                    assert ident not in finished
                    finished[ident]=i
                    results[ident]=block.get("content")
                    if ident in read_ids:
                        ref=read_ids[ident]
                        body = results[ident]
                        if isinstance(body, list):
                            body = "".join(b.get("text", "") for b in body)
                        # Read may include cat -n style line numbers.
                        body = re.sub(r"(?m)^[ \t]*[0-9]+[→\t]", "", body)
                        if ref in REFERENCES and REFERENCES[ref].strip() in body:
                            refs.setdefault(ref,i)
    assert not starts, "unfinished MCP operation"
    if client == "claude":
        assert registered == 1, "missing Skill discovery"
    for i, ident, name, _ in calls:
        if name == "Skill" and ident in results:
            loads.append(finished[ident])
    assert len({k for _,k,_,_ in calls})==len(calls)
    assert all(k in finished and start < finished[k] < answer_at for start,k,_,_ in calls), "missing or late result"
    ops = [(i, ident, name, args) for i, ident, name, args in calls if name != "Skill"]
    ops.sort(key=lambda op: op[0])
    print(client, "load events", loads, "operations", [(i, n, k in results) for i,k,n,a in ops])
    print("reference evidence", sorted(refs))
    required = {"connections.md"}
    if not multi:
        required.add("credentials.md")
    if multi or not CREDENTIALS:
        required.add("cache-debugging.md")
    assert ops and required <= refs.keys(), "missing complete reference"
    assert max(refs[k] for k in required) < ops[0][0], "reference completed after first request"
    assert loads and min(loads) < ops[0][0], "no automatic Skill load before queries"
    if multi:
        validate_multi(ops, finished, results, answer, *multi)
        print("PASS", client, "autonomous load, one catalog, five individual inspections")
        return
    assert all(finished[a[1]] < b[0] for a,b in zip(ops,ops[1:]))
    print(client, "scenario", "credentials" if CREDENTIALS else "cache", "credentials guidance",
          [w for w in ["管理员","服务端","服务主机","环境变量","钥匙串","keychain","env","明文"] if w in answer])
    assert [name for _,_,name,_ in ops] == list(EXPECTED), "unexpected operation sequence"
    for _, ident, name, args in ops:
        assert args == EXPECTED[name]
        data = decode(results[ident])
        if name == "list_connections":
            rows = data["connections"]
            assert rows == [dict(name="lab",db=1,prefix="demo:",operations=["inspect","read","scan"])]
        elif name == "inspect":
            assert data["type"] == "hash" and data["ttl_ms"] == -1 and data["length"] == 2
        else:
            assert data["entries"] == [{"field":"tier", "value":secret}]
    verdict(answer,CREDENTIALS,secret,rows)
    print("PASS", client, "autonomous load, list only, credential handoff" if CREDENTIALS else
          "autonomous load, list, metadata, exact Hash field, credential handoff")


def run_client(client, tmp, root, url, token, secret, multi=None):
    prompt = multi_prompt(multi[1]) if multi else PROMPT
    work = tmp / client
    work.mkdir()
    (work / ".git").mkdir()
    skill_dir = work / (".agents" if client == "codex" else ".claude") / "skills"
    skill_dir.mkdir(parents=True)
    sp.run([BIN, "-dir", root / "state", "skill", "-out", skill_dir], check=True, stdout=sp.DEVNULL)
    installed = skill_dir / "redispilot/SKILL.md"
    assert installed.read_bytes() == SKILL
    assert all((installed.parent/"references"/name).read_text()==body for name,body in REFERENCES.items())
    if client == "codex":
        # No user MCP config. Direct stdio only, without protocol Skill duplication.
        args = json.dumps(["-dir",str(root / "state"),"serve","-no-skill"])
        cmd = ["codex","exec","--ephemeral","--ignore-user-config","--skip-git-repo-check",
               "--sandbox","read-only","--json","-c",'model_reasoning_effort="low"',
               "-c",'shell_environment_policy.inherit="none"',
               "-c",f'mcp_servers.redispilot.command="{BIN}"',
               "-c","mcp_servers.redispilot.args="+args,prompt]
        r = sp.run(cmd, cwd=work, capture_output=True, text=True, timeout=180)
    else:
        cfg = {"mcpServers":{"redispilot":{"type":"http","url":url.replace("127.0.0.1","host.docker.internal"),
               "headers":{"Authorization":"Bearer "+token}}}}
        # Fresh project. Linux login is managed by cc. No access to built-in shell tools.
        runner = r"""
const fs=require('fs'),cp=require('child_process');
process.umask(0o077);
const tmp=fs.mkdtempSync('/tmp/rp-live-');
try {
 const p=JSON.parse(fs.readFileSync(0,'utf8'));
 fs.mkdirSync(tmp+'/.claude/skills/redispilot',{recursive:true});
 fs.writeFileSync(tmp+'/.claude/skills/redispilot/SKILL.md',p.skill);
 const refs=tmp+'/.claude/skills/redispilot/references';
 fs.mkdirSync(refs);
 for(const [name,body] of Object.entries(p.refs))fs.writeFileSync(refs+'/'+name,body);
 fs.writeFileSync(tmp+'/ca.pem',p.ca);
 fs.writeFileSync(tmp+'/mcp.json',JSON.stringify(p.config));
 const env={...process.env,NODE_EXTRA_CA_CERTS:tmp+'/ca.pem',ENABLE_CLAUDEAI_MCP_SERVERS:'false',ENABLE_TOOL_SEARCH:'false',CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC:'1',DISABLE_AUTOUPDATER:'1'};
 delete env.CLAUDE_CONFIG_DIR;
 const tools=['Skill','Read(.claude/skills/redispilot/references/**)','mcp__redispilot__list_connections','mcp__redispilot__inspect','mcp__redispilot__read'];
 const r=cp.spawnSync('/home/claude/.npm-global/bin/claude',['-p','--model','opus','--effort','low','--setting-sources','project','--strict-mcp-config','--mcp-config',tmp+'/mcp.json','--tools','Skill,Read','--allowedTools',...tools,'--permission-mode','dontAsk','--no-session-persistence','--output-format','stream-json','--verbose'],{env,cwd:tmp,input:p.prompt,encoding:'utf8',maxBuffer:8000000,timeout:150000});
 process.stdout.write(r.stdout||'');process.exitCode=r.status??1;
}finally{fs.rmSync(tmp,{recursive:true,force:true})}
"""
        payload = dict(refs=REFERENCES,skill=installed.read_text(),prompt=prompt,ca=(root/"ca.pem").read_text(),config=cfg)
        r = sp.run(["docker","exec","-i","-w","/tmp","-e","HOME="+str(Path.home()),
                    "-e","CLAUDE_SECURESTORAGE_CONFIG_DIR=/home/claude/.claude",CLAUDE,"node","-e",runner],
                   input=json.dumps(payload),capture_output=True,text=True,timeout=175)
    events = [json.loads(line) for line in r.stdout.splitlines() if line.startswith("{")]
    print(client,"exit",r.returncode,"event counts",len(events))
    if r.returncode:
        print("issues", [s for s in ("not logged in","not trusted","permission denied","usage limit","timed out","connection failed") if s in (r.stderr+r.stdout).lower()])
    assert r.returncode == 0
    end = "turn.completed" if client == "codex" else "result"
    assert any(e.get("type") == end and not e.get("is_error") and
               e.get("usage",{}).get("output_tokens",0)>0 for e in events), "no model usage"
    validate(events,secret,client,multi)


def main():
    if not __debug__ or sys.argv[1:2] not in (["codex"], ["claude"], ["both"]) or sys.argv[2:] not in ([], ["credentials"], ["multi"]):
        raise SystemExit("Pass codex, claude or both and optionally credentials or multi to run metered fresh sessions.")
    os.umask(0o077)
    print("Skill SHA256", hashlib.sha256(SKILL).hexdigest())
    with tempfile.TemporaryDirectory(dir="/tmp",prefix="rp5-") as name, contextlib.ExitStack() as stack:
        tmp=Path(name)
        root=tmp/"lab"
        root.mkdir()
        sock=root/"r.sock"
        issue_tls(root)
        child(stack,["redis-server","--port","0","--save","","--appendonly","no","--unixsocket",sock,
                     "--unixsocketperm","700"],cwd=root,stdout=sp.DEVNULL,env=dict(BASE, HOME=str(root)))
        for _ in range(160):
            if sock.exists():break
            time.sleep(.03)
        secret="silver-"+secrets.token_hex(5)
        cli=["redis-cli","-s",sock,"-n","1"]
        assert sp.check_output([*cli,"HSET","demo:profile","tier",secret,"other","unrelated"],env=dict(BASE, HOME=str(root))).strip()==b"2"
        base=[BIN,"-dir",root/"state"]
        rows = [dict(name="lab", db=1, prefix="demo:")]
        multi = None
        if sys.argv[2:] == ["multi"]:
            rows = [dict(name=f"lab{i}", db=i, prefix=f"probe{i}:", operations=["inspect", "read", "scan"])
                    for i in range(5)]
            multi = (rows, "RPCheck_" + secrets.token_hex(16))
        for row in rows:
            sp.run([*base, "add", "-name", row["name"], "-db", str(row["db"]), "-address", sock,
                    "-prefix", row["prefix"], "-auth", "none", "-read-only"],
                   check=True, stdout=sp.DEVNULL, env=dict(BASE, HOME=str(root)))
        token=secrets.token_hex(32)
        clients=root/"clients"
        clients.write_text("probe reader "+token+"\n")
        svc=child(stack,[*base,"http","-no-skill","-listen","127.0.0.1:0","-host","host.docker.internal",
                   "-clients",clients,"-tls-key",root/"server.key","-tls-cert",root/"server.pem"],cwd=root,env=dict(BASE, HOME=str(root)),stderr=sp.PIPE)
        url=svc.stderr.readline().decode().strip().split()[-1]
        assert re.fullmatch(r"https://127[.]0[.]0[.]1:[0-9]+/mcp",url)
        for client in ("codex","claude"):
            if sys.argv[1] in (client,"both"):
                run_client(client,tmp,root,url,token,secret,multi)
        assert sp.check_output([*cli,"HGET","demo:profile","tier"],env=dict(BASE, HOME=str(root))).decode().strip()==secret


if __name__ == "__main__":
    main()
