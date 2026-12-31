'use strict';
const $ = id => document.getElementById(id);
const panel = document.querySelector('.panel'), sidebar = document.querySelector('aside');
let id = location.hash.slice(1), data, timer, revision = 0, pending = false;
const statusText={pending:'等待下发',submitted:'已提交',preparing:'准备输入',queued:'执行机排队中',running:'执行中',
  cancelling:'停止中',completed:'已完成',failed:'失败',cancelled:'已停止',unknown:'结果待确认'};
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
function showError(e) {
  $(editor.open?'editError':'error').textContent=e.message;
}
const pickedMembers=new Map();
function selectSession(next, keepDraft=false) {
  id = next;
  $('trace').value='';
  history.replaceState(null,'',location.pathname+(id?'#'+id:''));
  sidebar.classList.remove('open');
  if(!keepDraft){
    pickedMembers.clear();clearAttachments();$('text').value='';$('delivery').value='';
  }
  return refresh(true);
}
async function refresh(reset=false) {
  clearTimeout(timer);
  const token=++revision;
  try {
    const next=await request('state');
    if (revision!==token) return;
    if(data && data.agents.map(a=>a.Name).join()!==next.agents.map(a=>a.Name).join()) reset=true;
    const draft=data && !data.session && !next.session ? selections() : null;
    data=next;
    if (!id && data.sessions?.length) return selectSession(data.sessions[0].id);
    render(reset,draft);
    document.body.classList.remove('loading');
    if(data.run?.Active||data.session?.executions?.some(x=>x.State==='unknown'&&!x.Confirmed)) timer=setTimeout(()=>refresh(),550);
    else if(data.session&&data.session.status!=='closed') timer=setTimeout(()=>refresh(),3000);
  } catch(e) {
    if(revision!==token || e.status===401) return;
    if(id && (e.message.includes('not found')||e.message.includes('invalid session id'))) return selectSession('');
    document.body.classList.remove('loading');
    showError(e);
    if(data?.run?.Active||data?.session) timer=setTimeout(()=>refresh(),1800);
  }
}
function button(label,fn) {
  const b=node('button','',label); b.type='button'; b.onclick=fn; return b;
}
function avatar(name) {
  const index=data.agents.findIndex(a=>a.Name===name);
  return node('span','avatar '+(index<0?'me':index%2?'alt':''),name.slice(0,1).toUpperCase());
}
function displayBlocks(m){
  if(!m.content?.length)return [m.text];
  const names=new Map(Object.entries(data.session?.agents||{}).map(([name,a])=>[a.id,name]));
  names.set(data.session?.human_id,'我');
  const sequence=new Map((data.messages||[]).map(v=>[v.id,v.seq]));
  return m.content.map(b=>{
    if(b.type==='mention')return '@'+(names.get(b.member_id)||'已离群成员')+(m.kind==='send'?' ':'');
    if(b.type==='reference'){
      const number=sequence.get(b.message_id)??'?';
      if(!b.end)return '[[#'+number+']]';
      const source=data.messages.find(v=>v.id===b.message_id)?.content?.[b.source_block||0];
      const quote=Array.from(source?.text||'').slice(b.start,b.end).join('');
      return '#'+number+'「'+quote+'」';
    }
    if(b.type==='artifact')return '〔附件 '+b.artifact_id.slice(0,8)+'〕';
    if(b.type==='group')return '@团队 '+b.session_id.slice(0,8)+' ';
    return b.text||'';
  });
}
function displayContent(m){
  return displayBlocks(m).join('')||m.text;
}
function referenceToken(item,m){
  const selection=window.getSelection();
  if(!selection?.rangeCount||selection.isCollapsed)return '[[#'+m.seq+']]';
  const range=selection.getRangeAt(0), text=range.startContainer;
  const block=text.parentElement;
  if(text!==range.endContainer||text.nodeType!==Node.TEXT_NODE||!item.contains(block)||block.dataset.block===undefined){
    throw Error('请在同一条消息的一个正文段内选择文字，或取消选区引用整条消息');
  }
  const offset=n=>Array.from(text.data.slice(0,n)).length;
  return '[[#'+[m.seq,block.dataset.block,offset(range.startOffset),offset(range.endOffset)].join(':')+']]';
}
function message(m,live=false) {
  const user=m.role==='user', author=m.role==='system'?'Loom → '+m.agent:m.from||(user?'我':m.agent);
  const article=node('article',user&&!m.from?'user':'');
  const by=node('div','by');
  by.append(avatar(author),node('span','',author+(user&&m.agent?' → '+m.agent:'')));
  const stamp=live?'回答中':new Date(m.ts).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit'});
  by.append(node('small','',[m.provider,m.model,stamp].filter(Boolean).join(' · ')));
  const body=node('div','body');
  displayBlocks(m).forEach((value,index)=>{
    const span=node('span','',value);
    if(m.content?.[index]?.type==='text')span.dataset.block=index;
    body.append(span);
  });
  article.append(by,body);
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
function previewTool(reset=true,draft=null) {
  const spec=data.providers.find(p=>p.Name===$('provider').value);
  if(!data.session)renderMembers($('agent').value);
  const agent=data.agents.find(a=>a.Name===$('agent').value);
  const record=draft || (agent?.Provider===spec?.Name && data.session?.agents?.[agent?.Name]);
  if(reset)harnessOptions($('tool'),spec,record?.harness);
  const selected=$('tool').value;
  const tool=selectedTool(spec,selected);
  const current=record && selected===(record.harness||'');
  $('host').textContent=!spec?.Machine?.Online?locationLabel(spec):tool?
    '并发上限 '+tool.Limit+' · 空闲回收 '+(spec.Machine.Settings?.idle_timeout||idleTime(tool)):'未开放所选 Harness';
  $('model').value=current?record.model||'':'';
  const initial=!data.session && agent?.Provider===spec?.Name && agent?.ConfiguredModel;
  bindModel($('model'),$('effort'),spec,tool,current?record.effort:'',{
    profile:data.catalog.agents?.[agent?.Profile],initial
  });
}
function executionInfo(x){
  const info=node('div','execution '+x.State);
  if(x.Kind==='prompt')info.append(node('strong','','@'+x.Agent));
  const cfg=x.Config;
  const label=[statusText[x.State],cfg?.Provider,cfg?.Harness,cfg?.Model,cfg?.Effort].filter(Boolean).join(' · ');
  info.append(node('span','',label));
  if(['submitted','preparing','queued','running'].includes(x.State)){
    const sources=new Set((x.Inputs||[]).flatMap(input=>input.MessageIDs));
    const labels=data.messages.filter(m=>sources.has(m.id)).map(m=>'#'+m.seq);
    if(labels.length)info.append(node('small','','本轮 '+labels.join('、')));
    info.append(button(x.State==='running'?'终止':'取消此项',()=>change('interrupt',{executionID:x.ID})));
  }
  if(x.State==='unknown'||x.FinishedAt&&x.Inputs?.some(i=>['unknown','submitted'].includes(i.State))){
    if(!x.Confirmed&&!x.FinishedAt)info.append(x.StopRequested?node('span','','已请求停止'):button('请求停止',()=>change('interrupt',{executionID:x.ID})));
    if(x.Confirmed)info.append(node('span','','已核对'));
    else info.append(button('核对后继续',()=>{
      if(confirm('请先检查工作目录。确认后将继续处理后续消息，原请求不会重跑。'))change('confirm',{executionID:x.ID});
    }));
  }
  const live=data.run?.Agents[x.Agent];
  if(x.Pending)info.append(node('div','', (['preparing','queued','running'].includes(x.State)?'追加待送达 · ':'追加送达待确认 · ')+x.Pending));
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
  if(x.ResolvedCwd){
    const path=node('div','detail','工作目录 · '+x.Config.Provider);
    path.append(directoryLink(x.ResolvedCwd));
    fields.append(path);
  }
  if(x.SubmittedAt&&data.storage)fields.append(button('回放执行记录',()=>replay(session,x.ID)));
  const c=x.Config;
  if(c)detail('下发快照',[c.Provider,c.Harness,c.Model,c.Effort,c.Cwd,c.Workflow,c.Interaction,c.ContextSelection,...c.Tools||[]].filter(Boolean).join(' · '));
  for(const [label,t] of [['创建',x.CreatedAt],['提交',x.SubmittedAt],['启动',x.StartedAt],['结束',x.FinishedAt]]){
    if(t)detail(label,new Date(t).toLocaleString('zh-CN'));
  }
  const byID=new Map((data.messages||[]).map(m=>[m.id,m]));
  const states={submitted:'已提交',delivered:'已送达',rejected:'未送达',unknown:'交付待核对'};
  for(const [index,input] of (x.Inputs||[]).entries()){
    for(const mid of input.MessageIDs){
      const m=byID.get(mid);
      if(m)detail('输入 '+index+' · #'+m.seq+' · '+(states[input.State]||input.State),m.text);
    }
  }
  const reply=byID.get(x.ReplyID);
  if(reply)detail('执行结果 · #'+reply.seq,displayContent(reply));
  if(x.Pending)detail(['preparing','queued','running'].includes(x.State)?'追加待送达':'追加未确认送达',x.Pending);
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
  const s=data.session, deliveries=new Map(), attempts=new Map();
  function collect(map,key,item){
    if(!map.has(key))map.set(key,[]);
    map.get(key).push(item);
  }
  for(const d of s?.deliveries||[])collect(deliveries,d.message_id,d);
  for(const x of executions)collect(attempts,x.MessageID,x);
  const labels={available:'已进入收件箱',pending:'待消费',submitted:'已提交',delivered:'已送达',unknown:'交付待核对',rejected:'未接受',skipped:'已跳过',failed:'执行失败',completed:'完成'};
  const output=[];
  for(const m of records){
    const ds=deliveries.get(m.id)||[];
    if(agent===':human'?!ds.some(d=>d.member_id===s.human_id):agent&&m.agent!==agent&&m.from!==agent&&!ds.some(d=>d.agent===agent))continue;
    const xs=attempts.get(m.id)||[];
    const item=message({...m,agent:m.role==='user'?ds.map(d=>d.agent).join('、')||m.agent:m.agent,evidence:m.evidence||xs[0]?.Evidence});
    const ref=button('#'+m.seq,()=>{
      const input=$('text');
      try{
        input.setRangeText(referenceToken(item,m)+' ',input.selectionStart,input.selectionEnd,'end');
        window.getSelection()?.removeAllRanges();
        input.focus();
      }catch(e){showError(e);}
    });
    ref.onmousedown=e=>e.preventDefault();
    ref.title='引用此消息，或先选中一个正文段内的文字再引用';
    item.querySelector('.by').append(ref);
    if(s.status!=='closed'&&m.sender_member_id===s.human_id&&!ds.some(d=>d.execution_id)){
      item.append(button('撤回消息',()=>change('withdraw',{messageID:m.id})));
    }
    for(const d of ds){
      if(agent===':human'?d.member_id!==s.human_id:agent&&d.agent!==agent)continue;
      const target={messageID:m.id,memberID:d.member_id};
      const reason=d.reason==='offline'?'成员离线':d.reason==='manual'?'手动跳过':d.reason;
      const row=node('div','receipt',['@'+d.agent,labels[d.state]||d.state,reason].filter(Boolean).join(' · '));
      if(s.status!=='closed'){
        if(d.state==='pending'&&!d.execution_id)row.append(button('跳过',()=>change('skip',target)));
        if(d.state==='unknown'||(d.state==='skipped'&&d.reason==='offline')){
          row.append(button('重新投递',()=>{
            if(d.state==='unknown'&&!confirm('交付结果未知，重新投递可能重复执行。确认已检查工作目录并继续？'))return;
            change('redeliver',{...target,risk:d.state==='unknown'});
          }));
        }
      }
      item.append(row);
    }
    const approval=s.approvals?.find(a=>a.message_id===m.id);
    if(approval?.state==='waiting'){
      const names=Object.entries(s.agents).filter(([,a])=>approval.member_ids?.includes(a.id)).map(([k])=>'@'+k);
      item.append(node('small','','已达到自主协作上限 · '+([...names,...(approval.group?['团队 '+approval.group.slice(0,8)]:[])].join('、'))+' '),
      button('放行',()=>change('approve',{messageID:m.id})),button('拒绝',()=>change('decline',{messageID:m.id})));
    }
    for(const x of xs)if(!agent||agent===x.Agent)item.append(executionInfo(x));
    output.push(item);
  }
  return output;
}

function deliveryOptions(){
  const el=$('delivery');
  if(!el.options.length)options(el,[['','连续消息'],['new','独立消息'],['post','仅发表，不投递']],'');
  el.hidden=false;
}
function renderMembers(agent){
  const s=data.session, run=data.run;
  const agents=s?data.agents:data.agents.map(a=>a.Name===agent?{...a,Provider:$('provider').value}:a);
  const dirs=directoryViews(s,agents);
  const selected=$('trace').value===':human'?agent:($('trace').value||agent);
  renderDirectoryHeader(selected,dirs.get(selected));
  $('count').textContent=data.agents.length;
  $('members').replaceChildren(...agents.map(a=>{
    const row=node('div','person'), info=node('div','');
    const {spec}=binding(a), state=run?.Agents[a.Name];
    info.append(node('span','name',a.Name),node('small','',locationLabel(spec)));
    row.title=state?.Error||info.lastChild.textContent;
    row.append(avatar(a.Name),info,node('span','state '+(state?.State||''),statusText[state?.State]||'空闲'));
    const settings=button('编辑',()=>member(a.Name));
    settings.className='settings'; settings.hidden=!s;
    settings.setAttribute('aria-label','编辑 '+a.Name);
    row.append(settings);
    const record=s?.agents?.[a.Name];
    const details=[record?.profile,record?.harness,...(data.catalog.agents?.[record?.profile]?.tags||[]),...new Set([...(s?.tags||[]),...(record?.tags||[])])].filter(Boolean);
    if(details.length)info.append(node('small','',details.join(' · ')));
    const view=dirs.get(a.Name);
    const location=node('div','agent-dir');
    const label=node('span','',view.label);
    if(view.shared)label.append(node('span','shared-dir','共享工作目录'));
    location.append(label);
    if(view.path)location.append(directoryLink(view.path));
    const card=node('div','member-card');
    card.append(row,location);
    if(record){
      const tools=node('div','receipt');
      const unavailable=record.offline_at&&Date.now()>=Date.parse(record.offline_at);
      if(record.offline||record.offline_at)tools.append(node('span','',record.offline?'已下线':unavailable?'执行机离线':'正在重连'));
      if(state?.Error)tools.append(node('span','',state.Error));
      if(s.status!=='closed')tools.append(button(record.offline?'上线':'下线',()=>change(record.offline?'online':'offline',{memberID:record.id})),
        button('清空上下文',()=>{if(confirm('从下一轮开始使用新上下文，保留群消息。'))change('clear',{memberID:record.id});}));
      card.append(tools);
    }
    return card;
  }));
}

function render(reset,draft) {
  const s=data.session, run=data.run, busy=!!run?.Active;
  const agent=s?.default_agent||draft?.agent||data.defaultAgent;
  const log=$('log'), atEnd=log.scrollHeight-log.scrollTop-log.clientHeight<80;
  renderSessions();
  renderSession(s);
  $('title').textContent=s?.title||'新会话';
  const trace=$('trace');
  trace.hidden=!s;
  if(reset)options(trace,[['','全部轨迹'],[':human','我的收件箱'],...data.agents.map(a=>[a.Name,'@'+a.Name])],trace.value);
  $('error').textContent=run?.Error||'';
  if(s||!reset)renderMembers(agent);
  if(reset) {
    const agents=data.agents.map(a=>[a.Name,'@'+a.Name]);
    const tools=data.providers.map(p=>[p.Name,locationLabel(p)]);
    options($('agent'),agents,agent);
    const initial=[...data.initial.map(a=>a.Name),...keys(data.catalog.agents)];
    options($('initial'),initial.map(name=>[name,'@'+name]),initial.includes(agent)?agent:data.defaultAgent);
    $('initial').onchange=()=>{
      const name=$('initial').value;
      const provider=!id&&name===$('agent').value?$('provider').value:
        data.initial.find(a=>a.Name===name)?.Provider||data.catalog.agents[name]?.provider||data.defaultProvider;
      options($('initialTool'),[['',providerDefault(provider)],...tools]);
      $('initialTool').onchange=()=>previewNew(provider);
      previewNew(provider);
    };
    options($('workflow'),data.workflows.map(w=>[w,w==='none'?'无工作流':'工作流 · '+w]),s?.agents[agent]?.workflow||draft?.workflow||data.defaultWorkflow);
    const current=binding(data.agents.find(a=>a.Name===agent)||data.agents[0]);
    const saved=draft && data.providers.some(p=>p.Name===draft.provider);
    options($('provider'),tools,saved?draft.provider:current.provider);
    previewTool(true,saved?draft:null);
    $('feedback').textContent='';
    const recipients=data.agents.map(a=>['@'+a.Name,'@'+a.Name,s?.agents[a.Name]?.id]);
    if(s)for(const child of data.sessions.filter(q=>q.parent_id===s.id&&q.status!=='closed')){
      recipients.push(['@团队 '+child.id.slice(0,8),'@群['+child.id+']']);
    }
    $('choices').replaceChildren(...recipients.map(([label,address,memberID])=>button(label,()=>{
      if(memberID)pickedMembers.set(label.slice(1),memberID);
      const input=$('text');
      input.value+=(input.value && !input.value.endsWith('\n')?'\n':'')+address+' ';
      $('choices').hidden=true; input.focus();
    })));
  }
  for(const key of ['usage','export','rename','delete','editTeam']) $(key).hidden=!s;
  for(const key of ['rename','delete','workflow','addAgent','editTeam']) $(key).disabled=busy;
  for(const key of ['apply','provider','tool','model','effort']) $(key).disabled=!data.providers.length;
  $('firstTip').hidden=!!s;
  $('apply').textContent=s?'应用设置':'应用设置并创建会话';
  $('logout').hidden=!data.loginRequired;
  $('stop').hidden=!busy;
  const stopping=busy && s?.executions?.some(x=>x.State==='cancelling') &&
    !s.executions.some(x=>['pending','submitted','preparing','queued','running'].includes(x.State));
  $('stop').disabled=!!stopping;
  $('stop').textContent=stopping?'正在停止…':'全部停止';
  deliveryOptions(run);
  const messages=transcript(data.messages||[],s?.executions||[],trace.value);
  for(const [name,p] of Object.entries(run?.Agents||{})){
    if(trace.value&&name!==trace.value)continue;
    if(p.Text&&['running','cancelling'].includes(p.State)) messages.push(message({agent:name,text:p.Text||statusText[p.State]+'…'},true));
  }
  $('empty').hidden=busy||messages.length>0||!!trace.value;
  if(trace.value&&!messages.length)messages.push(node('p','empty-list',trace.value===':human'?'暂时没有发给我的消息':'这位助手还没有执行记录'));
  $('sample').hidden=data.agents.length<2;
  $('messages').replaceChildren(...messages);
  if(reset||atEnd)log.scrollTop=log.scrollHeight;
  $('attach').hidden=$('link').hidden=!data.storage;
  const online=data.providers.filter(p=>p.Machine?.Online).length;
  $('connection').classList.toggle('online',online>0);
  $('connection').textContent=online?online+' 台执行机在线':'暂无在线执行机';
  $('send').disabled=s?.status==='closed';
  $('text').placeholder=s?.status==='closed'?'会话已关闭，可在会话详情中重新打开':busy?'继续补充，或选择独立消息另开一轮…':'输入消息，或 @助手 分工…';
}
function selections() {
  return {agent:$('agent').value,provider:$('provider').value,harness:$('tool').value,
    effort:$('effort').value,model:$('model').value.trim(),workflow:$('workflow').value};
}

// First send, invitation and Apply all use the same draft. Bind the session
// before uploading or dispatching, so a failed request can be retried.
let creating;
async function ensureSession(){
  if(creating)return creating;
  if(id){
    if(data.session?.id!==id)throw Error('正在加载会话，请稍后再试');
    return id;
  }
  creating=request('new',{cwd:'.',...selections()}).then(async session=>{
    if(id)throw Error('会话已切换，请重新操作');
    await selectSession(session.id,true);
    if(id!==session.id||data.session?.id!==id)throw Error('请重新选择新建的会话');
    return id;
  }).finally(()=>{creating=null;});
  return creating;
}
async function change(action,body) {
  try {await request(action,body);await refresh(true);return true;}
  catch(e){await refresh(true);showError(e);return false;}
}
$('mention').onclick=()=>{$('choices').hidden=!$('choices').hidden;};
$('provider').onchange=()=>previewTool();
$('tool').onchange=()=>previewTool(false);
$('apply').onclick=async()=>{
  if(!id){
    try{await ensureSession();$('feedback').textContent='已创建会话并应用设置';}
    catch(e){showError(e);}
    return;
  }
  const target=id;
  const ok=await change('provider',selections());
  if(ok && id===target && data.session?.id===target){
    $('feedback').textContent='已保存，尚未下发的工作将使用新设置';
    if(!data.session.agents[$('agent').value].cwd)member($('agent').value);
  }
};
$('workflow').onchange=()=>{if(id)change('workflow',{agent:$('agent').value,workflow:$('workflow').value});};
$('agent').onchange=()=>{
  if(id)return change('agent',{agent:$('agent').value});
  $('provider').value=data.agents.find(a=>a.Name===$('agent').value).Provider;
  previewTool();
};
function newSettings(){
  const agent=$('initial').value,provider=$('initialTool').value;
  if(!id && agent===$('agent').value && (!provider||provider===$('provider').value))return selections();
  return {agent,provider,workflow:id?'':$('workflow').value};
}
function previewNew(fallback){
  const v=newSettings();
  const p=data.providers.find(x=>x.Name===(v.provider||fallback));
  directoryHint($('path'),p);
  const h=selectedTool(p,v.harness);
  const initial=data.initial.find(a=>a.Name===v.agent);
  const profile=data.catalog.agents[initial?initial.Profile:v.agent];
  const view=previewDefaults(p,h,v.model,{profile,initial:initial?.Provider===p?.Name && initial?.ConfiguredModel});
  const flow=v.workflow||data.defaultWorkflow;
  $('newDefaults').textContent=[
    'Harness · '+(h?.Name||'未上报'), '模型 · '+view.model,
    '思考强度 · '+(v.effort||view.effort), '工作流 · '+(flow==='none'?'无工作流':flow)
  ].join('\n');
}
$('new').onclick=()=>{sidebar.classList.remove('open');$('newError').textContent='';$('initial').onchange();$('create').showModal();};
$('back').onclick=()=>$('create').close();
$('newForm').onsubmit=async e=>{
  e.preventDefault();
  const submit=$('newForm').querySelector('.primary');
  if(submit.disabled)return;
  submit.disabled=true;
  try {
    const session=await request('new',{...newSettings(),
      text:$('name').value.trim(),cwd:$('path').value.trim()});
    $('create').close();$('newForm').reset();selectSession(session.id,!id);
  }catch(err){$('newError').textContent=err.message;}
  finally{submit.disabled=false;}
};
$('text').onkeydown=e=>{
  if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing){e.preventDefault();$('composer').requestSubmit();}
};
$('composer').onsubmit=async e=>{
  e.preventDefault();
  const text=$('text').value.trim();
  if(!data||pending)return;
  if(!text){showError(Error('请填写消息'));return;}
  pending=true;
  for(const key of ['send','attach','link','unlink','attachmentURL'])$(key).disabled=true;
  $('fileList').inert=true;
  try {
    const mentions=Object.fromEntries(pickedMembers);
    const target=await ensureSession();
    const newTurn=$('delivery').value==='new',publishOnly=$('delivery').value==='post';
    const files=[...$('attachments').files];
    const source=$('attachmentURL').value.trim();

    const artifacts=[];
    if(source){
      const response=await storageRequest({id:target,import:true},{method:'POST',body:JSON.stringify({url:source})});
      const {artifact_id,receipt}=await response.json();
      artifacts.push({artifact_id,receipt});
    }
    for(const file of files){
      const body=new FormData();
      body.append('file',file);
      const response=await storageRequest({id:target},{method:'POST',body});
      const {artifact_id,receipt}=await response.json();
      artifacts.push({artifact_id,receipt});
    }
    if(id!==target)return;
    await request('ask',{id:target,text,newTurn,publishOnly,artifacts,mentions});
    if(id!==target)return;
    $('delivery').value='';clearAttachments();
    if($('text').value.trim()===text){$('text').value='';pickedMembers.clear();}
    $('choices').hidden=true;
    await refresh(true);
  }catch(e){showError(e);}
  finally{
    pending=false;
    for(const key of ['send','attach','link','unlink','attachmentURL'])$(key).disabled=false;
    $('fileList').inert=false;
  }
};
$('stop').onclick=()=>change('stop');
$('export').onclick=()=>{
  const session=data?.session;
  if(!session || session.id!==id)return;
  const lines=['# '+(session.title||session.id),'',...Object.entries(session.agents).map(([name,a])=>'@'+name+' 工作流 · '+(a.workflow||data.defaultWorkflow)),''];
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
$('team').onclick=()=>{
  if(matchMedia('(max-width:1050px)').matches)panel.classList.toggle('open');
  else document.body.classList.toggle('focus');
};
$('close').onclick=()=>panel.classList.remove('open');
$('menu').onclick=()=>sidebar.classList.toggle('open');
document.addEventListener('click',e=>{
 if(!sidebar.contains(e.target)&&!$('menu').contains(e.target))sidebar.classList.remove('open');
 if(!panel.contains(e.target)&&!$('team').contains(e.target))panel.classList.remove('open');
 if(e.target!==$('mention'))$('choices').hidden=true;
});

document.addEventListener('keydown',e=>{
  if(e.key!=='Escape'||document.querySelector('dialog[open]'))return;
  for(const drawer of [sidebar,panel])drawer.classList.remove('open');
  $('choices').hidden=true;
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
      for(const r of page.records||[]){
        box.append(node('pre','detail',r.id+' · '+r.direction+' · '+r.observed_at+'\n'+JSON.stringify(r.data,null,2)));
      }
      after=page.next_after;
      if(!after)box.append(node('div','',page.complete===null?'尚未确认完整性':page.complete?'记录完整':'存在缺帧'));
    }while(after);
  }catch(e){box.textContent=e.message;}
}
