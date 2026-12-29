(function () {
  const qs = (s) => document.querySelector(s);
  let paused = false;

  function toast(msg) {
    const el = qs('#toast');
    el.textContent = msg;
    el.hidden = false;
    clearTimeout(toast._t);
    toast._t = setTimeout(() => { el.hidden = true; }, 3200);
  }

  function fmtBytes(n) {
    if (!n || n <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let i = 0;
    let v = n;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return v.toFixed(1) + ' ' + units[i];
  }

  async function api(path, opts) {
    const res = await fetch(path, Object.assign({
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin',
    }, opts || {}));
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
    return data;
  }

  document.querySelectorAll('.tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.tab').forEach((b) => b.classList.remove('active'));
      document.querySelectorAll('.panel').forEach((p) => p.classList.remove('active'));
      btn.classList.add('active');
      qs('#tab-' + btn.dataset.tab).classList.add('active');
      if (btn.dataset.tab === 'envs') loadEnvs();
      if (btn.dataset.tab === 'policy') loadConfig();
      if (btn.dataset.tab === 'logs') loadLogs();
    });
  });

  async function loadStatus() {
    try {
      const s = await api('/api/status');
      paused = !!s.paused;
      qs('#agent-version').textContent = 'v' + (s.version || '');
      qs('#st-conn').textContent = s.connected ? 'Online' : 'Offline';
      qs('#st-master').textContent = s.master_url || 'Not enrolled';
      qs('#st-node-id').textContent = s.node_id || '—';
      qs('#st-paused').textContent = paused ? 'Paused' : 'Yes';
      qs('#btn-pause').textContent = paused ? 'Resume' : 'Pause';
      qs('#st-host').textContent = s.hostname || '—';
      qs('#st-mem').textContent = fmtBytes(s.mem_used_bytes) + ' / ' + fmtBytes(s.mem_total_bytes);
      qs('#st-disk').textContent = fmtBytes(s.disk_free_bytes);
      qs('#st-active-count').textContent = String((s.active_jobs || []).length);

      const dot = qs('#conn-dot');
      dot.className = 'dot ' + (paused ? 'paused' : ((s.active_jobs || []).length > 0 ? 'busy' : (s.connected ? 'online' : '')));

      const gpus = s.gpus || [];
      const gpuEl = qs('#gpu-list');
      if (!gpus.length) {
        gpuEl.textContent = 'None detected';
      } else {
        gpuEl.innerHTML = '';
        gpus.forEach((g) => {
          const d = document.createElement('div');
          d.style.marginBottom = '10px';
          const hdr = document.createElement('div');
          hdr.className = 'kv';
          const name = document.createElement('span');
          name.textContent = `#${g.index} ${g.name}`;
          const info = document.createElement('span');
          info.className = 'mono';
          info.textContent = `${g.util_percent}% | ${g.mem_used_mb}/${g.mem_total_mb} MiB | ${g.temp_c}C`;
          hdr.append(name, info);
          const bar = document.createElement('div');
          bar.className = 'bar';
          const fill = document.createElement('span');
          fill.style.width = Math.min(100, Math.max(0, g.util_percent)) + '%';
          bar.append(fill);
          d.append(hdr, bar);
          gpuEl.append(d);
        });
      }

      const jobs = s.active_jobs || [];
      const jobsEl = qs('#active-jobs');
      if (!jobs.length) {
        jobsEl.textContent = 'No active jobs';
      } else {
        jobsEl.innerHTML = '';
        jobs.forEach((j) => {
          const row = document.createElement('div');
          row.className = 'kv';
          const l = document.createElement('span');
          l.textContent = `${j.name || j.job_id} (${j.status})`;
          const r = document.createElement('span');
          r.className = 'mono';
          r.textContent = j.job_id;
          row.append(l, r);
          jobsEl.append(row);
        });
      }
    } catch (e) {
      toast('Status error: ' + e.message);
    }
  }

  async function loadEnvs() {
    try {
      const data = await api('/api/envs');
      const tbody = qs('#env-tbody');
      tbody.innerHTML = '';
      (data.envs || []).forEach((env) => {
        const tr = document.createElement('tr');
        [
          env.id,
          env.kind,
          env.name,
          env.version || '—',
          env.read_only ? 'read-only' : 'isolated venv',
          env.path || 'workspace default',
        ].forEach((val) => {
          const td = document.createElement('td');
          td.textContent = val;
          tr.append(td);
        });
        tbody.append(tr);
      });
    } catch (e) {
      toast('Env load error: ' + e.message);
    }
  }

  async function loadConfig() {
    try {
      const c = await api('/api/config');
      qs('#cfg-data-root').value = c.data_root || '';
      qs('#cfg-max-conc').value = c.global_max_concurrency || 1;
      qs('#cfg-gc-days').value = c.gc_retention_days || 30;
      qs('#cfg-gc-wm').value = c.gc_disk_high_watermark_pct || 85;
      qs('#cfg-max-bundle').value = c.max_bundle_mb || 1024;
      qs('#cfg-shared-dirs').value = JSON.stringify(c.shared_data_dirs || {}, null, 2);
      qs('#enroll-master').value = c.master_url || '';
    } catch (e) {
      toast('Config error: ' + e.message);
    }
  }

  async function loadLogs() {
    try {
      const data = await api('/api/logs');
      qs('#logs-pre').textContent = (data.lines || []).join('\n') || '(no logs yet)';
    } catch (e) {
      toast('Logs error: ' + e.message);
    }
  }

  qs('#btn-pause').addEventListener('click', async () => {
    try {
      await api('/api/pause', { method: 'POST', body: JSON.stringify({ paused: !paused }) });
      await loadStatus();
      toast(!paused ? 'Paused' : 'Resumed');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-kill').addEventListener('click', async () => {
    try {
      await api('/api/kill', { method: 'POST', body: '{}' });
      await loadStatus();
      toast('Kill signal sent to active jobs');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-rescan').addEventListener('click', async () => {
    try {
      await api('/api/envs/rescan', { method: 'POST', body: '{}' });
      await loadEnvs();
      toast('Environments rescanned');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-venv-create').addEventListener('click', async () => {
    const wsId = qs('#venv-ws-id').value.trim();
    if (!wsId) return toast('Enter workspace ID');
    try {
      await api('/api/envs/venv', { method: 'POST', body: JSON.stringify({ workspace_id: wsId, reset: false }) });
      toast('Workspace venv ready');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-venv-reset').addEventListener('click', async () => {
    const wsId = qs('#venv-ws-id').value.trim();
    if (!wsId) return toast('Enter workspace ID');
    try {
      await api('/api/envs/venv', { method: 'POST', body: JSON.stringify({ workspace_id: wsId, reset: true }) });
      toast('Workspace venv recreated');
    } catch (e) { toast(e.message); }
  });

  qs('#cfg-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      const shared = JSON.parse(qs('#cfg-shared-dirs').value || '{}');
      await api('/api/config', {
        method: 'POST',
        body: JSON.stringify({
          data_root: qs('#cfg-data-root').value.trim(),
          global_max_concurrency: Number(qs('#cfg-max-conc').value),
          gc_retention_days: Number(qs('#cfg-gc-days').value),
          gc_disk_high_watermark_pct: Number(qs('#cfg-gc-wm').value),
          max_bundle_mb: Number(qs('#cfg-max-bundle').value),
          shared_data_dirs: shared,
        }),
      });
      toast('Policy saved');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-gc').addEventListener('click', async () => {
    try {
      const r = await api('/api/gc', { method: 'POST', body: '{}' });
      toast('GC complete: purged ' + ((r.purged_job_ids || []).length) + ' job(s)');
    } catch (e) { toast(e.message); }
  });

  qs('#enroll-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api('/api/enroll', {
        method: 'POST',
        body: JSON.stringify({
          master_url: qs('#enroll-master').value.trim(),
          auth_code: qs('#enroll-code').value.trim(),
          name: qs('#enroll-name').value.trim() || null,
        }),
      });
      qs('#enroll-code').value = '';
      toast('Enrolled successfully');
      await loadStatus();
    } catch (e) { toast(e.message); }
  });

  qs('#btn-refresh-logs').addEventListener('click', loadLogs);

  loadStatus();
  setInterval(loadStatus, 3000);
})();
