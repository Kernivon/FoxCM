(() => {
  'use strict';

  // Bridge between FoxCM's danmaku API and artplayer-plugin-danmuku. The
  // plugin owns the danmaku layer, the composer and its settings panel; this
  // file only loads the server timeline, streams live updates and sends new
  // danmaku through the authenticated API.
  const art = window.FoxCMPlayer || null;
  const plugin = art && art.plugins ? art.plugins.artplayerPluginDanmuku : null;
  if (!plugin) return;

  const container = document.getElementById('video-player');
  const videoId = (container && container.dataset.video) || '';
  if (!videoId) return;

  const ui = window.FoxCMUI || {};
  const csrfMeta = document.querySelector('meta[name="csrf-token"]');
  const baseUrl = `/api/videos/${encodeURIComponent(videoId)}/danmaku`;
  const eventsUrl = `/api/videos/${encodeURIComponent(videoId)}/events`;
  const configKey = 'foxcm:danmaku-config';
  const loggedIn = document.body.classList.contains('is-logged-in');
  const seen = new Set();
  let reloadTimer = 0;
  let saveTimer = 0;

  const notify = (message, type = 'info') => {
    if (typeof ui.toast === 'function') {
      ui.toast(message, type);
      return;
    }
    window.dispatchEvent(new CustomEvent('foxcm:toast', { detail: { message, type } }));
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

  // The API stores modes as scroll/top, the plugin speaks 0 (scroll) and
  // 1 (top); the colour palette is shared verbatim.
  const toPluginItem = (item) => ({
    id: item.id != null ? String(item.id) : undefined,
    text: item.content || '',
    time: Number(item.time_sec) || 0,
    mode: item.mode === 'top' ? 1 : 0,
    color: item.color || '#ffffff',
  });

  function applyItems(items) {
    const mapped = items.map(toPluginItem).filter((item) => item.text);
    seen.clear();
    for (const item of mapped) if (item.id) seen.add(item.id);
    // load() without arguments clears the queue and the rendered layer before
    // replaying option.danmuku, which is what a full refresh needs.
    plugin.config({ danmuku: mapped });
    plugin.load();
  }

  async function fetchItems() {
    const data = await request(baseUrl);
    return Array.isArray(data.items) ? data.items : [];
  }

  async function refresh() {
    const items = await fetchItems();
    const ids = items.map((item) => String(item.id));
    const unchanged = ids.length === seen.size && ids.every((id) => seen.has(id));
    if (!unchanged) applyItems(items);
  }

  // Deletions are rare and the plugin has no per-item removal API, so rebuild
  // the layer once the burst of events settles.
  function scheduleRefresh() {
    if (reloadTimer) return;
    reloadTimer = window.setTimeout(() => {
      reloadTimer = 0;
      refresh().catch(() => { /* keep the current layer on transient failures */ });
    }, 600);
  }

  // ---- Sending ---------------------------------------------------------------
  window.FoxCMDmSend = async (item) => {
    if (!loggedIn) {
      notify('请先登录后再发送弹幕', 'warning');
      return false;
    }
    const text = String(item && item.text != null ? item.text : '').trim();
    if (!text) return false;
    try {
      const data = await request(baseUrl, {
        method: 'POST',
        body: JSON.stringify({
          content: text,
          color: (item && item.color) || '#ffffff',
          mode: Number(item && item.mode) === 1 ? 'top' : 'scroll',
          time_sec: Number(item && item.time) || 0,
        }),
      });
      const created = data && data.item;
      if (created && created.id != null) seen.add(String(created.id));
      return true;
    } catch (error) {
      const message = error && error.status === 401
        ? '请先登录后再发送弹幕'
        : (error && error.message) || '弹幕发送失败';
      notify(message, 'error');
      return false;
    }
  };

  // ---- Persist the plugin's settings panel ------------------------------------
  // The player preferences object owns local storage and the per-account copy
  // on the server; the legacy key is only a fallback for older browsers.
  const playerPrefs = window.FoxCMPlayerPrefs || null;
  let applyingRemote = false;
  const saveConfig = (patch) => {
    if (playerPrefs && typeof playerPrefs.patch === 'function') {
      playerPrefs.patch({ danmaku: { ...(playerPrefs.data.danmaku || {}), ...patch } });
      return;
    }
    try {
      const stored = JSON.parse(window.localStorage.getItem(configKey) || '{}');
      window.localStorage.setItem(configKey, JSON.stringify({ ...(stored || {}), ...patch }));
    } catch (_) { /* private mode may block storage */ }
  };

  art.on('artplayerPluginDanmuku:config', (option) => {
    if (!option || saveTimer || applyingRemote) return;
    saveTimer = window.setTimeout(() => {
      saveTimer = 0;
      saveConfig({
        fontSize: option.fontSize,
        opacity: option.opacity,
        speed: option.speed,
        margin: option.margin,
        visible: option.visible,
      });
    }, 400);
  });
  art.on('artplayerPluginDanmuku:show', () => {
    if (!applyingRemote) saveConfig({ visible: true });
  });
  art.on('artplayerPluginDanmuku:hide', () => {
    if (!applyingRemote) saveConfig({ visible: false });
  });

  // Settings restored from the account after the page has loaded.
  window.addEventListener('foxcm:player-prefs', (event) => {
    const remote = event.detail && event.detail.danmaku;
    if (!remote || typeof remote !== 'object') return;
    const next = {};
    if (Number.isFinite(Number(remote.fontSize))) next.fontSize = Number(remote.fontSize);
    if (Number.isFinite(Number(remote.opacity))) next.opacity = Number(remote.opacity);
    if (Number.isFinite(Number(remote.speed))) next.speed = Number(remote.speed);
    if (Array.isArray(remote.margin)) next.margin = remote.margin;
    if (typeof remote.visible === 'boolean') next.visible = remote.visible;
    if (!Object.keys(next).length) return;
    applyingRemote = true;
    try {
      plugin.config(next);
    } finally {
      applyingRemote = false;
    }
  });

  // ---- Initial load + live updates -------------------------------------------
  fetchItems()
    .then((items) => applyItems(items))
    .catch(() => { /* the player keeps working without the timeline */ });

  if (typeof window.EventSource !== 'function') return;
  const source = new window.EventSource(eventsUrl);
  source.addEventListener('danmaku', (event) => {
    let payload = null;
    try { payload = JSON.parse(event.data); } catch (_) { return; }
    if (!payload) return;
    if (Array.isArray(payload.danmaku)) {
      const items = payload.danmaku;
      const unchanged = items.length === seen.size && items.every((item) => seen.has(String(item.id)));
      if (!unchanged) applyItems(items);
      return;
    }
    const id = payload.id != null ? String(payload.id) : '';
    if (id && seen.has(id)) return;
    if (id) seen.add(id);
    if (payload.content) plugin.emit(toPluginItem(payload));
  });
  source.addEventListener('danmaku_delete', () => scheduleRefresh());
})();
