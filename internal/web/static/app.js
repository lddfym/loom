'use strict';
const $ = id => document.getElementById(id);
const panel = document.querySelector('.panel'), sidebar = document.querySelector('aside');
let id = location.hash.slice(1), data, timer, revision = 0, pending = false;
const statusText = {running:'运行中',done:'已完成',failed:'失败',stopped:'已停止'};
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
  if (!r.ok) throw new Error((await r.text()).trim());
  if (r.status===204) return;
  return r.json();
}
function showError(e) { $('error').textContent = e.message; }
function selectSession(next) {
  id = next;
  history.replaceState(null,'',location.pathname+(id?'#'+id:''));
  sidebar.classList.remove('open');
  $('text').value='';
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
    if(data.run?.Active) timer=setTimeout(()=>refresh(),550);
    else if(data.session?.task?.status==='waiting') timer=setTimeout(()=>refresh(),3000);
  } catch(e) {
    if(revision!==token) return;
    if(id && (e.message.includes('not found')||e.message.includes('invalid session id'))) return selectSession('');
    showError(e);
    if(data?.run?.Active) timer=setTimeout(()=>refresh(),1800);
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
function previewTool() {
  const spec=data.providers.find(p=>p.Name===$('provider').value);
  const agent=data.agents.find(a=>a.Name===$('agent').value);
  const current=agent && binding(agent).provider===spec?.Name;
  const selected=current && data.session?.agents?.[agent.Name]?.harness;
  const tool=spec?.Machine?.Harnesses?.find(h=>selected?h.Name===selected:h.Primary);
  $('host').textContent=tool?'Harness · '+tool.Name:spec?.Machine?.Online?'未开放所选 Harness':locationLabel(spec);
  $('host').title=$('host').textContent;
  options($('models'),modelOptions(spec,selected));
  $('model').value=current?data.session?.agents?.[agent.Name]?.model||'':'';
  $('model').placeholder=(current&&agent.Model)||tool?.DefaultModel||'工具默认值';
}
function render(reset) {
  const s=data.session, run=data.run, busy=!!run?.Active;
  const agent=s?.default_agent||data.defaultAgent;
  const log=$('log'), atEnd=log.scrollHeight-log.scrollTop-log.clientHeight<80;
  renderSessions();
  renderTask(s);
  $('title').textContent=s?.title||'新会话';
  const sandbox=s?.cwd.endsWith('/workspaces/'+s.id);
  $('cwd').textContent=sandbox?'独立工作区':s?.cwd||'发送第一条消息自动创建会话';
  $('cwd').title=s?.cwd||'';
  $('error').textContent=run?.Error||'';
  $('count').textContent=data.agents.length;
  $('members').replaceChildren(...data.agents.map(a=>{
    const row=node('div','person'), info=node('div','');
    const {spec}=binding(a), state=run?.Agents[a.Name];
    info.append(node('span','name',a.Name),node('small','',locationLabel(spec)));
    row.title=state?.Error||info.lastChild.textContent;
    row.append(avatar(a.Name),info,node('span','state '+(state?.State||''),statusText[state?.State]||'空闲'));
    const settings=button('编辑',()=>member(a.Name));
    settings.className='settings'; settings.disabled=busy||!s;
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
  for(const key of ['rename','delete','export','agent','workflow','apply','provider','model','addAgent','editTeam']) $(key).disabled=busy||!s;
  if(!data.providers.length){
    for(const key of ['apply','provider','model']) $(key).disabled=true;
  }
  $('logout').hidden=!data.loginRequired;
  $('usage').disabled=!s;
  $('send').hidden=busy; $('stop').hidden=!busy;
  const messages=(data.messages||[]).map(m=>message(m));
  for(const [name,p] of Object.entries(run?.Agents||{})){
    if(p.State==='running') messages.push(message({agent:name,text:p.Text||'正在处理…'},true));
  }
  $('empty').hidden=busy||messages.length>0;
  $('sample').hidden=data.agents.length<2;
  $('messages').replaceChildren(...messages);
  if(reset||atEnd)log.scrollTop=log.scrollHeight;
  $('text').placeholder=busy?'本批任务执行中，可先准备下一条消息…':'输入消息，或 @助手 分配任务…';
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
$('provider').onchange=previewTool;
$('apply').onclick=async()=>{
  const ok=await change('provider',{agent:$('agent').value,provider:$('provider').value,model:$('model').value.trim()});
  if(ok)$('feedback').textContent='已保存，下一轮生效';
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
  if(!data||!text||pending||data.run?.Active)return;
  pending=true;
  try {
    if(!id){
      const created=await request('new',{});
      if(id)return;
      id=created.id;
      history.replaceState(null,'','#'+id);
    }
    const target=id;
    await request('ask',{text});
    if(id!==target)return;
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
  if(!confirm('删除会话及其独立工作区？外部项目目录将保留。'))return;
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
