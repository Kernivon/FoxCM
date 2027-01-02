(() => {
  'use strict';

  const csrfMeta = document.querySelector('meta[name="csrf-token"]');
  const csrf = csrfMeta ? csrfMeta.getAttribute('content') || '' : '';

  const toast = (message, type = 'info') => {
    window.dispatchEvent(new CustomEvent('foxcm:toast', { detail: { message, type } }));
  };

  const escapeHtml = (value) => String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[ch]));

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
    const response = await fetch(url, { credentials: 'same-origin', ...options, method, headers });
    const raw = await response.text();
    let data = null;
    if (raw) {
      try { data = JSON.parse(raw); } catch (_) { data = { error: raw.trim().slice(0, 200) || `请求失败（${response.status}）` }; }
    }
    if (!response.ok) {
      const error = new Error((data && data.error) || `请求失败（${response.status}）`);
      error.status = response.status;
      error.data = data;
      throw error;
    }
    return data || {};
  }

  // ---- Service worker (PWA / offline) --------------------------------------
  if ('serviceWorker' in navigator && (location.protocol === 'https:' || location.hostname === 'localhost' || location.hostname === '127.0.0.1')) {
    navigator.serviceWorker.register('/sw.js').catch(() => { /* registration is optional */ });
  }

  // ---- Unread notification badge + SSE -------------------------------------
  const unreadBadge = document.querySelector('[data-unread-badge]');
  const loggedIn = document.body.classList.contains('is-logged-in');
  function setUnreadBadge(count) {
    if (!unreadBadge) return;
    const n = Math.max(0, Number(count) || 0);
    unreadBadge.textContent = String(n);
    unreadBadge.classList.toggle('is-hidden', n === 0);
  }
  function bumpUnreadBadge(delta) {
    if (!unreadBadge) return;
    const current = Number(unreadBadge.textContent) || 0;
    setUnreadBadge(current + delta);
  }
  if (loggedIn && 'EventSource' in window) {
    try {
      const source = new EventSource('/api/notifications/events');
      source.addEventListener('notification', (event) => {
        bumpUnreadBadge(1);
        try {
          const item = JSON.parse(event.data || '{}');
          toast(item.text || '你收到一条新消息', 'info', 4200);
        } catch (_) { /* ignore malformed payload */ }
        document.dispatchEvent(new CustomEvent('foxcm:notification'));
      });
      // Close the stream when the page is hidden so the server does not keep a
      // dead SSE connection (and its rate-limit slots) for every closed tab.
      window.addEventListener('pagehide', () => { source.close(); });
    } catch (_) { /* SSE unsupported */ }
  }

  // ---- History progress bars ----------------------------------------------
  document.querySelectorAll('.history-progress').forEach((el) => {
    const position = Number(el.dataset.position) || 0;
    const duration = Number(el.dataset.duration) || 0;
    if (duration <= 0) return;
    const percent = Math.max(0, Math.min(100, Math.round((position / duration) * 100)));
    el.style.setProperty('--progress', percent + '%');
    el.setAttribute('aria-label', `已观看 ${percent}%`);
  });

  // ---- Notifications page --------------------------------------------------
  const notificationList = document.getElementById('notification-list');
  if (notificationList) {
    const updateUnreadCount = () => {
      const remaining = notificationList.querySelectorAll('.notification-item.is-unread').length;
      const countEl = document.getElementById('notification-unread-count');
      if (countEl) countEl.textContent = String(remaining);
      setUnreadBadge(remaining);
    };
    const markRead = async (id) => {
      await api('/api/notifications/read', { method: 'POST', body: JSON.stringify({ id: Number(id) || 0 }) });
    };
    notificationList.addEventListener('click', async (event) => {
      const button = event.target instanceof Element ? event.target.closest('.js-mark-read') : null;
      if (!button) return;
      button.disabled = true;
      try {
        await markRead(button.dataset.id);
        const item = button.closest('.notification-item');
        if (item) { item.classList.remove('is-unread'); button.remove(); }
        updateUnreadCount();
      } catch (error) {
        button.disabled = false;
        toast(error.message || '更新失败', 'error');
      }
    });
    const markAll = document.getElementById('mark-all-read');
    if (markAll) {
      markAll.addEventListener('click', async () => {
        markAll.disabled = true;
        try {
          await markRead(0);
          notificationList.querySelectorAll('.notification-item.is-unread').forEach((item) => {
            item.classList.remove('is-unread');
            const button = item.querySelector('.js-mark-read');
            if (button) button.remove();
          });
          updateUnreadCount();
          toast('已全部标为已读', 'success');
        } catch (error) {
          toast(error.message || '更新失败', 'error');
        } finally {
          markAll.disabled = false;
        }
      });
    }
  }

  // ---- Playlists page ------------------------------------------------------
  const playlistCreateForm = document.getElementById('playlist-create-form');
  if (playlistCreateForm) {
    playlistCreateForm.addEventListener('submit', async (event) => {
      event.preventDefault();
      const name = (playlistCreateForm.querySelector('[name="name"]') || {}).value || '';
      const description = (playlistCreateForm.querySelector('[name="description"]') || {}).value || '';
      const isPublic = Boolean((playlistCreateForm.querySelector('[name="is_public"]') || {}).checked);
      if (!name.trim()) { toast('请填写列表名称', 'error'); return; }
      const button = playlistCreateForm.querySelector('[data-playlist-create]');
      if (button) button.disabled = true;
      try {
        await api('/api/playlists', { method: 'POST', body: JSON.stringify({ name: name.trim(), description: description.trim(), is_public: isPublic }) });
        toast('播放列表已创建', 'success');
        window.setTimeout(() => window.location.reload(), 250);
      } catch (error) {
        toast(error.message || '创建失败', 'error');
        if (button) button.disabled = false;
      }
    });
  }

  // ---- Topics --------------------------------------------------------------
  const topicCreateForm = document.getElementById('topic-create-form');
  if (topicCreateForm) {
    topicCreateForm.addEventListener('submit', async (event) => {
      event.preventDefault();
      const input = topicCreateForm.querySelector('[name="name"]');
      const name = input ? String(input.value || '').trim() : '';
      if (!name) { toast('请填写话题名称', 'error'); return; }
      const button = topicCreateForm.querySelector('button[type="submit"]');
      if (button) button.disabled = true;
      try {
        const data = await api('/api/topics', { method: 'POST', body: JSON.stringify({ name }) });
        toast(data && data.existed ? `话题 #${data.topic.name} 已存在` : `已创建话题 #${data.topic.name}`, 'success');
        const target = '/topics/' + encodeURIComponent(data.topic.name);
        window.setTimeout(() => { window.location.href = target; }, 250);
      } catch (error) {
        toast(error.message || '创建失败', 'error');
        if (button) button.disabled = false;
      }
    });
  }

  document.addEventListener('click', async (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (!target) return;
    const deleteButton = target.closest('.js-delete-playlist');
    if (deleteButton) {
      if (!window.confirm('确定删除这个播放列表吗？列表内的视频不会受影响。')) return;
      deleteButton.disabled = true;
      try {
        await api(`/api/playlists/${encodeURIComponent(deleteButton.dataset.playlistId)}`, { method: 'DELETE' });
        toast('播放列表已删除', 'success');
        window.setTimeout(() => { window.location.href = '/playlists'; }, 250);
      } catch (error) {
        deleteButton.disabled = false;
        toast(error.message || '删除失败', 'error');
      }
      return;
    }
    const removeButton = target.closest('.js-playlist-remove');
    if (removeButton) {
      removeButton.disabled = true;
      try {
        await api(`/api/playlists/${encodeURIComponent(removeButton.dataset.playlistId)}/videos/${encodeURIComponent(removeButton.dataset.video)}`, { method: 'DELETE' });
        toast('已移出播放列表', 'success');
        window.setTimeout(() => window.location.reload(), 250);
      } catch (error) {
        removeButton.disabled = false;
        toast(error.message || '移除失败', 'error');
      }
    }
  });

  // ---- Play page: related videos -------------------------------------------
  const relatedList = document.getElementById('related-list');
  const playPage = document.getElementById('play-page');
  const videoId = playPage ? playPage.dataset.video || '' : '';
  const encodedVideo = videoId ? encodeURIComponent(videoId) : '';
  if (relatedList && videoId) {
    // Defer the request until the sidebar is about to become visible (or the
    // browser is idle) so it never competes with video start-up.
    const loadRelated = () => {
      api(`/api/videos/${encodedVideo}/related`).then((data) => {
        const items = Array.isArray(data.items) ? data.items : [];
        if (!items.length) {
          relatedList.innerHTML = '<p class="related-empty form-hint">暂时没有相关推荐</p>';
          return;
        }
        relatedList.innerHTML = items.map((item) => {
          const id = item.fcv_id || item.video_filename || '';
          const href = `/play/${encodeURIComponent(id)}`;
          const cover = `/media/covers/${encodeURIComponent(item.cover_filename || '')}`;
          return `<a class="related-item" href="${escapeHtml(href)}">
          <img class="related-thumb" src="${escapeHtml(cover)}" alt="${escapeHtml(item.title || '')} 的封面" loading="lazy">
          <span class="related-info">
            <strong class="related-title">${escapeHtml(item.title || '')}</strong>
            <span class="related-meta">${escapeHtml(item.uploader || '')} · ${Number(item.play_count || 0).toLocaleString('zh-CN')} 次播放</span>
          </span>
        </a>`;
        }).join('');
      }).catch(() => {
        relatedList.innerHTML = '<p class="related-empty form-hint">相关推荐加载失败</p>';
      });
    };
    if ('IntersectionObserver' in window) {
      const observer = new IntersectionObserver((entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return;
        observer.disconnect();
        loadRelated();
      }, { rootMargin: '300px' });
      observer.observe(relatedList);
    } else if (typeof window.requestIdleCallback === 'function') {
      window.requestIdleCallback(loadRelated, { timeout: 2000 });
    } else {
      window.setTimeout(loadRelated, 300);
    }
  }

  // ---- Play page: playlist dialog ------------------------------------------
  const playlistDialog = document.getElementById('playlist-dialog');
  const playlistDialogList = document.getElementById('playlist-dialog-list');
  const playlistButton = document.getElementById('playlist-button');
  if (playlistDialog && playlistButton && videoId) {
    const renderPlaylists = async () => {
      playlistDialogList.innerHTML = '<p class="form-hint">加载中…</p>';
      try {
        const data = await api('/api/playlists');
        const items = Array.isArray(data.items) ? data.items : [];
        if (!items.length) {
          playlistDialogList.innerHTML = '<p class="form-hint">你还没有播放列表，可以在下方新建一个。</p>';
          return;
        }
        playlistDialogList.innerHTML = items.map((p) => `<div class="playlist-dialog-row" data-id="${Number(p.id)}">
          <div class="playlist-dialog-info">
            <strong>${escapeHtml(p.name || '')}</strong>
            <span class="form-hint">${escapeHtml(p.description || '')}</span>
          </div>
          <button type="button" class="btn btn-secondary btn-xs js-add-to-playlist" data-id="${Number(p.id)}">加入</button>
        </div>`).join('');
      } catch (error) {
        playlistDialogList.innerHTML = `<p class="form-hint">${escapeHtml(error.message || '加载失败')}</p>`;
      }
    };
    playlistButton.addEventListener('click', () => {
      if (typeof playlistDialog.showModal === 'function') playlistDialog.showModal();
      else playlistDialog.setAttribute('open', 'open');
      renderPlaylists();
    });
    playlistDialog.addEventListener('click', async (event) => {
      const button = event.target instanceof Element ? event.target.closest('.js-add-to-playlist') : null;
      if (!button || button.disabled) return;
      button.disabled = true;
      try {
        await api(`/api/playlists/${encodeURIComponent(button.dataset.id)}/videos`, {
          method: 'POST', body: JSON.stringify({ video_id: videoId }),
        });
        button.textContent = '已加入';
        toast('已加入播放列表', 'success', 1800);
      } catch (error) {
        button.disabled = false;
        toast(error.message || '加入失败', 'error');
      }
    });
    const quickForm = document.getElementById('playlist-quick-create');
    if (quickForm) {
      quickForm.addEventListener('submit', async (event) => {
        event.preventDefault();
        const input = document.getElementById('playlist-quick-name');
        const name = input ? input.value.trim() : '';
        if (!name) { toast('请填写列表名称', 'error'); return; }
        try {
          const data = await api('/api/playlists', { method: 'POST', body: JSON.stringify({ name, description: '', is_public: false }) });
          const playlist = data.playlist || {};
          if (playlist.id) {
            await api(`/api/playlists/${encodeURIComponent(playlist.id)}/videos`, {
              method: 'POST', body: JSON.stringify({ video_id: videoId }),
            });
          }
          if (input) input.value = '';
          toast('已新建并加入播放列表', 'success', 1800);
          renderPlaylists();
        } catch (error) {
          toast(error.message || '创建失败', 'error');
        }
      });
    }
  }

  // ---- Play page: report dialog --------------------------------------------
  const reportDialog = document.getElementById('report-dialog');
  const reportForm = document.getElementById('report-form');
  const reportLabel = document.getElementById('report-target-label');
  let reportTarget = null;
  if (reportDialog && reportForm && videoId) {
    const openReport = (target, label) => {
      reportTarget = target;
      if (reportLabel) reportLabel.textContent = label || '';
      reportForm.reset();
      if (typeof reportDialog.showModal === 'function') reportDialog.showModal();
      else reportDialog.setAttribute('open', 'open');
    };
    document.addEventListener('click', (event) => {
      const target = event.target instanceof Element ? event.target : null;
      if (!target) return;
      const videoReport = target.closest('#report-video-button');
      if (videoReport) {
        if (videoReport.dataset.loggedIn !== 'true') {
          window.location.href = '/login?next=' + encodeURIComponent(location.pathname + location.search);
          return;
        }
        openReport({ kind: 'video' }, '举报对象：视频《' + (document.querySelector('#play-page h1') || {}).textContent + '》');
        return;
      }
      const commentReport = target.closest('.js-report-comment');
      if (commentReport) {
        openReport({ kind: 'comment', commentId: commentReport.dataset.id }, '举报对象：评论 #' + commentReport.dataset.id);
      }
    });
    reportForm.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (!reportTarget) return;
      const reason = (document.getElementById('report-reason') || {}).value || 'other';
      const detail = ((document.getElementById('report-detail') || {}).value || '').trim();
      const submit = reportForm.querySelector('button[type="submit"]');
      if (submit) submit.disabled = true;
      try {
        if (reportTarget.kind === 'comment') {
          await api(`/api/comments/${encodeURIComponent(reportTarget.commentId)}/report`, {
            method: 'POST',
            body: JSON.stringify({ video_id: videoId, reason, detail }),
          });
        } else {
          await api(`/api/videos/${encodedVideo}/report`, {
            method: 'POST',
            body: JSON.stringify({ video_id: videoId, reason, detail }),
          });
        }
        toast('举报已提交，感谢你的反馈', 'success');
        if (typeof reportDialog.close === 'function') reportDialog.close();
        else reportDialog.removeAttribute('open');
      } catch (error) {
        toast(error.message || '举报失败', 'error');
      } finally {
        if (submit) submit.disabled = false;
      }
    });
  }

  // ---- Admin: moderation tab -------------------------------------------------
  const adminRoot = document.getElementById('admin-app');
  const moderationPanel = document.getElementById('moderation-panel');
  if (adminRoot && moderationPanel) {
    const reportStatusLabels = { pending: '待处理', resolved: '已处理', dismissed: '已驳回' };
    const targetTypeLabels = { video: '视频', comment: '评论', danmaku: '弹幕' };
    const state = { tab: null, reportPage: 1, reportTotalPages: 1, danmakuPage: 1, danmakuTotalPages: 1, danmakuQuery: '' };
    const reportsBody = document.getElementById('moderation-reports-body');
    const danmakuBody = document.getElementById('moderation-danmaku-body');

    const loadReports = async () => {
      const status = (document.getElementById('moderation-report-status') || {}).value || '';
      const params = new URLSearchParams({ page: String(state.reportPage) });
      if (status) params.set('status', status);
      reportsBody.innerHTML = '<tr><td colspan="7"><div class="loading-line"></div></td></tr>';
      try {
        const data = await api('/api/admin/reports?' + params.toString());
        const items = Array.isArray(data.reports) ? data.reports : [];
        const total = Number(data.total) || 0;
        state.reportTotalPages = Math.max(1, Math.ceil(total / 20));
        const info = document.getElementById('moderation-reports-page-info');
        if (info) info.textContent = `第 ${state.reportPage} / ${state.reportTotalPages} 页 · 共 ${total} 条`;
        if (!items.length) {
          reportsBody.innerHTML = '<tr><td colspan="7"><div class="empty-state empty-state-sm">暂无举报</div></td></tr>';
          return;
        }
        reportsBody.innerHTML = items.map((r) => {
          const type = targetTypeLabels[r.target_type] || r.target_type || '内容';
          const target = r.target_type === 'video' ? `视频 ${escapeHtml(r.video_id || '')}` : `${type} #${escapeHtml(r.target_id || '')}（${escapeHtml(r.video_id || '')}）`;
          const statusLabel = reportStatusLabels[r.status] || r.status || '';
          const actions = r.status === 'pending'
            ? `<button type="button" class="btn btn-primary btn-xs js-report-status" data-id="${Number(r.id)}" data-status="resolved">处理</button>
               <button type="button" class="btn btn-ghost btn-xs js-report-status" data-id="${Number(r.id)}" data-status="dismissed">驳回</button>`
            : `<span class="form-hint">${escapeHtml(r.handler_name || '')}</span>`;
          return `<tr>
            <td>${escapeHtml(type)}</td>
            <td><div class="cell-ellipsis">${target}</div></td>
            <td><div class="cell-ellipsis">${escapeHtml(r.reason || '')}${r.detail ? ' · ' + escapeHtml(r.detail) : ''}</div></td>
            <td>${escapeHtml(r.reporter_name || '')}</td>
            <td>${escapeHtml(statusLabel)}</td>
            <td class="nowrap">${escapeHtml((r.created_at || '').replace('T', ' ').slice(0, 16))}</td>
            <td class="align-right"><div class="row-actions">${actions}</div></td>
          </tr>`;
        }).join('');
      } catch (error) {
        reportsBody.innerHTML = `<tr><td colspan="7"><div class="empty-state empty-state-sm">${escapeHtml(error.message || '加载失败')}</div></td></tr>`;
      }
    };

    const loadDanmaku = async () => {
      const params = new URLSearchParams({ page: String(state.danmakuPage) });
      if (state.danmakuQuery) params.set('q', state.danmakuQuery);
      danmakuBody.innerHTML = '<tr><td colspan="6"><div class="loading-line"></div></td></tr>';
      try {
        const data = await api('/api/admin/danmaku?' + params.toString());
        const items = Array.isArray(data.danmaku) ? data.danmaku : [];
        const total = Number(data.total) || 0;
        state.danmakuTotalPages = Math.max(1, Math.ceil(total / 50));
        const info = document.getElementById('moderation-danmaku-page-info');
        if (info) info.textContent = `第 ${state.danmakuPage} / ${state.danmakuTotalPages} 页`;
        const count = document.getElementById('moderation-danmaku-total');
        if (count) count.textContent = `共 ${total} 条弹幕`;
        if (!items.length) {
          danmakuBody.innerHTML = '<tr><td colspan="6"><div class="empty-state empty-state-sm">暂无弹幕</div></td></tr>';
          return;
        }
        danmakuBody.innerHTML = items.map((d) => `<tr>
          <td><div class="cell-ellipsis">${escapeHtml(d.content || '')}</div></td>
          <td>${escapeHtml(d.username || '')}</td>
          <td><div class="cell-ellipsis">${escapeHtml(d.video_id || '')}</div></td>
          <td class="nowrap">${Number(d.time_sec || 0).toFixed(1)}s</td>
          <td class="nowrap">${escapeHtml((d.created_at || '').replace('T', ' ').slice(0, 16))}</td>
          <td class="align-right"><button type="button" class="btn btn-ghost btn-xs js-danmaku-delete" data-id="${Number(d.id)}">删除</button></td>
        </tr>`).join('');
      } catch (error) {
        danmakuBody.innerHTML = `<tr><td colspan="6"><div class="empty-state empty-state-sm">${escapeHtml(error.message || '加载失败')}</div></td></tr>`;
      }
    };

    const loadModerationConfig = async () => {
      const form = document.getElementById('moderation-form');
      if (!form) return;
      try {
        const overview = await api('/api/admin/overview');
        const mod = overview.moderation || {};
        form.querySelector('[name="sensitive_words"]').value = (mod.sensitive_words || []).join('\n');
        form.querySelector('[name="max_duration_sec"]').value = mod.max_duration_sec || 14400;
        form.querySelector('[name="max_width"]').value = mod.max_width || 7680;
        form.querySelector('[name="max_height"]').value = mod.max_height || 4320;
      } catch (error) {
        toast(error.message || '加载审核配置失败', 'error');
      }
    };

    const switchToModeration = () => {
      state.tab = 'moderation';
      adminRoot.querySelectorAll('[data-admin-tab]').forEach((button) => {
        const active = button.dataset.adminTab === 'moderation';
        button.classList.toggle('is-active', active);
        if (active) button.setAttribute('aria-current', 'page'); else button.removeAttribute('aria-current');
      });
      adminRoot.querySelectorAll('.admin-panel').forEach((panel) => {
        panel.classList.toggle('is-active', panel.dataset.panel === 'moderation');
      });
      try { window.history.replaceState(null, '', '#moderation'); } catch (_) { /* ignore */ }
      loadReports();
      loadDanmaku();
      loadModerationConfig();
    };

    adminRoot.addEventListener('click', async (event) => {
      const target = event.target instanceof Element ? event.target : null;
      if (!target) return;
      const tabButton = target.closest('[data-admin-tab]');
      if (tabButton) {
        if (tabButton.dataset.adminTab === 'moderation') {
          event.stopImmediatePropagation();
          switchToModeration();
        } else {
          state.tab = null;
        }
        return;
      }
      const pageButton = target.closest('[data-moderation-page]');
      if (pageButton) {
        const kind = pageButton.dataset.moderationPage;
        const dir = Number(pageButton.dataset.dir) || 0;
        if (kind === 'reports') {
          const next = state.reportPage + dir;
          if (next < 1 || next > state.reportTotalPages) return;
          state.reportPage = next;
          loadReports();
        } else {
          const next = state.danmakuPage + dir;
          if (next < 1 || next > state.danmakuTotalPages) return;
          state.danmakuPage = next;
          loadDanmaku();
        }
        return;
      }
      const statusButton = target.closest('.js-report-status');
      if (statusButton) {
        statusButton.disabled = true;
        try {
          await api(`/api/admin/reports/${encodeURIComponent(statusButton.dataset.id)}/status`, {
            method: 'POST', body: JSON.stringify({ status: statusButton.dataset.status }),
          });
          toast('举报状态已更新', 'success');
          loadReports();
        } catch (error) {
          statusButton.disabled = false;
          toast(error.message || '更新失败', 'error');
        }
        return;
      }
      const danmakuButton = target.closest('.js-danmaku-delete');
      if (danmakuButton) {
        if (!window.confirm('确定删除这条弹幕吗？')) return;
        danmakuButton.disabled = true;
        try {
          await api(`/api/admin/danmaku/${encodeURIComponent(danmakuButton.dataset.id)}`, { method: 'DELETE' });
          toast('弹幕已删除', 'success');
          loadDanmaku();
        } catch (error) {
          danmakuButton.disabled = false;
          toast(error.message || '删除失败', 'error');
        }
      }
    }, true);

    const statusFilter = document.getElementById('moderation-report-status');
    if (statusFilter) statusFilter.addEventListener('change', () => { state.reportPage = 1; loadReports(); });
    const danmakuSearch = document.getElementById('moderation-danmaku-search');
    if (danmakuSearch) {
      danmakuSearch.addEventListener('submit', (event) => {
        event.preventDefault();
        const input = danmakuSearch.querySelector('[name="q"]');
        state.danmakuQuery = input ? input.value.trim() : '';
        state.danmakuPage = 1;
        loadDanmaku();
      });
    }
    const moderationForm = document.getElementById('moderation-form');
    if (moderationForm) {
      moderationForm.addEventListener('submit', async (event) => {
        event.preventDefault();
        const submit = moderationForm.querySelector('[data-submit-button]');
        const payload = {
          sensitive_words: (moderationForm.querySelector('[name="sensitive_words"]').value || '').split(/\r?\n/).map((w) => w.trim()).filter(Boolean),
          max_duration_sec: Number(moderationForm.querySelector('[name="max_duration_sec"]').value),
          max_width: Number(moderationForm.querySelector('[name="max_width"]').value),
          max_height: Number(moderationForm.querySelector('[name="max_height"]').value),
        };
        if (submit) submit.disabled = true;
        try {
          await api('/api/admin/moderation', { method: 'PUT', body: JSON.stringify(payload) });
          toast('审核配置已保存', 'success');
        } catch (error) {
          toast(error.message || '保存失败', 'error');
        } finally {
          if (submit) submit.disabled = false;
        }
      });
    }

    if (window.location.hash === '#moderation') switchToModeration();
  }
})();
