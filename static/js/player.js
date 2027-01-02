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
    autoMini: true,
    screenshot: !compact,
    setting: true,
    loop: false,
    flip: !compact,
    playbackRate: true,
    aspectRatio: !compact,
    // On phones use ArtPlayer's web-fullscreen so the danmaku overlay and the
    // custom layout stay inside the fullscreen surface. Native fullscreen on
    // small screens hands the picture to the system video player, which cannot
    // render our HTML overlay.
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

  window.addEventListener('pagehide', () => {
    try { art.destroy(false); } catch (_) { /* ignore teardown */ }
  }, { once: true });
})();
