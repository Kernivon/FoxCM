(() => {
  'use strict';

  const bar = document.getElementById('danmaku-bar');
  if (!bar) return;

  const videoId = bar.dataset.video || '';
  if (!videoId) return;

  const layer = document.getElementById('danmaku-layer');
  const toggle = document.getElementById('danmaku-toggle');
  const countEl = document.getElementById('danmaku-count');
  const form = document.getElementById('danmaku-form');
  const input = document.getElementById('danmaku-input');
  const sendButton = document.getElementById('danmaku-send');
  const hint = document.getElementById('danmaku-hint');
  const listToggle = document.getElementById('danmaku-list-toggle');
  const panel = document.getElementById('danmaku-panel');
  const listEl = document.getElementById('danmaku-list');
  const art = window.FoxCMPlayer || null;
  const video = art && art.video ? art.video : null;
  const ui = window.FoxCMUI || {};
  const baseUrl = `/api/videos/${encodeURIComponent(videoId)}/danmaku`;
  const storageKey = 'foxcm-danmaku-enabled';
  const csrfMeta = document.querySelector('meta[name="csrf-token"]');
  const state = {
    items: [],
    emitted: new Set(),
    lastTime: 0,
    lane: 0,
    topLane: 0,
    polling: false,
  };
  let enabled = true;

  try {
    if (window.localStorage.getItem(storageKey) === 'off') enabled = false;
  } catch (_) {
    // Private browsing may disable storage; defaults remain in-memory.
  }

  const notify = (message, type = 'info') => {
    if (typeof ui.toast === 'function') ui.toast(message, type);
  };

  async function request(url, options = {}) {
    if (typeof ui.api === 'function') return ui.api(url, options);
    const headers = new Headers(options.headers || {});
    headers.set('Accept', 'application/json');
    const method = (options.method || 'GET').toUpperCase();
    if (method !== 'GET' && method !== 'HEAD') {
      headers.set('X-CSRF-Token', csrfMeta ? csrfMeta.content : '');
      if (typeof options.body === 'string') headers.set('Content-Type', 'application/json');
    }
    const response = await fetch(url, {
      credentials: 'same-origin',
      ...options,
      method,
      headers,
    });
    const raw = await response.text();
    let data = {};
    if (raw) {
      try { data = JSON.parse(raw); } catch (_) { data = { error: raw.trim().slice(0, 200) }; }
    }
    if (!response.ok) {
      const error = new Error((data && data.error) || `请求失败（${response.status}）`);
      error.status = response.status;
      throw error;
    }
    return data || {};
  }

  function formatTime(seconds) {
    const total = Math.max(0, Math.floor(Number(seconds) || 0));
    const minutes = Math.floor(total / 60);
    return `${minutes}:${String(total % 60).padStart(2, '0')}`;
  }

  function updateCount() {
    if (countEl) countEl.textContent = String(state.items.length);
    bar.dataset.danmakuCount = String(state.items.length);
  }

  // Keep the overlay inside the video element itself so it survives native
  // fullscreen, where only the fullscreen element (and its descendants) render.
  function mountLayer() {
    if (!layer) return;
    const player = document.getElementById('video-player');
    if (!player) return;
    // ArtPlayer renders its own .art-video-player inside #video-player and
    // makes that element the fullscreen surface. Keep the layer in that
    // subtree so native container fullscreen and web-fullscreen both include
    // the danmaku, above the video but below ArtPlayer's controls.
    const host = player.querySelector('.art-video-player') || player;
    if (layer.parentNode !== host) host.appendChild(layer);
  }

  function clearLayer() {
    if (layer) layer.replaceChildren();
    state.emitted.clear();
    state.lane = 0;
    state.topLane = 0;
  }

  function markPast(now) {
    for (const item of state.items) {
      if (item.time_sec < now - 0.35) state.emitted.add(item.id);
    }
  }

  function spawn(item) {
    if (!enabled || !layer || !item || !item.content) return;
    const element = document.createElement('span');
    const isTop = item.mode === 'top';
    element.className = `danmaku-item ${isTop ? 'danmaku-top' : 'danmaku-scroll'}`;
    element.textContent = item.content;
    element.style.color = item.color || '#ffffff';
    if (isTop) {
      element.style.top = `${8 + (state.topLane++ % 3) * 30}px`;
      element.style.setProperty('--dm-duration', '3.2s');
    } else {
      const height = layer.clientHeight || 180;
      const lanes = Math.max(2, Math.floor((height - 8) / 28));
      element.style.top = `${8 + (state.lane++ % lanes) * 28}px`;
      const length = Array.from(String(item.content)).length;
      const duration = Math.max(7, Math.min(12, 8 + length * 0.06));
      element.style.setProperty('--dm-start', `${layer.clientWidth || 640}px`);
      element.style.setProperty('--dm-duration', `${duration}s`);
    }
    layer.appendChild(element);
    if (!isTop) {
      const width = element.getBoundingClientRect().width || 120;
      element.style.setProperty('--dm-end', `-${width + 16}px`);
    }
    element.addEventListener('animationend', () => element.remove(), { once: true });
  }

  function sync(forceReset = false) {
    if (!layer || !video) return;
    const now = Number(video.currentTime) || 0;
    if (forceReset || now < state.lastTime - 0.4 || now > state.lastTime + 1.5) {
      clearLayer();
      markPast(now);
      state.lastTime = now;
      return;
    }
    if (enabled && !video.paused && !video.ended) {
      for (const item of state.items) {
        if (state.emitted.has(item.id) || item.time_sec > now + 0.15) continue;
        state.emitted.add(item.id);
        if (item.time_sec >= now - 1.5) spawn(item);
      }
    }
    state.lastTime = now;
  }

  function setEnabled(value, persist = true) {
    enabled = Boolean(value);
    if (toggle) {
      toggle.setAttribute('aria-pressed', String(enabled));
      toggle.classList.toggle('is-off', !enabled);
      toggle.title = enabled ? '隐藏弹幕' : '显示弹幕';
    }
    if (persist) {
      try { window.localStorage.setItem(storageKey, enabled ? 'on' : 'off'); } catch (_) { /* ignore */ }
    }
    if (!enabled) {
      clearLayer();
    } else {
      sync(true);
    }
  }

  async function removeItem(item) {
    if (!item || !window.confirm('确定删除这条弹幕吗？')) return;
    try {
      await request(`${baseUrl}/${encodeURIComponent(item.id)}`, { method: 'DELETE' });
      state.items = state.items.filter((entry) => entry.id !== item.id);
      state.emitted.delete(item.id);
      updateCount();
      if (panel && !panel.hidden) renderList();
      notify('弹幕已删除', 'success');
    } catch (error) {
      notify(error.message || '弹幕删除失败，请稍后再试', 'error');
    }
  }

  function renderList() {
    if (!listEl) return;
    listEl.replaceChildren();
    if (!state.items.length) {
      const empty = document.createElement('p');
      empty.className = 'danmaku-empty';
      empty.textContent = '还没有弹幕，来发第一条吧。';
      listEl.appendChild(empty);
      return;
    }
    const sorted = [...state.items].sort((a, b) => (a.time_sec - b.time_sec) || (a.id - b.id));
    for (const item of sorted) {
      const row = document.createElement('div');
      row.className = 'danmaku-row';

      const time = document.createElement('button');
      time.type = 'button';
      time.className = 'danmaku-time';
      time.textContent = formatTime(item.time_sec);
      time.title = video ? '跳转到这条弹幕的时间' : '弹幕时间';
      time.disabled = !video;
      if (video) {
        time.addEventListener('click', () => {
          try {
            video.currentTime = Math.max(0, Number(item.time_sec) || 0);
            sync(true);
          } catch (_) { /* seeking is best-effort */ }
        });
      }

      const author = document.createElement('span');
      author.className = 'danmaku-author';
      author.textContent = item.username || '观众';

      const marker = document.createElement('span');
      marker.className = 'danmaku-marker';
      marker.style.background = item.color || '#ffffff';
      marker.setAttribute('aria-hidden', 'true');

      const text = document.createElement('span');
      text.className = 'danmaku-text';
      text.textContent = item.content;

      row.append(time, marker, author, text);
      if (item.can_delete) {
        const remove = document.createElement('button');
        remove.type = 'button';
        remove.className = 'link-btn link-danger danmaku-delete';
        remove.textContent = '删除';
        remove.addEventListener('click', () => removeItem(item));
        row.appendChild(remove);
      }
      listEl.appendChild(row);
    }
  }

  async function loadDanmaku() {
    try {
      const data = await request(baseUrl);
      const loaded = Array.isArray(data.items) ? data.items : [];
      const seen = new Set(loaded.map((item) => item.id));
      const extra = state.items.filter((item) => !seen.has(item.id));
      state.items = loaded.concat(extra);
      updateCount();
      if (panel && !panel.hidden) renderList();
      sync(true);
    } catch (error) {
      if (hint) hint.textContent = '弹幕加载失败，请稍后刷新页面重试。';
      notify(error.message || '弹幕加载失败', 'error');
    }
  }

  function addIncoming(item) {
    if (!item || item.id == null) return;
    if (state.items.some((entry) => entry.id === item.id)) return;
    const now = video ? Number(video.currentTime) || 0 : 0;
    state.items.push(item);
    if (item.time_sec < now - 0.5) state.emitted.add(item.id);
    updateCount();
    if (panel && !panel.hidden) renderList();
    sync(false);
  }

  function removeIncoming(id) {
    const numeric = Number(id);
    const before = state.items.length;
    state.items = state.items.filter((entry) => Number(entry.id) !== numeric);
    state.emitted.delete(numeric);
    if (state.items.length !== before) {
      updateCount();
      if (panel && !panel.hidden) renderList();
    }
  }

  async function pollDanmaku() {
    if (state.polling || document.hidden) return;
    const after = state.items.reduce((max, item) => Math.max(max, Number(item.id) || 0), 0);
    state.polling = true;
    try {
      const data = await request(`${baseUrl}?after=${after}`);
      const fresh = Array.isArray(data.items) ? data.items : [];
      for (const item of fresh) addIncoming(item);
    } catch (_) {
      // Polling is best-effort; the next interval retries.
    } finally {
      state.polling = false;
    }
  }

  function connectEvents() {
    if (!('EventSource' in window)) return false;
    try {
      const source = new EventSource(`/api/videos/${encodeURIComponent(videoId)}/events`);
      source.addEventListener('danmaku', (event) => {
        if (!event.data) return;
        try {
          const payload = JSON.parse(event.data);
          if (payload && Array.isArray(payload.danmaku)) {
            // Initial snapshot: merge without losing danmaku already loaded.
            for (const item of payload.danmaku) addIncoming(item);
          } else if (payload && payload.id != null) {
            addIncoming(payload);
          }
        } catch (_) { /* ignore malformed payloads */ }
      });
      source.addEventListener('danmaku_delete', (event) => {
        if (!event.data) return;
        try {
          const payload = JSON.parse(event.data);
          if (payload && payload.id != null) removeIncoming(payload.id);
        } catch (_) { /* ignore malformed payloads */ }
      });
      source.addEventListener('open', () => {
        state.polling = false;
        if (hint && hint.textContent === '弹幕实时连接中断，正在重连…') hint.textContent = '';
      });
      source.addEventListener('error', () => {
        // EventSource reconnects automatically; keep a hint for the user.
        if (hint && video && !video.paused) hint.textContent = '弹幕实时连接中断，正在重连…';
      });
      window.addEventListener('pagehide', () => source.close(), { once: true });
      return true;
    } catch (_) {
      return false;
    }
  }

  mountLayer();
  document.addEventListener('fullscreenchange', mountLayer);
  document.addEventListener('webkitfullscreenchange', mountLayer);

  if (toggle) toggle.addEventListener('click', () => setEnabled(!enabled));

  if (listToggle && panel) {
    listToggle.addEventListener('click', () => {
      const open = panel.hidden;
      panel.hidden = !open;
      listToggle.setAttribute('aria-expanded', String(open));
      listToggle.textContent = open ? '收起弹幕列表' : '查看弹幕列表';
      if (open) renderList();
    });
  }

  if (form && input && sendButton) {
    if (!video) {
      input.disabled = true;
      sendButton.disabled = true;
      if (hint) hint.textContent = '播放器尚未就绪，请刷新页面后再发送弹幕。';
    }
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (sendButton.disabled) return;
      const content = input.value.trim();
      if (!content) {
        input.focus();
        return;
      }
      const colorInput = form.querySelector('input[name="danmaku-color"]:checked');
      const modeSelect = document.getElementById('danmaku-mode');
      const timeSec = Math.max(0, Number(video ? video.currentTime : 0) || 0);
      sendButton.disabled = true;
      sendButton.textContent = '发送中…';
      try {
        const data = await request(baseUrl, {
          method: 'POST',
          body: JSON.stringify({
            content,
            color: colorInput ? colorInput.value : '#ffffff',
            mode: modeSelect ? modeSelect.value : 'scroll',
            time_sec: timeSec,
          }),
        });
        if (data && data.item && !state.items.some((item) => item.id === data.item.id)) {
          state.items.push(data.item);
          updateCount();
        }
        input.value = '';
        if (panel && !panel.hidden) renderList();
        notify('弹幕已发送', 'success');
        sync(false);
      } catch (error) {
        if (error.status === 401) notify('登录状态已失效，请刷新页面后重新登录', 'error');
        else notify(error.message || '弹幕发送失败，请稍后再试', 'error');
      } finally {
        sendButton.disabled = false;
        sendButton.textContent = '发送';
        input.focus();
      }
    });
  }

  if (video) {
    video.addEventListener('timeupdate', () => sync(false));
    video.addEventListener('seeked', () => sync(true));
    video.addEventListener('play', () => {
      if (layer) layer.classList.remove('is-paused');
      sync(false);
    });
    video.addEventListener('playing', () => {
      if (layer) layer.classList.remove('is-paused');
    });
    video.addEventListener('waiting', () => {
      if (layer) layer.classList.add('is-paused');
    });
    video.addEventListener('pause', () => {
      if (layer) layer.classList.add('is-paused');
    });
    video.addEventListener('ended', () => clearLayer());
  }

  setEnabled(enabled, false);
  loadDanmaku();
  if (!connectEvents()) {
    // Fallback for browsers without EventSource: periodic polling.
    const pollTimer = window.setInterval(pollDanmaku, 15000);
    window.addEventListener('pagehide', () => window.clearInterval(pollTimer), { once: true });
  }
})();
