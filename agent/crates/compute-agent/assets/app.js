(function () {
  const qs = (s) => document.querySelector(s);
  const qsa = (s) => document.querySelectorAll(s);

  let paused = false;
  let lang = localStorage.getItem('if-compute-lang') || 'zh-CN';
  let theme = localStorage.getItem('if-compute-theme') || (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
  let wizStep = 1;
  let lastEnrolled = false;
  let activeTab = 'overview';
  let rawLogLines = [];

  const I18N = {
    'zh-CN': {
      'tabs.overview': '概览', 'tabs.envs': '环境', 'tabs.policy': '存储与策略', 'tabs.logs': '日志',
      'wizard.title': '计算节点安装向导',
      'wizard.step1Short': '环境', 'wizard.step2Short': '连接', 'wizard.step3Short': '安装',
      'wizard.step1Title': '硬件与环境检测', 'wizard.step2Title': '接入主控配置', 'wizard.step3Title': '安装选项',
      'wizard.masterUrl': '主控地址', 'wizard.authCode': '计算节点授权码',
      'wizard.nodeName': '节点名称（可选）', 'wizard.nodeNameShort': '节点名称', 'wizard.dataRoot': '数据目录',
      'wizard.installBin': '安装到标准用户目录',
      'wizard.installBinDesc': '将可执行文件复制到系统用户目录，便于托盘常驻与升级。',
      'wizard.autostart': '开机登录自动启动',
      'wizard.autostartDesc': '登录桌面后自动在后台启动节点守护进程与托盘图标。',
      'wizard.next': '下一步', 'wizard.prev': '上一步', 'wizard.submit': '安装并接入 InfoFlow',
      'overview.master': '主控连接', 'overview.gpus': 'GPU 监控', 'overview.activeJobs': '活动任务',
      'labels.status': '状态', 'labels.master': '主控', 'labels.nodeId': '节点 ID', 'labels.accepting': '接收任务',
      'labels.host': '主机', 'labels.gpu': 'GPU', 'labels.vram': '显存', 'labels.memory': '内存',
      'labels.disk': '可用磁盘', 'labels.activeJobs': '运行中任务',
      'actions.rescan': '重新扫描', 'actions.kill': '终止活动任务', 'actions.refresh': '刷新', 'actions.copy': '复制', 'actions.remove': '移除',
      'envs.title': '已检测环境', 'envs.colId': 'ID', 'envs.colKind': '类型', 'envs.colVersion': '版本',
      'envs.colAccess': '权限', 'envs.colPath': '路径',
      'envs.venvTitle': '工作空间隔离 venv', 'envs.wsPlaceholder': '输入工作空间 ID',
      'envs.ensure': '创建 / 检查', 'envs.reset': '重建',
      'envs.accessIsolated': '隔离 venv', 'envs.accessReadOnly': '只读宿主机', 'envs.accessMatlab': 'MATLAB',
      'policy.title': '存储与调度策略', 'policy.maxConc': '最大并发', 'policy.gcDays': 'GC 保留天数',
      'policy.gcWm': '磁盘水位 (%)', 'policy.maxBundle': '最大压缩包 (MB)',
      'policy.sharedDirsTitle': '公共只读数据目录', 'policy.addSharedDir': '添加目录',
      'policy.noSharedDirs': '未配置共享目录',
      'policy.save': '保存策略', 'policy.gcNow': '立即清理', 'policy.reenroll': '重新接入主控', 'policy.enrollBtn': '接入',
      'policy.wsIdPlaceholder': '工作空间 ID', 'policy.aliasPlaceholder': '别名 (如 datasets)', 'policy.pathPlaceholder': '本地绝对路径',
      'logs.filterPlaceholder': '筛选日志...', 'logs.autoRefresh': '自动刷新',
      online: '在线', offline: '离线', notEnrolled: '未接入', paused: '已暂停', accepting: '正常接单',
      busy: '运行中', pause: '暂停接单', resume: '恢复接单',
      noGpu: '未检测到 NVIDIA GPU', noJobs: '暂无运行中任务', noLogs: '暂无日志',
      reqFields: '请填写主控地址和授权码', reqWsId: '请输入工作空间 ID',
      installed: '安装并接入成功', saved: '已保存', rescanned: '环境已刷新', killed: '已发送终止信号',
      copied: '已复制日志', venvOk: '隔离环境已就绪', reenrolled: '已重新接入主控',
      gcDone: '清理完成，已移除任务数：', statusErr: '状态读取失败：',
      defaultName: '主机名（默认）',
    },
    en: {
      'tabs.overview': 'Overview', 'tabs.envs': 'Environments', 'tabs.policy': 'Storage & Policy', 'tabs.logs': 'Logs',
      'wizard.title': 'Compute Node Setup',
      'wizard.step1Short': 'Check', 'wizard.step2Short': 'Connect', 'wizard.step3Short': 'Install',
      'wizard.step1Title': 'Hardware & Environment Check', 'wizard.step2Title': 'Master Connection', 'wizard.step3Title': 'Install Options',
      'wizard.masterUrl': 'Master URL', 'wizard.authCode': 'Compute Auth Code',
      'wizard.nodeName': 'Node Name (optional)', 'wizard.nodeNameShort': 'Node Name', 'wizard.dataRoot': 'Data Root',
      'wizard.installBin': 'Install to standard user directory',
      'wizard.installBinDesc': 'Copy the binary to your user folder for tray persistence and upgrades.',
      'wizard.autostart': 'Start automatically on login',
      'wizard.autostartDesc': 'Launch the daemon and tray icon automatically when you sign in.',
      'wizard.next': 'Next', 'wizard.prev': 'Back', 'wizard.submit': 'Install & Connect',
      'overview.master': 'Master Connection', 'overview.gpus': 'GPUs', 'overview.activeJobs': 'Active Jobs',
      'labels.status': 'Status', 'labels.master': 'Master', 'labels.nodeId': 'Node ID', 'labels.accepting': 'Accepting',
      'labels.host': 'Host', 'labels.gpu': 'GPU', 'labels.vram': 'VRAM', 'labels.memory': 'Memory',
      'labels.disk': 'Disk Free', 'labels.activeJobs': 'Active Jobs',
      'actions.rescan': 'Rescan', 'actions.kill': 'Kill Active', 'actions.refresh': 'Refresh', 'actions.copy': 'Copy', 'actions.remove': 'Remove',
      'envs.title': 'Detected Environments', 'envs.colId': 'ID', 'envs.colKind': 'Kind', 'envs.colVersion': 'Version',
      'envs.colAccess': 'Access', 'envs.colPath': 'Path',
      'envs.venvTitle': 'Workspace Isolated venv', 'envs.wsPlaceholder': 'Workspace ID',
      'envs.ensure': 'Create / Check', 'envs.reset': 'Reset',
      'envs.accessIsolated': 'Isolated venv', 'envs.accessReadOnly': 'Read-only host', 'envs.accessMatlab': 'MATLAB',
      'policy.title': 'Storage & Scheduler Policy', 'policy.maxConc': 'Max Concurrency', 'policy.gcDays': 'GC Retention (days)',
      'policy.gcWm': 'Disk Watermark (%)', 'policy.maxBundle': 'Max Bundle (MB)',
      'policy.sharedDirsTitle': 'Read-Only Shared Data Dirs', 'policy.addSharedDir': 'Add Dir',
      'policy.noSharedDirs': 'No shared directories configured',
      'policy.save': 'Save Policy', 'policy.gcNow': 'Run GC Now', 'policy.reenroll': 'Re-enroll Master', 'policy.enrollBtn': 'Enroll',
      'policy.wsIdPlaceholder': 'Workspace ID', 'policy.aliasPlaceholder': 'Alias (e.g. datasets)', 'policy.pathPlaceholder': 'Absolute local path',
      'logs.filterPlaceholder': 'Filter logs...', 'logs.autoRefresh': 'Auto-refresh',
      online: 'Online', offline: 'Offline', notEnrolled: 'Not enrolled', paused: 'Paused', accepting: 'Accepting',
      busy: 'Running', pause: 'Pause', resume: 'Resume',
      noGpu: 'No NVIDIA GPU detected', noJobs: 'No active jobs', noLogs: 'No logs yet',
      reqFields: 'Master URL and auth code are required', reqWsId: 'Please enter a workspace ID',
      installed: 'Installed & connected', saved: 'Saved', rescanned: 'Environments rescanned', killed: 'Kill signal sent',
      copied: 'Logs copied', venvOk: 'Workspace venv ready', reenrolled: 'Re-enrolled to master',
      gcDone: 'GC complete, purged jobs: ', statusErr: 'Status error: ',
      defaultName: 'Hostname (default)',
    },
  };

  function tr(key) {
    return (I18N[lang] && I18N[lang][key]) || I18N.en[key] || key;
  }

  function applyTheme() {
    document.documentElement.setAttribute('data-theme', theme);
  }

  function toggleTheme() {
    theme = theme === 'dark' ? 'light' : 'dark';
    localStorage.setItem('if-compute-theme', theme);
    applyTheme();
  }

  function applyI18n() {
    document.documentElement.lang = lang;
    qsa('[data-i18n]').forEach((el) => { el.textContent = tr(el.dataset.i18n); });
    qsa('[data-i18n-placeholder]').forEach((el) => { el.placeholder = tr(el.dataset.i18nPlaceholder); });
    const langBtnLabel = lang === 'zh-CN' ? 'EN' : '中文';
    qs('#btn-lang').textContent = langBtnLabel;
    qs('#wiz-btn-lang').textContent = langBtnLabel;
    qs('#btn-pause').textContent = paused ? tr('resume') : tr('pause');
  }

  function shortVersion(ver) {
    if (!ver) return '';
    return String(ver).replace(/\s*\([^)]*\)\s*/g, '').replace(/^uv\s+/i, '').replace(/^Python\s+/i, '').trim();
  }

  function envBadgeClass(env) {
    const k = String(env.kind || '').toLowerCase();
    if (k === 'matlab') return 'warning';
    if (k === 'venv' && !env.read_only) return 'success';
    if (k === 'conda' || k === 'mamba' || env.read_only) return 'info';
    return 'neutral';
  }

  function envAccessLabel(env) {
    const k = String(env.kind || '').toLowerCase();
    if (k === 'matlab') return tr('envs.accessMatlab');
    if (env.read_only) return tr('envs.accessReadOnly');
    return tr('envs.accessIsolated');
  }

  function barTone(pct) {
    if (pct >= 90) return 'danger';
    if (pct >= 75) return 'warn';
    return 'ok';
  }

  function fmtBytes(n) {
    if (!n || n <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let i = 0;
    let v = n;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return v.toFixed(1) + ' ' + units[i];
  }

  function toast(msg, isErr) {
    const el = qs('#toast');
    el.textContent = msg;
    el.classList.toggle('err', !!isErr);
    el.hidden = false;
    clearTimeout(toast._t);
    toast._t = setTimeout(() => { el.hidden = true; }, 3200);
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

  function setWizardStep(step) {
    wizStep = step;
    qsa('.wizard-pane').forEach((p) => p.classList.toggle('active', Number(p.dataset.pane) === step));
    qsa('.step-item').forEach((s) => {
      const n = Number(s.dataset.step);
      s.classList.toggle('active', n === step);
      s.classList.toggle('done', n < step);
    });
    if (step === 3) {
      qs('#wiz-sum-master').textContent = qs('#wiz-master').value.trim() || '—';
      qs('#wiz-sum-name').textContent = qs('#wiz-name').value.trim() || tr('defaultName');
      qs('#wiz-sum-root').textContent = qs('#wiz-data-root').value.trim() || '—';
    }
  }

  qs('#btn-theme').addEventListener('click', toggleTheme);
  qs('#wiz-btn-theme').addEventListener('click', toggleTheme);
  function toggleLang() {
    lang = lang === 'zh-CN' ? 'en' : 'zh-CN';
    localStorage.setItem('if-compute-lang', lang);
    applyI18n();
    loadStatus();
    if (activeTab === 'envs') loadEnvs();
    if (activeTab === 'logs') renderLogs();
  }
  qs('#btn-lang').addEventListener('click', toggleLang);
  qs('#wiz-btn-lang').addEventListener('click', toggleLang);

  qs('#wiz-toggle-code').addEventListener('click', () => {
    const inp = qs('#wiz-code');
    inp.type = inp.type === 'password' ? 'text' : 'password';
  });

  qsa('.nav-item').forEach((btn) => {
    btn.addEventListener('click', () => {
      activeTab = btn.dataset.tab;
      qsa('.nav-item').forEach((b) => {
        const active = b === btn;
        b.classList.toggle('active', active);
        b.setAttribute('aria-selected', active ? 'true' : 'false');
      });
      qsa('.panel').forEach((p) => p.classList.remove('active'));
      qs('#tab-' + activeTab).classList.add('active');
      if (activeTab === 'envs') loadEnvs();
      if (activeTab === 'policy') loadConfig();
      if (activeTab === 'logs') loadLogs();
    });
  });

  async function loadWizardEnvs() {
    try {
      const data = await api('/api/envs');
      const wrap = qs('#wiz-envs');
      wrap.textContent = '';
      (data.envs || []).forEach((env) => {
        const chip = document.createElement('span');
        chip.className = 'chip ' + envBadgeClass(env);
        const sv = shortVersion(env.version);
        chip.textContent = sv ? `${env.name} ${sv}` : env.name;
        if (env.path) chip.title = env.path;
        wrap.appendChild(chip);
      });
    } catch (e) {
      toast(e.message, true);
    }
  }

  function renderGpus(gpus) {
    const gpuEl = qs('#gpu-list');
    qs('#gpu-count').textContent = gpus.length ? String(gpus.length) : '';
    gpuEl.textContent = '';
    if (!gpus.length) {
      const empty = document.createElement('div');
      empty.className = 'empty-inline muted';
      empty.textContent = tr('noGpu');
      gpuEl.appendChild(empty);
      return;
    }
    gpus.forEach((g) => {
      const memPct = g.mem_total_mb > 0 ? Math.round((g.mem_used_mb / g.mem_total_mb) * 100) : 0;
      const utilPct = Math.round(Math.min(100, Math.max(0, g.util_percent || 0)));

      const card = document.createElement('div');
      card.className = 'gpu-card';

      const head = document.createElement('div');
      head.className = 'gpu-card-head';
      const name = document.createElement('span');
      name.className = 'gpu-name truncate';
      name.textContent = `#${g.index} ${g.name}`;
      const pills = document.createElement('div');
      pills.className = 'gpu-pills';
      const tempPill = document.createElement('span');
      tempPill.className = 'badge neutral mono';
      tempPill.textContent = `${g.temp_c || 0}°C`;
      pills.appendChild(tempPill);
      if (g.power_w > 0) {
        const pwrPill = document.createElement('span');
        pwrPill.className = 'badge neutral mono';
        pwrPill.textContent = `${Math.round(g.power_w)}W`;
        pills.appendChild(pwrPill);
      }
      head.append(name, pills);

      const m1 = document.createElement('div');
      m1.className = 'gpu-metric';
      const m1r = document.createElement('div');
      m1r.className = 'gpu-metric-row';
      const m1l = document.createElement('span');
      m1l.textContent = tr('labels.gpu');
      const m1v = document.createElement('span');
      m1v.className = 'mono';
      m1v.textContent = `${utilPct}%`;
      m1r.append(m1l, m1v);
      const b1 = document.createElement('div');
      b1.className = 'bar';
      const f1 = document.createElement('span');
      f1.className = barTone(utilPct);
      f1.style.width = utilPct + '%';
      b1.appendChild(f1);
      m1.append(m1r, b1);

      const m2 = document.createElement('div');
      m2.className = 'gpu-metric';
      const m2r = document.createElement('div');
      m2r.className = 'gpu-metric-row';
      const m2l = document.createElement('span');
      m2l.textContent = tr('labels.vram');
      const m2v = document.createElement('span');
      m2v.className = 'mono';
      m2v.textContent = `${g.mem_used_mb} / ${g.mem_total_mb} MiB (${memPct}%)`;
      m2r.append(m2l, m2v);
      const b2 = document.createElement('div');
      b2.className = 'bar';
      const f2 = document.createElement('span');
      f2.className = barTone(memPct);
      f2.style.width = Math.min(100, memPct) + '%';
      b2.appendChild(f2);
      m2.append(m2r, b2);

      card.append(head, m1, m2);
      gpuEl.appendChild(card);
    });
  }

  async function loadStatus() {
    try {
      const s = await api('/api/status');
      const enrolled = !!s.enrolled;
      lastEnrolled = enrolled;
      paused = !!s.paused;

      qs('#wizard-shell').hidden = enrolled;
      qs('#dashboard-shell').hidden = !enrolled;

      const verText = 'v' + (s.version || '');
      qs('#agent-version').textContent = verText;
      qs('#wiz-version').textContent = verText;

      const jobs = s.active_jobs || [];
      const dot = qs('#conn-dot');
      const stateClass = paused ? 'paused' : (jobs.length > 0 ? 'busy' : (s.connected ? 'online' : ''));
      dot.className = 'dot ' + stateClass;
      qs('#sidebar-status-text').textContent = paused ? tr('paused') : (jobs.length > 0 ? `${tr('busy')} (${jobs.length})` : (s.connected ? tr('online') : tr('offline')));

      qs('#st-conn').textContent = s.connected ? tr('online') : tr('offline');
      qs('#st-master').textContent = s.master_url || tr('notEnrolled');
      qs('#st-node-id').textContent = s.node_id ? s.node_id.slice(0, 13) + '…' : '—';
      qs('#st-node-id').title = s.node_id || '';
      qs('#st-paused').textContent = paused ? tr('paused') : tr('accepting');
      qs('#btn-pause').textContent = paused ? tr('resume') : tr('pause');
      qs('#st-host').textContent = s.hostname || '—';
      qs('#st-mem').textContent = fmtBytes(s.mem_used_bytes) + ' / ' + fmtBytes(s.mem_total_bytes);
      const memPct = s.mem_total_bytes > 0 ? Math.min(100, Math.round((s.mem_used_bytes / s.mem_total_bytes) * 100)) : 0;
      const memBar = qs('#st-mem-bar');
      memBar.className = barTone(memPct);
      memBar.style.width = memPct + '%';

      qs('#st-disk').textContent = fmtBytes(s.disk_free_bytes);
      qs('#st-data-root').textContent = s.data_root || '—';
      qs('#st-data-root').title = s.data_root || '';
      qs('#st-active-count').textContent = String(jobs.length);

      const gpus = s.gpus || [];
      if (!enrolled) {
        qs('#wiz-host').textContent = s.hostname || '—';
        qs('#wiz-gpu').textContent = gpus.length ? gpus.map((g) => `${g.name}`).join(', ') : tr('noGpu');
        qs('#wiz-mem').textContent = fmtBytes(s.mem_total_bytes);
        qs('#wiz-disk').textContent = fmtBytes(s.disk_free_bytes);
        if (!qs('#wiz-data-root').value && s.data_root) qs('#wiz-data-root').value = s.data_root;
        if (!qs('#wiz-envs').childElementCount) loadWizardEnvs();
        return;
      }

      renderGpus(gpus);

      const jobsEl = qs('#active-jobs');
      jobsEl.textContent = '';
      if (!jobs.length) {
        jobsEl.className = 'empty-inline muted';
        jobsEl.textContent = tr('noJobs');
      } else {
        jobsEl.className = '';
        jobs.forEach((j) => {
          const row = document.createElement('div');
          row.className = 'job-row';
          const left = document.createElement('span');
          left.textContent = j.name || j.job_id;
          const right = document.createElement('div');
          right.style.display = 'flex';
          right.style.alignItems = 'center';
          right.style.gap = '8px';
          const st = document.createElement('span');
          st.className = 'badge info';
          st.textContent = j.status;
          const id = document.createElement('span');
          id.className = 'mono muted';
          id.textContent = String(j.job_id || '').slice(0, 8);
          right.append(st, id);
          row.append(left, right);
          jobsEl.appendChild(row);
        });
      }
    } catch (e) {
      toast(tr('statusErr') + e.message, true);
    }
  }

  qs('#wiz-rescan').addEventListener('click', async () => {
    try {
      await api('/api/envs/rescan', { method: 'POST', body: '{}' });
      await loadWizardEnvs();
      toast(tr('rescanned'));
    } catch (e) { toast(e.message, true); }
  });
  qs('#wiz-next-1').addEventListener('click', () => setWizardStep(2));
  qs('#wiz-prev-2').addEventListener('click', () => setWizardStep(1));
  qs('#wiz-next-2').addEventListener('click', () => {
    const errEl = qs('#wiz-step2-error');
    if (!qs('#wiz-master').value.trim() || !qs('#wiz-code').value.trim()) {
      errEl.textContent = tr('reqFields');
      errEl.hidden = false;
      return;
    }
    errEl.hidden = true;
    setWizardStep(3);
  });
  qs('#wiz-prev-3').addEventListener('click', () => setWizardStep(2));
  qs('#wiz-submit').addEventListener('click', async () => {
    const errBox = qs('#wiz-error');
    errBox.hidden = true;
    const btn = qs('#wiz-submit');
    const spin = qs('#wiz-spinner');
    btn.disabled = true;
    spin.hidden = false;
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
      spin.hidden = true;
    }
  });

  async function loadEnvs() {
    try {
      const data = await api('/api/envs');
      const tbody = qs('#env-tbody');
      tbody.textContent = '';
      (data.envs || []).forEach((env) => {
        const row = document.createElement('tr');

        const tdId = document.createElement('td');
        tdId.className = 'mono';
        tdId.textContent = env.id;

        const tdKind = document.createElement('td');
        tdKind.textContent = env.kind;

        const tdVer = document.createElement('td');
        tdVer.className = 'mono';
        tdVer.textContent = shortVersion(env.version) || '—';
        if (env.version) tdVer.title = env.version;

        const tdAcc = document.createElement('td');
        const badge = document.createElement('span');
        badge.className = 'badge ' + envBadgeClass(env);
        badge.textContent = envAccessLabel(env);
        tdAcc.appendChild(badge);

        const tdPath = document.createElement('td');
        tdPath.className = 'path-cell mono';
        tdPath.textContent = env.path || '—';
        if (env.path) tdPath.title = env.path;

        row.append(tdId, tdKind, tdVer, tdAcc, tdPath);
        tbody.appendChild(row);
      });
    } catch (e) { toast(e.message, true); }
  }

  function updateSharedDirsEmpty() {
    qs('#shared-dirs-empty').hidden = qs('#shared-dirs-list').childElementCount > 0;
  }

  function addSharedDirRow(wsId, alias, path) {
    const list = qs('#shared-dirs-list');
    const row = document.createElement('div');
    row.className = 'shared-dir-row';

    const inWs = document.createElement('input');
    inWs.type = 'text';
    inWs.className = 'mono';
    inWs.dataset.role = 'ws';
    inWs.placeholder = tr('policy.wsIdPlaceholder');
    inWs.value = wsId || '';

    const inAlias = document.createElement('input');
    inAlias.type = 'text';
    inAlias.className = 'mono';
    inAlias.dataset.role = 'alias';
    inAlias.placeholder = tr('policy.aliasPlaceholder');
    inAlias.value = alias || '';

    const inPath = document.createElement('input');
    inPath.type = 'text';
    inPath.className = 'mono';
    inPath.dataset.role = 'path';
    inPath.placeholder = tr('policy.pathPlaceholder');
    inPath.value = path || '';

    const rm = document.createElement('button');
    rm.type = 'button';
    rm.className = 'btn btn-sm danger-outline';
    rm.textContent = tr('actions.remove');
    rm.addEventListener('click', () => {
      row.remove();
      updateSharedDirsEmpty();
    });

    row.append(inWs, inAlias, inPath, rm);
    list.appendChild(row);
    updateSharedDirsEmpty();
  }

  function collectSharedDirsMap() {
    const map = {};
    qsa('#shared-dirs-list .shared-dir-row').forEach((row) => {
      const ws = row.querySelector('[data-role="ws"]').value.trim();
      const alias = row.querySelector('[data-role="alias"]').value.trim();
      const path = row.querySelector('[data-role="path"]').value.trim();
      if (!ws || !alias || !path) return;
      if (!map[ws]) map[ws] = [];
      map[ws].push({ alias, path });
    });
    return map;
  }

  qs('#btn-add-shared-dir').addEventListener('click', () => addSharedDirRow('', '', ''));

  async function loadConfig() {
    try {
      const c = await api('/api/config');
      qs('#cfg-data-root').value = c.data_root || '';
      qs('#cfg-max-conc').value = c.global_max_concurrency || 1;
      qs('#cfg-gc-days').value = c.gc_retention_days || 30;
      qs('#cfg-gc-wm').value = c.gc_disk_high_watermark_pct || 85;
      qs('#cfg-max-bundle').value = c.max_bundle_mb || 1024;
      qs('#enroll-master').value = c.master_url || '';

      const list = qs('#shared-dirs-list');
      list.textContent = '';
      const map = c.shared_data_dirs || {};
      Object.keys(map).forEach((ws) => {
        (map[ws] || []).forEach((d) => addSharedDirRow(ws, d.alias, d.path));
      });
      updateSharedDirsEmpty();
    } catch (e) { toast(e.message, true); }
  }

  function renderLogs() {
    const filter = qs('#log-filter').value.trim().toLowerCase();
    const lines = filter
      ? rawLogLines.filter((l) => l.toLowerCase().includes(filter))
      : rawLogLines;
    qs('#logs-pre').textContent = lines.length ? lines.join('\n') : tr('noLogs');
  }

  async function loadLogs() {
    try {
      const data = await api('/api/logs');
      rawLogLines = data.lines || [];
      renderLogs();
    } catch (e) { toast(e.message, true); }
  }

  qs('#log-filter').addEventListener('input', renderLogs);
  qs('#btn-copy-logs').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(qs('#logs-pre').textContent || '');
      toast(tr('copied'));
    } catch {
      toast('Copy failed', true);
    }
  });
  qs('#btn-refresh-logs').addEventListener('click', loadLogs);

  qs('#btn-pause').addEventListener('click', async () => {
    try {
      await api('/api/pause', { method: 'POST', body: JSON.stringify({ paused: !paused }) });
      await loadStatus();
      toast(paused ? tr('paused') : tr('accepting'));
    } catch (e) { toast(e.message, true); }
  });

  qs('#btn-kill').addEventListener('click', async () => {
    try {
      await api('/api/kill', { method: 'POST', body: '{}' });
      await loadStatus();
      toast(tr('killed'));
    } catch (e) { toast(e.message, true); }
  });

  qs('#btn-rescan').addEventListener('click', async () => {
    try {
      await api('/api/envs/rescan', { method: 'POST', body: '{}' });
      await loadEnvs();
      toast(tr('rescanned'));
    } catch (e) { toast(e.message, true); }
  });

  qs('#btn-venv-create').addEventListener('click', async () => {
    const wsId = qs('#venv-ws-id').value.trim();
    if (!wsId) return toast(tr('reqWsId'), true);
    try {
      await api('/api/envs/venv', { method: 'POST', body: JSON.stringify({ workspace_id: wsId, reset: false }) });
      toast(tr('venvOk'));
    } catch (e) { toast(e.message, true); }
  });

  qs('#btn-venv-reset').addEventListener('click', async () => {
    const wsId = qs('#venv-ws-id').value.trim();
    if (!wsId) return toast(tr('reqWsId'), true);
    try {
      await api('/api/envs/venv', { method: 'POST', body: JSON.stringify({ workspace_id: wsId, reset: true }) });
      toast(tr('venvOk'));
    } catch (e) { toast(e.message, true); }
  });

  qs('#cfg-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      await api('/api/config', {
        method: 'POST',
        body: JSON.stringify({
          data_root: qs('#cfg-data-root').value.trim(),
          global_max_concurrency: Number(qs('#cfg-max-conc').value),
          gc_retention_days: Number(qs('#cfg-gc-days').value),
          gc_disk_high_watermark_pct: Number(qs('#cfg-gc-wm').value),
          max_bundle_mb: Number(qs('#cfg-max-bundle').value),
          shared_data_dirs: collectSharedDirsMap(),
        }),
      });
      toast(tr('saved'));
    } catch (e) { toast(e.message, true); }
  });

  qs('#btn-gc').addEventListener('click', async () => {
    try {
      const r = await api('/api/gc', { method: 'POST', body: '{}' });
      toast(tr('gcDone') + ((r.purged_job_ids || []).length));
    } catch (e) { toast(e.message, true); }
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
      toast(tr('reenrolled'));
      await loadStatus();
    } catch (e) { toast(e.message, true); }
  });

  applyTheme();
  applyI18n();
  loadStatus();
  setInterval(() => {
    if (!lastEnrolled) return;
    loadStatus();
    if (activeTab === 'logs' && qs('#log-auto-refresh').checked) loadLogs();
  }, 3000);
})();
