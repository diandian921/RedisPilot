"""Execute the two shipped examples verbatim, each under a new HOME."""
from release_version import VERSION
import contextlib, json, os, re, subprocess as sp, tempfile
from pathlib import Path
archive=next(Path('dist').resolve().glob(f'redispilot-{VERSION}-darwin-*.tar.gz'))
for i,client in enumerate(('codex','claude')):
    with tempfile.TemporaryDirectory(dir='/tmp',prefix='q-') as tmp:
        home=Path(tmp)
        sp.run(['tar','-xzf',archive,'--strip-components','1'],cwd=tmp,check=True)
        blocks=re.findall(r'```sh\n(.*?)```',(home/'QUICKSTART.md').read_text(),re.S)
        assert len(blocks)==2
        # Put the exact example's ephemeral directory in the cleanup scope.
        with contextlib.ExitStack() as stack:
            dest=home/"isolated bin"
            sp.run(["sh","scripts/install.sh",str(dest)],cwd=tmp,check=True)
            assert (dest/"redispilot").read_bytes()==(home/"redispilot").read_bytes()
            out=sp.check_output(['sh','-c',blocks[i]],cwd=tmp,env=dict(HOME=tmp,PATH=os.environ['PATH']),text=True,timeout=25)
            _,added,read,plan=out.splitlines()
            p=json.loads(plan)
            lab=Path(p['config']).parent
            assert lab.parent==Path('/tmp') and re.fullmatch('rp-demo[.][a-zA-Z0-9]{6}',lab.name)
            assert not (lab/'cache.sock').exists() and lab.owner()==home.owner()
            import shutil
            stack.callback(shutil.rmtree,lab)
            assert json.loads(added)['access']=='read-only' and json.loads(read)['value']=='hello'
            assert p['client']==client and not p['applied'] and not Path(p['config']).exists()
            print(client,'empty HOME + shipped quick start OK')
