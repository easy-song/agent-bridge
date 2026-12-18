'use strict';
const $ = id => document.getElementById(id);
const names = {codex:'Codex',agy:'agy',claude:'Claude'};
const states = {running:'运行中',queued:'排队中',held:'待批准',completed:'已完成',failed:'失败',
  canceled:'已取消',canceling:'取消中',interrupted:'已中断',blocked:'受阻'};
const time = new Intl.DateTimeFormat('zh-CN',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false});
const size = n => n >= 1024**3 ? (n/1024**3).toFixed(1)+' GiB' : +(n/1024**2).toFixed(1)+' MiB';
function node(tag,text,cls) {
  const el = document.createElement(tag);
  if(text!=null) el.textContent=text;
  if(cls) el.className=cls;
  return el;
}
for(const [k,v] of Object.entries(states)) $('state').add(new Option(v,k));
let token='', current, data, page=0, selection='', refreshing=false, dirty=false;
function live(msg,ok=false){
  $('live').textContent=msg;
  $('live').classList.toggle('connected',ok);
}
function disconnect(){
  current?.abort();
  current=null;
  token=selection='';
  data=null;
  document.querySelectorAll('dialog[open]').forEach(d=>d.close());
  $('submit').reset();
  for(const id of ['rows','agents','prompt','result','id','meta','cwd']) $(id).replaceChildren();
  $('board').hidden=$('exit').hidden=true;
  $('welcome').hidden=false;
  live('本机服务');
  $('key').focus();
}
async function request(path,body,signal=current?.signal){
  const headers={Authorization:'Bearer '+token};
  const init={headers,signal};
  if(body){init.method='POST';headers['Content-Type']='application/json';init.body=JSON.stringify(body)}
  const r=await fetch(path,init);
  if(r.status===401){disconnect();throw Error('令牌无效，请检查后重新连接。')}
  if(!r.ok) throw Error('读取失败，请检查本机服务。');
  return r;
}
async function rpc(method,params){
  const obj=await (await request('/a2a',{jsonrpc:'2.0',id:1,method,params})).json();
  if(obj.error)throw Error(obj.error.message);
  return obj.result;
}
function overview(){
  const total=data.pool.find(s=>s.agent==='total');
  $('summary').textContent=total.running+' / '+total.capacity+' 运行中 · '+total.queued+' 个排队';
  const blocks=data.agents.map(({agent,installed})=>{
    const {running,capacity,queued}=data.pool.find(s=>s.agent===agent);
    const el=node('section'), heading=node('div',null,'line'), bar=node('progress');
    heading.append(node('strong',names[agent]),node('b',running+' / '+capacity));
    bar.max=capacity;bar.value=running;bar.setAttribute('aria-label',names[agent]+' 并发');
    const state=installed?(running?'运行中':'空闲'):'未安装';
    el.append(heading,bar,node('div',state+' · '+queued+' 排队',installed?'':'warning'));
    return el;
  });
  $('agents').replaceChildren(...blocks);
  const {live,limit,free,reserve}=data.storage;
  $('usage').textContent=size(live)+' / '+size(limit);
  $('bar').max=limit;$('bar').value=live;
  $('free').textContent='可用 '+size(free)+' · 预留 '+size(reserve);
  $('free').classList.toggle('warning',free<reserve);
  render();
}
function render(){
  if(!data)return;
  const query=$('query').value.trim().toLowerCase();
  const tasks=data.tasks.filter(t=>(!$('agent').value||t.agent===$('agent').value)
    &&(!$('state').value||t.state===$('state').value)&&t.task_id.includes(query));
  const pages=Math.max(1,Math.ceil(tasks.length/10));
  page=Math.min(page,pages-1);
  const rows=tasks.slice(page*10,page*10+10).map(t=>{
    const row=node('button',null,'row');
    row.title=t.task_id;
    row.append(node('span','#'+t.task_id.slice(-9)),node('span',names[t.agent]),
      node('span',states[t.state],'status '+t.state),node('span',t.write?'编辑':'只读'),
      node('span',time.format(t.updated)),node('span','›'));
    row.onclick=()=>detail(t.task_id);
    return row;
  });
  if(!rows.length)rows.push(node('div',data.tasks.length?'没有符合条件的任务':'暂无任务，可以在这里新建只读任务。','empty'));
  $('rows').replaceChildren(...rows);
  $('counts').textContent=tasks.length+' 条 · 第 '+(page+1)+' / '+pages+' 页';
  $('prev').disabled=!page;
  $('next').disabled=page+1===pages;
}
async function detail(id){
  const d=$('detail'),error=d.querySelector('.problem');
  if(!d.open){
    selection=id;
    $('id').textContent=id;
    for(const field of ['meta','cwd','prompt','result']) $(field).textContent='';
    $('meta').textContent='正在读取…';
    $('cancel').hidden=true;
    error.textContent='';
    d.showModal();
  }
  try{
    const t=await rpc('status',{task_id:id});
    if(id!==selection)return;
    $('meta').textContent=[names[t.agent],states[t.state],t.write?'编辑':'只读',t.attempt+' 次尝试'].join(' · ');
    $('cwd').textContent=t.cwd;
    $('prompt').textContent=t.spec.prompt;
    $('result').textContent=[t.result,t.error].filter(Boolean).join('\n')||'尚无结果';
    $('cancel').hidden=!['queued','held','running'].includes(t.state);
  }catch(e){error.textContent=e.message}
}
async function refresh(){
  if(refreshing){dirty=true;return}
  refreshing=true;
  try {
    do {
      dirty=false;
      data=await (await request('/monitor/snapshot')).json();
      overview();
      if(selection)await detail(selection);
    }while(dirty&&current);
  }finally{refreshing=false}
}
async function follow(controller){
  const {signal}=controller;
  while(!signal.aborted){
    try{
      const r=await request('/events?after='+data.seq,null,signal);
      const reader=r.body.getReader();
      live('实时连接',true);
      while(!(await reader.read()).done){
        await new Promise(resolve=>setTimeout(resolve,100));
        if(signal.aborted)return;
        await refresh();
      }
    }catch(e){
      if(signal.aborted)return;
    }
    live('连接中断，正在重连');
    await new Promise(resolve=>setTimeout(resolve,4000));
  }
}
$('login').onsubmit=async e=>{
  e.preventDefault();
  const btn=e.target.querySelector('button'), error=e.target.querySelector('.problem');
  btn.disabled=true;
  error.textContent='';
  token=$('key').value.trim();$('key').value='';
  current=new AbortController();
  try{
    await refresh();
    $('welcome').hidden=true;
    $('board').hidden=$('exit').hidden=false;
    follow(current);
  }catch(e){
    disconnect();
    error.textContent=e.name==='TypeError'?'无法连接，请确认本机服务已启动。':e.message;
  }finally{btn.disabled=false}
};
$('submit').onsubmit=async e=>{
  e.preventDefault();
  const f=e.target,btn=f.querySelector('button'),error=f.querySelector('.problem');
  error.textContent='';btn.disabled=true;
  try{
    const job=await rpc('delegate',Object.fromEntries(new FormData(f)));
    $('new').close();f.elements.prompt.value='';
    $('agent').value=$('state').value=$('query').value='';page=0;
    await detail(job.task_id);
    await refresh();
  }catch(e){error.textContent=e.message}
  finally{btn.disabled=false}
};
$('cancel').onclick=async()=>{
  if(!confirm('确定取消当前任务？已产生的文件将保留。'))return;
  $('cancel').disabled=true;
  try{await rpc('cancel',{task_id:selection});await refresh()}
  catch(e){$('detail').querySelector('.problem').textContent=e.message}
  finally{$('cancel').disabled=false}
};
$('detail').onclose=()=>{selection=''};
$('create').onclick=()=>$('new').showModal();
document.querySelectorAll('.close').forEach(btn=>btn.onclick=()=>btn.closest('dialog').close());
$('exit').onclick=disconnect;
$('refresh').onclick=()=>refresh().catch(()=>live('刷新失败'));
$('prev').onclick=()=>{page--;render()};
$('next').onclick=()=>{page++;render()};
for(const field of ['query','state','agent'])$(field).oninput=()=>{page=0;render()};
