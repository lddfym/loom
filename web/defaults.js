'use strict';

function selectedTool(spec,harness){
  return spec?.Machine?.Harnesses?.find(h=>harness?h.Name===harness:h.Primary);
}
function harnessOptions(el,spec,value){
  const primary=selectedTool(spec,'');
  const list=(spec?.Machine?.Harnesses||[]).map(h=>[h.Name,h.Name]);
  if(value&&!list.some(([k])=>k===value))list.push([value,value+'（不可用）']);
  options(el,[['',primary?'默认 · '+primary.Name:'未上报默认 Harness'],...list],value);
}
function providerDefault(name){
  const p=data.providers.find(p=>p.Name===name);
  return '默认 · '+(p?locationLabel(p):name||'未接入执行机');
}
function modelName(h,key){
  const resolved=h?.Profiles?.[key]?.resolved_model;
  return resolved&&resolved!==key?resolved+'（'+key+'）':key;
}
function modelOptions(h){
  const names=new Set([...(h?.Models||[]),h?.DefaultModel]);
  return [...names].filter(Boolean).map(key=>[key,modelName(h,key)]);
}

// Match resolveDefaults and plan. Empty form values must stay empty so the
// next execution still inherits changes made at the source.
function previewDefaults(spec,h,model,{profile,initial,local=false}={}){
  const settings=local?null:spec?.Machine?.Settings;
  const machine=settings?.models?.[h?.Name];
  const agent=profile && (!profile.provider||profile.provider===spec?.Name)?profile:null;
  const fallback=initial||agent?.model||(!local&&data.defaultModel)||machine;
  const native=h?.DefaultModel||(h?.Profiles?.default?.resolved_model?'default':'');
  const chosen=model||fallback;
  const key=chosen||native;
  const source=model?'指定':initial?'初始助手':agent?.model?'全局助手':
    !local&&data.defaultModel?'Server':machine?'执行机':'Harness';
  const alias=h?.Profiles?.[key];
  const inherited=agent && (!(model||initial)||(model||initial)===agent.model) && agent.effort;
  const configured=(!chosen||chosen===machine)&&settings?.efforts?.[h?.Name];
  const effort=inherited||configured||alias?.default_effort;
  const effortSource=inherited?'全局助手':configured?'执行机':'Harness';
  return {
    placeholder:modelName(h,fallback||native)||'工具未上报默认模型',
    model:key?modelName(h,key)+' · '+source:'工具未上报默认值',
    levels:alias?.efforts||[],
    effort:effort?effort+' · '+effortSource:'工具未上报默认值'
  };
}

function bindModel(model,effort,spec,h,selected,scope){
  const available=modelOptions(h);
  options(model.list,available);
  if(model.id==='model'){
    const picker=$('modelPicker');
    picker.hidden=!available.length;
    options(picker,[['','可选模型 · '+available.length],['','使用默认模型'],...available]);
    picker.options[0].disabled=true;
    picker.onchange=()=>{
      model.value=picker.value;
      picker.selectedIndex=0;
      update('');
    };
  }
  const noteID=model.id+'Summary';
  let note=$(noteID);
  if(!note){
    note=node('small','resolved');
    note.id=noteID;
    if(model.id==='model')$('sources').append(note);
    else effort.parentElement.after(note);
  }
  function update(value){
    const view=previewDefaults(spec,h,model.value.trim(),scope);
    model.placeholder=view.placeholder;
    const choices=pairs(view.levels);
    if(effort.list){
      options(effort.list,choices);
      effort.placeholder=view.effort;
      effort.value=value||'';
    }else{
      if(value&&!view.levels.includes(value))choices.push([value,value+'（未声明支持）']);
      const inherited=view.effort==='工具未上报默认值'?'默认值未上报':'默认 · '+view.effort;
      options(effort,[['',inherited],...choices],value);
      effort.parentElement.hidden=!choices.length;
    }
    const show=()=>{
      note.textContent='模型 · '+view.model+'\n思考强度 · '+(effort.value?effort.value+' · 指定':view.effort);
    };
    effort.oninput=show;
    show();
  }
  model.oninput=()=>update('');
  update(selected);
}

function idleTime(h){
  const ms=h.IdleTimeout/1e6;
  if(!ms)return '未上报';
  if(ms%60000===0)return ms/60000+'m';
  if(ms%1000===0)return ms/1000+'s';
  return ms+'ms';
}
