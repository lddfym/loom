'use strict';
const sessionLabels={active:'活跃',closed:'已关闭'};
const sessionSummary=s=>[sessionLabels[s.status]||'活跃',s.owner&&'@'+s.owner,s.accepted&&'已验收'].filter(Boolean).join(' · ');
$('sessionFilter').onchange=renderSessions;

function renderSession(s){
  const bar=$('sessionBar');
  bar.hidden=!s;
  if(!s)return;
  const controls=[];
  if(s.parent_id)controls.push(button('↖ 父会话',()=>selectSession(s.parent_id)));
  const details=button('会话详情 · '+sessionSummary(s),()=>sessionEditor(false));
  details.className='sessionBadge';
  controls.push(details);
  if(s.status!=='closed'){
    controls.push(button('协作设置',()=>policyEditor(s)),button('定时消息',()=>triggerEditor(s)));
  }
  if(s.accepted)controls.push(button('沉淀经验与方法',()=>reviewSession(s)));
  if(s.status!=='closed')controls.push(button('＋ 子会话',()=>sessionEditor(true)));
  const children=data.sessions.filter(c=>c.parent_id===s.id);
  if(children.length){
    const count=children.filter(c=>c.status==='closed').length;
    controls.push(button('子会话 '+count+'/'+children.length,()=>{
      begin('子会话',false);
      for(const c of children){
        const row=button(c.title||'未命名会话',()=>{editor.close();selectSession(c.id);});
        row.className='childRow';
        row.append(node('small','',sessionSummary(c)));
        fields.append(row);
      }
    }));
  }
  if(s.owner&&s.status==='active'&&!data.run?.Active){
    controls.push(button('交给负责人',()=>{
      if(!$('text').value.trim())$('text').value='@'+s.owner+' 请按已讨论的内容和验收条件继续工作。';
      $('text').focus();
    }));
  }
  bar.replaceChildren(...controls);
}

function sessionEditor(child){
  const session=data.session, s=child?{}:session;
  const closed=s.status==='closed';
  begin(child?'新建子会话':'会话详情',!closed);
  if(closed){
    detail(sessionSummary(s),s.title||'未命名会话');
    detail('业务与条件',[s.business,s.conditions].filter(Boolean).join(' · ')||'未指定');
    detail('验收条件',s.acceptance||'未指定');
    detail('结果',s.result||'未提交结果');
    fields.append(button('重新打开',()=>save('session',{id:s.id,settings:{owner:s.owner,status:'active',acceptance:s.acceptance,business:s.business,conditions:s.conditions,result:s.result,budget:s.budget}})));
    if(s.result&&!s.accepted)fields.append(button('确认验收',()=>{
      if(confirm('确认已核对并接受该结果？'))save('accept',{id:s.id});
    }));
    return;
  }
  const childTitle=child&&field('childTitle','子会话名称','','text');
  const owner=field('owner','负责人',s.owner,[['','默认负责人为 @'+session.default_agent],...data.agents.map(a=>[a.Name,'@'+a.Name])]);
  const acceptance=field('acceptance','验收条件',s.acceptance,'textarea');
  const business=field('business','业务',s.business,'text','用于匹配个人经验');
  const conditions=field('conditions','已知条件',s.conditions,'text','渠道=甲, 生效期=2026');
  const budget=field('budget','自主调用预算（续答次数）',s.budget||0,'number');
  budget.min=s.used||0;budget.max=100;
  info('本会话已用 '+budget.min+' 次。0 表示关闭，技能、工具和模型仍需授权。');
  let status,result,dir,wf,accept,handoff;
  if(child){
    info('沿用成员和执行配置，对话独立。创建后在子会话发消息说明目标和必要背景。');
    dir=field('childPath','负责人或默认助手的工作目录');
    owner.onchange=()=>{
      const name=owner.value||session.default_agent;
      const inherited=session.agents[name]?.cwd;
      dir.placeholder='@'+name+' · '+(inherited||'未配置工作目录');
      const agent=data.agents.find(a=>a.Name===name);
      directoryHint(dir,agent&&binding(agent).spec,inherited);
    };
    owner.onchange();
    wf=field('childWorkflow','负责人工作流','default',data.workflows.map(w=>[w,w==='none'?'无工作流':w]));
  }else{
    handoff=field('handoff','将原负责人任内的收发记录用于新负责人的上下文重建（含项目群往来）','','checkbox');
    owner.onchange=()=>{
      handoff.parentElement.hidden=(owner.value||session.default_agent)===(s.owner||session.default_agent);
      handoff.checked=false;
    };
    owner.onchange();
    status=field('sessionStatus' ,'协作状态',s.status||'active',Object.entries(sessionLabels));
    result=field('result','结果',s.result,'textarea');
    const last=(data.messages||[]).findLast(m=>m.role==='assistant'&&m.kind==='reply'&&!m.text.startsWith('@session '));
    if(last)fields.append(button('使用最近一次回复',()=>{result.value=last.text;}));
    accept=field('accepted','已核对结果，确认验收','','checkbox');
    status.onchange=()=>{
      accept.parentElement.hidden=status.value!=='closed';
      if(status.value!=='closed')accept.checked=false;
    };
    status.onchange();
    info('关闭会话将停用现有计划。跨群汇报请由负责人明确发送给目标群。');
  }
  submit(async()=>{
    const settings={business:business.value.trim(),conditions:conditions.value.trim(),budget:Number(budget.value),owner:owner.value,acceptance:acceptance.value,status:status?.value,result:result?.value,accepted:accept?.checked};
    if(!child)return save('session',{id:s.id,settings,handoff:handoff.checked});
    $('save').disabled=true;
    try{
      const created=await request('child',{id:session.id,text:childTitle.value.trim(),settings,cwd:dir.value.trim(),workflow:wf.value});
      editor.close();selectSession(created.id);
    }catch(e){$('editError').textContent=e.message;}
    finally{$('save').disabled=false;}
  });
}

