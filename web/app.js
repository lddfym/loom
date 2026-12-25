'use strict';
const $ = id => document.getElementById(id);
const panel = document.querySelector('.panel'), sidebar = document.querySelector('aside');
let id = location.hash.slice(1), data, timer, revision = 0, pending = false;
const statusText={pending:'等待下发',submitted:'已提交',preparing:'准备输入',queued:'执行机排队中',running:'执行中',
  cancelling:'停止中',completed:'已完成',failed:'失败',cancelled:'已停止',withdrawn:'已撤回',unknown:'结果待确认'};
const node = (tag, cls, text) => {
  const el = document.createElement(tag);
  el.className = cls;
  el.textContent = text;
  return el;
};
function options(el, pairs, selected) {
  el.replaceChildren(...pairs.map(([v,label])=>new Option(label||v,v)));
  if (selected) el.value = selected;
}
async function request(action, input = {}) {
  const r = await fetch('/api/'+action, {method:'POST',headers:{'X-Loom':'1','Content-Type':'application/json'},body:JSON.stringify({id,...input})});
  if (r.status===401) location.replace('/login.html'+location.hash);
  if (!r.ok) throw Object.assign(new Error((await r.text()).trim()), {status:r.status});
  if (r.status===204) return;
  return r.json();
}
function showError(e) { $('error').textContent = e.message; }
function selectSession(next) {
  id = next;
  $('trace').value='';
  history.replaceState(null,'',location.pathname+(id?'#'+id:''));
  sidebar.classList.remove('open');
  $('attachments').value='';$('attachmentURL').value='';$('text').value='';$('delivery').value='';
  refresh(true);
}
async function refresh(reset=false) {
  clearTimeout(timer);
  const token=++revision;
  try {
    const next=await request('state');
    if (revision!==token) return;
    if(data && data.agents.map(a=>a.Name).join()!==next.agents.map(a=>a.Name).join()) reset=true;
    data=next;
    if (!id && data.sessions?.length) return selectSession(data.sessions[0].id);
    render(reset);
    document.body.classList.remove('loading');
    if(data.run?.Active||data.session?.executions?.some(x=>x.State==='unknown'&&!x.Confirmed)) timer=setTimeout(()=>refresh(),550);
    else if(data.session?.status==='waiting') timer=setTimeout(()=>refresh(),3000);
  } catch(e) {
    if(revision!==token || e.status===401) return;
    if(id && (e.message.includes('not found')||e.message.includes('invalid session id'))) return selectSession('');
    document.body.classList.remove('loading');
    showError(e);
    if(data?.run?.Active||data?.session?.status==='waiting') timer=setTimeout(()=>refresh(),1800);
  }
}
function button(label,fn) {
  const b=node('button','',label); b.type='button'; b.onclick=fn; return b;
}
function avatar(name) {
  const index=data.agents.findIndex(a=>a.Name===name);
  return node('span','avatar '+(index<0?'me':index%2?'alt':''),name.slice(0,1).toUpperCase());
}
function message(m,live=false) {
  const user=m.role==='user', author=m.role==='system'?'Loom → '+m.agent:m.from||(user?'我':m.agent);
  const article=node('article',user&&!m.from?'user':'');
  const by=node('div','by');
  by.append(avatar(author),node('span','',author+(user?' → '+m.agent:'')));
  const stamp=live?'回答中':new Date(m.ts).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit'});
  by.append(node('small','',[m.provider,m.model,stamp].filter(Boolean).join(' · ')));
  article.append(by,node('div','body',m.text));
  if(m.evidence?.length){
    const list=node('details','detail');
    list.append(node('summary','','本轮依据 · '+m.evidence.length));
    for(const h of m.evidence){
      if(h.notice)article.append(node('div','detail',[h.notice,h.source,h.value].filter(Boolean).join(' · ')));
      list.append(node('p','',[h.key,h.description,h.scope,h.when,h.source,h.value,h.notice].filter(Boolean).join(' · ')));
    }
    article.append(list);
  }
  return article;
}
function binding(a) {
  const provider=a.Provider;
  return {provider,spec:data.providers.find(p=>p.Name===provider)};
}
function locationLabel(spec) {
  if(!spec)return '未接入 Runtime';
  return (spec.Machine?.Settings?.label||spec.Name)+(spec.Machine?.Online?'':'（离线）');
}
function previewTool(reset=true) {
  const spec=data.providers.find(p=>p.Name===$('provider').value);
  const agent=data.agents.find(a=>a.Name===$('agent').value);
  const record=agent?.Provider===spec?.Name && data.session?.agents?.[agent?.Name];
  const list=spec?.Machine?.Harnesses||[];
  if(reset){
    const choices=list.map(h=>[h.Name,h.Name]);
    if(record?.harness&&!list.some(h=>h.Name===record.harness))choices.push([record.harness,record.harness+'（不可用）']);
    options($('tool'),[['','沿用默认'],...choices],record?.harness);
  }
  const selected=$('tool').value;
  const tool=selectedTool(spec,selected);
  const current=record && selected===(record.harness||'');
  $('host').textContent=tool?'当前 · '+tool.Name:spec?.Machine?.Online?'未开放所选 Harness':locationLabel(spec);
  options($('models'),modelOptions(spec,selected));
  $('model').value=current?record.model||'':'';
  const profile=data.catalog.agents?.[record?.profile];
  const inherited=profile && (!profile.provider||profile.provider===spec?.Name) && profile.model;
  const fallback=inherited||(current&&!record.model&&agent.Model)||spec?.Machine?.Settings?.models?.[tool?.Name]||tool?.DefaultModel;
  $('model').placeholder=fallback||'工具默认值';
  const update=value=>effortOptions($('effort'),tool,$('model').value.trim()||fallback,value);
  $('model').oninput=()=>update('');
  update(current?record.effort:'');
}
function executionInfo(x,canWithdraw){
  const info=node('div','execution '+x.State);
  if(x.Kind==='prompt')info.append(node('strong','','@'+x.Agent));
  const cfg=x.Config;
  const label=[statusText[x.State],cfg?.Provider,cfg?.Harness,cfg?.Model,cfg?.Effort].filter(Boolean).join(' · ');
  info.append(node('span','',label));
  if(canWithdraw)info.append(button('撤回消息',()=>change('withdraw',{messageID:x.MessageID})));
  if(['pending','submitted','preparing','queued','running'].includes(x.State)){
    info.append(button(x.State==='running'?'终止':'取消此项',()=>change('interrupt',{executionID:x.ID})));
  }
  if(x.State==='unknown'){
    if(!x.Confirmed)info.append(x.StopRequested?node('span','','已请求停止'):button('请求停止',()=>change('interrupt',{executionID:x.ID})));
    if(x.Confirmed)info.append(node('span','','已核对'));
    else info.append(button('核对后继续',()=>{
      if(confirm('请先检查工作目录。确认后将继续处理后续消息，原请求不会重跑。'))change('confirm',{executionID:x.ID});
    }));
  }
  const live=data.run?.Agents[x.Agent];
  if(x.Pending)info.append(node('div','', (x.State==='running'?'插话待送达 · ':x.State==='unknown'?'插话送达待确认 · ':'插话未送达 · ')+x.Pending));
  const reason=x.Error||(live?.ID===x.ID?live.Error:'');
  if(reason&&x.State!=='cancelled')info.append(node('div','',reason));
  if(x.Partial)info.append(node('div','',x.Partial));
  info.append(button('详情',()=>executionDetail(x)));
  return info;
}

