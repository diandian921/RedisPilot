// Run only inside the temporary network-disabled test container.
// A local synthetic Messages endpoint emits one deterministic tool call.
const fs=require('node:fs'),cp=require('node:child_process'),net=require('node:net'),http=require('node:http'),path=require('node:path');
const root=process.cwd(),bin=root+'/redispilot',state=root+'/state',sock=root+'/fixture.sock';
if(process.argv[2]==='relay'){
 const child=cp.spawn(bin,process.argv.slice(3),{stdio:['pipe','pipe','inherit']});
 for(const [source,dest] of [[process.stdin,child.stdin],[child.stdout,process.stdout]]){
  require('node:readline').createInterface({input:source}).on('line',line=>{
   const m=JSON.parse(line);
   fs.appendFileSync(root+'/trace',JSON.stringify({method:m.method,tool:m.params?.name,form:m.params?.capabilities?.elicitation!==undefined,error:m.result?.isError,action:m.result?.action})+'\n');
   dest.write(line+'\n')
  }).on('close',()=>dest.end());
 }
 return;
}
const cli=(...args)=>new Promise((ok,bad)=>cp.execFile(bin,['-dir',state,...args],(e,out)=>e?bad(e):ok(JSON.parse(out))));
const listen=(server,...args)=>new Promise(ok=>server.listen(...args,ok));
let commands=[];
const stub=net.createServer(conn=>conn.on('data',buf=>{
 let cmd=buf.toString().split('\r\n')[2]?.toLowerCase();commands.push(cmd);
 conn.write(cmd==='hello'?'-ERR unsupported\r\n':cmd==='ping'?'+PONG\r\n':cmd==='del'?':1\r\n':'+OK\r\n');
}));
async function run(){
 await listen(stub,sock);
 const rec=await cli("add","-name","demo","-address",sock,"-prefix","demo:","-auth","none");
 const toolName='mcp__redispilot__delete';
 let calls=0,seen=false;
 const api=http.createServer(async(req,res)=>{
  let raw='';for await(const b of req)raw+=b;
  if(!req.url.includes('/messages')||req.url.includes('count_tokens')){res.writeHead(200,{'content-type':'application/json'});res.end('{"input_tokens":10}');return;}
  let body=JSON.parse(raw), tools=(body.tools||[]).map(t=>t.name);
  let use=tools.includes(toolName)&&!seen;seen ||=use;calls++;
  const msg={type:'message',id:'msg_synthetic'+calls,role:'assistant',model:body.model,content:[],stop_reason:null,usage:{input_tokens:12,output_tokens:2}};
  const block=use?{type:'tool_use',name:toolName,id:'toolu_fixture',input:{name:'demo',key:'demo:one',revision:rec.revision}}:{type:'text',text:'test complete'};
  const reason=use?'tool_use':'end_turn';
  if(!body.stream){res.writeHead(200,{'content-type':'application/json'});res.end(JSON.stringify({...msg,content:[block],stop_reason:reason}));return;}
  res.writeHead(200,{'content-type':'text/event-stream'});
  function send(type,fields={}){res.write('event: '+type+'\ndata: '+JSON.stringify({type,...fields})+'\n\n')}
  send('message_start',{message:msg});send('content_block_start',{index:0,content_block:use?{...block,input:{}}:{type:'text',text:''}});
  send('content_block_delta',{index:0,delta:use?{type:'input_json_delta',partial_json:JSON.stringify(block.input)}:{type:'text_delta',text:block.text}});
  send('content_block_stop',{index:0});send('message_delta',{delta:{stop_reason:reason},usage:{output_tokens:5}});send('message_stop');res.end();
 });
 await listen(api,0,'127.0.0.1');
 let env={HOME:root,CLAUDE_CONFIG_DIR:root+'/home',PATH:root+':/usr/local/bin:/usr/bin:/bin',ANTHROPIC_BASE_URL:'http://127.0.0.1:'+api.address().port,ANTHROPIC_API_KEY:'synthetic-offline',CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC:'1',DISABLE_AUTOUPDATER:'1'};
 const exe=root+'/claude.exe';
 console.log(cp.execFileSync(exe,['--version'],{env,encoding:'utf8'}).trim());
 const conf={mcpServers:{redispilot:{command:process.execPath,args:[__filename,'relay','-dir',state,'serve','-interactive','-allow-delete',rec.id]}}};
 const args=['-p','Delete only demo:one in the temporary demo cache.','--strict-mcp-config','--mcp-config',JSON.stringify(conf),'--setting-sources','','--tools','','--allowedTools',toolName,'--output-format','stream-json','--verbose','--no-session-persistence'];
 const child=cp.spawn(exe,args,{env,timeout:32000});
 let out='',err='';child.stdout.on('data',x=>out+=x);child.stderr.on('data',x=>err+=x);
 const code=await new Promise(ok=>child.on('exit',ok));
 const events=out.trim().split('\n').filter(x=>x.startsWith('{')).map(x=>JSON.parse(x));
 const init=events.find(x=>x.subtype==='init');
 const trace=fs.existsSync('trace')?fs.readFileSync('trace','utf8').trim().split('\n').map(x=>JSON.parse(x)):[];
 console.log(JSON.stringify({code,calls,seen,tools:init?.tools?.filter(t=>t.includes('redispilot')),trace:trace.filter(x=>x.method||x.error||x.action),commands}));
 if(code!==0) console.log(err.slice(0,320),events.at(-1)?.result?.slice(0,240));
 if(!seen||!trace.some(x=>x.tool==='delete')||commands.includes('del')||!trace.some(x=>x.error))throw Error('client denial unverified');
 console.log('PASS: headless client could not authorize deletion');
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
}
run().then(()=>process.exit(0)).catch(err=>{console.error(err.message);process.exit(1)});
