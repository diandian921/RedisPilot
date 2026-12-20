"""Upgrade only the known signed-off fixture. Never use the user's HOME."""
from pathlib import Path
import tempfile,subprocess as sp,sys,os
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/".verify"))
from recovery import BIN,unpack,VERSION
with tempfile.TemporaryDirectory() as tmp:
    root=Path(tmp)
    old=unpack("1.0.0-rc.5",root)
    dest=root/".agents/skills"
    def run(binary,*args,ok=True):
        cp=sp.run([binary,"skill","-out",dest,*args],env=dict(HOME=tmp,PATH=os.environ["PATH"]),capture_output=True,text=True)
        assert (cp.returncode==0)==ok,cp.stderr
        return cp.stdout
    run(old)
    assert "installed=1.0.0-rc.5" in run(BIN,"-action","check")
    run(BIN,ok=False)
    for action,ver in [("update",VERSION),("rollback","1.0.0-rc.5"),("update",VERSION)]:
        run(BIN,"-action",action)
        assert "installed="+ver in run(BIN,"-action","check")
        assert len(list(dest.rglob("SKILL.md")))==1
    for p in Path("skills/redispilot").rglob("*.md"):
        assert (dest/p.relative_to("skills")).read_bytes()==p.read_bytes()
    custom=dest/"redispilot/references/credentials.md"
    custom.write_text("custom")
    for action in ["rollback","update"]:
        run(BIN,"-action",action,ok=False)
        assert custom.read_text()=="custom"
print("PASS RC5 -> candidate -> RC5 -> candidate, six files, custom edits preserved")

with tempfile.TemporaryDirectory() as tmp:
    root=Path(tmp)
    dest=root/".agents/skills"
    old=unpack("1.0.2",root)
    run(old)
    for action,ver in [("update",VERSION),("rollback","1.0.0-rc.6..1.0.2"),("update",VERSION)]:
        run(BIN,"-action",action)
        assert "installed="+ver in run(BIN,"-action","check")
    assert (dest/"redispilot/references/cache-debugging.md").read_bytes()==Path("skills/redispilot/references/cache-debugging.md").read_bytes()
print("PASS 1.0.2 Skill upgrade and rollback")
