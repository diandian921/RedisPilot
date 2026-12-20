"""Build the candidate's license inventory from the actual binary and module cache."""
import json, os, shutil, subprocess as sp, sys
from pathlib import Path

exe=Path(sys.argv[1])
root=exe.parent/'third-party'
root.mkdir(exist_ok=True)
def go(*args):
    return sp.check_output(['go',*args],text=True).strip()
data=go("version","-m",str(exe)).splitlines()
target=dict(line.split()[-1].split('=',1) for line in data if line.strip().startswith('build') and line.split()[-1].startswith(('GOOS=','GOARCH=','CGO_ENABLED=')))
modules={}
for dependency in sp.check_output(['go','list','-deps','-f','{{if .Module}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}','.'],text=True,env=dict(os.environ,**target)).splitlines():
    if dependency and not dependency.startswith('github.com/diandian921/RedisPilot '):
        name,v,directory=dependency.split(' ',2)
        modules[(name,v)]=Path(directory)
version=data[0].split()[-1]
if version!=go("env","GOVERSION"):raise SystemExit("build toolchain mismatch")
shutil.copyfile(Path(go('env','GOROOT'))/'LICENSE',root/'Go-LICENSE')
inventory=[dict(module="Go",version=version,license="BSD-3-Clause",notices=["Go-LICENSE"])]
for line in data:
    items=line.split()
    if not items:continue
    if items[0]=='=>':raise SystemExit("unexpected module replacement")
    if items[0]!='dep':continue
    _,name,v,checksum=items
    src=modules[(name,v)]
    if not src.is_absolute():raise SystemExit("module missing from cache: "+name)
    primary=next(x for x in src.iterdir() if x.name.lower() in ('license','license.txt','copying'))
    text=primary.read_text().lower()
    if name=='github.com/modelcontextprotocol/go-sdk':kind="Apache-2.0 AND MIT (transition; see upstream terms)"
    elif 'permission is hereby granted' in text:kind="MIT"
    elif 'redistribution and use' in text:kind="BSD-3-Clause" if 'neither the name' in text else "BSD-2-Clause"
    else:raise SystemExit("review license: "+name)
    notices=[]
    for f in sorted(src.iterdir()):
        if not f.is_file() or not f.name.lower().startswith(('license','copying','notice','sqlite-license')):continue
        dest=name.replace('/','_')+'-'+f.name
        shutil.copyfile(f,root/dest)
        notices.append(dest)
    inventory.append(dict(module=name,version=v,checksum=checksum,license=kind,notices=notices))
(root/'inventory.json').write_text(json.dumps(inventory,indent=2)+'\n')
print(exe.name,version,len(inventory)-1,"linked modules, upstream terms included")
