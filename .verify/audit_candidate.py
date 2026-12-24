"""Local checks for integrity, package contents and accidental fixture inclusion."""
from release_version import VERSION
import macos
import hashlib, json, re, subprocess as sp, tarfile, tempfile
from pathlib import Path

version=VERSION
dist=Path('dist')
assert not any(Path(name).exists() for name in (".mcp.json",".codex-plugin",".claude-plugin","plugin.json","mcp.json"))
templates={str(p.relative_to(base)):p for base in map(Path,("packaging/compat","packaging/portable")) for p in base.rglob("*") if p.is_file()}
rows=(dist/('SHA256SUMS-'+version)).read_text().splitlines()
expected={f'redispilot-{version}-{os}-{arch}.tar.gz':(os,arch)
          for os in ('darwin','linux','windows') for arch in ('amd64','arm64')}
assert len(rows)==len(expected) and {line.split()[1] for line in rows}==set(expected)
for line in rows:
    checksum,name=line.split()
    path=dist/name
    assert hashlib.sha256(path.read_bytes()).hexdigest()==checksum
    prefix=name[:-7]+'/'
    files={}
    with tarfile.open(path) as archive:
        for item in archive:
            assert item.name.startswith(prefix.rstrip('/')+'/') or item.name==prefix.rstrip('/')
            assert '..' not in Path(item.name).parts
            if item.isdir():continue
            assert item.isfile()
            key=item.name[len(prefix):]
            assert key not in files
            assert not re.search(r'(^|/)(clients|runtime[.]json|[.]env|.*[.](db|pem|key|sock))$',key)
            files[key]=archive.extractfile(item).read()
    exe='redispilot.exe' if 'windows' in name else 'redispilot'
    required={exe,'CHANGELOG.md','ROADMAP.md','scripts/install.sh','README.md','README.en.md','README.zh-CN.md','docs/cover.png','docs/demo.svg','docs/guide.md','docs/verification.md',
              'examples/compare.sh','packaging/readers.example.json','QUICKSTART.md','CANDIDATE.md','SECURITY.md','CONTRIBUTING.md',
              '.codex-plugin/plugin.json','.claude-plugin/plugin.json','.mcp.json','skills/redispilot/SKILL.md','plugin.json','mcp.json'}
    required.update('skills/redispilot/references/'+n+'.md' for n in ('connections','cache-debugging','credentials','mutation-safety','performance'))
    assert json.loads(files['plugin.json'])['version']==version
    assert json.loads(files['mcp.json'])['mcpServers']['redispilot']==dict(type='stdio',command='redispilot',args=['serve','-no-skill'])
    assert {k for k in files if not k.startswith('third-party/')}==required
    for k in required-{exe}:
        assert files[k]==templates.get(k,Path(k)).read_bytes()
    for k in required:
        assert not re.search(rb'/Users/[^/\s]+/|-----BEGIN (?:RSA |EC )?PRIVATE KEY-----|Bearer [a-f0-9]{64}|synthetic-linux|marker-never-print',files[k]),k
    for k in ['.codex-plugin/plugin.json','.claude-plugin/plugin.json']:
        assert json.loads(files[k])['version']==version
    assert json.loads(files['.mcp.json'])['mcpServers']['redispilot']==dict(command='redispilot',args=['serve','-no-skill'])
    inventory=json.loads(files['third-party/inventory.json'])
    for item in inventory:
        assert item['notices'] and item['license']
        for n in item['notices']:assert files['third-party/'+n]
    with tempfile.TemporaryDirectory() as tmp:
        binary=Path(tmp)/exe
        binary.write_bytes(files[exe])
        lines=sp.check_output(['go','version','-m',binary],text=True).splitlines()
        assert lines[0].endswith('go1.26.12') and inventory[0]['version']=='go1.26.12'
        os_name,arch=expected[name]
        flags=dict(x.strip().split(None,1)[1].split('=',1) for x in lines
                   if x.strip().startswith('build') and '=' in x)
        if os_name == "darwin":
            macos.verify(binary)
        assert flags['GOOS']==os_name and flags['GOARCH']==arch, name
        assert flags['CGO_ENABLED']==('1' if os_name=='darwin' else '0'), name
        assert any(x.split()==['path','github.com/diandian921/RedisPilot'] for x in lines),name
        deps=[tuple(x.split()[1:]) for x in lines if x.strip().startswith('dep\t')]
        assert deps and deps==[(x['module'],x['version'],x['checksum']) for x in inventory[1:]]
    print(name,'OK',len(deps),'linked modules; notices and scoped redaction checks passed')
