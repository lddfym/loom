'use strict';
const sessionLabels={active:'活跃',waiting:'等待子会话',closed:'已关闭'};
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
  if(s.accepted)controls.push(button('沉淀经验与方法',()=>reviewSession(s)));
  if(s.status!=='closed')controls.push(button('＋ 子会话',()=>sessionEditor(true)));
  const children=data.sessions.filter(c=>c.parent_id===s.id);
  if(children.length){
    const count=children.filter(c=>c.status==='closed'&&!c.pending_delivery).length;
    controls.push(button('子会话 '+count+'/'+children.length,()=>{
      begin('子会话',false);
      for(const c of children){
        const row=button(c.title||c.goal||'未命名会话',()=>{editor.close();selectSession(c.id);});
        row.className='childRow';
        row.append(node('small','',sessionSummary(c)));
        fields.append(row);
      }
    }));
  }
  if(s.owner&&s.status==='active'&&!data.run?.Active){
    controls.push(button('交给负责人',()=>{
      if(!$('text').value.trim())$('text').value='@'+s.owner+' 请按会话目标和验收条件继续工作。';
      $('text').focus();
    }));
  }
  if(s.goal){
    const summary=node('small','goal',s.goal);
    summary.title=s.goal;
    controls.push(summary);
  }
  bar.replaceChildren(...controls);
}

function sessionEditor(child){
  const session=data.session, s=child?{}:session;
  const closed=s.status==='closed';
  begin(child?'新建子会话':'会话详情',!closed);
  if(closed){
    detail(sessionSummary(s),s.goal||'未设置目标');
    detail('业务与条件',[s.business,s.conditions].filter(Boolean).join(' · ')||'未指定');
    detail('验收条件',s.acceptance||'未指定');
    detail('结果',s.result||'未提交结果');
    if(s.result&&!s.accepted)fields.append(button('确认验收',()=>{
      if(confirm('确认已核对并接受该结果？'))save('accept',{id:s.id});
    }));
    return;
  }
  const goal=field('goal','目标',s.goal,'textarea','可选，直接讨论时留空');
  const owner=field('owner','负责人',s.owner,[['','未指定'],...data.agents.map(a=>[a.Name,'@'+a.Name])]);
  const acceptance=field('acceptance','验收条件',s.acceptance,'textarea');
  const business=field('business','业务',s.business,'text','用于匹配个人经验');
  const conditions=field('conditions','已知条件',s.conditions,'text','渠道=甲, 生效期=2026');
  const budget=field('budget','自主调用预算（续答次数）',s.budget||0,'number');
  budget.min=s.used||0;budget.max=100;
  info('本会话已用 '+budget.min+' 次。0 表示关闭，技能、工具和模型仍需授权。');
  let status,result,dir,wf,accept;
  if(child){
    info('沿用成员和执行配置，对话独立。请在目标里写明必要背景，创建后在子会话发起工作。');
    dir=field('childPath','负责人或默认助手的工作目录','','text','留空沿用该成员的目录');
    wf=field('childWorkflow','工作流','default',data.workflows.map(w=>[w,w==='none'?'无工作流':w]));
  }else{
    status=field('sessionStatus','协作状态',s.status||'active',Object.entries(sessionLabels));
    result=field('result','结果',s.result,'textarea');
    const last=(data.messages||[]).findLast(m=>m.role==='assistant'&&m.kind==='reply'&&!m.text.startsWith('@session '));
    if(last)fields.append(button('使用最近一次回复',()=>{result.value=last.text;}));
    accept=field('accepted','已核对结果，确认验收','','checkbox');
    status.onchange=()=>{
      accept.parentElement.hidden=status.value!=='closed';
      if(status.value!=='closed')accept.checked=false;
    };
    status.onchange();
    info('等待时，所有直接子会话关闭后唤醒负责人一次。未指定负责人时使用默认助手。关闭会锁定会话详情，仍可继续追问。');
    if(session.parent_id)info('关闭后回传结果到父会话。验收由用户确认。');
  }
  submit(async()=>{
    const settings={business:business.value.trim(),conditions:conditions.value.trim(),budget:Number(budget.value),goal:goal.value,owner:owner.value,acceptance:acceptance.value,status:status?.value,result:result?.value,accepted:accept?.checked};
    if(!child)return save('session',{id:s.id,settings});
    $('save').disabled=true;
    try{
      const created=await request('child',{id:session.id,settings,cwd:dir.value.trim(),workflow:wf.value});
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