$('trace').onchange=()=>render(false);

async function executionDetail(x){
  const session=id;
  begin('@'+x.Agent+' · '+statusText[x.State],false);
  detail('执行编号',x.ID);
  for(const source of x.Links||[]){
    const label=source.relation==='aggregate'?'汇总自':'委派自';
    fields.append(button(label+' '+source.execution_id,async()=>{
      try{
        const origin=await request('state',{id:source.session_id});
        const prev=origin.session?.executions?.find(v=>v.ID===source.execution_id);
        if(!prev)throw new Error('来源执行不可用');
        if(source.session_id!==id){selectSession(source.session_id);data=origin;}
        executionDetail(prev);
      }catch(err){showError(err);}
    }));
  }
  for(const artifactID of [...x.Artifacts||[],...x.Outputs||[]]){
    fields.append(button((x.Outputs?.includes(artifactID)?'下载产物 ':'下载附件 ')+artifactID.slice(0,8),async()=>{
      try{
        const response=await storageRequest({id:session,executionID:x.ID,artifactID});
        const link=document.createElement('a');
        link.href=URL.createObjectURL(await response.blob());
        link.download=artifactID;
        link.click();
        setTimeout(()=>URL.revokeObjectURL(link.href),60000);
      }catch(err){showError(err);}
    }));
  }
  if(x.SubmittedAt&&data.storage)fields.append(button('回放执行记录',()=>replay(session,x.ID)));
  const c=x.Config;
  if(c)detail('下发快照',[c.Provider,c.Harness,c.Model,c.Effort,c.Cwd,c.Workflow,...c.Tools||[]].filter(Boolean).join(' · '));
  for(const [label,t] of [['创建',x.CreatedAt],['提交',x.SubmittedAt],['启动',x.StartedAt],['结束',x.FinishedAt]]){
    if(t)detail(label,new Date(t).toLocaleString('zh-CN'));
  }
  const records=(data.messages||[]).filter(m=>m.execution_id===x.ID);
  if(!records.some(m=>m.source_id)&&x.Input)detail(x.State==='pending'?'待下发':x.State==='unknown'?'送达待核对':x.SubmittedAt?'尚未确认启动':'未送达',x.Input);
  for(const m of records)detail(m.kind==='steer'?'已送达插话':m.role==='assistant'?'执行结果':m.from?'来自 @'+m.from:'已启动的分工',m.text);
  if(x.Pending)detail(x.State==='running'?'插话待送达':'插话未确认送达',x.Pending);
  if(x.Error)detail('执行说明',x.Error);
  const events=node('div','');fields.append(events);
  try{
    const history=await request('usage',{id:session});
    for(const ev of history||[]){
      if(ev.execution_id===x.ID&&ev.type.startsWith('tool.'))events.append(node('div','detail',(ev.type==='tool.start'?'调用工具 · ':'工具结束 · ')+ev.detail));
    }
  }catch(e){events.textContent=e.message;}
}

