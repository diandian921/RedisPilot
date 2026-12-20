"""D2. Kill only a migration we launched. No user databases, homes or keyrings."""
import contextlib, json, os, secrets, sqlite3, subprocess as sp, tempfile, time
from recovery import PREVIOUS, unpack
from pathlib import Path
from shared_smoke import BIN, child, BASE

def run(root,stack,version):
    prev=unpack(version,root)
    sock=str(root/"redis.sock")
    secret=secrets.token_hex(24)
    env=dict(BASE,HOME=str(root),REDISPILOT_SECRET_LAB=secret)
    redis=child(stack,["redis-server","-"],cwd=root,env=BASE,stdin=sp.PIPE,stdout=sp.DEVNULL)
    redis.stdin.write(f'port 0\nsave ""\nappendonly no\nunixsocket {sock}\nrequirepass {secret}\n'.encode())
    redis.stdin.close()
    for _ in range(200):
        if os.path.exists(sock):break
        time.sleep(.02)
    sp.check_call(["redis-cli","-s",sock,"-n","1","SET","demo:one","upgraded","EX","180"],env=dict(BASE,REDISCLI_AUTH=secret),stdout=sp.DEVNULL)
    state=root/"state"
    def cli(binary,*args):
        cp=sp.run([binary,"-dir",state,*args],env=env,timeout=12,capture_output=True)
        assert secret.encode() not in cp.stdout+cp.stderr
        assert cp.returncode==0,cp.stderr[:140]
        return json.loads(cp.stdout)
    def read(binary):
        assert cli(binary,"read","-name","lab","-key","demo:one")["value"]=="upgraded"
    rec=cli(prev,"add","-name","lab","-prefix","demo:","-address",sock,"-db","1","-auth","env","-env","REDISPILOT_SECRET_LAB","-read-only")
    read(prev)
    for client,name,other in [("codex","config.toml",'[mcp_servers.other]\ncommand="untouched"\n'),
                             ("claude",".mcp.json",'{"mcpServers":{"other":{"command":"untouched"}}}')]:
        path=root/name
        path.write_text(other)
        args=["setup","-client",client,"-config",path,"-apply","-no-skill"]
        cli(prev,*args)
        baseline=path.read_bytes()
        assert cli(BIN,*args,"-replace")["change"]=="replace"
        assert "untouched" in path.read_text()
        assert cli(BIN,"list")["connections"][0]==rec
        read(BIN)
        assert cli(prev,*args,"-replace")["change"]=="replace" and path.read_bytes()==baseline
        read(prev)
        cli(BIN,*args,"-replace")
        assert cli(BIN,*args,"-remove")["change"]=="remove"
        assert "redispilot" not in path.read_text() and "untouched" in path.read_text()
        assert cli(BIN,*args,"-remove")["change"]=="unchanged"
        read(BIN)
        print(client,version,"-> candidate -> previous -> candidate uninstall retained DB and unrelated entries")
    state=root/"legacy"; state.mkdir(mode=0o700)
    db=state/"redispilot.db"
    db.touch(mode=0o600)
    row=("lab",sock,1,"demo:",0,"","fixture","env","legacy-rev","REDISPILOT_SECRET_LAB",0)
    with contextlib.closing(sqlite3.connect(db)) as conn:
        conn.execute("CREATE TABLE connections(name TEXT PRIMARY KEY,address TEXT,db INTEGER,prefix TEXT,tls INTEGER,username TEXT,description TEXT,auth TEXT,revision TEXT,ref TEXT,approved INTEGER) STRICT")
        conn.execute("INSERT INTO connections VALUES(?,?,?,?,?,?,?,?,?,?,?)",row)
        # Give the UPDATE a real journal window without modifying shipping code.
        conn.executescript("""CREATE TABLE ballast(block BLOB);
        WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<6000)
          INSERT INTO ballast SELECT zeroblob(3500) FROM n;
        CREATE TRIGGER delay AFTER UPDATE ON connections BEGIN
          UPDATE ballast SET block=zeroblob(3501);
        END;""")
    journal=Path(str(db)+"-journal")
    proc=child(stack,[BIN,"-dir",state,"list"],cwd=root,env=env,stdout=sp.PIPE,stderr=sp.PIPE)
    deadline=time.monotonic()+6
    while time.monotonic()<deadline and proc.poll() is None:
        if journal.exists() and journal.stat().st_size>65536:
            proc.kill()
            break
        time.sleep(.0005)
    out,err=proc.communicate(timeout=5)
    assert proc.returncode==-9 and secret.encode() not in out+err
    with contextlib.closing(sqlite3.connect(db)) as conn:
        assert conn.execute("PRAGMA integrity_check").fetchone()==("ok",)
        assert conn.execute("PRAGMA user_version").fetchone()==(0,)
        assert conn.execute("SELECT * FROM connections").fetchall()==[row]
        conn.executescript("DROP TRIGGER delay; DROP TABLE ballast;")
    read(BIN)
    migrated=cli(BIN,"list")["connections"][0]
    assert migrated["access"]=="default" and migrated["revision"]=="legacy-rev" and migrated["id"]
    assert cli(prev,"list")["connections"][0]==migrated
    read(prev)
    for f in root.rglob("*"):
        if f.is_file() and f!=prev:
            assert secret.encode() not in f.read_bytes(),f.name
    print("killed active legacy migration, integrity + exact rollback, retry, old client read and secret scan OK")

for version in PREVIOUS:
    with tempfile.TemporaryDirectory(dir="/tmp",prefix="up-") as tmp,contextlib.ExitStack() as stack:
        run(Path(tmp),stack,version)
