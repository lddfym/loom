'use strict';

const splitList = text=>[...new Set(text.split(/[,，\n]/).map(v=>v.trim()).filter(Boolean))];
const joined = list=>(list||[]).join(', ');
const keys = map=>Object.keys(map||{}).sort();
const pairs = values=>values.map(v=>[v,v]);
const editor=$('editor'), fields=$('fields');
const info=text=>fields.append(node('p','',text));

function renderSessions(){
  const terms=$('filter').value.trim().toLowerCase().split(/\s+/);
  const rows=[];
  for(const s of data.sessions||[]){
    if($('sessionFilter').value&&$('sessionFilter').value!==s.status)continue;
    const agents=Object.entries(s.agents||{});
    const search=[s.title,s.goal,s.owner,sessionLabels[s.status],...(s.tags||[]),...agents.flatMap(([k,a])=>[k,a.profile,...(data.catalog.agents?.[a.profile]?.tags||[]),...(a.tags||[])])].join(' ').toLowerCase();
    if(!terms.every(term=>search.includes(term)))continue;
    const b=button(s.title||'新会话',()=>selectSession(s.id));
    const tags=new Set([...(s.tags||[]),...agents.flatMap(([,a])=>a.tags||[])]);
    if(s.owner||s.status!=='active')b.append(node('small','sessionStatus',sessionSummary(s)));
    if(tags.size)b.append(node('small','',[...tags].map(tag=>'#'+tag).join(' ')));
    if(terms[0]){
      const hits=agents.filter(([name,a])=>terms.some(term=>[name,a.profile,...a.tags||[]].join(' ').toLowerCase().includes(term)));
      if(hits.length)b.append(node('small','',hits.map(([k])=>'@'+k).join(' ')));
    }
    b.title=b.innerText;
    if(s.id===id)b.className='selected';
    rows.push(b);
  }
  $('sessions').replaceChildren(...rows);
}
$('filter').oninput=()=>{if(data)renderSessions();};

function selectedTool(spec,harness){
  return spec?.Machine?.Harnesses?.find(h=>harness?h.Name===harness:h.Primary);
}
function effortOptions(el,tool,model,selected){
  const profile=tool?.Profiles?.[model];
  const levels=profile?.efforts||[];
  options(el,[['',levels.length?'沿用默认':'未声明可选强度'],...pairs(levels)],levels.includes(selected)?selected:'');
  el.parentElement.hidden=!levels.length;
}
function modelOptions(spec,harness){
  if(!spec)return [];
  const tool=selectedTool(spec,harness);
  const result=new Set([...(tool?.Models||[]),tool?.DefaultModel]);
  return pairs([...result].filter(Boolean));
}

function field(id,label,value='',type='text',hint=''){
  const wrap=node('label','',label);
  const el=document.createElement(Array.isArray(type)?'select':type==='textarea'?'textarea':'input');
  el.id=id;
  if(el.tagName==='SELECT')options(el,type,value);
  else{
    if(el.tagName==='INPUT')el.type=type;
    el.value=value??'';
    el.placeholder=hint;
  }
  wrap.append(el);fields.append(wrap);
  return el;
}

function begin(title,showSave=true){
  $('editTitle').textContent=title;
  $('save').hidden=!showSave;
  $('remove').hidden=true;
  $('editError').textContent='';
  for(const key of ['items','tabs','fields'])$(key).replaceChildren();
  $('editArea').className='';
  editor.className='';
  $('editorForm').onsubmit=e=>e.preventDefault();
  if(!editor.open)editor.showModal();
}

async function save(action,input){
  $('save').disabled=true;
  try{
    await request(action,input);
    editor.close();
    await refresh(true);
  }catch(err){$('editError').textContent=err.message;}
  finally{$('save').disabled=false;}
}
function submit(fn){
  $('editorForm').onsubmit=e=>{
    e.preventDefault();
    try{fn();}catch(err){$('editError').textContent=err.message;}
  };
}