function transcript(records,executions,agent){
  const blocked=new Set(executions.filter(x=>x.State!=='pending').map(x=>x.MessageID));
  if(agent){
    records=records.filter(m=>m.agent===agent||m.from===agent);
    executions=executions.filter(x=>x.Agent===agent||x.From===agent);
  }
  const started=new Set(records.filter(m=>m.source_id).map(m=>m.execution_id));
  const byID=new Map(executions.map(x=>[x.ID,x]));
  const entries=records.map(m=>({m,x:m.source_id&&byID.get(m.execution_id)}));
  for(const x of executions){
    if(started.has(x.ID))continue;
    entries.push({x,m:{agent:x.Agent,from:x.From,role:x.Kind==='prompt'?'user':'system',text:x.Input,ts:x.CreatedAt}});
  }
  const groups=new Map();
  for(const x of executions){
    if(x.Kind!=='prompt')continue;
    if(!groups.has(x.MessageID))groups.set(x.MessageID,[]);
    groups.get(x.MessageID).push(x);
  }
  entries.sort((a,b)=>Date.parse(a.x?.CreatedAt||a.m.ts)-Date.parse(b.x?.CreatedAt||b.m.ts));
  const rendered=new Set();
  const output=[];
  for(const {m,x} of entries){
    if(agent&&x?.Kind==='prompt'&&x.State!=='withdrawn'){
      const item=message(m);
      item.append(executionInfo(x,!blocked.has(x.MessageID)));
      output.push(item);continue;
    }
    const group=x?.Kind==='prompt'&&groups.get(x.MessageID);
    if(!group){
      const item=message(m);
      if(x)item.append(executionInfo(x,false));
      output.push(item);
      continue;
    }
    if(rendered.has(x.MessageID))continue;
    rendered.add(x.MessageID);
    const first=group[0];
    const withdrawn=first.State==='withdrawn';
    const item=message({...m,ts:first.CreatedAt,agent:[...new Set(group.map(v=>v.Agent))].join('、'),
      text:withdrawn?'消息已撤回':first.Original||m.text});
    if(withdrawn)item.querySelector('.by').classList.add('execution','withdrawn');
    else{
      group.forEach((v,i)=>item.append(executionInfo(v,i===0&&!blocked.has(x.MessageID))));
    }
    output.push(item);
  }
  return output;
}

