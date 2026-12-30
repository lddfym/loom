'use strict';

// Only Runtime can resolve links and check that a directory is accessible.
// Preview the configured path without interpreting it on the browser's machine.
function previewPath(root,dir){
  if(!dir)return '';
  if(dir.startsWith('/')||/^(?:[A-Za-z]:[\\/]|\\\\)/.test(dir))return dir;
  if(!root)return '';
  if(dir==='.')return root;
  const sep=root.startsWith('/')?'/':'\\';
  return root+(root.endsWith(sep)?'':sep)+dir;
}
function directoryHint(input,provider,inherited=''){
  const root=provider?.Machine?.WorkspaceRoot;
  let hint=$(input.id+'Preview');
  if(!hint){
    hint=node('small','dir-preview');
    hint.id=input.id+'Preview';
    input.parentElement.after(hint);
  }
  input.oninput=()=>{
    const dir=input.value.trim()||inherited;
    const path=previewPath(root,dir);
    hint.textContent=path?'目录预览 · '+path:root?'允许的根目录 · '+root:'执行机尚未上报根目录';
  };
  input.oninput();
}
function directoryLink(path){
  const link=button(path,async()=>{
    let copied=false;
    if(navigator.clipboard){
      try{
        await navigator.clipboard.writeText(path);
        copied=true;
      }catch{ /* A browser policy may still permit copying a selection. */ }
    }
    if(!copied){
      // HTTP review deployments do not have Clipboard API.
      const range=document.createRange(), selection=window.getSelection();
      range.selectNodeContents(link);
      selection.removeAllRanges();
      selection.addRange(range);
      copied=document.execCommand('copy');
      if(copied)selection.removeAllRanges();
    }
    link.dataset.note=copied?'已复制':'请手动复制';
    setTimeout(()=>delete link.dataset.note,1600);
  });
  link.className='dir-link';
  link.title='复制工作目录 · '+path;
  return link;
}
function directoryViews(session,agents){
  const latest=new Map();
  for(const x of session?.executions||[]){
    if(x.Config)latest.set(x.Agent,x);
  }
  const views=new Map();
  const used=new Map();
  for(const a of agents){
    const {provider,spec}=binding(a);
    const dir=session?session.agents[a.Name]?.cwd:'.';
    const root=spec?.Machine?.WorkspaceRoot;
    const x=latest.get(a.Name);
    const actual=x&&x.Config.Provider===provider&&x.Config.Cwd===dir?x.ResolvedCwd:'';
    const path=actual||previewPath(root,dir);
    const view={provider,path,label:actual?'最近解析':path?'目录预览':dir?'待执行机确认':'未设置工作目录'};
    views.set(a.Name,view);
    if(!provider||!path)continue;
    const key=JSON.stringify([provider,path]);
    const other=used.get(key);
    if(other)other.shared=view.shared=true;
    used.set(key,view);
  }
  return views;
}
function renderDirectoryHeader(name,view){
  const cwd=$('cwd');
  if(!view)return cwd.replaceChildren();
  cwd.replaceChildren(node('span','','@'+name+' · '+view.provider+' · '+view.label));
  if(view.path)cwd.append(directoryLink(view.path));
}
