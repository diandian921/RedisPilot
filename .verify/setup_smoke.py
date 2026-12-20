"""Real CLI registration from staged binary paths, no global config edits."""
import json, os, shutil, subprocess as sp, tempfile
from pathlib import Path
with tempfile.TemporaryDirectory(dir='/tmp',prefix='rps-') as tmp:
    root=Path(tmp)
    env=dict(HOME=tmp,PATH=os.environ['PATH'])
    if os.getenv("GOCOVERDIR"):env["GOCOVERDIR"]=os.environ["GOCOVERDIR"]
    a,b=root/'candidate one',root/'candidate two'
    for f in (a,b):shutil.copy2('bin/redispilot',f)
    for client,name,other in [('codex','config.toml','[mcp_servers.other]\ncommand="keep-me"\n'),
                              ('claude','.mcp.json','{"mcpServers":{"other":{"command":"keep-me"}}}')]:
        config=root/name
        config.write_text(other)
        flags=['-dir',root/'state','setup','-config',config,'-client',client,'-no-skill']
        def setup(binary,*extra):
            return json.loads(sp.check_output([binary,*flags,*extra],env=env))
        assert setup(a)['change']=='add' and config.read_text()==other
        assert setup(a,'-apply')['applied']
        first=config.read_bytes()
        assert setup(a,'-apply')['change']=='unchanged' and first==config.read_bytes()
        assert setup(b,'-apply','-replace')['change']=='replace'
        assert 'candidate two' in config.read_text() and 'keep-me' in config.read_text()
        assert setup(a,'-apply','-replace')['change']=='replace'
        assert config.read_bytes()==first
        print(client,'preview, install twice, binary path upgrade and rollback OK')
    offline=sp.run([a,'doctor'],env=env,stdout=sp.PIPE,stderr=sp.PIPE)
    assert offline.returncode and json.loads(offline.stdout)['state']=='offline'
