(() => {
  'use strict';

  const container = document.getElementById('video-player');
  if (!container) return;

  const notify = (message, type = 'info') => {
    window.dispatchEvent(new CustomEvent('foxcm:toast', { detail: { message, type } }));
  };
  const normalize = (value) => {
    if (!value) return '';
    try { return new URL(value, window.location.href).href; } catch (_) { return value; }
  };

  if (typeof window.Artplayer === 'undefined') {
    container.innerHTML = '<div class="player-unavailable"><strong>播放器加载失败</strong><span>请刷新页面重试，或使用下载按钮保存视频。</span></div>';
    return;
  }

  const playUrl = container.dataset.playUrl || '';
  const fallbackUrl = container.dataset.fallbackUrl || '';
  const brand = getComputedStyle(document.documentElement).getPropertyValue('--brand').trim();
  const compact = window.matchMedia('(max-width: 600px)').matches;
  const loggedIn = document.body.classList.contains('is-logged-in');
  let usingFallback = false;

  // ---- Remembered playback preferences --------------------------------------
  const prefsKey = 'foxcm:player-prefs';
  const readPrefs = () => {
    try {
      const parsed = JSON.parse(window.localStorage.getItem(prefsKey) || '{}');
      return parsed && typeof parsed === 'object' ? parsed : {};
    } catch (_) {
      return {};
    }
  };
  const storedPrefs = readPrefs();
  const storedVolume = Number(storedPrefs.volume);
  const storedRate = Number(storedPrefs.rate);
  const allowedRates = [0.5, 0.75, 1, 1.25, 1.5, 2];
  const initialVolume = Number.isFinite(storedVolume) ? Math.min(1, Math.max(0, storedVolume)) : 0.8;
  const initialRate = allowedRates.indexOf(storedRate) >= 0 ? storedRate : 1;

  const readLegacyDanmakuPrefs = () => {
    try {
      const parsed = JSON.parse(window.localStorage.getItem('foxcm:danmaku-config') || '{}');
      return parsed && typeof parsed === 'object' ? parsed : {};
    } catch (_) {
      return {};
    }
  };
  const clampDanmakuNumber = (value, fallback, min, max) => {
    const number = Number(value);
    if (!Number.isFinite(number)) return fallback;
    return Math.min(max, Math.max(min, number));
  };
  const danmakuPrefs = { ...readLegacyDanmakuPrefs(), ...(storedPrefs.danmaku || {}) };
  const danmakuDock = document.getElementById('danmaku-dock');
  const danmakuPlugins = window.artplayerPluginDanmuku ? [
    window.artplayerPluginDanmuku({
      danmuku: [],
      theme: document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light',
      maxLength: 80,
      emitter: true,
      mount: danmakuDock || undefined,
      modes: [0, 1],
      COLOR: ['#ffffff', '#ffd166', '#ff7a85', '#4ecdc4', '#a78bfa', '#7dd3fc'],
      visible: danmakuPrefs.visible !== false,
      fontSize: clampDanmakuNumber(danmakuPrefs.fontSize, 25, 12, 48),
      opacity: clampDanmakuNumber(danmakuPrefs.opacity, 1, 0.1, 1),
      speed: clampDanmakuNumber(danmakuPrefs.speed, 5, 1, 10),
      margin: Array.isArray(danmakuPrefs.margin) ? danmakuPrefs.margin : [10, '25%'],
      beforeEmit: (item) => (typeof window.FoxCMDmSend === 'function' ? window.FoxCMDmSend(item) : false),
    }),
  ] : [];

  const art = new window.Artplayer({
    container,
    url: playUrl || fallbackUrl,
    poster: container.dataset.poster || '',
    title: container.dataset.title || '',
    volume: initialVolume,
    muted: Boolean(storedPrefs.muted),
    autoplay: false,
    pip: !compact,
    autoSize: false,
    autoMini: !compact,
    screenshot: !compact,
    setting: true,
    loop: false,
    flip: !compact,
    playbackRate: true,
    aspectRatio: !compact,
    fullscreen: true,
    fullscreenWeb: true,
    miniProgressBar: true,
    mutex: true,
    backdrop: true,
    theme: brand || '#1f5c8a',
    lang: 'zh-cn',
    moreVideoAttr: { playsinline: true },
    plugins: danmakuPlugins,
  });

  window.FoxCMPlayer = art;
  if (initialRate !== 1) {
    try { art.playbackRate = initialRate; } catch (_) { /* keep provider default */ }
  }
  window.dispatchEvent(new CustomEvent('foxcm:player-ready', { detail: { art } }));

  const PlayerPrefs = {
    key: prefsKey,
    data: storedPrefs,
    timer: 0,
    patch(patch) {
      this.data = { ...this.data, ...patch };
      try { window.localStorage.setItem(this.key, JSON.stringify(this.data)); } catch (_) { /* ignore */ }
      this.save();
    },
    save() {
      if (!loggedIn || this.timer) return;
      this.timer = window.setTimeout(() => {
        this.timer = 0;
        const ui = window.FoxCMUI || {};
        if (typeof ui.put !== 'function') return;
        const volume = Math.round(Number(art.volume || 0) * 100) / 100;
        const rate = Number(art.playbackRate || 1);
        const body = {
          prefs: {
            volume,
            muted: Boolean(art.muted),
            rate,
            danmaku: this.data.danmaku || {},
          },
        };
        ui.put('/api/player-prefs', body).catch(() => { /* keep the local copy */ });
      }, 1200);
    },
  };
  window.FoxCMPlayerPrefs = PlayerPrefs;

  const applyPrefs = (prefs) => {
    const volume = Number(prefs.volume);
    if (Number.isFinite(volume)) art.volume = Math.min(1, Math.max(0, volume));
    if (typeof prefs.muted === 'boolean') art.muted = prefs.muted;
    const rate = Number(prefs.rate);
    if (allowedRates.indexOf(rate) >= 0) {
      try { art.playbackRate = rate; } catch (_) { /* keep provider default */ }
    }
  };

  let prefsTimer = 0;
  const savePrefs = () => {
    if (prefsTimer) return;
    prefsTimer = window.setTimeout(() => {
      prefsTimer = 0;
      PlayerPrefs.patch({
        volume: Math.round(Number(art.volume || 0) * 100) / 100,
        muted: Boolean(art.muted),
        rate: Number(art.playbackRate || 1),
      });
    }, 400);
  };
  art.on('video:volumechange', savePrefs);
  art.on('video:ratechange', savePrefs);

  if (loggedIn && window.FoxCMUI && typeof window.FoxCMUI.get === 'function') {
    window.FoxCMUI.get('/api/player-prefs').then((data) => {
      const remote = (data && data.prefs) || null;
      if (!remote) return;
      const merged = { ...PlayerPrefs.data, ...remote };
      if (remote.danmaku) merged.danmaku = { ...(PlayerPrefs.data.danmaku || {}), ...remote.danmaku };
      PlayerPrefs.data = merged;
      try { window.localStorage.setItem(prefsKey, JSON.stringify(merged)); } catch (_) { /* ignore */ }
      applyPrefs(merged);
      window.dispatchEvent(new CustomEvent('foxcm:player-prefs', { detail: merged }));
    }).catch(() => { /* stay on the local copy */ });
  }

  // ---- Keyboard shortcuts: J / L seek, M mute -------------------------------
  const isTypingTarget = (target) => {
    const element = target instanceof Element ? target : null;
    if (!element) return false;
    return Boolean(element.closest('input, textarea, select, [contenteditable=""], [contenteditable="true"]'));
  };
  document.addEventListener('keydown', (event) => {
    if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey) return;
    if (isTypingTarget(event.target) || isTypingTarget(document.activeElement)) return;
    const key = String(event.key || '').toLowerCase();
    if (key === 'm') {
      art.muted = !art.muted;
      savePrefs();
      notify(art.muted ? '已静音' : '已取消静音');
      event.preventDefault();
      return;
    }
    const delta = key === 'j' ? -10 : key === 'l' ? 10 : 0;
    if (!delta) return;
    const duration = Number(art.duration);
    const position = Number(art.currentTime);
    if (!Number.isFinite(duration) || duration <= 0 || !Number.isFinite(position)) return;
    art.currentTime = Math.min(Math.max(0, position + delta), duration);
    notify(delta < 0 ? '快退 10 秒' : '快进 10 秒');
    event.preventDefault();
  });

  const switchToFallback = () => {
    if (usingFallback || !fallbackUrl) return;
    if (normalize(playUrl) === normalize(fallbackUrl)) return;
    usingFallback = true;
    const resumeAt = Number.isFinite(art.currentTime) ? art.currentTime : 0;
    art.switchUrl(fallbackUrl);
    if (resumeAt > 0) {
      art.once('video:loadedmetadata', () => {
        try { art.currentTime = resumeAt; } catch (_) { /* best-effort resume */ }
      });
    }
    notify('下载直链播放失败，已切换为站点中转播放', 'info');
  };

  art.on('video:error', switchToFallback);
  if (playUrl && normalize(playUrl) !== normalize(fallbackUrl) && art.video && art.video.error) {
    switchToFallback();
  }

  art.on('play', () => {
    window.dispatchEvent(new CustomEvent('foxcm:play'));
  });

  // ---- Watch history: resume where the viewer left off and remember progress ----
  const historyKey = container.dataset.video || '';
  const csrfMeta = document.querySelector('meta[name="csrf-token"]');
  const csrfToken = csrfMeta ? csrfMeta.getAttribute('content') || '' : '';
  const historyURL = historyKey && loggedIn ? '/api/videos/' + encodeURIComponent(historyKey) + '/history' : '';
  let flushHistory = () => {};

  if (historyURL) {
    let lastSentAt = 0;
    let lastSentPosition = -1;
    const postHistory = (position, duration, keepalive) => {
      fetch(historyURL, {
        method: 'POST',
        credentials: 'same-origin',
        keepalive: Boolean(keepalive),
        headers: {
          'Content-Type': 'application/json',
          'Accept': 'application/json',
          'X-Requested-With': 'XMLHttpRequest',
          'X-CSRF-Token': csrfToken,
        },
        body: JSON.stringify({ position_sec: position, duration_sec: duration }),
      }).catch(() => { /* progress saving is best-effort */ });
    };
    const readProgress = () => {
      const duration = Number(art.duration);
      const position = Number(art.currentTime);
      if (!Number.isFinite(duration) || duration <= 0 || !Number.isFinite(position) || position < 0) return null;
      return { duration, position };
    };
    // Coalesced save: frequent timeupdate reports collapse into at most one
    // request per window, and identical positions are skipped entirely.
    const saveHistory = (force) => {
      const progress = readProgress();
      if (!progress) return;
      const now = Date.now();
      if (!force) {
        if (now - lastSentAt < 8000) return;
        if (Math.abs(progress.position - lastSentPosition) < 3) {
          lastSentAt = now;
          return;
        }
      }
      lastSentAt = now;
      lastSentPosition = progress.position;
      postHistory(progress.position, progress.duration, Boolean(force));
    };
    flushHistory = () => saveHistory(true);

    art.on('video:timeupdate', () => saveHistory(false));
    art.on('video:pause', () => saveHistory(false));
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden') saveHistory(true);
    });

    fetch(historyURL, {
      credentials: 'same-origin',
      headers: { 'Accept': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
    }).then((resp) => {
      if (!resp.ok) return null;
      return resp.json();
    }).then((data) => {
      if (!data || data.position_sec === undefined) return;
      const savedPosition = Number(data.position_sec);
      const savedDuration = Number(data.duration_sec);
      if (!Number.isFinite(savedPosition) || savedPosition <= 5) return;
      if (savedDuration > 0 && savedPosition >= savedDuration - 5) return;
      const applyResume = () => {
        // Never fight the viewer: skip when playback already moved on while the
        // history request was in flight.
        const current = Number(art.currentTime);
        if (Number.isFinite(current) && current > 1) return;
        try {
          art.currentTime = savedPosition;
          lastSentPosition = savedPosition;
          notify('已从上次观看的位置继续播放', 'info');
        } catch (_) { /* ignore resume failure */ }
      };
      if (Number(art.duration) > 0) applyResume();
      else art.once('video:loadedmetadata', applyResume);
    }).catch(() => { /* anonymous viewers simply do not resume */ });
  }

  let destroyed = false;
  window.addEventListener('pagehide', (event) => {
    flushHistory();
    // A page restored from the back/forward cache keeps its player; destroying
    // it there would leave a blank video when the viewer navigates back.
    if (event.persisted || destroyed) return;
    destroyed = true;
    try { art.destroy(false); } catch (_) { /* ignore teardown */ }
  });
})();