function reviewSession(s){
  begin('沉淀经验与方法');
  const t=s, profile=s.agents[t.owner]?.profile;
  const kinds=[['skill','共享技能'],['workflow','全局工作流']];
  if(profile&&t.business)kinds.unshift(['experience','个人经验 · '+profile+' × '+t.business]);
  const kind=field('reviewKind','发布范围','',kinds);
  const name=field('reviewName','名称','','text','工作流请用英文、数字、短横线或下划线');
  const mode=field('reviewMode','操作','new',[['new','新增'],['replace','更新已有内容']]);
  const draft=button('请负责人起草',()=>{
    const scope=kind.selectedOptions[0].textContent;
    const previous=current();
    editor.close();
    $('text').value='@'+t.owner+' 请根据本会话的验收条件和交付结果，整理'+scope+' '+name.value+'。仅输出可复用的 Markdown 正文，写明适用条件、方法和验收要点。去掉订单、凭据和本次会话特有信息，业务规则只引用来源，不要发起委派。'+(previous?'结合本次结果修订以下内容。\n'+previous:'');
    $('text').focus();
  });
  fields.append(draft);
  const body=field('reviewBody','待审核的正文','','textarea');
  body.rows=8;body.required=true;
  const last=(data.messages||[]).findLast(m=>m.role==='assistant'&&m.kind==='reply'&&m.agent===t.owner);
  if(last)fields.append(button('填入负责人最近的回复',()=>{body.value=last.text;}));
  info('审核并去除敏感信息后再保存。共享技能与全局工作流会影响其他会话，个人经验仅供同一全局助手在同业务、条件匹配时参考。');
  function current(){
    if(kind.value==='experience')return data.catalog.agents[profile]?.experience?.[t.business]?.text;
    if(kind.value==='skill')return data.catalog.skills[name.value.trim()];
    return data.globalWorkflows?.[name.value.trim()];
  }
  function select(){
    name.parentElement.hidden=kind.value==='experience';
    name.required=!name.parentElement.hidden;
    mode.value=current()?'replace':'new';
    body.value=current()||'';
  }
  kind.onchange=name.onchange=select;select();
  submit(()=>{
    if(mode.value==='replace'&&!confirm('确认更新已有内容？'))return;
    save('publish',{id:s.id,review:{kind:kind.value,name:name.value.trim(),body:body.value,replace:mode.value==='replace'}});
  });
}

