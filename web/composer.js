'use strict';

// A static weave of threads, drawn once at the native display resolution.
for(let i=0;i<23;i++){
  const path=document.createElementNS('http://www.w3.org/2000/svg','path');
  const t=i/22;
  path.setAttribute('d',`M4 ${50-11*t} C58 ${50+90*t} 73 ${-52+60*t} 120 ${40+10*t} S188 ${-16+100*t} 236 ${44-7*t}`);
  $('weave').append(path);
}
function usePrompt(prompt){
  const text=$('text');
  if(text.value.trim()&&!confirm('要用示例替换当前草稿吗？'))return;
  text.value=prompt;
  text.focus();
}
for(const suggestion of $('prompts').querySelectorAll('[data-prompt]')){
  suggestion.onclick=()=>usePrompt(suggestion.dataset.prompt);
}
$('sample').onclick=()=>usePrompt('@'+data.agents[0].Name+' 梳理项目的核心模块\n@'+data.agents[1].Name+' 检查测试覆盖的主要风险');

function showLink(open){
  $('urlRow').hidden=!open;
  $('link').setAttribute('aria-expanded',String(open));
}
$('link').onclick=()=>{
  if($('urlRow').hidden||$('attachmentURL').value){
    showLink(true);
    $('attachmentURL').focus();
  }else showLink(false);
};
$('unlink').onclick=()=>{
  $('attachmentURL').value='';
  showLink(false);
  $('text').focus();
};
$('attach').onclick=()=>$('attachments').click();
$('attachments').onchange=renderFiles;
function renderFiles(){
  const input=$('attachments'), list=$('fileList');
  list.hidden=!input.files.length;
  list.replaceChildren(...Array.from(input.files,(file,i)=>{
    const chip=node('span','file');
    const remove=button('×',()=>{
      const kept=new DataTransfer();
      Array.from(input.files).forEach((item,n)=>{if(i!==n)kept.items.add(item);});
      input.files=kept.files;
      renderFiles();
    });
    remove.setAttribute('aria-label','移除 '+file.name);
    const position=button('插入',()=>{
      const text=$('text'), n=i+1+Number(!!$('attachmentURL').value.trim());
      text.setRangeText('[[file:'+n+']]',text.selectionStart,text.selectionEnd,'end');
      text.focus();
    });
    position.title='按上传顺序编号，链接排第一。改变附件列表后请核对编号';
    chip.append(node('span','',file.name),position,remove);
    return chip;
  }));
}
function clearAttachments(){
  $('attachments').value='';
  $('attachmentURL').value='';
  renderFiles();
  showLink(false);
}
