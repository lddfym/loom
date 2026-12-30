'use strict';
const form = document.getElementById('login');
const password = document.getElementById('password');
const message = document.getElementById('loginError');
const submit = form.querySelector('button');

async function login(credentials) {
  message.textContent = '';
  submit.disabled = true;
  try {
    if (credentials) {
      const response = await fetch('/api/login', {
        method:'POST', headers:{'X-Loom':'1','Content-Type':'application/json'},
        body:JSON.stringify(credentials)
      });
      if (response.status === 401) {
        if (!credentials.review) {
          message.textContent = '密码不正确，请复制文件中的完整密码。';
          password.select();
          return;
        }
        // An already redeemed link may still be opened by its original browser.
        message.textContent = '走查链接已使用、已过期或无效，请使用新链接或密码登录。';
      } else if (response.status !== 204) {
        message.textContent = '登录请求失败（HTTP '+response.status+'），请检查访问地址。';
        return;
      }
      password.value = '';
    }
    const check = await fetch('/api/auth', {method:'POST', headers:{'X-Loom':'1'}});
    if (check.status === 204) {
      location.replace('/'+location.hash);
      return;
    }
    if (credentials && !message.textContent) {
      message.textContent = '未能保持登录。请允许此站点使用 Cookie，并检查代理配置。';
    } else if (check.status !== 401) {
      message.textContent = '无法验证登录状态，请检查访问地址。';
    }
  } catch {
    message.textContent = '无法连接 Loom，请检查网络后重试。';
  } finally {
    form.hidden = false;
    submit.disabled = false;
  }
}

form.onsubmit = event => {
  event.preventDefault();
  login({password:password.value});
};

function enter() {
  const review = new URLSearchParams(location.hash.slice(1)).get('review');
  if (review) history.replaceState(null, '', location.pathname);
  login(review ? {review} : null);
}
window.addEventListener('hashchange', enter);
enter();
