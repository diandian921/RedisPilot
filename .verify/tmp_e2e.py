import sys,os,tempfile,subprocess as sp,json,tarfile,time,pathlib,shutil
NEW=pathlib.Path(sys.argv[1]).resolve(); OLDDIR=pathlib.Path(sys.argv[3]).resolve(); OLD=OLDDIR/'redispilot'
part=sys.argv[2]; NEWSK=NEW.parent/'skills/redispilot'
def tree(d): return {p.relative_to(d).as_posix():p.read_bytes() for p in pathlib.Path(d).rglob('*') if p.is_file()}
tmp=tempfile.mkdtemp(prefix='rpe-',dir='/tmp'); root=pathlib.Path(tmp)
env=dict(HOME=tmp,PATH=os.environ['PATH'])
if part=='skill':
    def sk(b,dest,*a):
        r=sp.run([b,'skill','-out',dest,*a],env=env,capture_output=True,text=True); return r.returncode,(r.stdout+r.stderr).strip()
    dest=root/'.agents/skills'; d=dest/'redispilot'
    assert sk(OLD,dest)[0]==0; orig=tree(d); assert orig==tree(OLDDIR/'skills/redispilot')
    print('check',sk(NEW,dest,'-action','check')); r=sk(NEW,dest); print('plain install over old',r); assert r[0]
    for a,want in (('update',tree(NEWSK)),('rollback',orig),('update',tree(NEWSK))):
        r=sk(NEW,dest,'-action',a); assert r[0]==0,r; assert tree(d)==want; print(a,'OK',sk(NEW,dest,'-action','check')[1])
    for f in ['SKILL.md']+['references/'+x for x in ('connections.md','credentials.md','cache-debugging.md','mutation-safety.md','performance.md')]+['references/mine.md']:
        q=root/('c'+f.replace('/','_'))/'skills'; assert sk(OLD,q)[0]==0
        with open(q/'redispilot'/f,'a') as h: h.write('\n用户自己的修改\n')
        before=tree(q/'redispilot')
        for a in ('install','update','rollback'):
            r=sk(NEW,q,'-action',a); assert r[0]!=0,(f,a,r)
        assert tree(q/'redispilot')==before; print('custom kept',f,r[1][:80])
    (d/'SKILL.md').write_text('mine')
    for a in ('update','rollback'): assert sk(NEW,dest,'-action',a)[0]!=0
    assert (d/'SKILL.md').read_text()=='mine'; print('edited after upgrade kept')
if part in('service','setup'):
    sys.path.insert(0,os.getcwd()+'/.verify')

    import recovery
    recovery.BIN=NEW; recovery.PREVIOUS={'1.2.4':'x'}
    def unpack(v,r):
        p=r/'prev'; shutil.copy(OLD,p); p.chmod(0o700); return p
    recovery.unpack=unpack
    if part=='service':
        recovery.exercise(root,recovery.VERSION,NEW,False)
        for c in (True,False): recovery.exercise(root,'1.2.4',unpack('1.2.4',root),c)
    else:
        import shared_smoke; shared_smoke.BIN=NEW
        import upgrade
if part=='scan':
    procs=[]
    def redis(name,*conf):
        w=root/name; w.mkdir(); procs.append(sp.Popen(['redis-server',*conf,'--dir',w,'--save','','--appendonly','no'],stdout=sp.DEVNULL)); 
    try:
        s=root/'s.sock'; redis('s','--port','0','--unixsocket',s,'--rename-command','CONFIG','')
        n=root/'n.sock'; redis('n','--port','0','--unixsocket',n,'--rename-command','HELLO','')
        ports=[17001,17002,17003]
        for p in ports: redis(str(p),'--port',str(p),'--cluster-enabled','yes','--bind','127.0.0.1')
        time.sleep(1.5)
        sp.run(['redis-cli','--cluster','create',*[f'127.0.0.1:{p}' for p in ports],'--cluster-yes'],check=True,stdout=sp.DEVNULL); time.sleep(2)
        for i in range(300): 
            sp.run(['redis-cli','-c','-p','17001','set',f'demo:{i}','1'],stdout=sp.DEVNULL)
        for k in (s,n): sp.run(['redis-cli','-s',k,'eval',"for i=1,300 do redis.call('set','demo:'..i,'1') end",'0'],stdout=sp.DEVNULL)
        sp.run(['redis-cli','-s',s,'acl','setuser','lim','on','>pw','~demo:*','+scan','+ping','+select','+client'],stdout=sp.DEVNULL)
        for label,b in (('1.2.4',OLD),('1.2.5',NEW)):
            st=root/('st'+label)
            def cli(*a,e=env):
                r=sp.run([b,'-dir',st,*a],env=e,capture_output=True,text=True,timeout=20); return r
            le=dict(env,REDISPILOT_SECRET_LIM='pw')
            for nm,ad,ex in (('alone',s,['-auth','none']),('nohello',n,['-auth','none']),('cluster','127.0.0.1:17001',['-auth','none']),('acl',s,['-auth','env','-env','REDISPILOT_SECRET_LIM','-username','lim'])):
                a=cli('add','-name',nm,'-address',ad,'-prefix','demo:','-read-only',*ex,e=le)
                if a.returncode: print(label,nm,'add failed',a.stderr.strip()); continue
                r=cli('scan','-name',nm,'-prefix','demo:','-strict','-pages','512',e=le)
                keys=sum(len(json.loads(l).get('keys',[])) for l in r.stdout.splitlines() if l.startswith('{'))
                i=cli('inspect','-name',nm,'-key','demo:1',e=le)
                print(label,nm,'exit',r.returncode,'keys',keys,r.stderr.strip()[:160],'| inspect',i.returncode,i.stderr.strip()[:80])
    finally:
        for p in procs: p.kill()
shutil.rmtree(tmp,ignore_errors=True)
print('PASS',part)
