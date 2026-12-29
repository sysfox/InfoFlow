(function () {
  const qs = (s) => document.querySelector(s);
  const qsa = (s) => document.querySelectorAll(s);
  let paused = false;
  let lang = 'zh-CN';
  let wizStep = 1;
  let lastEnrolled = true;

  const I18N = {
    'zh-CN': {
      'tabs.overview': '概览', 'tabs.envs': '环境', 'tabs.policy': '存储与策略', 'tabs.logs': '日志',
      'wizard.title': 'InfoFlow 计算节点安装向导',
      'wizard.step1Title': '硬件与环境检测', 'wizard.step2Title': '接入主控配置', 'wizard.step3Title': '安装选项',
      'wizard.masterUrl': '主控地址', 'wizard.authCode': '计算节点授权码',
      'wizard.nodeName': '节点名称（可选）', 'wizard.dataRoot': '数据目录',
      'wizard.installBin': '安装到标准用户目录', 'wizard.autostart': '开机登录自动启动',
      'wizard.next': '下一步', 'wizard.prev': '上一步', 'wizard.submit': '安装并接入 InfoFlow',
      'overview.connection': '连接状态', 'overview.system': '系统信息', 'overview.gpus': 'NVIDIA GPU', 'overview.activeJobs': '活动任务',
      'labels.status': '状态', 'labels.master': '主控', 'labels.nodeId': '节点 ID', 'labels.accepting': '接收任务',
      'labels.host': '主机', 'labels.gpu': 'GPU', 'labels.memory': '内存', 'labels.disk': '可用磁盘', 'labels.activeJobs': '运行中任务',
      'actions.rescan': '重新扫描', 'actions.kill': '终止活动任务', 'actions.refresh': '刷新',
      'envs.title': '已检测环境', 'envs.venvTitle': '工作空间隔离 venv', 'envs.ensure': '创建 / 检查', 'envs.reset': '重建',
      'policy.title': '存储与调度策略', 'policy.maxConc': '最大并发', 'policy.gcDays': 'GC 保留天数',
      'policy.gcWm': '磁盘水位 (%)', 'policy.maxBundle': '最大压缩包 (MB)',
      'policy.sharedDirs': '公共只读数据目录（JSON: workspace_id → [{alias, path}]）',
      'policy.save': '保存策略', 'policy.gcNow': '立即清理', 'policy.reenroll': '重新接入主控', 'policy.enrollBtn': '接入',
      'logs.title': '节点日志',
      online: '在线', offline: '离线', notEnrolled: '未接入', paused: '已暂停', yes: '正常', pause: '暂停', resume: '恢复',
      noGpu: '未检测到 NVIDIA GPU', noJobs: '暂无运行中任务', reqFields: '请填写主控地址和授权码', installed: '安装并接入成功',
    },
    en: {
      'tabs.overview': 'Overview', 'tabs.envs': 'Environments', 'tabs.policy': 'Storage & Policy', 'tabs.logs': 'Logs',
      'wizard.title': 'InfoFlow Compute Node Setup Wizard',
      'wizard.step1Title': 'Hardware & Environment Check', 'wizard.step2Title': 'Master Connection', 'wizard.step3Title': 'Install Options',
      'wizard.masterUrl': 'Master URL', 'wizard.authCode': 'Compute Auth Code',
      'wizard.nodeName': 'Node Name (optional)', 'wizard.dataRoot': 'Data Root',
      'wizard.installBin': 'Install to standard user directory', 'wizard.autostart': 'Start automatically on login',
      'wizard.next': 'Next', 'wizard.prev': 'Back', 'wizard.submit': 'Install & Connect',
      'overview.connection': 'Connection', 'overview.system': 'System', 'overview.gpus': 'NVIDIA GPUs', 'overview.activeJobs': 'Active Jobs',
      'labels.status': 'Status', 'labels.master': 'Master', 'labels.nodeId': 'Node ID', 'labels.accepting': 'Accepting Jobs',
      'labels.host': 'Host', 'labels.gpu': 'GPU', 'labels.memory': 'Memory', 'labels.disk': 'Disk Free', 'labels.activeJobs': 'Active Jobs',
      'actions.rescan': 'Rescan', 'actions.kill': 'Kill Active', 'actions.refresh': 'Refresh',
      'envs.title': 'Detected Environments', 'envs.venvTitle': 'Workspace Isolated venv', 'envs.ensure': 'Create / Ensure', 'envs.reset': 'Reset',
      'policy.title': 'Storage & Scheduler Policy', 'policy.maxConc': 'Max Concurrency', 'policy.gcDays': 'GC Retention (days)',
      'policy.gcWm': 'GC Disk Watermark (%)', 'policy.maxBundle': 'Max Bundle (MB)',
      'policy.sharedDirs': 'Shared Data Dirs (JSON map: workspace_id → [{alias, path}])',
      'policy.save': 'Save Policy', 'policy.gcNow': 'Run GC Now', 'policy.reenroll': 'Enroll / Re-Enroll', 'policy.enrollBtn': 'Enroll',
      'logs.title': 'Agent Logs',
      online: 'Online', offline: 'Offline', notEnrolled: 'Not enrolled', paused: 'Paused', yes: 'Yes', pause: 'Pause', resume: 'Resume',
      noGpu: 'None detected', noJobs: 'No active jobs', reqFields: 'Master URL and auth code are required', installed: 'Installed & connected',
    },
  };

  function tr(key) {
    return (I18N[lang] && I18N[lang][key]) || I18N.en[key] || key;
  }

  function applyI18n() {
    document.documentElement.lang = lang;
    qsa('[data-i18n]').forEach((el) => { el.textContent = tr(el.dataset.i18n); });
    qs('#btn-lang').textContent = lang === 'zh-CN' ? 'EN' : '中文';
    qs('#btn-pause').textContent = paused ? tr('resume') : tr('pause');
  }

  function setWizardStep(step) {
    wizStep = step;
    qsa('.wizard-pane').forEach((p) => p.classList.toggle('active', Number(p.dataset.pane) === step));
    qsa('.step').forEach((s) => s.classList.toggle('active', Number(s.dataset.step) <= step));
  }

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

  qs('#btn-lang').addEventListener('click', () => {
    lang = lang === 'zh-CN' ? 'en' : 'zh-CN';
    applyI18n();
    loadStatus();
  });

  qsa('.tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      qsa('.tab').forEach((b) => b.classList.remove('active'));
      qsa('.panel').forEach((p) => p.classList.remove('active'));
      btn.classList.add('active');
      qs('#tab-' + btn.dataset.tab).classList.add('active');
      if (btn.dataset.tab === 'envs') loadEnvs();
      if (btn.dataset.tab === 'policy') loadConfig();
      if (btn.dataset.tab === 'logs') loadLogs();
    });
  });

  async function loadWizardEnvs() {
    try {
      const data = await api('/api/envs');
      const wrap = qs('#wiz-envs');
      wrap.textContent = '';
      (data.envs || []).forEach((env) => {
        const chip = document.createElement('span');
        chip.className = 'chip';
        chip.textContent = env.version ? `${env.name} (${env.version})` : env.name;
        wrap.appendChild(chip);
      });
    } catch (e) {
      toast(e.message);
    }
  }

  async function loadStatus() {
    try {
      const s = await api('/api/status');
      const enrolled = !!s.enrolled;
      lastEnrolled = enrolled;
      paused = !!s.paused;

      qs('#wizard-view').hidden = enrolled;
      qs('#dashboard-view').hidden = !enrolled;
      qs('#main-tabs').style.display = enrolled ? '' : 'none';

      qs('#agent-version').textContent = 'v' + (s.version || '');
      qs('#st-conn').textContent = s.connected ? tr('online') : tr('offline');
      qs('#st-master').textContent = s.master_url || tr('notEnrolled');
      qs('#st-node-id').textContent = s.node_id || '—';
      qs('#st-paused').textContent = paused ? tr('paused') : tr('yes');
      qs('#btn-pause').textContent = paused ? tr('resume') : tr('pause');
      qs('#st-host').textContent = s.hostname || '—';
      qs('#st-mem').textContent = fmtBytes(s.mem_used_bytes) + ' / ' + fmtBytes(s.mem_total_bytes);
      qs('#st-disk').textContent = fmtBytes(s.disk_free_bytes);
      qs('#st-active-count').textContent = String((s.active_jobs || []).length);

      const gpus = s.gpus || [];
      if (!enrolled) {
        qs('#wiz-host').textContent = s.hostname || '—';
        qs('#wiz-gpu').textContent = gpus.length ? gpus.map((g) => `${g.name} (${g.mem_total_mb} MiB)`).join(', ') : tr('noGpu');
        qs('#wiz-mem').textContent = fmtBytes(s.mem_total_bytes);
        qs('#wiz-disk').textContent = fmtBytes(s.disk_free_bytes);
        if (!qs('#wiz-data-root').value && s.data_root) qs('#wiz-data-root').value = s.data_root;
        if (!qs('#wiz-envs').childElementCount) loadWizardEnvs();
      }

      const dot = qs('#conn-dot');
      dot.className = 'dot ' + (paused ? 'paused' : ((s.active_jobs || []).length > 0 ? 'busy' : (s.connected ? 'online' : '')));

      const gpuEl = qs('#gpu-list');
      if (!gpus.length) {
        gpuEl.textContent = tr('noGpu');
      } else {
        gpuEl.textContent = '';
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
        jobsEl.textContent = tr('noJobs');
      } else {
        jobsEl.textContent = '';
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

  qs('#wiz-rescan').addEventListener('click', async () => {
    try {
      await api('/api/envs/rescan', { method: 'POST', body: '{}' });
      await loadWizardEnvs();
      toast('OK');
    } catch (e) { toast(e.message); }
  });
  qs('#wiz-next-1').addEventListener('click', () => setWizardStep(2));
  qs('#wiz-prev-2').addEventListener('click', () => setWizardStep(1));
  qs('#wiz-next-2').addEventListener('click', () => {
    if (!qs('#wiz-master').value.trim() || !qs('#wiz-code').value.trim()) {
      return toast(tr('reqFields'));
    }
    setWizardStep(3);
  });
  qs('#wiz-prev-3').addEventListener('click', () => setWizardStep(2));
  qs('#wiz-submit').addEventListener('click', async () => {
    const errBox = qs('#wiz-error');
    errBox.hidden = true;
    const btn = qs('#wiz-submit');
    btn.disabled = true;
    try {
      await api('/api/setup/install', {
        method: 'POST',
        body: JSON.stringify({
          master_url: qs('#wiz-master').value.trim(),
          auth_code: qs('#wiz-code').value.trim(),
          name: qs('#wiz-name').value.trim() || null,
          data_root: qs('#wiz-data-root').value.trim() || null,
          install_to_standard_dir: qs('#wiz-install-bin').checked,
          register_autostart: qs('#wiz-autostart').checked,
        }),
      });
      qs('#wiz-code').value = '';
      toast(tr('installed'));
      await loadStatus();
    } catch (e) {
      errBox.textContent = e.message;
      errBox.hidden = false;
    } finally {
      btn.disabled = false;
    }
  });

  async function loadEnvs() {
    try {
      const data = await api('/api/envs');
      const tbody = qs('#env-tbody');
      tbody.textContent = '';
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
    } catch (e) { toast(e.message); }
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
    } catch (e) { toast(e.message); }
  }

  async function loadLogs() {
    try {
      const data = await api('/api/logs');
      qs('#logs-pre').textContent = (data.lines || []).join('\n') || '(no logs yet)';
    } catch (e) { toast(e.message); }
  }

  qs('#btn-pause').addEventListener('click', async () => {
    try {
      await api('/api/pause', { method: 'POST', body: JSON.stringify({ paused: !paused }) });
      await loadStatus();
      toast(!paused ? tr('paused') : tr('yes'));
    } catch (e) { toast(e.message); }
  });

  qs('#btn-kill').addEventListener('click', async () => {
    try {
      await api('/api/kill', { method: 'POST', body: '{}' });
      await loadStatus();
      toast('OK');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-rescan').addEventListener('click', async () => {
    try {
      await api('/api/envs/rescan', { method: 'POST', body: '{}' });
      await loadEnvs();
      toast('OK');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-venv-create').addEventListener('click', async () => {
    const wsId = qs('#venv-ws-id').value.trim();
    if (!wsId) return toast('Enter workspace ID');
    try {
      await api('/api/envs/venv', { method: 'POST', body: JSON.stringify({ workspace_id: wsId, reset: false }) });
      toast('OK');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-venv-reset').addEventListener('click', async () => {
    const wsId = qs('#venv-ws-id').value.trim();
    if (!wsId) return toast('Enter workspace ID');
    try {
      await api('/api/envs/venv', { method: 'POST', body: JSON.stringify({ workspace_id: wsId, reset: true }) });
      toast('OK');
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
      toast('OK');
    } catch (e) { toast(e.message); }
  });

  qs('#btn-gc').addEventListener('click', async () => {
    try {
      const r = await api('/api/gc', { method: 'POST', body: '{}' });
      toast('GC: ' + ((r.purged_job_ids || []).length));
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
      toast('OK');
      await loadStatus();
    } catch (e) { toast(e.message); }
  });

  qs('#btn-refresh-logs').addEventListener('click', loadLogs);

  applyI18n();
  loadStatus();
  setInterval(() => { if (lastEnrolled) loadStatus(); }, 3000);
})();
