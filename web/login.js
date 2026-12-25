'use strict';
const form = document.getElementById('login');
const password = document.getElementById('password');
const message = document.getElementById('loginError');
const submit = form.querySelector('button');
form.onsubmit = async event => {
  event.preventDefault();
  message.textContent = '';
  submit.disabled = true;
  try {
    const response = await fetch('/api/login', {
      method:'POST', headers:{'X-Loom':'1','Content-Type':'application/json'},
      body:JSON.stringify({password:password.value})
    });
    if (response.status === 401) {
      message.textContent = '密码不正确，请复制文件中的完整密码。';
      password.select();
      return;
    }
    if (response.status !== 204) {
      message.textContent = '登录请求失败（HTTP '+response.status+'），请检查访问地址。';
      return;
    }
    password.value = '';
    const check = await fetch('/api/auth', {method:'POST', headers:{'X-Loom':'1'}});
    if (check.status !== 204) {
      message.textContent = '密码正确，但未能保持登录。请允许此站点使用 Cookie，并检查代理配置。';
      return;
    }
    location.replace('/'+location.hash);
  } catch {
    message.textContent = '无法连接 Loom，请检查网络后重试。';
  } finally {
    submit.disabled = false;
  }
};
