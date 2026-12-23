'use strict';
const taskLabels={active:'进行中',waiting:'等待子任务',review:'待验收',done:'已交付',cancelled:'已取消'};
const finished=t=>t?.status==='done'||t?.status==='cancelled';
$('taskFilter').onclick=()=>{
  const b=$('taskFilter');
  b.setAttribute('aria-pressed',String(b.getAttribute('aria-pressed')!=='true'));
  renderSessions();
};

function renderTask(session){
  const bar=$('taskBar');
  bar.hidden=!session;
  if(!session)return;
  const t=session.task;
  const buttons=[];
  if(session.parent_id)buttons.push(button('↖ 父会话',()=>selectSession(session.parent_id)));
  const edit=button(t?taskLabels[t.status]+' · @'+t.owner:'转为任务',()=>taskEditor(false));
  edit.className=t?'taskBadge':'';
  buttons.push(edit);
  if(t?.status==='done')buttons.push(button('沉淀经验与方法',()=>reviewTask(session)));
  if(!finished(t))buttons.push(button('＋ 子任务',()=>taskEditor(true)));
  const children=data.sessions.filter(s=>s.parent_id===session.id);
  if(children.length)buttons.push(button('子任务 '+children.filter(c=>finished(c.task)).length+'/'+children.length,()=>{
    begin('子任务',false);
    for(const c of children){
      const row=button(c.title,()=>{editor.close();selectSession(c.id);});
      row.className='childRow';
      row.append(node('small','',taskLabels[c.task.status]+' · @'+c.task.owner));
      fields.append(row);
    }
  }));
  bar.replaceChildren(...buttons);
  if(t){
    if(!finished(t)&&t.status!=='waiting'&&!data.run?.Active){
      const start=button('交给负责人',()=>{
        if($('text').value.trim()){ $('text').focus();return; }
        $('text').value='@'+t.owner+' 请按当前任务目标和验收条件继续工作。';
        $('text').focus();
      });
      bar.append(start);
    }
    const summary=node('small','goal',t.goal);
    summary.title=t.goal;
    bar.append(summary);
  }
}

function taskEditor(child){
  const session=data.session, t=child?null:session.task;
  const closed=finished(t);
  begin(child?'新建子任务':t?'任务详情':'将讨论转为任务',!closed);
  if(closed){
    detail(taskLabels[t.status]+' · @'+t.owner,t.goal);
    detail('业务与条件',[t.business,t.conditions].filter(Boolean).join(' · ')||'未指定');
    detail('验收条件',t.acceptance||'未指定');
    detail('结果',t.result||'无交付');
    return;
  }
  const goal=field('taskGoal','交付目标',t?.goal||(!child&&session.title)||'','textarea');
  goal.required=true;
  const owner=field('owner','负责人',t?.owner||session.default_agent,data.agents.map(a=>[a.Name,'@'+a.Name]));
  const acceptance=field('acceptance','验收条件',t?.acceptance,'textarea');
  const business=field('taskBusiness','业务',t?.business,'text','同一业务名才会复用个人经验');
  const conditions=field('taskConditions','已知条件',t?.conditions,'text','渠道=甲, 生效期=2026');
  const budget=field('taskBudget','自主调用预算（续答次数）',t?.budget||0,'number');
  budget.min=child?0:session.used||0;budget.max=100;
  info('本任务已用 '+budget.min+' 次。0 表示关闭，技能、工具和模型还需全局助手授权。');
  let status,result,dir,wf;
  if(child){
    info('沿用成员及其执行配置，独立对话。请在目标里写明必要背景，创建后在子会话发起工作。');
    dir=field('childPath','本机项目目录','','text','留空创建独立工作区');
    wf=field('childWorkflow','工作流','default',data.workflows.map(w=>[w,w==='none'?'无工作流':w]));
  }else{
    status=field('taskStatus','状态',t?.status||'active',Object.entries(taskLabels));
    result=field('result','交付结果或取消说明',t?.result,'textarea');
    if(session.parent_id)info('交付或取消后，结果将回传父会话。');
    const last=(data.messages||[]).findLast(m=>m.role==='assistant'&&m.kind==='reply');
    if(last)fields.append(button('使用最近一次回复',()=>{result.value=last.text;}));
    info('等待子任务时，全部直接子任务结束后将自动唤醒负责人一次。交付或取消后仍可追问，任务信息锁定。');
  }
  submit(async()=>{
    const task={business:business.value.trim(),conditions:conditions.value.trim(),budget:Number(budget.value),goal:goal.value,owner:owner.value,acceptance:acceptance.value,status:status?.value,result:result?.value};
    if(!child)return save('task',{id:session.id,task});
    $('save').disabled=true;
    try{
      const s=await request('child',{id:session.id,task,cwd:dir.value.trim(),workflow:wf.value});
      editor.close();selectSession(s.id);
    }catch(e){$('editError').textContent=e.message;}
    finally{$('save').disabled=false;}
  });
}

function reviewTask(s){
  begin('沉淀经验与方法');
  const t=s.task, profile=s.agents[t.owner]?.profile;
  const kinds=[['skill','共享技能'],['workflow','全局工作流']];
  if(profile&&t.business)kinds.unshift(['experience','个人经验 · '+profile+' × '+t.business]);
  const kind=field('reviewKind','发布范围','',kinds);
  const name=field('reviewName','名称','','text','工作流请用英文、数字、短横线或下划线');
  const mode=field('reviewMode','操作','new',[['new','新增'],['replace','更新已有内容']]);
  const draft=button('请负责人起草',()=>{
    const scope=kind.selectedOptions[0].textContent;
    const previous=current();
    editor.close();
    $('text').value='@'+t.owner+' 请根据本任务的验收条件和交付结果，整理'+scope+' '+name.value+'。仅输出可复用的 Markdown 正文，写明适用条件、方法和验收要点。去掉订单、凭据和本次任务特有信息，业务规则只引用来源，不要发起委派。'+(previous?'结合本次结果修订以下内容。\n'+previous:'');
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