function deliveryOptions(run){
  const el=$('delivery'), previous=el.value;
  const choices=[['','普通发送']];
  for(const [name,p] of Object.entries(run?.Agents||{})){
    if(p.State==='running'&&p.CanSteer&&!p.Pending)choices.push([p.ID,'插入 @'+name+' 当前轮']);
  }
  // Never turn an addressed supplement into a new message on a refresh.
  if(previous&&!choices.some(([key])=>key===previous))choices.push([previous,'该轮已结束，请重选']);
  if(JSON.stringify(choices)!==el.dataset.choices){
    options(el,choices,previous);el.dataset.choices=JSON.stringify(choices);
  }
  el.hidden=choices.length===1;
}
function render(reset) {
  const s=data.session, run=data.run, busy=!!run?.Active;
  const agent=s?.default_agent||data.defaultAgent;
  const log=$('log'), atEnd=log.scrollHeight-log.scrollTop-log.clientHeight<80;
  renderSessions();
  renderSession(s);
  $('title').textContent=s?.title||'新会话';
  const path=s?.agents?.[agent]?.cwd;
  $('cwd').textContent=s?'@'+agent+' · '+(path||'请设置工作目录'):'首次发送使用执行机根目录（.）';
  $('cwd').title=path||'';
  const trace=$('trace');
  trace.hidden=!s;
  if(reset)options(trace,[['','全部轨迹'],...data.agents.map(a=>[a.Name,'@'+a.Name])],trace.value);
  $('error').textContent=run?.Error||'';
  $('count').textContent=data.agents.length;
  $('members').replaceChildren(...data.agents.map(a=>{
    const row=node('div','person'), info=node('div','');
    const {spec}=binding(a), state=run?.Agents[a.Name];
    info.append(node('span','name',a.Name),node('small','',locationLabel(spec)));
    row.title=state?.Error||info.lastChild.textContent;
    row.append(avatar(a.Name),info,node('span','state '+(state?.State||''),statusText[state?.State]||'空闲'));
    const settings=button('编辑',()=>member(a.Name));
    settings.className='settings'; settings.disabled=!s;
    settings.setAttribute('aria-label','编辑 '+a.Name);
    row.append(settings);
    const record=s?.agents?.[a.Name];
    const details=[record?.profile,record?.harness,...(data.catalog.agents?.[record?.profile]?.tags||[]),...(record?.tags||[])].filter(Boolean);
    if(details.length)info.append(node('small','',details.join(' · ')));
    return row;
  }));
  if(reset) {
    const agents=data.agents.map(a=>[a.Name,'@'+a.Name]);
    const tools=data.providers.map(p=>[p.Name,locationLabel(p)]);
    options($('agent'),agents,agent);
    const initial=[...data.initial.map(a=>a.Name),...keys(data.catalog.agents)];
    options($('initial'),initial.map(name=>[name,'@'+name]),initial.includes(agent)?agent:data.defaultAgent);
    options($('initialTool'),[['','使用助手配置'],...tools]);
    options($('workflow'),data.workflows.map(w=>[w,w==='none'?'无工作流':'工作流 · '+w]),s?.workflow||'default');
    const current=binding(data.agents.find(a=>a.Name===agent)||data.agents[0]);
    options($('provider'),tools,current.provider);
    previewTool();
    $('feedback').textContent='';
    $('choices').replaceChildren(...data.agents.map(a=>button('@'+a.Name,()=>{
      const input=$('text');
      input.value+=(input.value && !input.value.endsWith('\n')?'\n':'')+'@'+a.Name+' ';
      $('choices').hidden=true; input.focus();
    })));
  }
  for(const key of ['rename','delete','workflow','addAgent','editTeam']) $(key).disabled=busy||!s;
  for(const key of ['export','agent','apply','provider','tool','model','effort'])$(key).disabled=!s;
  if(!data.providers.length){
    for(const key of ['apply','provider','tool','model','effort']) $(key).disabled=true;
  }
  $('logout').hidden=!data.loginRequired;
  $('usage').disabled=!s;
  $('stop').hidden=!busy;
  deliveryOptions(run);
  const messages=transcript(data.messages||[],s?.executions||[],trace.value);
  for(const [name,p] of Object.entries(run?.Agents||{})){
    if(trace.value&&name!==trace.value)continue;
    if(p.Text&&['running','cancelling'].includes(p.State)) messages.push(message({agent:name,text:p.Text||statusText[p.State]+'…'},true));
  }
  $('empty').hidden=busy||messages.length>0;
  $('sample').hidden=data.agents.length<2;
  $('messages').replaceChildren(...messages);
  if(reset||atEnd)log.scrollTop=log.scrollHeight;
  $('attachments').hidden=$('attachmentURL').hidden=!data.storage;
  $('text').placeholder=busy?'继续发送，或选择插入支持插话的助手当前轮…':'输入消息，或 @助手 分工…';
}
async function change(action,body) {
  try {await request(action,body);await refresh(true);return true;}
  catch(e){await refresh(true);showError(e);return false;}
}
$('sample').onclick=()=>{
  $('text').value='@'+data.agents[0].Name+' 梳理项目的核心模块\n@'+data.agents[1].Name+' 检查测试覆盖的主要风险';
  $('text').focus();
};
$('mention').onclick=()=>{$('choices').hidden=!$('choices').hidden;};
$('provider').onchange=()=>previewTool();
$('tool').onchange=()=>previewTool(false);
$('apply').onclick=async()=>{
  const ok=await change('provider',{agent:$('agent').value,provider:$('provider').value,harness:$('tool').value,effort:$('effort').value,model:$('model').value.trim()});
  if(ok){
    $('feedback').textContent='已保存，尚未下发的工作将使用新设置';
    if(!data.session.agents[$('agent').value].cwd)member($('agent').value);
  }
};
$('workflow').onchange=()=>change('workflow',{workflow:$('workflow').value});
$('agent').onchange=()=>change('agent',{agent:$('agent').value});
$('new').onclick=()=>{sidebar.classList.remove('open');$('newError').textContent='';$('create').showModal();};
$('back').onclick=()=>$('create').close();
$('newForm').onsubmit=async e=>{
  e.preventDefault();
  try {
    const session=await request('new',{text:$('name').value.trim(),cwd:$('path').value.trim(),agent:$('initial').value,provider:$('initialTool').value});
    $('create').close();$('newForm').reset();selectSession(session.id);
  }catch(err){$('newError').textContent=err.message;}
};
$('text').onkeydown=e=>{
  if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing){e.preventDefault();$('composer').requestSubmit();}
};
$('composer').onsubmit=async e=>{
  e.preventDefault();
  const text=$('text').value.trim();
  if(!data||!text||pending||(id&&data.session?.id!==id))return;
  pending=true;
  try {
    if(!id){
      const created=await request('new',{cwd:'.'});
      if(id)return;
      id=created.id;
      history.replaceState(null,'','#'+id);
    }
    const target=id;
    const executionID=$('delivery').value;
    const files=[...$('attachments').files];
    const source=$('attachmentURL').value.trim();
    if((source||files.length)&&executionID)throw new Error('附件请通过下一轮消息发送');
    const artifacts=[];
    if(source){
      const response=await storageRequest({id:target,import:true},{method:'POST',body:JSON.stringify({url:source})});
      artifacts.push((await response.json()).artifact_id);
    }
    for(const file of files){
      const body=new FormData();
      body.append('file',file);
      const response=await storageRequest({id:target},{method:'POST',body});
      artifacts.push((await response.json()).artifact_id);
    }
    if(id!==target)return;
    await request(executionID?'steer':'ask',{id:target,text,executionID,artifacts});
    if(id!==target)return;
    $('delivery').value='';$('attachments').value='';$('attachmentURL').value='';
    if($('text').value.trim()===text)$('text').value='';$('choices').hidden=true;
    await refresh(true);
  }catch(e){showError(e);}
  finally{pending=false;}
};
$('stop').onclick=()=>change('stop');
$('export').onclick=()=>{
  const session=data?.session;
  if(!session || session.id!==id)return;
  const lines=['# '+(session.title||session.id),'','工作流 · '+session.workflow,''];
  for(const m of data.messages||[]){
    const who=m.role==='user'?'我':m.role==='system'?'系统':'@'+m.agent;
    const sender=m.from?' · 来自 @'+m.from:'';
    lines.push('## '+m.seq+' · '+who+sender+' · '+m.ts,'',m.text,'');
  }
  const link=document.createElement('a');
  link.href=URL.createObjectURL(new Blob([lines.join('\n')],{type:'text/markdown;charset=utf-8'}));
  link.download='loom-'+session.id+'.md';
  link.click();
  setTimeout(()=>URL.revokeObjectURL(link.href),1000);
};
$('rename').onclick=()=>{const text=prompt('会话名称',data.session.title||'');if(text?.trim())change('rename',{text:text.trim()});};
$('delete').onclick=async()=>{
  if(!confirm('删除会话记录？执行机上的工作目录会保留。'))return;
  try{await request('delete');selectSession('');}catch(e){showError(e);}
};
$('team').onclick=()=>panel.classList.add('open');
$('close').onclick=()=>panel.classList.remove('open');
$('menu').onclick=()=>sidebar.classList.toggle('open');
document.addEventListener('click',e=>{
 if(!sidebar.contains(e.target)&&e.target!==$('menu'))sidebar.classList.remove('open');
 if(!panel.contains(e.target)&&e.target!==$('team'))panel.classList.remove('open');
 if(e.target!==$('mention'))$('choices').hidden=true;
});

$('logout').onclick=async()=>{
  try {
    await request('logout');
    location.replace('/login.html');
  } catch(e) { showError(e); }
};

async function storageRequest(params,options={},after=''){
  const grant=await request('storage',params);
  const url=new URL(grant.url,location.origin);
  if(after)url.searchParams.set('after',after);
  const response=await fetch(url,{...options,redirect:'error',credentials:'omit',headers:{Authorization:'Bearer '+grant.token}});
  if(!response.ok)throw new Error(response.status===410?'内容已回收':'存储访问失败 '+response.status);
  return response;
}
async function replay(session,executionID){
  const box=node('div','detail','正在读取记录…');
  fields.append(box);
  try{
    let after='';
    do{
      const page=await (await storageRequest({id:session,executionID},{},after)).json();
      if(!box.isConnected)return;
      if(!after)box.replaceChildren();
      for(const r of page.records){
        box.append(node('pre','detail',r.id+' · '+r.direction+' · '+r.observed_at+'\n'+JSON.stringify(r.data,null,2)));
      }
      after=page.next_after;
      if(!after)box.append(node('div','',page.complete===null?'尚未确认完整性':page.complete?'记录完整':'存在缺帧'));
    }while(after);
  }catch(e){box.textContent=e.message;}
}
