(() => {
  'use strict';

  const csrfMeta = document.querySelector('meta[name="csrf-token"]');
  const csrf = csrfMeta ? csrfMeta.content : '';
  const toastRoot = document.getElementById('toast-root');

  function hideBrokenAvatar(image) {
    if (image instanceof HTMLImageElement && image.classList.contains('avatar-img')) {
      image.classList.add('is-hidden');
    }
  }

  // Cdifit 头像直连加载失败时保留首字母占位，避免出现破图图标。
  document.addEventListener('error', (event) => hideBrokenAvatar(event.target), true);
  document.querySelectorAll('img.avatar-img').forEach((image) => {
    if (image.complete && image.naturalWidth === 0) {
      hideBrokenAvatar(image);
    }
  });

  function toast(message, type = 'info', timeout = 3800) {
    if (!toastRoot) return;
    const item = document.createElement('div');
    item.className = `toast toast-${type}`;
    const text = document.createElement('span');
    text.textContent = message;
    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'toast-close';
    close.setAttribute('aria-label', '关闭提示');
    close.textContent = '×';
    close.addEventListener('click', () => item.remove());
    item.append(text, close);
    toastRoot.appendChild(item);
    requestAnimationFrame(() => item.classList.add('is-visible'));
    if (timeout > 0) {
      window.setTimeout(() => {
        item.classList.remove('is-visible');
        window.setTimeout(() => item.remove(), 260);
      }, timeout);
    }
  }

  async function api(url, options = {}) {
    const headers = new Headers(options.headers || {});
    headers.set('Accept', 'application/json');
    const method = (options.method || 'GET').toUpperCase();
    if (method !== 'GET' && method !== 'HEAD') {
      headers.set('X-CSRF-Token', csrf);
    }
    if (options.body && typeof options.body === 'string' && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
    const response = await fetch(url, {
      credentials: 'same-origin',
      ...options,
      method,
      headers,
    });
    const raw = await response.text();
    let data = null;
    if (raw) {
      try {
        data = JSON.parse(raw);
      } catch (_) {
        data = { error: raw.trim().slice(0, 200) || `请求失败（${response.status}）` };
      }
    }
    if (!response.ok) {
      const error = new Error((data && data.error) || `请求失败（${response.status}）`);
      error.status = response.status;
      error.data = data;
      throw error;
    }
    return data || {};
  }

  function escapeHtml(value) {
    return String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({
      '&': '&amp;',
      '<': '&lt;',
      '>': '&gt;',
      '"': '&quot;',
      "'": '&#39;',
    }[ch]));
  }

  function formatNumber(value) {
    const number = Number(value || 0);
    return Number.isFinite(number) ? number.toLocaleString('zh-CN') : '0';
  }

  function syncCoinBalances(value) {
    const number = Number(value);
    if (!Number.isFinite(number)) return;
    document.querySelectorAll('[data-coin-balance]').forEach((element) => {
      element.textContent = formatNumber(Math.max(0, Math.floor(number)));
    });
  }

  function formatBytes(value) {
    let bytes = Number(value || 0);
    if (!Number.isFinite(bytes) || bytes < 1024) return `${Math.max(0, Math.round(Number.isFinite(bytes) ? bytes : 0))} B`;
    const units = ['KB', 'MB', 'GB', 'TB', 'PB'];
    let index = -1;
    do {
      bytes /= 1024;
      index += 1;
    } while (bytes >= 1024 && index < units.length - 1);
    return `${bytes >= 100 ? bytes.toFixed(0) : bytes.toFixed(1)} ${units[index]}`;
  }

  function initial(value) {
    const chars = Array.from(String(value || '?').trim());
    return (chars[0] || '?').toUpperCase();
  }

  function safeAvatarUrl(value) {
    if (!value) return '';
    try {
      const parsed = new URL(String(value), window.location.origin);
      if ((parsed.protocol !== 'https:' && parsed.protocol !== 'http:') || !parsed.hostname) return '';
      return parsed.href;
    } catch (_) {
      return '';
    }
  }

  function avatarMarkup(url, name, size = 'sm') {
    const sizeClass = `avatar-${size}`;
    const fallback = `<span class="avatar ${sizeClass} avatar-fallback" aria-hidden="true">${escapeHtml(initial(name))}</span>`;
    const safeUrl = safeAvatarUrl(url);
    if (!safeUrl) return fallback;
    return `<span class="avatar-stack avatar-stack-${size}">${fallback}<img class="avatar ${sizeClass} avatar-img" src="${escapeHtml(safeUrl)}" alt="" loading="lazy" referrerpolicy="no-referrer"></span>`;
  }

  document.addEventListener('error', (event) => {
    const target = event.target;
    if (target instanceof HTMLImageElement && target.classList.contains('avatar-img')) target.remove();
  }, true);

  function setLoading(form, loading) {
    const button = form.querySelector('[data-submit-button]');
    form.classList.toggle('is-submitting', loading);
    if (!button) return;
    if (loading) {
      if (!button.dataset.originalLabel) button.dataset.originalLabel = button.textContent.trim();
      button.textContent = '处理中…';
      button.classList.add('is-loading');
    } else {
      if (button.dataset.originalLabel) button.textContent = button.dataset.originalLabel;
      button.classList.remove('is-loading');
    }
  }

  async function submitAjaxForm(form) {
    if (form.dataset.ajaxBusy === 'true') return;
    const method = (form.dataset.ajaxMethod || form.getAttribute('method') || 'GET').toUpperCase();
    const action = form.getAttribute('action') || window.location.href;
    const button = form.querySelector('[type="submit"], [data-submit-button]');
    const originalLabel = button ? button.textContent : '';
    let leaving = false;
    form.dataset.ajaxBusy = 'true';
    form.setAttribute('aria-busy', 'true');
    setLoading(form, true);
    if (button) {
      button.disabled = true;
      if (!button.matches('[data-submit-button]')) button.textContent = '处理中…';
    }
    try {
      const body = method === 'GET' || method === 'HEAD' ? null : new FormData(form);
      const data = await api(action, { method, body });
      if (Array.isArray(data.warnings)) {
        data.warnings.forEach((warning) => toast(warning, 'info', 6000));
      }
      toast(data.message || '操作成功', 'success');
      const target = data.redirect || data.profile_url;
      if (target) {
        leaving = true;
        window.setTimeout(() => window.location.assign(target), 320);
        return;
      }
      form.dispatchEvent(new CustomEvent('foxcm:ajax-success', { bubbles: true, detail: data }));
    } catch (error) {
      if (error.status === 401) {
        leaving = true;
        toast('登录已过期，正在前往登录页…', 'error');
        const next = window.location.pathname + window.location.search;
        window.setTimeout(() => window.location.assign(`/login?next=${encodeURIComponent(next)}`), 600);
        return;
      }
      toast(error.message || '操作失败，请稍后再试', 'error');
      form.dispatchEvent(new CustomEvent('foxcm:ajax-error', { bubbles: true, detail: error }));
    } finally {
      if (!leaving) {
        form.dataset.ajaxBusy = 'false';
        form.removeAttribute('aria-busy');
        setLoading(form, false);
        if (button) {
          button.disabled = false;
          if (!button.matches('[data-submit-button]')) button.textContent = originalLabel;
        }
      }
    }
  }

  // Theme -------------------------------------------------------------------
  try {
    const root = document.documentElement;
    const saved = window.localStorage.getItem('foxcm-theme');
    const media = window.matchMedia('(prefers-color-scheme: dark)');
    const apply = (theme) => {
      root.dataset.theme = theme === 'dark' ? 'dark' : 'light';
      const toggle = document.getElementById('theme-toggle');
      if (toggle) {
        toggle.setAttribute('aria-label', theme === 'dark' ? '切换到浅色模式' : '切换到深色模式');
        toggle.title = theme === 'dark' ? '切换到浅色模式' : '切换到深色模式';
      }
    };
    apply(saved || (media.matches ? 'dark' : 'light'));
    const themeToggle = document.getElementById('theme-toggle');
    if (themeToggle) {
      themeToggle.addEventListener('click', () => {
        const next = root.dataset.theme === 'dark' ? 'light' : 'dark';
        apply(next);
        try { window.localStorage.setItem('foxcm-theme', next); } catch (_) { /* ignore */ }
      });
    }
    if (media.addEventListener) {
      media.addEventListener('change', (event) => {
        let hasSaved = false;
        try { hasSaved = Boolean(window.localStorage.getItem('foxcm-theme')); } catch (_) { /* ignore */ }
        if (!hasSaved) apply(event.matches ? 'dark' : 'light');
      });
    }
  } catch (_) { /* ignore theme failures */ }

  // Navigation --------------------------------------------------------------
  const header = document.getElementById('site-header');
  const navToggle = document.getElementById('nav-toggle');
  if (header && navToggle) {
    navToggle.addEventListener('click', () => {
      const open = header.classList.toggle('is-open');
      navToggle.setAttribute('aria-expanded', String(open));
      navToggle.setAttribute('aria-label', open ? '收起导航' : '展开导航');
    });
    header.querySelectorAll('.main-nav a').forEach((link) => {
      link.addEventListener('click', () => {
        header.classList.remove('is-open');
        navToggle.setAttribute('aria-expanded', 'false');
      });
    });
    window.addEventListener('resize', () => {
      if (window.innerWidth > 900) {
        header.classList.remove('is-open');
        navToggle.setAttribute('aria-expanded', 'false');
      }
    });
  }

  document.addEventListener('click', (event) => {
    document.querySelectorAll('.user-menu[open]').forEach((menu) => {
      if (!menu.contains(event.target)) menu.removeAttribute('open');
    });
  });

  document.addEventListener('click', (event) => {
    const dismiss = event.target.closest('[data-dismiss]');
    if (!dismiss) return;
    const alert = dismiss.closest('.alert');
    if (alert) alert.remove();
  });

  document.querySelectorAll('.alert-success, .alert-info').forEach((alert) => {
    window.setTimeout(() => {
      alert.classList.add('is-hiding');
      window.setTimeout(() => alert.remove(), 320);
    }, 6500);
  });

  document.querySelectorAll('[data-go-back]').forEach((button) => {
    button.addEventListener('click', () => {
      if (window.history.length > 1) window.history.back();
      else window.location.href = '/';
    });
  });

  document.querySelectorAll('[data-toggle-password]').forEach((button) => {
    button.addEventListener('click', () => {
      const input = document.querySelector(button.dataset.togglePassword);
      if (!input) return;
      const showing = input.type === 'text';
      input.type = showing ? 'password' : 'text';
      button.textContent = showing ? '显示' : '隐藏';
      button.setAttribute('aria-label', showing ? '显示密码' : '隐藏密码');
    });
  });

  async function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return;
    }
    const area = document.createElement('textarea');
    area.value = text;
    area.setAttribute('readonly', '');
    area.className = 'clipboard-helper';
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand('copy');
    area.remove();
    if (!ok) throw new Error('copy failed');
  }

  document.querySelectorAll('[data-copy]').forEach((button) => {
    button.addEventListener('click', async () => {
      try {
        await copyText(window.location.href);
        toast('页面链接已复制', 'success');
      } catch (_) {
        toast('复制失败，请手动复制地址栏链接', 'error');
      }
    });
  });

  // Confirmation for destructive forms ---------------------------------------
  document.addEventListener('submit', (event) => {
    const form = event.target instanceof Element ? event.target.closest('form[data-confirm]') : null;
    if (!form) return;
    if (!window.confirm(form.dataset.confirm || '确定执行此操作吗？')) event.preventDefault();
  });

  document.addEventListener('submit', (event) => {
    if (event.defaultPrevented) return;
    const form = event.target instanceof Element ? event.target.closest('form[data-ajax]') : null;
    if (!form) return;
    event.preventDefault();
    submitAjaxForm(form);
  });

  // Share dialog -------------------------------------------------------------
  const shareDialog = document.getElementById('share-dialog');
  const shareOpenButton = document.getElementById('share-button');
  if (shareDialog && shareOpenButton) {
    const shareTitle = shareDialog.dataset.shareTitle || document.title;
    const canonical = document.querySelector('link[rel="canonical"]');
    const shareUrl = (canonical && canonical.href) || window.location.href.split('#')[0];
    const shareUrlInput = shareDialog.querySelector('#share-url');
    if (shareUrlInput) shareUrlInput.value = shareUrl;

    const networkLinks = {
      qq: `https://connect.qq.com/widget/shareqq/index.html?url=${encodeURIComponent(shareUrl)}&title=${encodeURIComponent(shareTitle)}`,
      weibo: `https://service.weibo.com/share/share.php?url=${encodeURIComponent(shareUrl)}&title=${encodeURIComponent(shareTitle)}`,
    };
    shareDialog.querySelectorAll('[data-share-network]').forEach((link) => {
      const target = networkLinks[link.dataset.shareNetwork];
      if (target) link.href = target;
    });

    const nativeShare = shareDialog.querySelector('#share-native');
    if (nativeShare && typeof navigator.share === 'function') nativeShare.hidden = false;
    const closeShare = () => {
      if (typeof shareDialog.close === 'function') shareDialog.close();
      else shareDialog.removeAttribute('open');
    };
    shareOpenButton.addEventListener('click', () => {
      if (typeof shareDialog.showModal === 'function') shareDialog.showModal();
      else shareDialog.setAttribute('open', '');
    });
    shareDialog.querySelectorAll('[data-close-dialog]').forEach((button) => {
      button.addEventListener('click', closeShare);
    });
    shareDialog.addEventListener('click', (event) => {
      if (event.target === shareDialog) closeShare();
    });
    shareDialog.addEventListener('click', async (event) => {
      const action = event.target instanceof Element ? event.target.closest('[data-share-action]') : null;
      if (!action) return;
      const type = action.dataset.shareAction;
      if (type === 'native') {
        if (typeof navigator.share !== 'function') {
          toast('当前浏览器不支持系统分享，请复制链接', 'info');
          return;
        }
        try {
          await navigator.share({ title: shareTitle, text: `《${shareTitle}》`, url: shareUrl });
          closeShare();
        } catch (error) {
          if (!error || error.name !== 'AbortError') toast('系统分享未能完成，请复制链接', 'error');
        }
      } else if (type === 'copy-link') {
        try {
          await copyText(shareUrl);
          toast('视频链接已复制', 'success');
        } catch (_) {
          toast('复制失败，请手动复制链接', 'error');
        }
      } else if (type === 'copy-text') {
        try {
          await copyText(`《${shareTitle}》\n${shareUrl}`);
          toast('标题和链接已复制', 'success');
        } catch (_) {
          toast('复制失败，请手动复制链接', 'error');
        }
      }
    });
  }

  // Two-stage upload: cover first, then video ---------------------------------
  function initUploadForm(form) {
    const progress = document.getElementById('upload-progress');
    const progressTitle = document.getElementById('upload-progress-title');
    const progressPercent = document.getElementById('upload-progress-percent');
    const progressFill = document.getElementById('upload-progress-fill');
    const progressBar = document.getElementById('upload-progress-bar');
    const progressDetail = document.getElementById('upload-progress-detail');
    const cancelButton = document.getElementById('upload-cancel');
    const submitButton = form.querySelector('[data-submit-button]');
    const coverInput = document.getElementById('cover-file');
    const videoInput = document.getElementById('video-file');
    const titleInput = document.getElementById('title');
    const categoryInput = document.getElementById('category');
    const descriptionInput = document.getElementById('description');
    const stepElements = {
      cover: form.querySelector('[data-upload-step="cover"]'),
      video: form.querySelector('[data-upload-step="video"]'),
      finish: form.querySelector('[data-upload-step="finish"]'),
    };
    let activeXHR = null;
    let session = null;
    let uploading = false;
    let finished = false;
    let cancelRequested = false;
    let aborted = false;
    let currentStep = 'cover';
    let currentPercent = 0;

    const abortedError = () => {
      const error = new Error('上传已取消');
      error.aborted = true;
      return error;
    };

    const setStep = (name, state, statusText) => {
      const element = stepElements[name];
      if (!element) return;
      element.classList.remove('is-active', 'is-done', 'is-error');
      if (state) element.classList.add(`is-${state}`);
      const label = element.querySelector('.upload-step-state');
      if (label) {
        label.textContent = statusText || (state === 'active' ? '上传中' : state === 'done' ? '完成' : state === 'error' ? '失败' : '等待');
      }
    };

    const updateProgress = (percent, title, detail) => {
      const value = Math.max(0, Math.min(100, Math.round(percent)));
      currentPercent = value;
      if (progressTitle && title) progressTitle.textContent = title;
      if (progressDetail && detail != null) progressDetail.textContent = detail;
      if (progressPercent) progressPercent.textContent = `${value}%`;
      if (progressFill) progressFill.style.width = `${value}%`;
      if (progressBar) progressBar.setAttribute('aria-valuenow', String(value));
    };

    const uploadBody = (url, body, onProgress) => new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      activeXHR = xhr;
      xhr.open('POST', url);
      xhr.withCredentials = true;
      xhr.setRequestHeader('Accept', 'application/json');
      xhr.setRequestHeader('X-CSRF-Token', csrf);
      xhr.upload.addEventListener('progress', (event) => {
        if (event.lengthComputable && event.total > 0) onProgress(event.loaded, event.total);
      });
      xhr.addEventListener('load', () => {
        if (activeXHR === xhr) activeXHR = null;
        let data = null;
        try { data = JSON.parse(xhr.responseText); } catch (_) { /* non-JSON proxy error */ }
        if (xhr.status >= 200 && xhr.status < 300) {
          resolve(data || {});
          return;
        }
        reject(new Error((data && data.error) || `上传失败（HTTP ${xhr.status}）`));
      });
      xhr.addEventListener('error', () => {
        if (activeXHR === xhr) activeXHR = null;
        reject(new Error('网络连接中断，上传失败'));
      });
      xhr.addEventListener('abort', () => {
        if (activeXHR === xhr) activeXHR = null;
        reject(abortedError());
      });
      xhr.send(body);
    });

    if (cancelButton) {
      cancelButton.addEventListener('click', () => {
        cancelRequested = true;
        if (activeXHR) activeXHR.abort();
      });
    }

    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (uploading) return;
      const cover = coverInput && coverInput.files && coverInput.files[0];
      const video = videoInput && videoInput.files && videoInput.files[0];
      const coverRequired = Boolean(coverInput && coverInput.required);
      const autoCover = !cover;
      if (!video || (!cover && coverRequired)) {
        toast(coverRequired ? '请选择封面图片和视频文件' : '请选择视频文件', 'error');
        return;
      }
      for (const input of [coverInput, videoInput]) {
        if (!input) continue;
        const max = Number(input.dataset.maxSize || 0);
        const file = input.files && input.files[0];
        if (file && max > 0 && file.size > max) {
          toast(`文件过大，请选择不超过 ${formatBytes(max)} 的文件`, 'error');
          return;
        }
      }

      uploading = true;
      finished = false;
      cancelRequested = false;
      aborted = false;
      session = null;
      currentStep = 'cover';
      form.dataset.uploading = 'true';
      if (submitButton) submitButton.disabled = true;
      if (progress) {
        progress.hidden = false;
        progress.dataset.state = 'active';
      }
      if (cancelButton) cancelButton.hidden = false;
      Object.keys(stepElements).forEach((name) => setStep(name, ''));
      if (autoCover) {
        setStep('cover', 'done', '自动生成');
        updateProgress(0, '正在上传视频', '未选择封面，视频上传后将自动截取');
      } else {
        setStep('cover', 'active');
        updateProgress(0, '正在上传封面', '准备封面数据…');
      }

      try {
        const coverBody = new FormData();
        coverBody.append('title', titleInput ? titleInput.value.trim() : '');
        coverBody.append('category', categoryInput ? categoryInput.value : '');
        coverBody.append('description', descriptionInput ? descriptionInput.value.trim() : '');
        if (cover) coverBody.append('cover', cover, cover.name);
        const initData = await uploadBody('/api/uploads', coverBody, (loaded, total) => {
          if (!cover) return;
          const percent = Math.round((loaded / total) * 15);
          updateProgress(percent, '正在上传封面', `${formatBytes(loaded)} / ${formatBytes(total)}`);
        });
        if (cancelRequested) throw abortedError();
        session = initData;
        setStep('cover', 'done', autoCover ? '自动生成' : '完成');
        setStep('video', 'active');
        currentStep = 'video';
        updateProgress(15, '正在上传视频', autoCover ? `视频编号 ${initData.fcv_id} · 上传后将自动截取封面` : `视频编号 ${initData.fcv_id} · 准备数据…`);

        const videoBody = new FormData();
        videoBody.append('video', video, video.name);
        const result = await uploadBody(`/api/uploads/${encodeURIComponent(initData.upload_id)}/video`, videoBody, (loaded, total) => {
          const ratio = loaded / total;
          const percent = 15 + Math.round(ratio * 85);
          if (ratio >= 1) {
            updateProgress(99, autoCover ? '正在生成封面' : '正在转存视频', autoCover
              ? 'FFmpeg 正在从视频中截取封面，随后服务器会分片转存到云端存储，请保持页面打开…'
              : `视频已送达服务器 · 正在分片转存到云端存储 · ${initData.fcv_id}`);
          } else {
            updateProgress(Math.min(99, percent), '正在上传视频', `${formatBytes(loaded)} / ${formatBytes(total)} · ${initData.fcv_id}`);
          }
        });
        if (cancelRequested) throw abortedError();
        finished = true;
        session = null;
        setStep('cover', 'done', autoCover ? '自动生成' : '完成');
        setStep('video', 'done');
        setStep('finish', 'done');
        currentStep = 'finish';
        if (progress) progress.dataset.state = 'done';
        updateProgress(100, '上传完成', `视频已发布 · ${result.fcv_id || initData.fcv_id}`);
        if (cancelButton) cancelButton.hidden = true;
        toast('视频已发布', 'success', 1800);
        const target = result.play_url || `/play/${encodeURIComponent(result.fcv_id || initData.fcv_id)}`;
        window.setTimeout(() => window.location.assign(target), 450);
      } catch (error) {
        if (error && error.aborted) {
          aborted = true;
          toast('上传已取消', 'info', 2200);
        } else {
          const raw = (error && error.message) || '上传失败，请稍后重试';
          const interrupted = currentStep === 'video' && /网络连接中断/.test(raw);
          const message = interrupted
            ? '视频已送达服务器，服务器仍在转存到云端存储，请稍后到个人主页查看结果'
            : raw;
          if (progress) progress.dataset.state = 'error';
          setStep(currentStep, 'error');
          updateProgress(currentPercent, '上传失败', message);
          toast(message, 'error');
        }
      } finally {
        activeXHR = null;
        if (!finished) {
          if (aborted && progress) progress.hidden = true;
          if (cancelButton) cancelButton.hidden = true;
          if (submitButton) submitButton.disabled = false;
          const stale = session;
          session = null;
          if (stale && stale.upload_id) {
            try { await api(`/api/uploads/${encodeURIComponent(stale.upload_id)}`, { method: 'DELETE' }); } catch (_) { /* best effort */ }
          }
        }
        uploading = false;
        delete form.dataset.uploading;
      }
    });
  }

  const uploadForm = document.getElementById('upload-form');
  if (uploadForm) initUploadForm(uploadForm);

  // Forms and uploads -------------------------------------------------------
  document.addEventListener('submit', (event) => {
    if (event.defaultPrevented) return;
    const form = event.target.closest('form[data-submit-lock]');
    if (!form) return;
    const oversized = Array.from(form.querySelectorAll('input[type="file"][data-max-size]')).find((input) => {
      const file = input.files && input.files[0];
      return file && Number(input.dataset.maxSize) > 0 && file.size > Number(input.dataset.maxSize);
    });
    if (oversized) {
      event.preventDefault();
      toast(`文件过大，请选择不超过 ${formatBytes(oversized.dataset.maxSize)} 的文件`, 'error');
      return;
    }
    setLoading(form, true);
    if (form.id === 'upload-form') {
      const button = form.querySelector('[data-submit-button]');
      if (button) window.setTimeout(() => { button.disabled = true; }, 0);
    }
  });

  document.querySelectorAll('form[data-auto-submit] input[data-auto-submit-input]').forEach((input) => {
    input.addEventListener('change', () => {
      const file = input.files && input.files[0];
      if (!file) return;
      if (Number(input.dataset.maxSize) > 0 && file.size > Number(input.dataset.maxSize)) {
        input.value = '';
        toast(`头像文件过大，请选择不超过 ${formatBytes(input.dataset.maxSize)} 的图片`, 'error');
        return;
      }
      const form = input.closest('form');
      if (form) {
        if (typeof form.requestSubmit === 'function') form.requestSubmit();
        else form.submit();
      }
    });
  });

  document.querySelectorAll('input[type="file"][data-file-name]').forEach((input) => {
    const nameEl = document.querySelector(input.dataset.fileName);
    const previewSelector = input.dataset.coverPreview;
    const previewEl = previewSelector ? document.querySelector(previewSelector) : null;
    const drop = input.closest('[data-drop]');
    let previewUrl = '';

    const reset = () => {
      if (nameEl) nameEl.textContent = '尚未选择文件';
      if (previewEl) {
        previewEl.classList.add('is-hidden');
        previewEl.removeAttribute('src');
      }
      if (drop) drop.classList.remove('has-preview');
      if (previewUrl) {
        URL.revokeObjectURL(previewUrl);
        previewUrl = '';
      }
    };

    const refresh = () => {
      const file = input.files && input.files[0];
      if (!file) {
        reset();
        if (nameEl) nameEl.textContent = input.id === 'cover-file' ? '尚未选择封面图片' : (input.id === 'video-file' ? '尚未选择视频文件' : '尚未选择文件');
        return;
      }
      const max = Number(input.dataset.maxSize || 0);
      if (max > 0 && file.size > max) {
        input.value = '';
        reset();
        toast(`文件过大，请选择不超过 ${formatBytes(max)} 的文件`, 'error');
        return;
      }
      if (nameEl) nameEl.textContent = `${file.name} · ${formatBytes(file.size)}`;
      if (previewEl) {
        if (previewUrl) URL.revokeObjectURL(previewUrl);
        previewUrl = URL.createObjectURL(file);
        previewEl.src = previewUrl;
        previewEl.classList.remove('is-hidden');
        if (drop) drop.classList.add('has-preview');
      }
    };

    input.addEventListener('change', refresh);
    if (drop) {
      ['dragenter', 'dragover'].forEach((type) => {
        drop.addEventListener(type, (event) => {
          event.preventDefault();
          drop.classList.add('is-dragover');
        });
      });
      ['dragleave', 'drop'].forEach((type) => {
        drop.addEventListener(type, (event) => {
          event.preventDefault();
          drop.classList.remove('is-dragover');
        });
      });
      drop.addEventListener('drop', (event) => {
        const files = event.dataTransfer && event.dataTransfer.files;
        if (!files || !files.length) return;
        try {
          input.files = files;
          input.dispatchEvent(new Event('change', { bubbles: true }));
        } catch (_) { /* browser doesn't allow assignment; user can click */ }
      });
    }
  });

  document.querySelectorAll('[data-count-target]').forEach((textarea) => {
    const target = document.querySelector(textarea.dataset.countTarget);
    if (!target) return;
    const update = () => { target.textContent = String(Array.from(textarea.value).length); };
    textarea.addEventListener('input', update);
    update();
  });

  // Player page -------------------------------------------------------------
  const playPage = document.getElementById('play-page');
  if (playPage) {
    const videoFile = playPage.dataset.video;
    const encodedVideo = encodeURIComponent(videoFile);
    let counted = false;
    window.addEventListener('foxcm:play', async () => {
      if (counted) return;
      counted = true;
      try {
        const data = await api(`/api/videos/${encodedVideo}/play`, { method: 'POST' });
        if (typeof data.play_count === 'number') {
          document.querySelectorAll('.js-play-count').forEach((el) => { el.textContent = formatNumber(data.play_count); });
        }
      } catch (_) {
        counted = false;
      }
    });
    window.addEventListener('foxcm:toast', (event) => {
      const detail = event.detail || {};
      if (detail.message) toast(detail.message, detail.type || 'info', 2800);
    });

    const likeButton = document.getElementById('like-button');
    if (likeButton) {
      likeButton.addEventListener('click', async () => {
        if (likeButton.disabled) return;
        likeButton.disabled = true;
        try {
          const data = await api(`/api/videos/${encodedVideo}/like`, { method: 'POST' });
          const liked = Boolean(data.liked);
          likeButton.dataset.liked = String(liked);
          likeButton.setAttribute('aria-pressed', String(liked));
          likeButton.classList.toggle('is-liked', liked);
          const label = likeButton.querySelector('.like-label');
          if (label) label.textContent = liked ? '已点赞' : '点赞';
          const count = document.getElementById('like-count');
          if (count && typeof data.like_count === 'number') count.textContent = formatNumber(data.like_count);
          toast(liked ? '已点赞' : '已取消点赞', 'success', 2000);
        } catch (error) {
          toast(error.message || '操作失败，请稍后再试', 'error');
        } finally {
          likeButton.disabled = false;
        }
      });
    }

    const favoriteButton = document.getElementById('favorite-button');
    if (favoriteButton) {
      favoriteButton.addEventListener('click', async () => {
        if (favoriteButton.disabled) return;
        favoriteButton.disabled = true;
        try {
          const data = await api(`/api/videos/${encodedVideo}/favorite`, { method: 'POST' });
          const favorited = Boolean(data.favorited);
          favoriteButton.dataset.favorited = String(favorited);
          favoriteButton.setAttribute('aria-pressed', String(favorited));
          favoriteButton.classList.toggle('is-favorited', favorited);
          const label = favoriteButton.querySelector('.favorite-label');
          if (label) label.textContent = favorited ? '已收藏' : '收藏';
          const count = document.getElementById('favorite-count');
          if (count && typeof data.favorite_count === 'number') count.textContent = formatNumber(data.favorite_count);
          toast(favorited ? '已添加到收藏' : '已取消收藏', 'success', 2000);
        } catch (error) {
          toast(error.message || '操作失败，请稍后再试', 'error');
        } finally {
          favoriteButton.disabled = false;
        }
      });
    }

    const tipButton = document.getElementById('tip-button');
    if (tipButton) {
      tipButton.addEventListener('click', async () => {
        if (tipButton.disabled || tipButton.dataset.busy === 'true') return;
        if (tipButton.dataset.isOwner === 'true') {
          toast('不能给自己的视频投币', 'info', 2200);
          return;
        }
        tipButton.dataset.busy = 'true';
        tipButton.disabled = true;
        try {
          const data = await api(`/api/videos/${encodedVideo}/tip`, { method: 'POST' });
          const tipped = Boolean(data.tipped);
          tipButton.dataset.tipped = String(tipped);
          tipButton.setAttribute('aria-pressed', String(tipped));
          tipButton.classList.toggle('is-tipped', tipped);
          const label = tipButton.querySelector('.tip-label');
          if (label) label.textContent = tipped ? '已投币' : '投币';
          const count = document.getElementById('tip-count');
          if (count && typeof data.coin_count === 'number') count.textContent = formatNumber(data.coin_count);
          if (typeof data.coins === 'number') syncCoinBalances(data.coins);
          toast(data.message || (tipped ? '投币成功' : '投币失败'), 'success', 2400);
        } catch (error) {
          toast(error.message || '投币失败，请稍后再试', 'error');
        } finally {
          tipButton.dataset.busy = 'false';
          tipButton.disabled = false;
        }
      });
    }

    const commentForm = document.getElementById('comment-form');
    if (commentForm) {
      let replyTarget = null;
      const replyBanner = document.createElement('div');
      replyBanner.className = 'comment-reply-banner';
      replyBanner.hidden = true;
      const replyBannerText = document.createElement('span');
      const replyBannerCancel = document.createElement('button');
      replyBannerCancel.type = 'button';
      replyBannerCancel.className = 'link-btn';
      replyBannerCancel.textContent = '取消回复';
      replyBanner.append(replyBannerText, replyBannerCancel);
      const replyTextarea = commentForm.querySelector('textarea[name="comment_text"]');
      if (replyTextarea && replyTextarea.parentNode) replyTextarea.parentNode.insertBefore(replyBanner, replyTextarea);
      replyBannerCancel.addEventListener('click', () => {
        replyTarget = null;
        replyBanner.hidden = true;
        if (replyTextarea) replyTextarea.placeholder = '说点什么吧，友善的评论更受欢迎…';
      });
      commentForm.addEventListener('foxcm:reply', (event) => {
        const detail = event.detail || {};
        replyTarget = { id: detail.id, username: detail.username || '' };
        replyBannerText.textContent = `回复 @${replyTarget.username}`;
        replyBanner.hidden = false;
        if (replyTextarea) {
          replyTextarea.placeholder = `回复 @${replyTarget.username}：`;
          replyTextarea.focus();
        }
      });
      commentForm.addEventListener('submit', async (event) => {
        event.preventDefault();
        const textarea = commentForm.querySelector('textarea[name="comment_text"]');
        const text = textarea ? textarea.value.trim() : '';
        if (!text) {
          toast('请先输入评论内容', 'error');
          if (textarea) textarea.focus();
          return;
        }
        setLoading(commentForm, true);
        try {
          const payload = { comment_text: text };
          if (replyTarget && replyTarget.id) payload.parent_id = Number(replyTarget.id);
          await api(`/api/videos/${encodedVideo}/comments`, {
            method: 'POST',
            body: JSON.stringify(payload),
          });
          toast('评论已发布', 'success', 1800);
          window.setTimeout(() => window.location.reload(), 300);
        } catch (error) {
          setLoading(commentForm, false);
          toast(error.message || '评论发布失败', 'error');
        }
      });
    }

    const commentsList = document.getElementById('comments-list');
    if (commentsList) {
      commentsList.addEventListener('click', async (event) => {
        const deleteButton = event.target.closest('.js-delete-comment');
        if (deleteButton) {
          if (!window.confirm('确定删除这条评论吗？此操作不可恢复。')) return;
          deleteButton.disabled = true;
          try {
            await api(`/api/videos/${encodedVideo}/comments/${deleteButton.dataset.id}`, { method: 'DELETE' });
            toast('评论已删除', 'success', 1800);
            window.setTimeout(() => window.location.reload(), 300);
          } catch (error) {
            deleteButton.disabled = false;
            toast(error.message || '删除失败', 'error');
          }
          return;
        }
        const like = event.target.closest('.js-like-comment');
        if (like) {
          if (like.dataset.busy === 'true') return;
          like.dataset.busy = 'true';
          try {
            const data = await api(`/api/videos/${encodedVideo}/comments/${like.dataset.id}/like`, { method: 'POST' });
            const liked = Boolean(data.liked);
            like.dataset.liked = String(liked);
            like.setAttribute('aria-pressed', String(liked));
            like.classList.toggle('is-liked', liked);
            const count = like.querySelector('.comment-like-count');
            if (count && typeof data.likes === 'number') count.textContent = formatNumber(data.likes);
          } catch (error) {
            toast(error.message || '操作失败', 'error');
          } finally {
            like.dataset.busy = 'false';
          }
          return;
        }
        const replyButton = event.target.closest('.js-reply-comment');
        if (replyButton && commentForm) {
          commentForm.dispatchEvent(new CustomEvent('foxcm:reply', {
            detail: { id: replyButton.dataset.id, username: replyButton.dataset.username || '' },
          }));
        }
      });
    }
  }

  // Favorites page -----------------------------------------------------------
  const favoritesPage = document.querySelector('.favorites-page');
  if (favoritesPage) {
    favoritesPage.addEventListener('click', async (event) => {
      const button = event.target instanceof Element ? event.target.closest('.js-unfavorite') : null;
      if (!button || button.disabled) return;
      button.disabled = true;
      try {
        const data = await api(`/api/videos/${encodeURIComponent(button.dataset.video)}/favorite`, { method: 'POST' });
        if (data.favorited) {
          button.disabled = false;
          return;
        }
        toast('已取消收藏', 'success', 1800);
        window.setTimeout(() => window.location.reload(), 250);
      } catch (error) {
        button.disabled = false;
        toast(error.message || '操作失败，请稍后再试', 'error');
      }
    });
  }

  // Profile wallet ----------------------------------------------------------
  const checkinButton = document.getElementById('checkin-button');
  if (checkinButton) {
    checkinButton.addEventListener('click', async () => {
      if (checkinButton.disabled || checkinButton.dataset.busy === 'true') return;
      checkinButton.dataset.busy = 'true';
      checkinButton.disabled = true;
      try {
        const data = await api('/api/coins/checkin', { method: 'POST' });
        syncCoinBalances(data.coins);
        const streak = document.querySelector('[data-wallet-streak]');
        if (streak && typeof data.checkin_streak === 'number') streak.textContent = String(data.checkin_streak);
        const label = checkinButton.querySelector('.checkin-button-label');
        if (label) label.textContent = '今日已签到';
        checkinButton.classList.add('is-done');
        toast(data.message || '签到成功', 'success', 3200);
      } catch (error) {
        if (error.status === 409) {
          const label = checkinButton.querySelector('.checkin-button-label');
          if (label) label.textContent = '今日已签到';
          checkinButton.classList.add('is-done');
          checkinButton.disabled = true;
        } else {
          checkinButton.disabled = false;
        }
        toast(error.message || '签到失败，请稍后再试', 'error');
      } finally {
        checkinButton.dataset.busy = 'false';
      }
    });
  }

  // Shared AJAX helpers. All interactive features reuse this single client so
  // CSRF headers, credentials and JSON error handling stay consistent.
  function requestBody(body) {
    if (body instanceof FormData || typeof body === 'string') return body;
    return JSON.stringify(body == null ? {} : body);
  }
  const FoxCM = {
    request: api,
    get: (url, options = {}) => api(url, { ...options, method: 'GET' }),
    post: (url, body, options = {}) => api(url, { ...options, method: 'POST', body: requestBody(body) }),
    put: (url, body, options = {}) => api(url, { ...options, method: 'PUT', body: requestBody(body) }),
    delete: (url, options = {}) => api(url, { ...options, method: 'DELETE' }),
    submitForm: submitAjaxForm,
    toast,
    formDataToObject(form) {
      return Object.fromEntries(new FormData(form).entries());
    },
  };
  window.FoxCM = FoxCM;
  // Kept for third-party/older widgets such as the danmaku controller.
  window.FoxCMUI = FoxCM;

  // Admin console -----------------------------------------------------------
  const adminRoot = document.getElementById('admin-app');
  if (adminRoot) initAdmin(adminRoot);

  function initAdmin(root) {
    const tabs = ['overview', 'users', 'videos', 'comments', 'coins', 'settings'];
    const state = {
      tab: 'overview',
      users: { page: 1, totalPages: 1, q: '' },
      videos: { page: 1, totalPages: 1, q: '' },
      comments: { page: 1, totalPages: 1, q: '' },
      coins: { page: 1, totalPages: 1, q: '', kind: '' },
      userMap: new Map(),
      videoMap: new Map(),
      editFilename: null,
    };

    const dialog = document.getElementById('video-edit-dialog');
    const editForm = document.getElementById('video-edit-form');
    const settingsForm = document.getElementById('settings-form');
    const coinSettingsForm = document.getElementById('coin-settings-form');
    const davTestResult = document.getElementById('dav-test-result');
    const crTestResult = document.getElementById('cr-test-result');

    function adminError(error) {
      toast(error.message || '操作失败', 'error');
      if (error.status === 401) {
        window.setTimeout(() => { window.location.href = '/login?next=/admin'; }, 900);
      } else if (error.status === 403) {
        window.setTimeout(() => { window.location.href = '/'; }, 1200);
      }
    }

    function loadingRow(cols) {
      return `<tr><td colspan="${cols}"><div class="loading-line"></div><div class="loading-line"></div></td></tr>`;
    }

    function emptyRow(cols, message) {
      return `<tr><td colspan="${cols}"><div class="table-empty">${escapeHtml(message)}</div></td></tr>`;
    }

    function errorRow(cols, message) {
      return `<tr><td colspan="${cols}"><div class="table-empty table-empty-error">${escapeHtml(message)}</div></td></tr>`;
    }

    function updatePager(tab, data) {
      const config = state[tab];
      config.page = Math.max(1, Number(data.page) || 1);
      config.totalPages = Math.max(1, Number(data.total_pages) || 1);
      const info = document.getElementById(`${tab}-page-info`);
      if (info) info.textContent = `第 ${config.page} / ${config.totalPages} 页`;
      const pager = root.querySelector(`[data-pager="${tab}"]`);
      if (pager) {
        pager.querySelectorAll('[data-admin-page]').forEach((button) => {
          const dir = Number(button.dataset.dir);
          const disabled = dir < 0 ? config.page <= 1 : config.page >= config.totalPages;
          button.disabled = disabled;
          button.classList.toggle('is-disabled', disabled);
        });
      }
    }

    async function loadOverview() {
      try {
        const [overview, recent] = await Promise.all([
          api('/api/admin/overview'),
          api('/api/admin/videos?page=1&page_size=5'),
        ]);
        const stats = overview.stats || {};
        root.querySelectorAll('[data-stat]').forEach((el) => {
          const key = el.dataset.stat;
          if (key === 'total_storage') el.textContent = formatBytes(stats[key]);
          else el.textContent = formatNumber(stats[key]);
        });
        const storageMode = document.getElementById('overview-storage-mode');
        if (storageMode) {
          const storage = overview.cloudreve && overview.cloudreve.enabled
            ? 'Cdifit 统一存储'
            : (overview.webdav && overview.webdav.enabled ? 'WebDAV 统一存储' : '本地磁盘');
          storageMode.textContent = storage;
        }
        const davUrl = document.getElementById('overview-dav-url');
        if (davUrl) {
          const cloudreve = overview.cloudreve && overview.cloudreve.enabled ? overview.cloudreve.base_url : '';
          davUrl.textContent = cloudreve || (overview.webdav && overview.webdav.url ? overview.webdav.url : '未配置');
        }
        const davRoot = document.getElementById('overview-dav-root');
        if (davRoot) {
          const cloudreveRoot = overview.cloudreve && overview.cloudreve.enabled ? overview.cloudreve.root : '';
          davRoot.textContent = cloudreveRoot || (overview.webdav && overview.webdav.root ? overview.webdav.root : 'FoxCM');
        }

        const recentList = document.getElementById('overview-recent');
        if (recentList) {
          const items = recent.items || [];
          if (!items.length) {
            recentList.innerHTML = '<div class="table-empty">还没有上传任何视频</div>';
          } else {
            recentList.innerHTML = items.map((video) => `
              <a class="recent-item" href="/play/${encodeURIComponent(video.fcv_id || video.video_filename)}">
                <img class="recent-thumb" src="/media/covers/${encodeURIComponent(video.cover_filename)}" alt="" loading="lazy">
                <span class="recent-info">
                  <strong>${escapeHtml(video.title)}</strong>
                  <span>${escapeHtml(video.uploader)} · ${escapeHtml(video.category || '其他')} · ${formatBytes(video.video_size || 0)}</span>
                </span>
                <span class="recent-plays">▶ ${formatNumber(video.play_count)}</span>
              </a>`).join('');
          }
        }
        if (state.tab === 'settings' && settingsForm && !settingsForm.classList.contains('is-submitting')) {
          const active = document.activeElement;
          const editing = active && settingsForm.contains(active);
          if (!editing) populateSettings(overview);
        }
      } catch (error) {
        adminError(error);
      }
    }

    async function loadUsers() {
      const config = state.users;
      const body = document.getElementById('users-body');
      if (body) body.innerHTML = loadingRow(7);
      try {
        const data = await api(`/api/admin/users?q=${encodeURIComponent(config.q)}&page=${config.page}&page_size=10`);
        const items = data.items || [];
        state.userMap = new Map(items.map((user) => [String(user.id), user]));
        if (body) {
          body.innerHTML = items.length ? items.map((user) => `
            <tr>
              <td>
                <div class="table-user">
                  ${avatarMarkup(user.avatar_url, user.username, 'sm')}
                  <div><strong>${escapeHtml(user.username)}</strong><span>${escapeHtml(user.email || '未绑定邮箱')}</span></div>
                </div>
              </td>
              <td data-label="角色">${user.is_admin ? '<span class="badge badge-admin">管理员</span>' : '<span class="badge badge-neutral">普通用户</span>'}</td>
              <td data-label="狐币"><span class="coin-balance-pill">${formatNumber(user.coins)} <small>枚</small></span></td>
              <td data-label="视频">${formatNumber(user.video_count)}</td>
              <td data-label="最近登录">${escapeHtml(user.last_login || '—')}</td>
              <td data-label="注册时间">${escapeHtml(user.created_at || '—')}</td>
              <td class="align-right">
                <div class="row-actions">
                  <button type="button" class="btn btn-ghost btn-xs" data-action="adjust-coins" data-id="${escapeHtml(user.id)}">调整狐币</button>
                  <button type="button" class="btn btn-ghost btn-xs" data-action="toggle-role" data-id="${escapeHtml(user.id)}" data-admin="${user.is_admin ? 'true' : 'false'}">${user.is_admin ? '设为普通用户' : '设为管理员'}</button>
                  <button type="button" class="btn btn-danger-ghost btn-xs" data-action="delete-user" data-id="${escapeHtml(user.id)}">删除</button>
                </div>
              </td>
            </tr>`).join('') : emptyRow(7, '没有找到匹配的用户');
        }
        const total = document.getElementById('users-total');
        if (total) total.textContent = `共 ${formatNumber(data.total)} 位用户`;
        updatePager('users', data);
      } catch (error) {
        if (body) body.innerHTML = errorRow(7, error.message || '加载失败');
        adminError(error);
      }
    }

    async function loadVideos() {
      const config = state.videos;
      const body = document.getElementById('videos-body');
      if (body) body.innerHTML = loadingRow(6);
      try {
        const data = await api(`/api/admin/videos?q=${encodeURIComponent(config.q)}&page=${config.page}&page_size=10`);
        const items = data.items || [];
        state.videoMap = new Map(items.map((video) => [video.video_filename, video]));
        if (body) {
          body.innerHTML = items.length ? items.map((video) => `
            <tr>
              <td>
                <div class="table-video">
                  <img class="table-thumb" src="/media/covers/${encodeURIComponent(video.cover_filename)}" alt="" loading="lazy">
                  <div><strong>${escapeHtml(video.title)}</strong><span>${escapeHtml(video.uploader)} · ${escapeHtml(video.fcv_id || video.video_filename)}</span></div>
                </div>
              </td>
              <td data-label="分类"><span class="badge badge-soft">${escapeHtml(video.category || '其他')}</span></td>
              <td data-label="数据">
                <div class="table-metrics">
                  <span title="播放">▶ ${formatNumber(video.play_count)}</span>
                  <span title="喜欢">♥ ${formatNumber(video.like_count)}</span>
                  <span title="评论">💬 ${formatNumber(video.comment_total)}</span>
                </div>
              </td>
              <td data-label="存储">
                <div class="storage-cell">
                  <span class="badge ${video.video_storage_type === 'cloudreve' ? 'badge-cloud' : (video.video_storage_type === 'webdav' ? 'badge-cloud' : 'badge-neutral')}">${video.video_storage_type === 'cloudreve' ? 'Cdifit' : (video.video_storage_type === 'webdav' ? 'WebDAV' : '本地')}</span>
                  <span>${formatBytes(video.video_size || 0)}</span>
                </div>
              </td>
              <td data-label="上传时间">${escapeHtml(video.created_at || video.upload_time || '—')}</td>
              <td class="align-right">
                <div class="row-actions">
                  <a class="btn btn-ghost btn-xs" href="/play/${encodeURIComponent(video.fcv_id || video.video_filename)}" target="_blank" rel="noopener">播放</a>
                  <button type="button" class="btn btn-ghost btn-xs" data-action="edit-video" data-filename="${escapeHtml(video.video_filename)}">编辑</button>
                  <button type="button" class="btn btn-danger-ghost btn-xs" data-action="delete-video" data-filename="${escapeHtml(video.video_filename)}">删除</button>
                </div>
              </td>
            </tr>`).join('') : emptyRow(6, '没有找到匹配的视频');
        }
        const total = document.getElementById('videos-total');
        if (total) total.textContent = `共 ${formatNumber(data.total)} 个视频`;
        updatePager('videos', data);
      } catch (error) {
        if (body) body.innerHTML = errorRow(6, error.message || '加载失败');
        adminError(error);
      }
    }

    async function loadComments() {
      const config = state.comments;
      const body = document.getElementById('comments-body');
      if (body) body.innerHTML = loadingRow(6);
      try {
        const data = await api(`/api/admin/comments?q=${encodeURIComponent(config.q)}&page=${config.page}&page_size=10`);
        const items = data.items || [];
        if (body) {
          body.innerHTML = items.length ? items.map((row) => {
            const comment = row.comment || {};
            return `
              <tr>
                <td><p class="table-comment">${escapeHtml(comment.comment_text)}</p></td>
                <td data-label="用户">${escapeHtml(comment.username)}</td>
                <td data-label="所属视频"><a class="table-link" href="/play/${encodeURIComponent(row.video_id)}" target="_blank" rel="noopener">${escapeHtml(row.video_title)}</a></td>
                <td data-label="喜欢">♥ ${formatNumber(comment.likes)}</td>
                <td data-label="时间">${escapeHtml(comment.comment_time || '—')}</td>
                <td class="align-right">
                  <div class="row-actions">
                    <button type="button" class="btn btn-danger-ghost btn-xs" data-action="delete-comment" data-id="${escapeHtml(comment.id)}" data-video-id="${escapeHtml(row.video_id)}">删除</button>
                  </div>
                </td>
              </tr>`;
          }).join('') : emptyRow(6, '没有找到匹配的评论');
        }
        const total = document.getElementById('comments-total');
        if (total) total.textContent = `共 ${formatNumber(data.total)} 条评论`;
        updatePager('comments', data);
      } catch (error) {
        if (body) body.innerHTML = errorRow(6, error.message || '加载失败');
        adminError(error);
      }
    }

    const coinKindNames = {
      checkin: '每日签到',
      tip_spend: '视频投币',
      tip_income: '收到投币',
      admin_adjust: '管理员调整',
    };

    async function loadCoins() {
      const config = state.coins;
      const body = document.getElementById('coins-body');
      if (body) body.innerHTML = loadingRow(6);
      try {
        const params = new URLSearchParams({
          page: String(config.page),
          page_size: '10',
        });
        if (config.q) params.set('q', config.q);
        if (config.kind) params.set('kind', config.kind);
        const data = await api(`/api/admin/coins/transactions?${params.toString()}`);
        const items = data.items || [];
        if (body) {
          body.innerHTML = items.length ? items.map((tx) => {
            const amount = Number(tx.amount || 0);
            const positive = amount > 0;
            const name = tx.username || '已删除用户';
            return `
              <tr>
                <td>
                  <div class="table-user">
                    <span class="avatar avatar-sm avatar-fallback" aria-hidden="true">${escapeHtml(initial(name))}</span>
                    <div><strong>${escapeHtml(name)}</strong><span>${escapeHtml(tx.user_id || '')}</span></div>
                  </div>
                </td>
                <td data-label="类型"><span class="badge badge-coin">${escapeHtml(coinKindNames[tx.kind] || '狐币变动')}</span></td>
                <td data-label="变动"><strong class="coin-delta ${positive ? 'is-positive' : 'is-negative'}">${positive ? '+' : ''}${formatNumber(amount)}</strong></td>
                <td data-label="余额">${formatNumber(tx.balance)} 枚</td>
                <td data-label="备注"><div class="table-note">${escapeHtml(tx.note || '—')}${tx.related_id ? `<small>${escapeHtml(tx.related_id)}</small>` : ''}</div></td>
                <td data-label="时间">${escapeHtml(tx.created_at || '—')}</td>
              </tr>`;
          }).join('') : emptyRow(6, '还没有狐币流水');
        }
        const total = document.getElementById('coins-total');
        if (total) total.textContent = `共 ${formatNumber(data.total)} 条流水`;
        updatePager('coins', data);
      } catch (error) {
        if (body) body.innerHTML = errorRow(6, error.message || '加载失败');
        adminError(error);
      }
    }

    function populateCoinSettings(overview) {
      if (!coinSettingsForm) return;
      const config = overview.coins || {};
      const setValue = (name, value) => {
        const field = coinSettingsForm.querySelector(`[name="${name}"]`);
        if (field) field.value = String(value);
      };
      setValue('checkin_min', config.checkin_min ?? 1);
      setValue('checkin_max', config.checkin_max ?? 5);
      setValue('tip_cost', config.tip_cost ?? 1);
    }

    async function loadCoinSettings() {
      try {
        const overview = await api('/api/admin/overview');
        populateCoinSettings(overview);
      } catch (error) {
        adminError(error);
      }
    }

    function populateSettings(overview) {
      if (!settingsForm) return;
      const title = settingsForm.querySelector('[name="title"]');
      const enabled = settingsForm.querySelector('[name="enabled"]');
      const url = settingsForm.querySelector('[name="url"]');
      const username = settingsForm.querySelector('[name="username"]');
      const password = settingsForm.querySelector('[name="password"]');
      const rootDir = settingsForm.querySelector('[name="root"]');
      const publicUrl = settingsForm.querySelector('[name="public_url"]');
      const webdav = overview.webdav || {};
      if (title) title.value = overview.title || '';
      if (enabled) enabled.checked = Boolean(webdav.enabled);
      if (url) url.value = webdav.url || '';
      if (username) username.value = webdav.username || '';
      if (password) {
        password.value = '';
        password.placeholder = webdav.has_password ? '已保存，留空保持不变' : '未设置密码';
      }
      if (rootDir) rootDir.value = webdav.root || 'FoxCM';
      if (publicUrl) publicUrl.value = webdav.public_url || '';

      const cr = overview.cloudreve || {};
      const crEnabled = settingsForm.querySelector('[name="cr_enabled"]');
      const crBaseURL = settingsForm.querySelector('[name="cr_base_url"]');
      const crEmail = settingsForm.querySelector('[name="cr_email"]');
      const crPassword = settingsForm.querySelector('[name="cr_password"]');
      const crRoot = settingsForm.querySelector('[name="cr_root"]');
      const crChunk = settingsForm.querySelector('[name="cr_chunk_size_mb"]');
      if (crEnabled) crEnabled.checked = Boolean(cr.enabled);
      if (crBaseURL) crBaseURL.value = cr.base_url || '';
      if (crEmail) crEmail.value = cr.email || '';
      if (crPassword) {
        crPassword.value = '';
        crPassword.placeholder = cr.has_password ? '已保存，留空保持不变' : '未设置密码';
      }
      if (crRoot) crRoot.value = cr.root || 'FoxCM';
      if (crChunk) crChunk.value = String(cr.chunk_size_mb || 0);

      if (davTestResult) {
        davTestResult.className = 'dav-result';
        davTestResult.textContent = '';
      }
      if (crTestResult) {
        crTestResult.className = 'dav-result';
        crTestResult.textContent = '';
      }
    }

    async function loadSettings() {
      try {
        const overview = await api('/api/admin/overview');
        populateSettings(overview);
      } catch (error) {
        adminError(error);
      }
    }

    function switchTab(tab) {
      if (!tabs.includes(tab)) return;
      state.tab = tab;
      root.querySelectorAll('[data-admin-tab]').forEach((button) => {
        const active = button.dataset.adminTab === tab;
        button.classList.toggle('is-active', active);
        if (active) button.setAttribute('aria-current', 'page');
        else button.removeAttribute('aria-current');
      });
      root.querySelectorAll('.admin-panel').forEach((panel) => {
        panel.classList.toggle('is-active', panel.dataset.panel === tab);
      });
      try { window.history.replaceState(null, '', `#${tab}`); } catch (_) { /* ignore */ }
      loadTab(tab);
    }

    function loadTab(tab) {
      if (tab === 'overview') loadOverview();
      else if (tab === 'users') loadUsers();
      else if (tab === 'videos') loadVideos();
      else if (tab === 'comments') loadComments();
      else if (tab === 'coins') {
        loadCoins();
        loadCoinSettings();
      }
      else if (tab === 'settings') loadSettings();
    }

    root.addEventListener('click', async (event) => {
      const tabButton = event.target.closest('[data-admin-tab]');
      if (tabButton) {
        switchTab(tabButton.dataset.adminTab);
        return;
      }
      const gotoButton = event.target.closest('[data-goto-tab]');
      if (gotoButton) {
        switchTab(gotoButton.dataset.gotoTab);
        return;
      }
      const refreshButton = event.target.closest('[data-refresh]');
      if (refreshButton) {
        loadOverview();
        return;
      }
      const pageButton = event.target.closest('[data-admin-page]');
      if (pageButton) {
        const tab = pageButton.dataset.adminPage;
        const config = state[tab];
        if (!config) return;
        const next = config.page + Number(pageButton.dataset.dir);
        if (next < 1 || next > config.totalPages) return;
        config.page = next;
        loadTab(tab);
        return;
      }

      const actionButton = event.target.closest('[data-action]');
      if (!actionButton) return;
      const action = actionButton.dataset.action;

      if (action === 'toggle-role') {
        const user = state.userMap.get(String(actionButton.dataset.id));
        if (!user) return;
        const targetAdmin = !user.is_admin;
        const prompt = targetAdmin
          ? `确定将 “${user.username}” 设为管理员吗？管理员可以访问后台并管理所有内容。`
          : `确定移除 “${user.username}” 的管理员权限吗？`;
        if (!window.confirm(prompt)) return;
        actionButton.disabled = true;
        try {
          await api(`/api/admin/users/${encodeURIComponent(user.id)}/role`, {
            method: 'POST',
            body: JSON.stringify({ is_admin: targetAdmin }),
          });
          toast('用户角色已更新', 'success');
          loadUsers();
        } catch (error) {
          adminError(error);
        } finally {
          actionButton.disabled = false;
        }
        return;
      }

      if (action === 'delete-user') {
        const user = state.userMap.get(String(actionButton.dataset.id));
        if (!user) return;
        const firstPrompt = `确定删除用户 “${user.username}” 吗？其评论与喜欢记录也会被清理，此操作不可恢复。`;
        if (!window.confirm(firstPrompt)) return;
        actionButton.disabled = true;
        let deleteContent = false;
        try {
          let result;
          try {
            result = await api(`/api/admin/users/${encodeURIComponent(user.id)}`, { method: 'DELETE' });
          } catch (error) {
            if (error.status === 409) {
              const secondPrompt = `该用户仍有 ${formatNumber(user.video_count)} 个视频。是否同时删除其全部视频、封面、评论和喜欢记录？此操作不可恢复。`;
              if (!window.confirm(secondPrompt)) return;
              deleteContent = true;
              result = await api(`/api/admin/users/${encodeURIComponent(user.id)}?delete_content=1`, { method: 'DELETE' });
            } else {
              throw error;
            }
          }
          toast(deleteContent ? `用户及其 ${formatNumber(result.deleted_videos)} 个视频已删除` : '用户已删除', 'success');
          if (result.warnings && result.warnings.length) toast(`媒体清理提示：${result.warnings[0]}`, 'warning', 6000);
          if (state.users.page > 1) state.users.page -= 1;
          loadUsers();
          loadOverview();
        } catch (error) {
          adminError(error);
        } finally {
          actionButton.disabled = false;
        }
        return;
      }

      if (action === 'adjust-coins') {
        const user = state.userMap.get(String(actionButton.dataset.id));
        if (!user) return;
        const rawAmount = window.prompt(`为用户 “${user.username}” 调整狐币\n当前余额：${formatNumber(user.coins)} 枚\n请输入调整数量（正数增加，负数扣减）：`, '');
        if (rawAmount === null) return;
        const amount = Number(String(rawAmount).trim());
        if (!Number.isInteger(amount) || amount === 0) {
          toast('请输入非零整数', 'error');
          return;
        }
        if (Math.abs(amount) > 1000000) {
          toast('单次调整不能超过 1,000,000 枚', 'error');
          return;
        }
        const note = window.prompt('填写调整备注（选填，最多 120 个字符）：', '管理员调整');
        if (note === null) return;
        actionButton.disabled = true;
        try {
          const data = await api(`/api/admin/users/${encodeURIComponent(user.id)}/coins`, {
            method: 'POST',
            body: JSON.stringify({ amount, note }),
          });
          toast(`狐币已调整，当前余额 ${formatNumber(data.coins)} 枚`, 'success');
          loadUsers();
          if (state.tab === 'coins') loadCoins();
          loadOverview();
        } catch (error) {
          adminError(error);
        } finally {
          actionButton.disabled = false;
        }
        return;
      }

      if (action === 'edit-video') {
        const video = state.videoMap.get(actionButton.dataset.filename);
        if (!video || !dialog || !editForm) return;
        state.editFilename = video.video_filename;
        const title = editForm.querySelector('[name="title"]');
        const category = editForm.querySelector('[name="category"]');
        const description = editForm.querySelector('[name="description"]');
        if (title) title.value = video.title || '';
        if (category) {
          const value = video.category || '其他';
          if (!Array.from(category.options).some((option) => option.value === value)) {
            const option = document.createElement('option');
            option.value = value;
            option.textContent = value;
            category.appendChild(option);
          }
          category.value = value;
        }
        if (description) description.value = video.description || '';
        dialog.showModal();
        if (title) title.focus();
        return;
      }

      if (action === 'delete-video') {
        const video = state.videoMap.get(actionButton.dataset.filename);
        if (!video) return;
        if (!window.confirm(`确定删除视频 “${video.title}” 吗？视频文件、封面与评论都会被清理，此操作不可恢复。`)) return;
        actionButton.disabled = true;
        try {
          const result = await api(`/api/admin/videos/${encodeURIComponent(video.video_filename)}`, { method: 'DELETE' });
          toast('视频已删除', 'success');
          if (result.warnings && result.warnings.length) toast(`媒体清理提示：${result.warnings[0]}`, 'warning', 6000);
          loadVideos();
          loadOverview();
        } catch (error) {
          adminError(error);
        } finally {
          actionButton.disabled = false;
        }
        return;
      }

      if (action === 'delete-comment') {
        if (!window.confirm('确定删除这条评论吗？此操作不可恢复。')) return;
        actionButton.disabled = true;
        try {
          await api(`/api/admin/videos/${encodeURIComponent(actionButton.dataset.videoId)}/comments/${encodeURIComponent(actionButton.dataset.id)}`, { method: 'DELETE' });
          toast('评论已删除', 'success');
          loadComments();
          loadOverview();
        } catch (error) {
          adminError(error);
        } finally {
          actionButton.disabled = false;
        }
      }
    });

    root.addEventListener('submit', (event) => {
      const form = event.target.closest('form[data-admin-search]');
      if (!form) return;
      event.preventDefault();
      const tab = form.dataset.adminSearch;
      const config = state[tab];
      if (!config) return;
      const input = form.querySelector('[name="q"]');
      config.q = input ? input.value.trim() : '';
      const kind = form.querySelector('[name="kind"]');
      if (kind && tab === 'coins') config.kind = kind.value;
      config.page = 1;
      loadTab(tab);
    });

    root.addEventListener('change', (event) => {
      const kind = event.target.closest('#coins-kind-filter');
      if (!kind) return;
      state.coins.kind = kind.value;
      state.coins.page = 1;
      loadCoins();
    });

    if (dialog && editForm) {
      editForm.addEventListener('submit', async (event) => {
        event.preventDefault();
        if (!state.editFilename) return;
        const title = editForm.querySelector('[name="title"]');
        const category = editForm.querySelector('[name="category"]');
        const description = editForm.querySelector('[name="description"]');
        const button = editForm.querySelector('[data-submit-button]');
        setLoading(editForm, true);
        if (button) button.disabled = true;
        try {
          await api(`/api/admin/videos/${encodeURIComponent(state.editFilename)}`, {
            method: 'PUT',
            body: JSON.stringify({
              title: title ? title.value.trim() : '',
              description: description ? description.value.trim() : '',
              category: category ? category.value : '',
            }),
          });
          dialog.close();
          toast('视频信息已更新', 'success');
          loadVideos();
        } catch (error) {
          adminError(error);
        } finally {
          setLoading(editForm, false);
          if (button) button.disabled = false;
        }
      });
      dialog.querySelectorAll('[data-close-dialog]').forEach((button) => {
        button.addEventListener('click', () => dialog.close());
      });
      dialog.addEventListener('click', (event) => {
        if (event.target === dialog) dialog.close();
      });
    }

    if (settingsForm) {
      settingsForm.addEventListener('submit', async (event) => {
        event.preventDefault();
        const valueOf = (name) => ((settingsForm.querySelector(`[name="${name}"]`) || {}).value || '').trim();
        const payload = {
          title: valueOf('title'),
          webdav: {
            enabled: Boolean((settingsForm.querySelector('[name="enabled"]') || {}).checked),
            url: valueOf('url'),
            username: valueOf('username'),
            password: (settingsForm.querySelector('[name="password"]') || {}).value || '',
            root: valueOf('root'),
            public_url: valueOf('public_url'),
          },
          cloudreve: {
            enabled: Boolean((settingsForm.querySelector('[name="cr_enabled"]') || {}).checked),
            base_url: valueOf('cr_base_url'),
            email: valueOf('cr_email'),
            password: (settingsForm.querySelector('[name="cr_password"]') || {}).value || '',
            root: valueOf('cr_root'),
            chunk_size_mb: Number(valueOf('cr_chunk_size_mb') || '0') || 0,
          },
        };
        const title = payload.title;
        if (!title) {
          toast('请填写站点名称', 'error');
          return;
        }
        if (payload.cloudreve.enabled && !payload.cloudreve.base_url) {
          toast('启用 Cdifit 存储前请先填写 Cdifit 地址', 'error');
          const input = settingsForm.querySelector('[name="cr_base_url"]');
          if (input) input.focus();
          return;
        }
        if (payload.cloudreve.enabled && !payload.cloudreve.email) {
          toast('启用 Cdifit 存储前请先填写登录邮箱', 'error');
          const input = settingsForm.querySelector('[name="cr_email"]');
          if (input) input.focus();
          return;
        }
        if (payload.webdav.enabled && !payload.webdav.url) {
          toast('启用 WebDAV 前请先填写 WebDAV 地址', 'error');
          const input = settingsForm.querySelector('[name="url"]');
          if (input) input.focus();
          return;
        }
        const button = settingsForm.querySelector('[data-submit-button]');
        setLoading(settingsForm, true);
        if (button) button.disabled = true;
        try {
          await api('/api/admin/settings', { method: 'PUT', body: JSON.stringify(payload) });
          toast('系统设置已保存', 'success');
          const overview = await api('/api/admin/overview');
          populateSettings(overview);
          loadOverview();
        } catch (error) {
          adminError(error);
        } finally {
          setLoading(settingsForm, false);
          if (button) button.disabled = false;
        }
      });

      const testButton = document.getElementById('dav-test-btn');
      if (testButton) {
        testButton.addEventListener('click', async () => {
          if (!settingsForm || !davTestResult) return;
          const url = ((settingsForm.querySelector('[name="url"]') || {}).value || '').trim();
          if (!url) {
            toast('请先填写 WebDAV 地址', 'error');
            const input = settingsForm.querySelector('[name="url"]');
            if (input) input.focus();
            return;
          }
          const payload = {
            enabled: Boolean((settingsForm.querySelector('[name="enabled"]') || {}).checked),
            url,
            username: ((settingsForm.querySelector('[name="username"]') || {}).value || '').trim(),
            password: (settingsForm.querySelector('[name="password"]') || {}).value || '',
            root: ((settingsForm.querySelector('[name="root"]') || {}).value || '').trim(),
          };
          testButton.disabled = true;
          const original = testButton.textContent;
          testButton.textContent = '测试中…';
          davTestResult.className = 'dav-result';
          davTestResult.textContent = '正在连接 WebDAV 并检查 videos / covers 目录…';
          try {
            const data = await api('/api/admin/webdav/test', { method: 'POST', body: JSON.stringify(payload) });
            davTestResult.className = 'dav-result is-success';
            davTestResult.textContent = `✓ ${data.message || '连接成功'}`;
            toast('WebDAV 连接测试通过', 'success');
          } catch (error) {
            davTestResult.className = 'dav-result is-error';
            davTestResult.textContent = `✕ ${error.message || '连接测试失败'}`;
          } finally {
            testButton.disabled = false;
            testButton.textContent = original;
          }
        });
      }

      const crTestButton = document.getElementById('cr-test-btn');
      if (crTestButton) {
        crTestButton.addEventListener('click', async () => {
          if (!settingsForm || !crTestResult) return;
          const valueOf = (name) => ((settingsForm.querySelector(`[name="${name}"]`) || {}).value || '').trim();
          if (!valueOf('cr_base_url')) {
            toast('请先填写 Cdifit 地址', 'error');
            const input = settingsForm.querySelector('[name="cr_base_url"]');
            if (input) input.focus();
            return;
          }
          const payload = {
            enabled: Boolean((settingsForm.querySelector('[name="cr_enabled"]') || {}).checked),
            base_url: valueOf('cr_base_url'),
            email: valueOf('cr_email'),
            password: (settingsForm.querySelector('[name="cr_password"]') || {}).value || '',
            root: valueOf('cr_root'),
            chunk_size_mb: Number(valueOf('cr_chunk_size_mb') || '0') || 0,
          };
          crTestButton.disabled = true;
          const original = crTestButton.textContent;
          crTestButton.textContent = '测试中…';
          crTestResult.className = 'dav-result';
          crTestResult.textContent = '正在登录 Cdifit 并检查 videos / covers 目录…';
          try {
            const data = await api('/api/admin/cloudreve/test', { method: 'POST', body: JSON.stringify(payload) });
            crTestResult.className = 'dav-result is-success';
            crTestResult.textContent = `✓ ${data.message || '连接成功'}`;
            toast('Cdifit 连接测试通过', 'success');
          } catch (error) {
            crTestResult.className = 'dav-result is-error';
            crTestResult.textContent = `✕ ${error.message || '连接测试失败'}`;
          } finally {
            crTestButton.disabled = false;
            crTestButton.textContent = original;
          }
        });
      }
    }

    if (coinSettingsForm) {
      coinSettingsForm.addEventListener('submit', async (event) => {
        event.preventDefault();
        const readNumber = (name) => Number(((coinSettingsForm.querySelector(`[name="${name}"]`) || {}).value || '').trim());
        const payload = {
          checkin_min: readNumber('checkin_min'),
          checkin_max: readNumber('checkin_max'),
          tip_cost: readNumber('tip_cost'),
        };
        if (!Number.isInteger(payload.checkin_min) || !Number.isInteger(payload.checkin_max) || !Number.isInteger(payload.tip_cost)) {
          toast('签到奖励和投币价格都必须填写整数', 'error');
          return;
        }
        if (payload.checkin_min < 1 || payload.checkin_max < payload.checkin_min || payload.checkin_max > 10000) {
          toast('签到奖励需为 1–10000，且最少奖励不能大于最多奖励', 'error');
          return;
        }
        if (payload.tip_cost < 1 || payload.tip_cost > 1000) {
          toast('单次投币价格需为 1–1000 之间的整数', 'error');
          return;
        }
        const button = coinSettingsForm.querySelector('[data-submit-button]');
        setLoading(coinSettingsForm, true);
        if (button) button.disabled = true;
        try {
          await api('/api/admin/coins/settings', { method: 'PUT', body: JSON.stringify(payload) });
          toast('金币规则已保存', 'success');
          await loadCoinSettings();
          loadOverview();
        } catch (error) {
          adminError(error);
        } finally {
          setLoading(coinSettingsForm, false);
          if (button) button.disabled = false;
        }
      });
    }

    const hashTab = window.location.hash.replace('#', '');
    if (hashTab === 'moderation') {
      // The moderation panel is wired by features.js; leave the hash intact
      // so it can open the panel on first load / refresh.
    } else {
      const initialTab = tabs.includes(hashTab) ? hashTab : 'overview';
      switchTab(initialTab);
    }
  }
})();
