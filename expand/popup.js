const apiInput = document.getElementById('api');
const saveButton = document.getElementById('save');
const saveLabel = document.getElementById('save-label');
const statusText = document.getElementById('status');

function setStatus(text, tone = '') {
  statusText.textContent = text;
  if (tone) {
    statusText.dataset.tone = tone;
  } else {
    delete statusText.dataset.tone;
  }
}

function setInvalid(invalid) {
  apiInput.classList.toggle('is-invalid', invalid);
  if (invalid) {
    apiInput.setAttribute('aria-invalid', 'true');
  } else {
    apiInput.removeAttribute('aria-invalid');
  }
}

function setLoading(loading) {
  saveButton.disabled = loading;
  saveButton.classList.toggle('is-loading', loading);
  saveLabel.textContent = loading ? '正在打开 Haven…' : '保存当前页面';
}

// 加载 API 配置
chrome.storage.sync.get(['havenApi'], (res) => {
  if (res.havenApi) apiInput.value = res.havenApi;
});

// 保存 API 地址
apiInput.addEventListener('input', (e) => {
  chrome.storage.sync.set({ havenApi: e.target.value });
  if (apiInput.classList.contains('is-invalid') && e.target.value.trim()) {
    setInvalid(false);
    setStatus('');
  }
});

apiInput.addEventListener('keydown', (e) => {
  if (e.key === 'Enter') {
    e.preventDefault();
    saveButton.click();
  }
});

// 替换 api 中的占位符
function replaceApi(api, text) {
  return api.replace(/\{\{(.*?)\}\}/g, text);
}

// 点击保存按钮
saveButton.addEventListener('click', async () => {
  const api = apiInput.value.trim();

  if (!api) {
    setInvalid(true);
    setStatus('请先填写 Haven 地址', 'error');
    apiInput.focus();
    return;
  }

  setInvalid(false);
  setStatus('');
  setLoading(true);

  try {
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
    if (!tab?.url) {
      setStatus('无法获取当前页面地址，请重试', 'error');
      return;
    }

    const currentUrl = encodeURIComponent(tab.url);

    // 半屏居中 popup
    const width = window.screen.width / 2;
    const height = window.screen.height / 2;
    const left = (window.screen.width - width) / 2;
    const top = (window.screen.height - height) / 2;

    const features = `
        popup=yes,
        width=${width},
        height=${height},
        left=${left},
        top=${top}
    `.replace(/\s+/g, '');

    const opened = window.open(replaceApi(api, currentUrl), '_blank', features);
    if (!opened) {
      setStatus('浏览器拦截了新窗口，请允许弹出窗口后重试', 'error');
      return;
    }

    setStatus('已在新窗口打开 Haven', 'success');
  } catch {
    setStatus('打开 Haven 失败，请检查地址后重试', 'error');
  } finally {
    setLoading(false);
  }
});
