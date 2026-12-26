'use strict';
const $ = id => document.getElementById(id);
const names = {codex:'Codex',agy:'agy',claude:'Claude'};
const modes = {cli:'跟随 CLI',read:'只读',edit:'允许编辑',full:'最高权限'};
const permission = t=>modes[t.launch_mode] || (t.write?'编辑':'只读');
const builtIns=new Map([['deep','深度思考'],['standard','标准执行'],['lite','轻量执行']]);
const profileName=k=>builtIns.get(k==='fast'?'standard':k)||k||'手动指定';
const profileKeys=s=>[...builtIns.keys(),...Object.keys(s.profiles).filter(k=>!builtIns.has(k))];
function options(select,prefs,value){
  const keys=profileKeys(prefs);
  select.replaceChildren(...keys.map(k=>new Option(profileName(k)+(k===prefs.default_profile?' · 默认':''),k)));
  select.value=keys.includes(value)?value:prefs.default_profile;
}
const profileText = s=>[profileName(s.default_profile),s.model||'默认模型',s.effort,s.full_access?'最高权限':modes[s.mode]||'跟随 CLI'].filter(Boolean).join(' · ');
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
  $('profiles').replaceChildren();
  $('notice').hidden=true;
  $('newDefaults').textContent='';
  for(const id of ['rows','agents','prompt','result','id','meta','runtime','cwd','progress','reviewSummary','flowInfo']) $(id).replaceChildren();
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
  if(path==='/settings' && !r.ok)throw Error(await r.text());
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
    const prefs=data.defaults[agent];
    const hint=node('div',profileText(prefs),prefs.full_access?'prefSummary warning':'prefSummary');
    hint.title=hint.textContent;
    el.append(hint);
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
    const choice=node('span',null,'choice');
    choice.append(node('span',names[t.agent]),node('small',t.profile?profileName(t.profile):''));
    const model=[t.model||'跟随 CLI',t.effort].filter(Boolean).join(' · ');
    choice.append(node('small',model,'modelLine'));
    choice.title=model;
    const stamp=node('span',time.format(t.updated),'taskTime');
    if(t.runtime){
      const r=t.runtime;
      stamp.append(node('small',[(r.elapsed_ms/1000).toFixed(1)+' 秒',r.retries&&r.retries+' 重试',
        r.reported_turns&&(r.input_tokens+r.output_tokens).toLocaleString()+' Token'].filter(Boolean).join(' · ')));
    }
    row.append(node('span','#'+t.task_id.slice(-9)),choice,
      node('span',t.stalled?'进度停滞':states[t.state],'status '+(t.stalled?'blocked':t.state)),node('span',permission(t),t.launch_mode==='full'?'warning':''),
      stamp,node('span','›'));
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
    for(const field of ['meta','runtime','cwd','prompt','result','progress','reviewSummary','flowInfo']) $(field).textContent='';
    $('meta').textContent='正在读取…';
    $('cancel').hidden=$('pauseTask').hidden=$('changeProfile').hidden=$('switchHint').hidden=$('profileHistory').hidden=true;
    error.textContent='';
    d.showModal();
  }
  try{
    const t=await rpc('status',{task_id:id});
    if(id!==selection)return;
    const delivery={retrying:'等待重试',unconfirmed:'送达待核实',pending:'等待回调',ready:'等待原会话接收',sending:'正在通知',hook:'已通知原窗口',queued:'已加入回调队列',queued_warning:'已排队，唤醒有警告',resumed:'已恢复原会话',failed:'通知失败',silent:'静默结束'};
    const cycle={checking:'检查中',needs_fix:'待发起方判断',continued:'已提交下一轮',limit:'已达轮数上限',blocked:'检查受阻',passed:'检查通过',canceled:'已取消'};
    const check=t.spec.review?'代码审查':t.spec.retest?'测试':'';
    const round=t.spec.auto_fix?'第 '+t.spec.round+'/'+t.spec.max_rounds+' 轮':'';
    $('meta').textContent=[names[t.agent],states[t.state],permission(t),check,round,t.verdict,
      cycle[t.cycle_state],delivery[t.delivery],t.spec.profile&&profileName(t.spec.profile),t.spec.model||'CLI 默认模型',t.spec.effort||'CLI 默认强度',t.attempt+' 次尝试'].filter(Boolean).join(' · ');
    $('cwd').textContent=t.cwd;
    renderModel(t);
    const flow=t.flow||{};
    const control={pause:'正在暂停',paused:'已暂停',quota:'额度交接中',switch:'正在切换模型'};
    const gate={waiting:'等待验收',reject:'验收未通过',passed:'验收通过'};
    const external={pending:'等待发送',sending:'发送中',failed:'失败',delivered:'已送达',not_configured:'未配置',invalid_config:'配置有误',unconfirmed:'待核实'};
    $('flowInfo').textContent=[control[flow.control],gate[flow.gate],flow.recoveries&&'已恢复 '+flow.recoveries+' 次',
      flow.turns&&'完成判定第 '+flow.turns+' 轮',flow.remaining_percent>=0&&'剩余额度 '+flow.remaining_percent+'%',
      flow.waiting_for_reply&&'等待消息 #'+flow.waiting_for_reply+' 的答复',
      flow.checkpoint_id&&'检查点 '+flow.checkpoint_id,flow.checkpoint_error,
      flow.external_delivery&&'外部通知 '+external[flow.external_delivery]].filter(Boolean).join(' · ');
    $('flowInfo').classList.toggle('warning',Boolean(flow.checkpoint_error||flow.gate==='reject'||
      (flow.remaining_percent>=0 && flow.remaining_percent<=t.spec.quota_threshold)));
    const paused=flow.control==='paused';
    $('pauseTask').hidden=Boolean(t.spec.restore_checkpoint||(!paused&&(flow.control||!(t.state==='queued'||(t.state==='running'&&t.session_id)))));
    $('pauseTask').textContent=paused?'继续任务':'暂停任务';
    $('pauseTask').dataset.action=paused?'continue':'pause';
    const p=t.progress;
    $('progress').textContent=p?[p.stalled?'长时间无进展':'最近进度',time.format(p.updated),p.stage,p.note].filter(Boolean).join(' · '):'';
    $('progress').classList.toggle('warning',Boolean(p?.stalled));
    $('reviewSummary').textContent='';
    if(t.group_id && t.spec.review){
      const group=await rpc('group_review',{group_id:t.group_id}).catch(()=>null);
      if(id!==selection)return;
      if(group)$('reviewSummary').textContent='联合审查 '+group.verdict+' · 通过 '+group.pass+' · 有问题 '+group.fail+' · 受阻 '+group.blocked+' · 等待 '+group.pending;
    }
    $('prompt').textContent=[t.spec.prompt,t.spec.check_note && '修复说明：'+t.spec.check_note,
      t.spec.previous_task && '上次任务：'+t.spec.previous_task,t.next_task && '下一轮：'+t.next_task].filter(Boolean).join('\n');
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
    const job=await rpc('delegate',{...Object.fromEntries(new FormData(f)),write:false});
    $('new').close();f.elements.prompt.value='';
    $('agent').value=$('state').value=$('query').value='';page=0;
    await detail(job.task_id);
    await refresh();
  }catch(e){error.textContent=e.message}
  finally{btn.disabled=false}
};
$('pauseTask').onclick=async()=>{
  const btn=$('pauseTask');
  btn.disabled=true;
  try{await rpc('control',{task_id:selection,action:btn.dataset.action});await refresh()}
  catch(e){$('detail').querySelector('.problem').textContent=e.message}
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
function renderModel(t){
  const r=t.runtime, stats=[];
  if(r){
    stats.push('累计执行 '+(r.elapsed_ms/1000).toFixed(1)+' 秒','重试 '+r.retries+' 次');
    stats.push(r.reported_turns?'Token 输入 '+r.input_tokens.toLocaleString()+' / 输出 '+r.output_tokens.toLocaleString()+'（'+r.reported_turns+' 轮上报）':'Token 用量未上报');
  }
  $('runtime').textContent=stats.join(' · ');
  const history=$('profileHistory');
  history.hidden=!t.model_history?.length;
  history.querySelector('ol').replaceChildren(...(t.model_history||[]).map(m=>{
    const item=node('li');
    item.append(node('span',[time.format(m.created),names[m.agent],profileName(m.profile),m.model||'CLI',m.effort].filter(Boolean).join(' · ')),
      node('p',m.reason));
    return item;
  }));
  const canChange=!t.spec.restore_checkpoint && (!t.write||data.allow_write) &&
    (!t.flow?.control||t.flow.control==='paused') &&
    (['held','queued'].includes(t.state)||(t.state==='running'&&t.session_id));
  $('changeProfile').hidden=!canChange;
  $('switchHint').hidden=!canChange||t.state!=='running';
  if(!canChange)return;
  const select=$('nextProfile'),prefs=data.defaults[t.agent];
  const key=JSON.stringify([t.task_id,t.spec.profile,prefs.revision,t.agent,t.spec.model,t.spec.effort]);
  if(select.dataset.key!==key){
    select.dataset.key=key;
    options(select,prefs,t.spec.profile);
    for(const opt of select.options){
      const p=prefs.profiles[opt.value];
      opt.textContent=[profileName(opt.value),p.model||'CLI',p.effort].filter(Boolean).join(' · ');
      opt.disabled=opt.value===t.spec.profile&&p.model===(t.spec.model||'')&&p.effort===(t.spec.effort||'');
    }
    select.value=[...select.options].find(o=>!o.disabled)?.value||'';
  }
}
$('applyProfile').onclick=async()=>{
  const btn=$('applyProfile'),profile=$('nextProfile').value;
  if(!profile)return;
  btn.disabled=true;
  try{await rpc('control',{task_id:selection,action:'switch_profile',profile,reason:'在看板切换配置'});await refresh()}
  catch(e){$('detail').querySelector('.problem').textContent=e.message}
  finally{btn.disabled=false}
};
function newDefaults(reset=false){
  const form=$('submit').elements, prefs=data.defaults[form.agent.value];
  if(reset)options(form.profile,prefs);
  const p=prefs.profiles[form.profile.value]||prefs;
  $('newDefaults').textContent=[p.model||'CLI 默认模型',p.effort||'CLI 默认强度','本次只读'].join(' · ');
}
$('submit').elements.agent.onchange=()=>newDefaults(true);
$('submit').elements.profile.onchange=()=>newDefaults();
$('create').onclick=()=>{newDefaults(true);$('new').showModal()};
document.querySelectorAll('.close').forEach(btn=>btn.onclick=()=>btn.closest('dialog').close());
$('exit').onclick=disconnect;
$('refresh').onclick=()=>refresh().catch(()=>live('刷新失败'));
$('prev').onclick=()=>{page--;render()};
$('next').onclick=()=>{page++;render()};
for(const field of ['query','state','agent'])$(field).oninput=()=>{page=0;render()};

const prefsForm=$('preferences'), settingsDialog=$('settings');
const prefsError=prefsForm.querySelector('.problem');
const accessHelp=$('accessInfo').textContent;
let noticeTimer;
function showAgent(section){
  for(const el of $('profiles').children)el.hidden=el!==section;
  for(const btn of $('agentTabs').children)btn.setAttribute('aria-pressed',String(btn.dataset.agent===section.original.agent));
  updatePrefs();
}
function presetRow(section,key,p,active){
  const agent=section.original.agent, builtIn=builtIns.has(key);
  const row=node('div',null,'preset');
  const radio=node('input');
  radio.type='radio';radio.name='default-'+agent;radio.checked=active;
  const label=node('label',null,'pickDefault');
  const title=node('span',profileName(key));
  label.append(radio,title);
  const name=node('input');
  name.value=key;name.maxLength=64;name.placeholder='配置名';name.className='key';
  name.setAttribute('aria-label','自定义配置名');
  name.hidden=builtIn;
  const heading=node('div',null,'presetTitle');
  if(builtIn)heading.append(label,node('small',key));
  else{
    title.textContent='默认';
    heading.append(label,name);
    const remove=node('button','删除','removePreset');remove.type='button';
    remove.onclick=()=>{
      if(radio.checked)section.querySelector('[data-profile="standard"] input[type=radio]').checked=true;
      row.remove();updatePrefs();
    };
    heading.append(remove);
  }
  if(builtIn)row.dataset.profile=key;
  if(builtIn)heading.append(name);
  const model=node('input');model.name='model';model.value=p.model;model.placeholder='跟随 CLI';model.maxLength=160;model.spellcheck=false;
  const effort=node('select');effort.name='effort';
  effort.add(new Option('跟随 CLI',''));
  for(const level of section.levels)effort.add(new Option(level,level));
  effort.value=p.effort;
  const ml=node('label','模型 ID'),el=node('label','思考强度');
  ml.append(model);el.append(effort);
  row.append(heading,ml,el);section.querySelector('.presets').append(row);
  return name;
}
function readProfile(section){
  const entries=[];let selected='';
  for(const row of section.querySelectorAll('.preset')){
    const key=row.querySelector('.key').value.trim();
    if(row.querySelector('[type=radio]').checked)selected=key;
    entries.push([key,{model:row.querySelector('[name=model]').value.trim(),effort:row.querySelector('[name=effort]').value}]);
  }
  const profiles=Object.fromEntries(entries);
  const p={...section.original,profiles,default_profile:selected,...profiles[selected],
    mode:section.querySelector('[name=mode]').value,full_access:section.querySelector('[name=full_access]').checked};
  const error=entries.some(([k])=>!k||/\s|^-/.test(k)||new TextEncoder().encode(k).length>64)?'配置名不能为空、包含空格、以短横线开头或超过 64 字节':
    Object.hasOwn(profiles,'fast')?'fast 是 standard 的兼容名称，请换一个配置名':
    Object.keys(profiles).length!==entries.length?'同一执行器的配置名不能重复':'';
  return {p,error};
}
function updatePrefs(){
  const changes=[],errors=[];
  for(const section of $('profiles').children){
    const {p,error}=readProfile(section);
    if(error)errors.push(names[p.agent]+' · '+error);
    if(JSON.stringify(p)!==section.initial)changes.push(p);
    section.querySelector('.modeSelect').hidden=p.full_access;
    if(!section.hidden){
      $('accessInfo').textContent=p.full_access?names[p.agent]+' 将跳过工具审批，可能读写工作目录之外的文件。只读入口与只读任务不受影响。':accessHelp;
      $('accessInfo').classList.toggle('warning',p.full_access);
    }
  }
  prefsError.textContent=errors.join(' · ');
  $('savePrefs').disabled=!!errors.length||!changes.length;
  return errors.length?[]:changes;
}
function fillProfile(section,p){
  section.querySelector('[name=mode]').value=p.mode;
  section.querySelector('[name=full_access]').checked=p.full_access;
  section.querySelector('.presets').replaceChildren();
  for(const k of profileKeys(p))presetRow(section,k,p.profiles[k],k===p.default_profile);
}
$('configure').onclick=async()=>{
  $('profiles').replaceChildren();$('agentTabs').replaceChildren();
  $('savePrefs').disabled=$('resetPrefs').disabled=true;
  prefsError.textContent='';
  $('accessInfo').classList.remove('warning');
  $('accessInfo').textContent='正在读取设置…';
  settingsDialog.showModal();
  try{
    const {agents,efforts}=await (await request('/settings')).json();
    if(!settingsDialog.open)return;
    for(const [agent,name] of Object.entries(names)){
      const section=$('profile').content.firstElementChild.cloneNode(true);
      section.original=agents[agent];section.levels=efforts[agent];
      section.querySelector('.addPreset').onclick=()=>{
        const input=presetRow(section,'',{model:'',effort:''},false);
        input.focus();updatePrefs();
      };
      fillProfile(section,agents[agent]);section.initial=JSON.stringify(readProfile(section).p);
      $('profiles').append(section);
      const tab=node('button',name);tab.type='button';tab.dataset.agent=agent;tab.onclick=()=>showAgent(section);
      $('agentTabs').append(tab);
    }
    $('resetPrefs').disabled=false;showAgent($('profiles').firstElementChild);
  }catch(e){prefsError.textContent=e.message;$('accessInfo').textContent='请关闭设置后重试。'}
};
prefsForm.oninput=updatePrefs;
$('resetPrefs').onclick=()=>{
  const section=$('profiles').querySelector('.profile:not([hidden])');
  if(!section)return;
  const blank={model:'',effort:''};
  fillProfile(section,{mode:'',full_access:false,default_profile:'standard',profiles:{deep:blank,standard:blank,lite:{model:'',effort:'low'}}});
  updatePrefs();
};
prefsForm.onsubmit=async e=>{
  e.preventDefault();
  const changes=updatePrefs();
  if(!changes.length)return;
  $('savePrefs').disabled=true;
  try{
    await request('/settings',changes);
    settingsDialog.close();
    $('notice').textContent='已保存，新任务将使用新设置';
    $('notice').hidden=false;
    clearTimeout(noticeTimer);
    noticeTimer=setTimeout(()=>$('notice').hidden=true,2800);
    await refresh();
  }catch(e){prefsError.textContent=e.message}
  finally{$('savePrefs').disabled=false}
};