$('dismiss').onclick=()=>editor.close();
$('editTeam').onclick=()=>{
  begin('会话设置');
  const limit=field('limit','助手人数上限',data.session.max_agents,'number');
  limit.min=data.agents.length;
  limit.required=true;
  info('已有 '+data.agents.length+' 名助手，手动和自主创建共用这个上限。');
  const tags=field('tags','会话标签',joined(data.session.tags),'text','用逗号分隔');
  submit(()=>save('team',{limit:Number(limit.value),tags:splitList(tags.value)}));
};

function member(name){
  const a=data.session.agents[name]||{};
  begin(name?'编辑 @'+name:'邀请助手');
  const key=field('memberName','助手名',name||'','text','例如 dev-1');
  key.required=true;key.disabled=!!name;
  const profile=field('profile','全局助手',a.profile,[['','仅本会话'],...pairs(keys(data.catalog.agents))]);
  const provider=field('memberProvider','执行机（Runtime）',a.provider||'',
    [['','沿用全局配置'],...data.providers.map(p=>[p.Name,locationLabel(p)])]);
  const harness=field('harness','Harness','',[]);
  const cwd=field('memberCwd','工作目录',a.cwd);
  cwd.required=true;
  const init=field('initWorkspace','执行前补齐项目记录文件（保留已有文件）','','checkbox');
  init.checked=!!a.init_workspace;
  const model=field('memberModel','模型',a.model,'text','使用默认模型');
  const effort=field('memberEffort','思考强度','',[]);
  function loadEffort(value){
    const p=machine(),tool=selectedTool(p,harness.value);
    const fallback=data.catalog.agents[profile.value]?.model||p?.Machine?.Settings?.models?.[tool?.Name]||tool?.DefaultModel;
    effortOptions(effort,tool,model.value.trim()||fallback,value);
  }
  model.oninput=()=>loadEffort('');
  model.setAttribute('list','memberModels');
  const models=document.createElement('datalist');models.id='memberModels';fields.append(models);
  const prompt=field('extra','补充指令',a.prompt,'textarea');
  const skills=field('agentSkills','技能',joined(a.skills));
  const tools=field('agentTools','授权工具',joined(a.tools));
  info('技能和工具用逗号分隔。留空跟随全局助手，填 - 表示全部禁用。');
  const tags=field('agentTags','助手标签',joined(a.tags),'text','用逗号分隔');
  function defaults(){
    const r=data.catalog.agents[profile.value]||{};
    skills.placeholder=joined(r.skills)||'技能名称';
    tools.placeholder=joined(r.tools)||'服务名.工具名';
  }
  function machine(){
    const target=provider.value||data.catalog.agents[profile.value]?.provider||data.defaultProvider;
    return data.providers.find(p=>p.Name===target);
  }
  function environment(initial){
    const p=machine()||{};
    harness.parentElement.hidden=!p.Machine;
    const choices=(p.Machine?.Harnesses||[]).map(h=>[h.Name,h.Name]);
    if(initial&&a.harness&&!choices.some(([k])=>k===a.harness))choices.push([a.harness,a.harness+'（当前不可用）']);
    options(harness,[['','Runtime 默认'],...choices],initial?a.harness:'');
    cwd.disabled=!p.Machine;
    cwd.placeholder='Runtime 根目录下的相对路径';
    options(models,modelOptions(p,harness.value));
    const r=data.catalog.agents[profile.value];
    model.placeholder=(!r?.provider||r.provider===p.Name)&&r?.model||'使用默认模型';
    if(!initial)model.value='';
    loadEffort(initial?a.effort:'');
  }
  provider.onchange=()=>{cwd.value='';init.checked=false;environment(false);};
  harness.onchange=()=>{
    options(models,modelOptions(machine(),harness.value));
    model.value='';loadEffort('');
  };
  profile.onchange=()=>{
    if(!name)key.value=profile.value;
    provider.value='';provider.onchange();
    defaults();
  };
  if(a.skills?.length===0)skills.value='-';
  if(a.tools?.length===0)tools.value='-';
  defaults();environment(true);
  const grants=el=>el.value.trim()==='-'?[]:el.value.trim()?splitList(el.value):null;
  submit(()=>save('member',{agent:key.value.trim(),create:!name,member:{
    profile:profile.value,provider:provider.value,harness:harness.value,effort:effort.value,cwd:cwd.value.trim(),init_workspace:init.checked,model:model.value.trim(),
    prompt:prompt.value,skills:grants(skills),tools:grants(tools),tags:splitList(tags.value)
  }}));
}
$('addAgent').onclick=()=>member('');

