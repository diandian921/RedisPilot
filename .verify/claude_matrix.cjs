// Run in the disposable Linux smoke container. No interactive approval is
// synthesized on behalf of Claude. A separate test MCP client changes the
// persistent policy on one ephemeral connection after a refusal.
const fs=require('node:fs'), cp=require('node:child_process'), rl=require('node:readline');
const assert=require('node:assert/strict'), crypto=require('node:crypto');
const root=process.cwd(), bin=root+'/redispilot', socket=root+'/r.sock';
const cli=(...args)=>JSON.parse(cp.execFileSync(bin,args,{encoding:'utf8'}));
const redis=(...args)=>cp.execFileSync('redis-cli',['-s',socket,'-n','1',...args],{encoding:'utf8'}).trim();
const record=()=>cli('list').connections.find(x=>x.name==='lab');
const sleep=ms=>new Promise(ok=>setTimeout(ok,ms));
async function grant(access){
 const r=record();
 assert.equal(r.address,socket);assert.equal(r.db,1);assert.equal(r.prefix,'demo:');
 const c=cp.spawn(bin,['serve','-no-skill','-manage','-interactive','-allow-delete',r.id],{timeout:15000});
 const send=m=>c.stdin.write(JSON.stringify({jsonrpc:'2.0',...m})+'\n');
 send({id:1,method:'initialize',params:{protocolVersion:'2025-11-25',capabilities:{elicitation:{form:{}}},clientInfo:{name:'test-admin',version:'1'}}});
 let asked=false,changed=false;
 for await(const line of rl.createInterface({input:c.stdout})){
  const m=JSON.parse(line);
  if(m.method==='elicitation/create'){
   const prompt=m.params.message;
   assert.ok(!asked&&prompt.includes(socket)&&prompt.includes(r.id)&&prompt.includes('PERMANENT')&&prompt.includes('to "'+access+'"'));
   asked=true;
   send({id:m.id,result:{action:'accept',content:{confirmation:prompt.match(/type ([a-f0-9]{8})/)[1]}}});
  }else if(m.id===1&&!m.method){
   send({method:'notifications/initialized'});
   send({id:2,method:'tools/call',params:{name:'change_access',arguments:{name:'lab',revision:r.revision,access}}});
  }else if(m.id===2&&!m.method){
   assert.ok(asked&&m.result&&!m.result.isError);
   changed=true;c.stdin.end();
  }
 }
 assert.ok(changed);assert.equal(record().access,access);
}
async function test(mode){
 const r=record();
 assert.equal(r.access,'default');
 const args=[mode,'-no-skill','-interactive','-allow-delete',r.id];
 let server,cfg;
 if(mode==='http'){
  const token=crypto.randomBytes(32).toString('hex');
  fs.writeFileSync('operators','test operator '+token+'\n',{mode:0o600});
  server=cp.spawn(bin,[...args,'-clients',root+'/operators','-listen','127.0.0.1:0'],{timeout:165000});
  const address=await new Promise((ok,bad)=>{
    server.stderr.once('data',line=>ok(line.toString().trim().split(' ').at(-1)));
    server.once('error',bad);
  });
  assert.match(address,/^http:\/\/127\.0\.0\.1:\d+\/mcp$/);
  cfg={type:'http',url:address,headers:{Authorization:'Bearer '+token}};
 }else{
  if(mode==='auto')args.push('-idle','4s');
  cfg={command:bin,args};
 }
 fs.writeFileSync('matrix.json',JSON.stringify({mcpServers:{redispilot:cfg}}),{mode:0o600});
 try{
  let previous=r;
  for(const phase of ['denied','granted','revoked']){
   if(phase==='granted')await grant('delete');
   if(phase==='revoked')await grant('default');
   const current=record();
   assert.equal(current.id,r.id);
   assert.equal(current.access,phase==='granted'?'delete':'default');
   if(phase!=='denied')assert.notEqual(current.revision,previous.revision);
   previous=current;
   // Use the current revision. A stale-revision failure cannot prove revocation.
   const value='fixture-'+phase;
   assert.equal(redis('SET','demo:one',value,'EX','120'),'OK');
   const p=cp.spawnSync(process.execPath,['shared_claude.cjs','--matrix',phase,current.revision],{timeout:50000,stdio:'inherit'});
   assert.equal(p.status,0);
   assert.equal(redis('EXISTS','demo:one'),phase==='granted'?'0':'1');
   if(phase!=='granted')assert.equal(redis('GET','demo:one'),value);
   assert.equal(redis('GET','demo:shared'),'T6-DB1');
   console.log('Claude',mode,phase,'current revision, read OK, delete',phase==='granted'?'applied, key gone':'denied, value intact');
  }
 }finally{
  if(server){server.kill();await new Promise(ok=>server.once('close',ok))}
  if(mode==='auto'){
   for(let i=0;i<80&&cli('status').state!=='offline';i++)await sleep(100);
   assert.equal(cli('status').state,'offline');
  }
 }
}
(async()=>{for(const mode of ['serve','auto','http'])await test(mode)})().catch(e=>{console.error(e.message);process.exit(1)});
