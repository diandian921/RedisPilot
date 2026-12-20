// Run inside the disposable test container. Claude Code makes actual MCP
// requests. The local deterministic model fixture only selects test tools.
const fs = require('node:fs'), cp = require('node:child_process');
const http = require('node:http'), https = require('node:https');
const root = process.cwd(), exe = root + '/claude.exe';
const matrix=process.argv[2]==='--matrix', pure=matrix||process.argv.includes('--pure');
const {stage,url,token} = pure ? {stage:'present'} : JSON.parse(fs.readFileSync('reader.json'));
const ca = pure ? undefined : fs.readFileSync('ca.pem');
const tools = (matrix?['read','delete']:['list_connections','read']).map(n=>'mcp__redispilot__'+n);
const pluginTest=process.argv.includes('--plugin');
let step=0;
function verifyResult(content){
 const text=JSON.stringify(content);
 if(matrix){
   if(step===1&&!text.includes('T6-DB1'))throw Error('read failed');
   if(step===2){
     const phase=process.argv[3];
     if(!['denied','granted','revoked'].includes(phase))throw Error('unexpected policy phase');
     if(phase!=='granted'&&!text.includes('operation not permitted by deployment, connection or approval'))
       throw Error('missing RedisPilot policy denial for '+phase);
     if(phase==='granted'&&content.is_error)throw Error('grant returned an error');
     if(process.argv[3]==='granted'&&!/applied.{1,8}true/.test(text))throw Error('authorized deletion not confirmed');
   }
   return;
 }
 if(step===1){
   if(stage==='present' && (!text.includes('lab') || !/db.{1,6}1/.test(text))) throw Error('missing DB 1 listing');
   if(stage==='revoked' && (!text.includes('connections') || text.includes('lab'))) throw Error('connection still listed');
 }else if(step===2){
   if(stage==='present' && !text.includes('T6-DB1')) throw Error('wrong DB value');
   if(stage==='revoked' && !text.includes('unknown connection')) throw Error('expected rejection after removal');
 }
}
async function run(){
 if(!pure) await new Promise((ok,bad)=>{
  const req=https.get(url,{ca,timeout:5000},res=>{res.resume();res.statusCode===401?ok():bad(Error('unexpected unauthenticated status '+res.statusCode))});
  req.on('timeout',()=>req.destroy(Error('container gateway timeout'))).on('error',bad);
 });
 const api=http.createServer(async(req,res)=>{
  let raw='';for await(const b of req)raw+=b;
  if(!req.url.includes('/messages') || req.url.includes('count_tokens')){res.end('{"input_tokens":10}');return}
  const body=JSON.parse(raw);
  const names=(body.tools||[]).map(t=>t.name);
  if(!pluginTest&&(!tools.every(x=>names.includes(x)) || !matrix && names.some(x=>x.endsWith('__delete')||x.endsWith('__add_connection'))))throw Error('unexpected reader tools');
  if(step>0){
   const results=body.messages.flatMap(m=>Array.isArray(m.content)?m.content:[])
    .filter(x=>x.type==='tool_result'&&x.tool_use_id==='toolu_test'+(step-1));
   if(results.length!==1)throw Error('missing or duplicate tool result');
   verifyResult(results[0]);
  }
  const use=!pluginTest&&step<2;
  const input=matrix?(step===0?{name:'lab',key:'demo:shared'}:{name:'lab',key:'demo:one',revision:process.argv[4]}):step===0?{}:{name:'lab',key:'demo:shared'};
  const block=use?{type:'tool_use',name:tools[step],id:'toolu_test'+step,input}:{type:'text',text:'Done'};
  step++;
  const msg={type:'message',id:'msg_local'+step,role:'assistant',model:body.model,content:[],stop_reason:null,usage:{input_tokens:12,output_tokens:2}};
  const reason=use?'tool_use':'end_turn';
  if(!body.stream){res.writeHead(200,{'content-type':'application/json'});res.end(JSON.stringify({...msg,content:[block],stop_reason:reason}));return}
  res.writeHead(200,{'content-type':'text/event-stream'});
  const send=(type,fields={})=>res.write('event: '+type+'\ndata: '+JSON.stringify({type,...fields})+'\n\n');
  send('message_start',{message:msg});send('content_block_start',{index:0,content_block:use?{...block,input:{}}:{type:'text',text:''}});
  send('content_block_delta',{index:0,delta:use?{type:'input_json_delta',partial_json:JSON.stringify(input)}:{type:'text_delta',text:block.text}});
  send('content_block_stop',{index:0});send('message_delta',{delta:{stop_reason:reason},usage:{output_tokens:5}});send('message_stop');res.end();
 });
 await new Promise(ok=>api.listen(0,'127.0.0.1',ok));
 const env={HOME:root,PATH:'/usr/local/bin:/usr/bin:/bin',CLAUDE_CONFIG_DIR:root+'/home',NODE_EXTRA_CA_CERTS:root+'/ca.pem',
   ...(pure?{REDISPILOT_SECRET_DEMO:process.env.REDISPILOT_SECRET_DEMO}:{}),ANTHROPIC_BASE_URL:'http://127.0.0.1:'+api.address().port,ANTHROPIC_API_KEY:'synthetic-test',CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC:'1',DISABLE_AUTOUPDATER:'1'};
 if(!pure) fs.writeFileSync('config.json',JSON.stringify({mcpServers:{redispilot:{type:'http',url,headers:{Authorization:'Bearer '+token}}}}),{mode:0o600});
 if(pluginTest){
 env.PATH=root+':'+env.PATH;
 const plugin=root+'/plugin';
 const inspect=cp.spawnSync(exe,['plugin','validate',plugin],{env,encoding:'utf8',timeout:10000});
 if(inspect.status!==0)throw Error('plugin validation: '+inspect.stdout.slice(0,400)+inspect.stderr.slice(0,240));
 const plug=cp.spawn(exe,['-p','List available test tools.','--no-session-persistence','--plugin-dir',plugin,'--tools','','--setting-sources','','--output-format','stream-json','--verbose'],{env,timeout:32000});
 let plugOut='';plug.stdout.on('data',x=>plugOut+=x);plug.stderr.resume();
 const plugExit=await new Promise(ok=>plug.on('exit',ok));
 const info=plugOut.trim().split('\n').filter(x=>x.startsWith('{')).map(x=>JSON.parse(x)).find(x=>x.subtype==='init');
 const skills=info?.skills?.filter(x=>x.includes('redispilot'))||[];
 const tools=info?.tools?.filter(x=>x.includes('redispilot'))||[];
 console.log(JSON.stringify({plugExit,skills,tools}));
 if(plugExit!==0||skills.length!==1||!tools.some(x=>x.endsWith('__read'))) throw Error('plugin discovery unverified');
 console.log("PASS Claude plugin discovery");
 return;
 }
 const child=cp.spawn(exe,['-p','List connections and look up the shared demo cache.','--strict-mcp-config','--mcp-config',root+(matrix?'/matrix.json':'/config.json'),
 '--setting-sources','','--tools','','--allowedTools',...tools,'--output-format','stream-json','--verbose','--no-session-persistence'],{env,timeout:40000});
 child.stdout.resume();child.stderr.resume();
 const code=await new Promise(ok=>child.on('exit',ok));
 if(code!==0||step!==3)throw Error('Claude tool sequence incomplete');
 console.log(cp.execFileSync(exe,['--version'],{env,encoding:'utf8'}).trim(), matrix?process.argv[3]:stage==='present'?'lab DB1 => T6-DB1':'empty list, read rejected');
}
run().then(()=>process.exit(0)).catch(err=>{console.error(err.message);process.exit(1)});