function detail(title,text){
  const item=node('div','detail',title);
  item.append(node('small','',text));fields.append(item);
}
const sections={directory:'资源目录',agents:'全局助手',knowledge:'知识索引',rules:'业务规则',skills:'技能',workflows:'工作流',services:'MCP 服务',models:'模型',machines:'机器'};
function library(section='agents',key=''){
  begin('资源库',!['machines','directory'].includes(section));
  editor.className='wide';
  for(const [id,label] of Object.entries(sections)){
    const tab=button(label,()=>library(id));
    tab.type='button';tab.classList.toggle('active',section===id);
    $('tabs').append(tab);
  }
  if(section==='directory'){
    const query=field('searchResources','查找资源','','search','名称、类型、适用范围、引用或来源');
    const list=node('div','directory');
    fields.append(list);
    query.oninput=()=>{
      const q=query.value.trim().toLowerCase();
      list.replaceChildren();
      for(const r of data.resources||[]){
        const label=sections[r.Kind]||'工作流';
        const summary=[r.Description,r.Scope,r.Source,r.Private?'需授权':'',...(r.References||[]).map(k=>'[['+k+']]')].filter(Boolean).join(' · ');
        if(![label,r.Key,summary,...r.Terms||[]].join(' ').toLowerCase().includes(q))continue;
        const row=node('div','detail');
        const title=label+' / '+r.Key;
        row.append(button(title,()=>library(r.Kind,r.Key)),node('small','',summary));
        list.append(row);
      }
      if(!list.childElementCount)list.append(node('p','','没有匹配的资源'));
    };
    query.oninput();query.focus();return;
  }
  if(section==='machines'){
    showMachines();return;
  }
  const items=section==='workflows'?Object.fromEntries(data.resources.filter(r=>r.Kind==='workflows').map(r=>[r.Key,r])):data.catalog[section]||{};
  $('editArea').className='split';
  for(const k of ['',...keys(items)]){
    const b=button(k||'＋ 新建'+sections[section],()=>library(section,k));
    b.type='button';b.classList.toggle('active',key===k);
    $('items').append(b);
  }
  if(section==='knowledge'){
    $('items').append(button('按助手试查',previewKnowledge));
  }
  if(section==='knowledge'||section==='agents'){
    const filter=node('input','');
    filter.placeholder='搜索'+sections[section];filter.type='search';
    filter.oninput=()=>{
      const q=filter.value.toLowerCase().trim();
      keys(items).forEach((k,i)=>{
        const item=items[k];
        $('items').children[i+2].hidden=!!q&&![k,item.description,item.scope,...item.terms||[],...item.tags||[]].join(' ').toLowerCase().includes(q);
      });
    };
    $('items').prepend(filter);
  }
  const name=field('resourceName',sections[section]+'名称',key);
  name.disabled=!!key;name.required=true;
  const current=items[key];
  if(section==='workflows'){
    const body=field('workflowBody','工作流正文','','textarea','填写 Markdown，可用 [[索引名]] 引用知识');
    body.rows=12;body.required=true;
    const readonly=current?.Source==='builtin';
    info(readonly?'内置模板只读，可复制内容后新建全局工作流。':'保存到 Server 全局工作流目录。');
    if(key){
      body.readOnly=true;$('save').hidden=true;
      request('workflowSource',{workflow:key}).then(text=>{
        if(!body.isConnected)return;
        body.value=text;body.readOnly=readonly;$('save').hidden=readonly;
      }).catch(e=>{if(body.isConnected)$('editError').textContent=e.message;});
    }
    submit(()=>save('saveWorkflow',{workflow:name.value.trim(),text:body.value,create:!key}));
    return;
  }
  let read;
  if(section==='agents'){
    const r=current||{};
    if(key){
      const sessions=(data.sessions||[]).filter(s=>Object.values(s.agents).some(a=>a.profile===key));
      if(sessions.length)fields.append(button('参与的会话 · '+sessions.length,()=>{
        begin('@'+key+' 的会话',false);
        for(const t of sessions){
          const view=button(t.title||t.goal||'未命名会话',()=>{editor.close();selectSession(t.id);});
          view.className='childRow';
          view.append(node('small','',sessionSummary(t)));
          fields.append(view);
        }
      }));
    }
    const desc=field('description','职责',r.description);
    const tags=field('globalTags','业务标签',joined(r.tags));
    const refs=field('globalRefs','优先知识与受限条目授权',joined(r.knowledge),'text',joined(keys(data.catalog.knowledge)));
    const prompt=field('instructions','基础指令',r.prompt,'textarea');
    const provider=field('profileProvider','默认执行机',r.provider,[['','使用全局默认'],...pairs(data.providers.map(p=>p.Name))]);
    const model=field('profileModel','默认模型',r.model);
    const effort=field('profileEffort','默认思考强度',r.effort,'text','留空沿用执行机设置');
    const skills=field('profileSkills','技能',joined(r.skills),'text',joined(keys(data.catalog.skills)));
    const tools=field('profileTools','授权工具',joined(r.tools),'text','例如 docs.search, docs.read');
    const extraSkills=field('optionalSkills','可按需装载的技能',joined(r.optional?.skills),'text',joined(keys(data.catalog.skills)));
    const extraTools=field('optionalTools','可按需授权的工具',joined(r.optional?.tools),'text','docs.search, docs.read');
    const extraModels=field('optionalModels','允许自主选择的模型',joined(r.optional?.models));
    info('按需能力只在有预算的会话中开放一次续答。会话单独设置技能或工具后，同类按需权限随之关闭。');
    for(const [business,exp] of Object.entries(r.experience||{}))detail([business,exp.conditions,'来源 '+exp.source].filter(Boolean).join(' · '),exp.text);
    const spawn=field('spawn','允许邀请或创建的助手',joined(r.spawn),'text',joined(keys(items)));
    info('列表用逗号分隔。子助手继承执行环境，其技能、工具和创建权限均不能超过创建者。');
    read=()=>({...r,effort:effort.value.trim(),optional:{skills:splitList(extraSkills.value),tools:splitList(extraTools.value),models:splitList(extraModels.value)},knowledge:splitList(refs.value),tags:splitList(tags.value),description:desc.value,prompt:prompt.value,provider:provider.value,model:model.value.trim(),
      skills:splitList(skills.value),tools:splitList(tools.value),spawn:splitList(spawn.value)});
  }else if(section==='knowledge'){
    const v=current||{};
    const desc=field('description','可以回答什么问题',v.description,'textarea');
    const scope=field('scope','适用边界',v.scope,'text','业务、渠道、生效条件及例外');
    const source=field('source','来源或使用入口',v.source,'text','文档位置、技能名、工作流或工具名');
    const topic=field('topic','规则主题（普通引用留空）',v.topic,'text','退款时限');
    const when=field('conditions','规则条件',v.when,'text','渠道=甲, 生效期=2026');
    info('填写主题后，来源须对应业务规则的名称。同一主题的规则会一起核对，条件逐项匹配会话设置。');
    const terms=field('terms','关键词和常见问法',joined(v.terms),'text','退款, 到账, 超时');
    const related=field('related','关联条目',joined(v.related));
    const visibility=field('visibility','助手可见范围',v.private?'private':'all',[['all','所有助手'],['private','仅明确授权的全局助手']]);
    for(const el of [desc,scope,source])el.required=true;
    info('按名称或关键词匹配本轮消息与会话目标。仅提供摘要和出处，工具仍需单独授权。');
    read=()=>({topic:topic.value.trim(),when:when.value.trim(),description:desc.value.trim(),scope:scope.value.trim(),source:source.value.trim(),terms:splitList(terms.value),related:splitList(related.value),private:visibility.value==='private'});
  }else if(section==='rules'){
    const value=field('ruleValue','当前规则值',current,'textarea','例如 3 个工作日');
    value.required=true;
    info('每条规则仅维护一个可核对的值。索引的来源填这里的名称，更新后新执行会读取最新值。');
    read=()=>value.value.trim();
  }else if(section==='skills'){
    const body=field('skillBody','技能说明',current,'textarea','在这里写入可复用的 Markdown 指令');
    body.rows=9;body.required=true;
    read=()=>body.value;
  }else if(section==='services'){
    const desc=field('serviceDescription','服务说明',current,'text','例如 文档检索');
    info('名称与执行机 providers.json 中的 MCP 服务名一致。连接地址或启动命令只在执行机配置。向全局助手或助手授权时填写 服务名.工具名。');
    read=()=>desc.value.trim();
  }else{
    const targets=field('targets','可使用此模型的工具',joined(current),'text','例如 codex, build/codex');
    info('填写 Runtime 名或 Runtime 名/Harness，用逗号分隔。留空时在所有工具中列出。名称应与工具接受的模型标识一致。');
    read=()=>splitList(targets.value);
  }
  const update=remove=>{
    const catalog=structuredClone(data.catalog);
    if(remove)delete catalog[section][key];
    else{
      const k=name.value.trim();
      if(!key&&Object.hasOwn(items,k))throw Error('名称已存在');
      catalog[section]={...items,[k]:read()};
    }
    save('catalog',{catalog});
  };
  $('remove').hidden=!key;
  $('remove').onclick=()=>{if(confirm('移除 '+key+'？'))update(true);};
  submit(()=>update(false));
}
function previewKnowledge(){
  begin('知识检索预览',false);
  editor.className='wide';
  const agent=field('previewAgent','使用助手的可见范围','',[['','仅公开条目'],...pairs(keys(data.catalog.agents))]);
  const query=field('query','本轮问题','','search','试试一个实际问题');
  const conditions=field('previewFacts','已知条件','','text','渠道=甲, 生效期=2026');
  const run=button('检索',async()=>{
    $('editError').textContent='';
    run.disabled=true;
    try{
      const hits=await request('rules',{agent:agent.value,text:query.value,conditions:conditions.value});
      list.replaceChildren();
      if(!hits?.length)list.append(node('p','','没有匹配条目'));
      for(const hit of hits||[]){
        const row=node('div','detail',hit.key+' · '+hit.description);
        row.append(node('small','',[hit.scope,hit.source,hit.when,hit.value,hit.notice].filter(Boolean).join(' · ')));
        list.append(row);
      }
    }catch(err){$('editError').textContent=err.message;}
    finally{run.disabled=false;}
  });
  const list=node('div','');
  fields.append(run,list);
  $('editorForm').onsubmit=e=>{e.preventDefault();run.click();};
  $('items').append(button('返回索引',()=>library('knowledge')));
  query.focus();
}
function editMachine(p){
  clearTimeout(machineTimer);
  begin('执行机 · '+p.Name);
  const m=p.Machine,s=m.Settings||{};
  const label=field('machineName','显示名称',s.label,'text',p.Name);

  const number=(key,title,n)=>{
    const input=field(key,title,n||'','number','继承上限');
    input.min=1;
    return input;
  };
  const timeout=field('idleTimeout','空闲进程保留时间',s.idle_timeout,'text','沿用各 Harness 配置，例如 30m');
  info('总上限由各 Harness 相加。下调上限后，已开始的执行可继续运行。');
  const limits={...s.limits},models={...s.models},efforts={...s.efforts};
  const inputs=(m.Harnesses||[]).map((h,i)=>{
    const cap=number('cap'+i,h.Name+' · 并发上限（当前 '+h.Limit+'）',limits[h.Name]);
    const model=field('machineModel'+i,h.Name+' · 默认模型',models[h.Name],'text',h.DefaultModel||'工具默认');
    const list=node('datalist','');list.id='modelList'+i;fields.append(list);
    model.setAttribute('list',list.id);options(list,modelOptions(p,h.Name));
    const effort=field('machineEffort'+i,'默认思考强度','',[]);
    model.oninput=()=>effortOptions(effort,h,model.value.trim()||h.DefaultModel,'');
    effortOptions(effort,h,model.value.trim()||h.DefaultModel,efforts[h.Name]);
    return ()=>{limits[h.Name]=Number(cap.value);models[h.Name]=model.value.trim();efforts[h.Name]=effort.value;};
  });
  submit(()=>{
    inputs.forEach(read=>read());
    const catalog=structuredClone(data.catalog);
    catalog.machines={...catalog.machines,[p.Name]:{label:label.value.trim(),idle_timeout:timeout.value.trim(),limits,models,efforts}};
    save('catalog',{catalog});
  });
}
let machineTimer;
editor.addEventListener('close',()=>clearTimeout(machineTimer));
async function showMachines(){
  clearTimeout(machineTimer);
  try{
    const list=await request('machines');
    if(!editor.open||!$('tabs').querySelector('button:last-child.active'))return;
    data.providers=list;
    fields.replaceChildren();
    if(!list.length)info("暂无执行机。请在服务端授权 Runtime，并从执行机连接。");
    for(const p of list){
      const status=p.Machine?.Online?'在线':'离线';
      const mcp=h=>h.Tools?.length?' · MCP 已配置 '+joined(h.Tools):'';
      const tools=p.Machine?.Harnesses?.map(h=>{
        const caps={Persistent:'进程复用',Streaming:'流式输出',NativeResume:'恢复会话',SoftInterrupt:'软中断',Steer:'补充消息',LiveModelSwitch:'进程内换模型'};
        const supported=Object.keys(caps).filter(key=>h.Capabilities?.[key]).map(key=>caps[key]);
        return h.Name+' · 执行 '+h.Used+'/'+h.Limit+' · 空闲 '+h.Idle+' · 排队 '+h.Queued+'/'+(h.QueueLimit||'暂停')+' · 启动均值 '+h.StartupMS+' ms'+(h.Primary?'（默认）':'')+' '+joined(h.Models)+mcp(h)+(supported.length?' · 适配器支持 '+joined(supported):'');
      }).join(' · ');
      const m=p.Machine;
      detail(locationLabel(p)+' · '+status+(m?.Online?' · 执行 '+m.Used+'/'+m.Limit:''),tools||p.Error||'暂无已开放的 Harness');
      if(m)fields.append(button('设置 '+p.Name,()=>editMachine(p)));
    }
    machineTimer=setTimeout(showMachines,4000);
  }catch(err){$('editError').textContent=err.message;}
}
$('library').onclick=()=>{if(data)library();};
$('usage').onclick=async()=>{
  begin('请求用量',false);
  try{
    const events=await request('usage');
    const groups=new Map();
    for(const ev of events||[]){
      if(ev.type!=='turn.end')continue;
      if(!groups.has(ev.request_id))groups.set(ev.request_id,[]);
      groups.get(ev.request_id).push(ev);
    }
    if(!groups.size)info('完成一次请求后，这里会显示各助手的执行记录。');
    for(const [requestID,rows] of [...groups].reverse()){
      const msg=data.messages?.find(m=>m.request_id===requestID);
      fields.append(node('h2','',msg?.text.slice(0,70)||requestID));
      const measured=rows.filter(r=>r.usage_reported);
      if(rows.length>1 && measured.length){
        const total=measured.reduce((sum,r)=>sum+(r.input_tokens||0)+(r.output_tokens||0),0);
        info(rows.length+' 次执行 · 已报告 '+total+' tokens'+(measured.length<rows.length?'（部分用量缺失）':''));
      }
      for(const e of rows){
        const model=e.reported_model||(e.model?e.model+'（指定）':'工具默认，未报告');
        const usage=e.usage_reported?'输入 '+(e.input_tokens||0)+' · 输出 '+(e.output_tokens||0)+' tokens':'用量未报告';
        detail('@'+e.agent+' · '+e.provider+' · '+model,(e.duration_ms||0)+' ms · '+usage+(e.error?' · '+e.error:''));
      }
    }
  }catch(err){$('editError').textContent=err.message;}
};
refresh(true);
