"""Upgrade only the known signed-off fixture. Never use the user's HOME."""
from pathlib import Path
import tempfile,subprocess as sp,sys,os,json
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
    # Offline grants must never inherit active Redis probe fields.
    grant=root/"clients"
    grant.write_text("tmp reader "+"a"*64+"\n")
    grant.chmod(0o600)
    result=sp.check_output([BIN,"-dir",root/"state","doctor","-clients",grant],env=dict(HOME=tmp,PATH=os.environ["PATH"]))
    assert json.loads(result)==[{"client":"tmp","state":"no_expiry"}]
print("PASS RC5 -> candidate -> RC5 -> candidate, six files, custom edits preserved")

for previous, label in [("1.0.2","1.0.0-rc.6..1.0.2"),("1.1.0","1.1.0..1.2.0"),("1.2.0","1.1.0..1.2.0"),("1.2.1","1.2.1"),
                        ("1.2.2","1.2.2..1.2.3"),("1.2.3","1.2.2..1.2.3"),("1.2.4","1.2.4")]:
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        dest=root/".agents/skills"
        run(unpack(previous,root))
        def content():
            return {p.relative_to(dest):p.read_bytes() for p in dest.rglob("*.md")}
        original=content()
        assert "installed="+label in run(BIN,"-action","check")
        for action,ver in [("update",VERSION),("rollback",label),("update",VERSION)]:
            run(BIN,"-action",action)
            assert "installed="+ver+" " in run(BIN,"-action","check")
            if action=="rollback":
                assert content()==original
            else:
                assert content()=={p.relative_to("skills"):p.read_bytes() for p in Path("skills/redispilot").rglob("*.md")}
    print("PASS",previous,"Skill upgrade and rollback")

# No Skill content changed between 1.2.5 and 1.2.6. No swap or backup
# should occur, and an edited tree must remain protected.
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    dest = root / ".agents/skills"
    run(unpack("1.2.5", root))
    original = content()
    assert original == {p.relative_to("skills"): p.read_bytes() for p in Path("skills/redispilot").rglob("*.md")}
    run(BIN, "-action", "update")
    assert run(BIN, "-action", "check").strip() == f"installed={VERSION} available={VERSION} backup=absent"
    assert content() == original
    (dest / "redispilot/references/connections.md").write_text("custom")
    edited = content()
    run(BIN, "-action", "update", ok=False)
    assert content() == edited
print("PASS 1.2.5 identical Skill preserved, no backup, custom update rejected")
