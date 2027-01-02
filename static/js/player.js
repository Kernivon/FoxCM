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
  let usingFallback = false;

  const art = new window.Artplayer({
    container,
    url: playUrl || fallbackUrl,
    poster: container.dataset.poster || '',
    title: container.dataset.title || '',
    volume: 0.8,
    autoplay: false,
    pip: !compact,
    autoSize: false,
    // Phones should never keep a floating mini player after the player
    // container has been scrolled out of view.
    autoMini: !compact,
    screenshot: !compact,
    setting: true,
    loop: false,
    flip: !compact,
    playbackRate: true,
    aspectRatio: !compact,
    // On phones use ArtPlayer's web-fullscreen so the danmaku overlay, the
    // composer and the custom layout stay inside the fullscreen surface.
    // Native fullscreen on small screens hands the picture to the system video
    // player, which cannot render our HTML overlay at all.
    fullscreen: !compact,
    fullscreenWeb: true,
    miniProgressBar: true,
    mutex: true,
    backdrop: true,
    theme: brand || '#1f5c8a',
    lang: 'zh-cn',
    moreVideoAttr: { playsinline: true },
  });

  // Shared with the danmaku layer and future player extensions on this page.
  window.FoxCMPlayer = art;
  window.dispatchEvent(new CustomEvent('foxcm:player-ready', { detail: { art } }));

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
  if (historyKey) {
    const saveHistory = (keepalive) => {
      const duration = Number(art.duration);
      const position = Number(art.currentTime);
      if (!Number.isFinite(duration) || duration <= 0 || !Number.isFinite(position) || position < 0) return;
      fetch('/api/videos/' + encodeURIComponent(historyKey) + '/history', {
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
    let lastSaved = 0;
    art.on('video:timeupdate', () => {
      const now = Date.now();
      if (now - lastSaved > 8000) {
        lastSaved = now;
        saveHistory(false);
      }
    });
    art.on('video:pause', () => saveHistory(false));
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden') saveHistory(true);
    });
    fetch('/api/videos/' + encodeURIComponent(historyKey) + '/history', {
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
        try {
          art.currentTime = savedPosition;
          notify('已从上次观看的位置继续播放', 'info');
        } catch (_) { /* ignore resume failure */ }
      };
      if (art.duration > 0) applyResume();
      else art.once('video:loadedmetadata', applyResume);
    }).catch(() => { /* anonymous viewers simply do not resume */ });
  }

  window.addEventListener('pagehide', () => {
    if (historyKey) {
      const duration = Number(art.duration);
      const position = Number(art.currentTime);
      if (Number.isFinite(duration) && duration > 0 && Number.isFinite(position) && position >= 0) {
        try {
          const payload = JSON.stringify({ position_sec: position, duration_sec: duration });
          if (navigator.sendBeacon) {
            const blob = new Blob([payload], { type: 'application/json' });
            // sendBeacon cannot set headers; fall back to keepalive fetch below when CSRF is required.
            if (!csrfToken) navigator.sendBeacon('/api/videos/' + encodeURIComponent(historyKey) + '/history', blob);
          }
          if (csrfToken) {
            fetch('/api/videos/' + encodeURIComponent(historyKey) + '/history', {
              method: 'POST',
              credentials: 'same-origin',
              keepalive: true,
              headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken, 'X-Requested-With': 'XMLHttpRequest' },
              body: payload,
            }).catch(() => {});
          }
        } catch (_) { /* ignore */ }
      }
    }
    try { art.destroy(false); } catch (_) { /* ignore teardown */ }
  }, { once: true });
})();