function policyEditor(s){
  begin('协作设置');
  const depth=!s.parent_id&&field('groupDepth','最大群深度（含本群）',s.policy.max_session_depth,'number');
  if(depth){depth.min=1;depth.max=32;depth.required=true;}
  const limit=field('autoLimit','自主投递上限',s.policy.max_auto_deliveries,'number');
  const grace=field('graceSeconds','执行机断线宽限期（秒）',s.policy.offline_grace_seconds,'number');
  const recent=field('recentLimit','附带最近群消息数',s.policy.recent_history_limit,'number');
  limit.min=1;grace.min=0;grace.max=86400;recent.min=0;recent.max=100;
  for(const el of [limit,grace,recent])el.required=true;
  const choices=data.policies;
  const variants=(ids,def)=>[['','跟随默认 · '+def],...ids.map(k=>[k,k])];
  const interaction=field('interactionPolicy','交互策略',s.policy.interaction||'',variants(choices.Interactions,choices.DefaultInteraction));
  const selection=field('contextSelection','背景选择策略',s.policy.context_selection||'',variants(choices.Selections,choices.DefaultSelection));
  const coordination=field('coordinationPolicy','协作策略',s.policy.coordination||'',[['','仅按明确指定的收件人投递'],...(choices.Coordinations||[]).map(k=>[k,choices.CoordinationHelp[k]+" · "+k])]);
  info('协作策略仅补充本群答复的默认收件人，自动投递仍受额度限制。');
  info('交互策略决定模型输入、工具参数和输出解析。背景策略只选择允许附带的历史，条数为 0 时关闭。');
  const defaults=data.policyDefaults;
  info('默认值为自主投递 '+defaults.max_auto_deliveries+' 次、宽限 '+defaults.offline_grace_seconds+' 秒、附带群消息 '+defaults.recent_history_limit+' 条。'+(depth?'群深度默认 '+defaults.max_session_depth+' 层，适用于整个群层级。':'群深度由根群设置。'));
  info('保存后用于后续决策。调高上限不会放行旧消息。宽限期后跳过离线收件，上线后可手动重投。');
  submit(()=>save('policy',{id:s.id,policy:{revision:s.policy.revision,coordination:coordination.value,interaction:interaction.value,context_selection:selection.value,max_session_depth:depth?Number(depth.value):s.policy.max_session_depth,max_auto_deliveries:Number(limit.value),offline_grace_seconds:Number(grace.value),recent_history_limit:Number(recent.value)}}));
}

function triggerEditor(s){
  begin('定时消息');
  const members=Object.entries(s.agents).map(([name,m])=>[m.id,name]);
  for(const t of s.triggers||[]){
    if(!t.active)continue;
    const when=t.idle_seconds?'空闲 '+t.idle_seconds+' 秒':new Date(t.next).toLocaleString()+(t.interval_seconds?' · 每 '+t.interval_seconds+' 秒':'');
    detail(when+' → '+members.find(m=>m[0]===t.member_id)?.[1],t.text);
    fields.append(button('停用计划',()=>save('trigger',{id:s.id,trigger:{id:t.id}})));
  }
  const member=field('recipient','收件成员',s.agents[s.owner]?.id||members[0][0],members);
  const body=field('scheduledText','消息内容','','textarea');body.required=true;
  const when=field('scheduledAt','发送时间（本地）','','datetime-local');when.required=true;
  const every=field('intervalSeconds','重复间隔（秒，0 为单次）',0,'number');every.min=0;
  const idle=field('idleSeconds','群空闲后唤醒（秒，0 为按时间发送）',0,'number');idle.min=0;
  idle.oninput=()=>{when.disabled=every.disabled=Number(idle.value)>0;when.required=!when.disabled;};
  submit(()=>save('trigger',{id:s.id,trigger:{member_id:member.value,text:body.value,
    next:when.disabled?undefined:new Date(when.value).toISOString(),interval_seconds:every.disabled?0:Number(every.value),idle_seconds:Number(idle.value)}}));
}
