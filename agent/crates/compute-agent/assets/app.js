(function () {
  const qs = (s) => document.querySelector(s);
  const qsa = (s) => document.querySelectorAll(s);
  const SVG_NS = 'http://www.w3.org/2000/svg';
  const SPARK_MAX = 60;
  const OTA_STEPS = ['checking', 'downloading', 'verifying', 'smoke_test', 'replacing', 'restarting'];

  let paused = false;
  let lang = localStorage.getItem('if-compute-lang') || 'zh-CN';
  let theme = localStorage.getItem('if-compute-theme') || (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
  let lastEnrolled = false;
  let activeTab = 'overview';
  let rawLogLines = [];
  let cachedEnvs = [];
  let cachedEnvNameOverrides = {};
  let renamingEnvId = '';
  let envKindFilter = 'all';
  let logLevelFilter = 'all';
  let currentMasterUrl = '';
  let currentNodeId = '';
  let currentDataRoot = '';
  let selectedUploadFile = null;
  let updatePollingTimer = null;
  let wasRestarting = false;
  let confirmCallback = null;
  let chartSeq = 0;

  const history = {
    cpu: [],
    mem: [],
    gpuUtil: {},
    gpuVram: {},
  };

  const I18N = {
    'zh-CN': {
      'tabs.overview': '概览', 'tabs.envs': '环境', 'tabs.policy': '存储与策略',
      'tabs.updates': '软件更新', 'tabs.logs': '日志',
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
      'overview.gpus': 'GPU 监控', 'overview.activeJobs': '活动任务',
      'overview.runtimeSummary': '环境与版本', 'overview.viewAll': '查看全部 →', 'overview.manageUpdates': '检查更新 →',
      'overview.idleTitle': '当前空闲', 'overview.idleSub': '等待主控调度计算任务',
      'labels.cpu': 'CPU', 'labels.memory': '内存', 'labels.storage': '存储', 'labels.disk': '可用磁盘',
      'labels.host': '主机', 'labels.gpu': 'GPU 算力', 'labels.vram': '显存占用',
      'labels.master': '主控', 'labels.nodeId': '节点', 'labels.scheduler': '任务调度',
      'labels.activeJobs': '运行中任务',
      'actions.rescan': '重新扫描', 'actions.kill': '终止活动任务', 'actions.refresh': '刷新',
      'actions.copy': '复制', 'actions.remove': '移除', 'actions.cancel': '取消', 'actions.confirm': '确认', 'actions.save': '保存',
      'envs.title': '已检测环境', 'envs.filterAll': '全部', 'envs.searchPlaceholder': '搜索环境...',
      'envs.colName': '名称', 'envs.colId': 'ID', 'envs.colKind': '类型', 'envs.colVersion': '版本',
      'envs.colAccess': '权限', 'envs.colPath': '路径',
      'envs.rename': '命名', 'envs.renameTitle': '命名环境',
      'envs.renamePlaceholder': '输入自定义名称（留空恢复默认）',
      'envs.resetName': '恢复默认', 'envs.nameSaved': '环境名称已更新', 'envs.nameReset': '已恢复默认名称',
      'envs.venvTitle': '工作空间隔离 venv', 'envs.wsPlaceholder': '输入工作空间 ID',
      'envs.ensure': '创建 / 检查', 'envs.reset': '重建',
      'envs.accessIsolated': '隔离 venv', 'envs.accessReadOnly': '只读宿主机', 'envs.accessMatlab': 'MATLAB',
      'policy.title': '存储与调度策略', 'policy.diskUsage': '磁盘使用情况',
      'policy.maxConc': '最大并发', 'policy.defaultTimeout': '默认超时 (s)', 'policy.gcDays': 'GC 保留天数',
      'policy.gcWm': '磁盘水位 (%)', 'policy.maxBundle': '最大压缩包 (MB)',
      'policy.allowRemoteEnvTitle': '允许远程管理环境',
      'policy.allowRemoteEnvDesc': '关闭后主控无法切换环境只读状态或创建/删除 Conda 环境。',
      'policy.allowSlicerTitle': '允许作为 OrcaSlicer 切片引擎',
      'policy.allowSlicerDesc': '关闭后主控无法将 3D 切片任务分派到本机。',
      'policy.allowPrinterControlTitle': '允许控制局域网 3D 打印机',
      'policy.allowPrinterControlDesc': '默认关闭。开启后主控可通过本机转发打印机指令与摄像头流。',
      'policy.orcaBin': 'OrcaSlicer 路径（留空自动检测）',
      'policy.installSlicer': '自动安装 OrcaSlicer',
      'policy.slicerReady': '已就绪',
      'policy.slicerMissing': '未安装',
      'policy.slicerInstalling': '安装中',
      'policy.sharedDirsTitle': '公共只读数据目录', 'policy.addSharedDir': '添加目录',
      'policy.noSharedDirs': '未配置共享目录',
      'policy.save': '保存策略', 'policy.gcNow': '立即清理', 'policy.reenroll': '重新接入主控', 'policy.enrollBtn': '接入',
      'policy.wsIdPlaceholder': '工作空间 ID', 'policy.aliasPlaceholder': '别名 (如 datasets)', 'policy.pathPlaceholder': '本地绝对路径',
      'updates.checkNow': '检查更新', 'updates.newVersion': '发现新版本',
      'updates.downloadAndUpdate': '下载并更新', 'updates.progressTitle': '更新进度',
      'updates.stepChecking': '检查', 'updates.stepDownloading': '下载', 'updates.stepVerifying': '校验',
      'updates.stepSmoke': '自检', 'updates.stepReplacing': '替换', 'updates.stepRestarting': '重启',
      'updates.restartingNotice': '正在重启并替换可执行文件，页面将自动重新连接...',
      'updates.autoToggleTitle': '允许远程与自动更新',
      'updates.autoToggleDesc': '关闭后主控无法远程推送升级，仍可在本机手动更新。',
      'updates.manualTitle': '本地安装包手动更新',
      'updates.dropHint': '拖拽 infoflow-compute-agent 二进制到此，或点击选择文件',
      'updates.verifyAndInstall': '验证并安装本地更新包',
      'updates.lastChecked': '上次检查：', 'updates.neverChecked': '尚未检查',
      'updates.stage.idle': '就绪', 'updates.stage.checking': '检查中', 'updates.stage.available': '有可用更新',
      'updates.stage.up_to_date': '已是最新', 'updates.stage.downloading': '下载中', 'updates.stage.verifying': '校验中',
      'updates.stage.smoke_test': '自检中', 'updates.stage.replacing': '替换中', 'updates.stage.restarting': '重启中',
      'updates.stage.failed': '更新失败',
      'updates.confirmTitle': '确认下载并更新？',
      'updates.confirmBody': '节点将下载新版本、校验 SHA-256 并重启进程。确定继续吗？',
      'updates.upToDate': '当前已是最新版本', 'updates.fileTooLarge': '文件超过 128 MiB 限制',
      'updates.uploadAccepted': '验证通过，正在替换并重启...', 'updates.reconnected': '节点已重启并重新连接',
      'logs.all': '全部', 'logs.filterPlaceholder': '筛选日志...',
      'logs.autoRefresh': '自动刷新', 'logs.autoScroll': '自动滚动',
      'killConfirmTitle': '确认终止所有活动任务？',
      'killConfirmBody': '此操作会立即向所有运行中的计算任务发送终止信号。',
      online: '在线', offline: '离线', notEnrolled: '未接入', paused: '已暂停', accepting: '正常接单',
      busy: '运行中', pause: '暂停接单', resume: '恢复接单',
      noGpu: '未检测到 NVIDIA GPU', noJobs: '暂无运行中任务', noLogs: '暂无日志', noEnvs: '无匹配环境',
      reqFields: '请填写主控地址和授权码', reqWsId: '请输入工作空间 ID',
      installed: '安装并接入成功', switchingBg: '已完成固化安装，正在切换至后台常驻服务...', saved: '已保存', rescanned: '环境已刷新', killed: '已发送终止信号',
      jobCancelled: '已取消任务', copied: '已复制', copyFailed: '复制失败',
      venvOk: '隔离环境已就绪', reenrolled: '已重新接入主控',
      gcDone: '清理完成，已移除任务数：', statusErr: '状态读取失败：',
      defaultName: '主机名（默认）', cores: '核', maxConcPrefix: '并发上限 ',
      uptimePrefix: '运行 ', shaPrefix: 'SHA-256: ',
      freeSuffix: ' 可用', usedPrefix: '已用 ', totalPrefix: '共 ',
      autoUpdateOn: '自动更新开', autoUpdateOff: '自动更新关',
    },
    en: {
      'tabs.overview': 'Overview', 'tabs.envs': 'Environments', 'tabs.policy': 'Storage & Policy',
      'tabs.updates': 'Updates', 'tabs.logs': 'Logs',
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
      'overview.gpus': 'GPUs', 'overview.activeJobs': 'Active Jobs',
      'overview.runtimeSummary': 'Runtimes & Version', 'overview.viewAll': 'View all →', 'overview.manageUpdates': 'Check updates →',
      'overview.idleTitle': 'Idle', 'overview.idleSub': 'Waiting for scheduled compute jobs',
      'labels.cpu': 'CPU', 'labels.memory': 'Memory', 'labels.storage': 'Storage', 'labels.disk': 'Disk Free',
      'labels.host': 'Host', 'labels.gpu': 'GPU Compute', 'labels.vram': 'VRAM Usage',
      'labels.master': 'Master', 'labels.nodeId': 'Node', 'labels.scheduler': 'Scheduler',
      'labels.activeJobs': 'Active Jobs',
      'actions.rescan': 'Rescan', 'actions.kill': 'Kill Active', 'actions.refresh': 'Refresh',
      'actions.copy': 'Copy', 'actions.remove': 'Remove', 'actions.cancel': 'Cancel', 'actions.confirm': 'Confirm', 'actions.save': 'Save',
      'envs.title': 'Detected Environments', 'envs.filterAll': 'All', 'envs.searchPlaceholder': 'Search environments...',
      'envs.colName': 'Name', 'envs.colId': 'ID', 'envs.colKind': 'Kind', 'envs.colVersion': 'Version',
      'envs.colAccess': 'Access', 'envs.colPath': 'Path',
      'envs.rename': 'Rename', 'envs.renameTitle': 'Rename Environment',
      'envs.renamePlaceholder': 'Custom display name (blank to reset)',
      'envs.resetName': 'Reset default', 'envs.nameSaved': 'Environment renamed', 'envs.nameReset': 'Default name restored',
      'envs.venvTitle': 'Workspace Isolated venv', 'envs.wsPlaceholder': 'Workspace ID',
      'envs.ensure': 'Create / Check', 'envs.reset': 'Reset',
      'envs.accessIsolated': 'Isolated venv', 'envs.accessReadOnly': 'Read-only host', 'envs.accessMatlab': 'MATLAB',
      'policy.title': 'Storage & Scheduler Policy', 'policy.diskUsage': 'Disk Usage',
      'policy.maxConc': 'Max Concurrency', 'policy.defaultTimeout': 'Default Timeout (s)', 'policy.gcDays': 'GC Retention (days)',
      'policy.gcWm': 'Disk Watermark (%)', 'policy.maxBundle': 'Max Bundle (MB)',
      'policy.allowRemoteEnvTitle': 'Allow Remote Environment Management',
      'policy.allowRemoteEnvDesc': 'When off, Master cannot toggle env read-only or create/delete Conda envs.',
      'policy.allowSlicerTitle': 'Allow as OrcaSlicer Engine',
      'policy.allowSlicerDesc': 'When off, Master cannot dispatch 3D slicing jobs to this host.',
      'policy.allowPrinterControlTitle': 'Allow LAN 3D Printer Control',
      'policy.allowPrinterControlDesc': 'Off by default. When on, Master can relay printer commands and camera streams via this host.',
      'policy.orcaBin': 'OrcaSlicer Path (auto-detect if blank)',
      'policy.installSlicer': 'Install OrcaSlicer',
      'policy.slicerReady': 'Ready',
      'policy.slicerMissing': 'Not installed',
      'policy.slicerInstalling': 'Installing',
      'policy.sharedDirsTitle': 'Read-Only Shared Data Dirs', 'policy.addSharedDir': 'Add Dir',
      'policy.noSharedDirs': 'No shared directories configured',
      'policy.save': 'Save Policy', 'policy.gcNow': 'Run GC Now', 'policy.reenroll': 'Re-enroll Master', 'policy.enrollBtn': 'Enroll',
      'policy.wsIdPlaceholder': 'Workspace ID', 'policy.aliasPlaceholder': 'Alias (e.g. datasets)', 'policy.pathPlaceholder': 'Absolute local path',
      'updates.checkNow': 'Check for Updates', 'updates.newVersion': 'Update Available',
      'updates.downloadAndUpdate': 'Download & Update', 'updates.progressTitle': 'Update Progress',
      'updates.stepChecking': 'Check', 'updates.stepDownloading': 'Download', 'updates.stepVerifying': 'Verify',
      'updates.stepSmoke': 'Smoke Test', 'updates.stepReplacing': 'Replace', 'updates.stepRestarting': 'Restart',
      'updates.restartingNotice': 'Replacing binary and restarting agent. This page will reconnect automatically...',
      'updates.autoToggleTitle': 'Allow Remote & Auto Updates',
      'updates.autoToggleDesc': 'When off, Master cannot push upgrades remotely. Local manual updates still work.',
      'updates.manualTitle': 'Manual Local Binary Update',
      'updates.dropHint': 'Drop infoflow-compute-agent binary here, or click to browse',
      'updates.verifyAndInstall': 'Verify & Install Local Binary',
      'updates.lastChecked': 'Last checked: ', 'updates.neverChecked': 'Never checked',
      'updates.stage.idle': 'Idle', 'updates.stage.checking': 'Checking', 'updates.stage.available': 'Available',
      'updates.stage.up_to_date': 'Up to date', 'updates.stage.downloading': 'Downloading', 'updates.stage.verifying': 'Verifying',
      'updates.stage.smoke_test': 'Smoke test', 'updates.stage.replacing': 'Replacing', 'updates.stage.restarting': 'Restarting',
      'updates.stage.failed': 'Failed',
      'updates.confirmTitle': 'Download and install update?',
      'updates.confirmBody': 'The agent will download the release, verify SHA-256, smoke test, and restart.',
      'updates.upToDate': 'Already up to date', 'updates.fileTooLarge': 'File exceeds 128 MiB limit',
      'updates.uploadAccepted': 'Verified — swapping and restarting...', 'updates.reconnected': 'Agent restarted and reconnected',
      'logs.all': 'All', 'logs.filterPlaceholder': 'Filter logs...',
      'logs.autoRefresh': 'Auto-refresh', 'logs.autoScroll': 'Auto-scroll',
      'killConfirmTitle': 'Kill all active jobs?',
      'killConfirmBody': 'This immediately sends a termination signal to every running job on this node.',
      online: 'Online', offline: 'Offline', notEnrolled: 'Not enrolled', paused: 'Paused', accepting: 'Accepting',
      busy: 'Running', pause: 'Pause', resume: 'Resume',
      noGpu: 'No NVIDIA GPU detected', noJobs: 'No active jobs', noLogs: 'No logs yet', noEnvs: 'No matching environments',
      reqFields: 'Master URL and auth code are required', reqWsId: 'Please enter a workspace ID',
      installed: 'Installed & connected', switchingBg: 'Installed! Switching to background daemon...', saved: 'Saved', rescanned: 'Environments rescanned', killed: 'Kill signal sent',
      jobCancelled: 'Job cancelled', copied: 'Copied', copyFailed: 'Copy failed',
      venvOk: 'Workspace venv ready', reenrolled: 'Re-enrolled to master',
      gcDone: 'GC complete, purged jobs: ', statusErr: 'Status error: ',
      defaultName: 'Hostname (default)', cores: 'cores', maxConcPrefix: 'Max conc ',
      uptimePrefix: 'Up ', shaPrefix: 'SHA-256: ',
      freeSuffix: ' free', usedPrefix: '', totalPrefix: 'Total ',
      autoUpdateOn: 'Auto-update on', autoUpdateOff: 'Auto-update off',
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

  function meterClass(pct, extra) {
    let tone = 'meter-ok';
    if (pct >= 90) tone = 'meter-danger';
    else if (pct >= 75) tone = 'meter-warn';
    return 'meter ' + tone + (extra ? ' ' + extra : '');
  }

  function badgeToneByPct(pct) {
    if (pct >= 90) return 'badge danger mono tabular';
    if (pct >= 75) return 'badge warning mono tabular';
    return 'badge neutral mono tabular';
  }

  function tempBadgeClass(tempC) {
    if (tempC >= 82) return 'badge danger mono tabular';
    if (tempC >= 68) return 'badge warning mono tabular';
    return 'badge success mono tabular';
  }

  function fmtBytes(n) {
    if (!n || n <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let i = 0;
    let v = n;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return v.toFixed(1) + ' ' + units[i];
  }

  function fmtUptime(sec) {
    const s = Math.max(0, Math.floor(sec || 0));
    const d = Math.floor(s / 86400);
    const h = Math.floor((s % 86400) / 3600);
    const m = Math.floor((s % 3600) / 60);
    if (d > 0) return tr('uptimePrefix') + d + 'd ' + h + 'h';
    if (h > 0) return tr('uptimePrefix') + h + 'h ' + m + 'm';
    return tr('uptimePrefix') + m + 'm ' + (s % 60) + 's';
  }

  function shortVersion(ver) {
    if (!ver) return '';
    return String(ver).replace(/\s*\([^)]*\)\s*/g, '').replace(/^uv\s+/i, '').replace(/^Python\s+/i, '').trim();
  }

  function envLabel(env) {
    const sv = shortVersion(env.version);
    if (!sv) return env.name;
    if (String(env.name || '').toLowerCase().includes(sv.toLowerCase())) return env.name;
    return env.name + ' ' + sv;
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

  function pushSample(arr, val) {
    const v = Math.max(0, Math.min(100, Number(val) || 0));
    arr.push(v);
    if (arr.length > SPARK_MAX) arr.shift();
  }

  function buildAreaSvg(samples, toneClass, width, height, showGrid, colorHex) {
    const gradId = 'g-' + toneClass + '-' + (++chartSeq);
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('viewBox', '0 0 ' + width + ' ' + height);
    svg.setAttribute('preserveAspectRatio', 'none');
    svg.setAttribute('class', (showGrid ? 'chart-svg ' : 'spark-svg ') + toneClass);

    const defs = document.createElementNS(SVG_NS, 'defs');
    const lg = document.createElementNS(SVG_NS, 'linearGradient');
    lg.setAttribute('id', gradId);
    lg.setAttribute('x1', '0');
    lg.setAttribute('y1', '0');
    lg.setAttribute('x2', '0');
    lg.setAttribute('y2', '1');
    const stop1 = document.createElementNS(SVG_NS, 'stop');
    stop1.setAttribute('offset', '0%');
    stop1.setAttribute('stop-color', colorHex);
    stop1.setAttribute('stop-opacity', '0.28');
    const stop2 = document.createElementNS(SVG_NS, 'stop');
    stop2.setAttribute('offset', '100%');
    stop2.setAttribute('stop-color', colorHex);
    stop2.setAttribute('stop-opacity', '0.02');
    lg.append(stop1, stop2);
    defs.appendChild(lg);
    svg.appendChild(defs);

    if (showGrid) {
      [0.25, 0.5, 0.75].forEach((ratio) => {
        const y = (height * ratio).toFixed(1);
        const gl = document.createElementNS(SVG_NS, 'line');
        gl.setAttribute('x1', '0');
        gl.setAttribute('y1', y);
        gl.setAttribute('x2', String(width));
        gl.setAttribute('y2', y);
        gl.setAttribute('class', 'chart-grid-line');
        svg.appendChild(gl);
      });
    }

    const pts = samples.length >= 2 ? samples : [samples[0] || 0, samples[0] || 0];
    const step = width / Math.max(1, pts.length - 1);
    const padTop = 3;
    const padBot = 3;
    const usable = height - padTop - padBot;
    const coords = pts.map((v, i) => {
      const x = (i * step).toFixed(1);
      const y = (height - padBot - ((v / 100) * usable)).toFixed(1);
      return x + ',' + y;
    });

    const area = document.createElementNS(SVG_NS, 'polygon');
    area.setAttribute('class', 'spark-area');
    area.setAttribute('fill', 'url(#' + gradId + ')');
    area.setAttribute('points', '0,' + height + ' ' + coords.join(' ') + ' ' + width + ',' + height);

    const line = document.createElementNS(SVG_NS, 'polyline');
    line.setAttribute('class', 'spark-line');
    line.setAttribute('points', coords.join(' '));

    svg.append(area, line);
    return svg;
  }

  function themeColor(varName, fallback) {
    const val = getComputedStyle(document.documentElement).getPropertyValue(varName).trim();
    return val || fallback;
  }

  function toast(msg, isErr) {
    const el = qs('#toast');
    el.textContent = msg;
    el.classList.toggle('err', !!isErr);
    el.hidden = false;
    clearTimeout(toast._t);
    toast._t = setTimeout(() => { el.hidden = true; }, 3200);
  }

  async function copyText(text) {
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      toast(tr('copied'));
    } catch {
      toast(tr('copyFailed'), true);
    }
  }

  function openConfirm(title, body, danger, onOk) {
    qs('#confirm-title').textContent = title;
    qs('#confirm-body').textContent = body;
    const okBtn = qs('#confirm-ok');
    okBtn.className = danger ? 'btn danger' : 'btn primary';
    confirmCallback = onOk;
    qs('#confirm-modal').hidden = false;
  }

  function closeConfirm() {
    qs('#confirm-modal').hidden = true;
    confirmCallback = null;
  }

  qs('#confirm-cancel').addEventListener('click', closeConfirm);
  qs('#confirm-ok').addEventListener('click', async () => {
    const cb = confirmCallback;
    closeConfirm();
    if (cb) await cb();
  });
  qs('#confirm-modal').addEventListener('click', (ev) => {
    if (ev.target === qs('#confirm-modal')) closeConfirm();
  });

  async function api(path, opts) {
    const res = await fetch(path, Object.assign({
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin',
    }, opts || {}));
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
    return data;
  }

  function selectTab(tab) {
    if (!qs('#tab-' + tab)) tab = 'overview';
    activeTab = tab;
    qsa('.nav-item').forEach((b) => {
      const isActive = b.dataset.tab === tab;
      b.classList.toggle('active', isActive);
      b.setAttribute('aria-selected', isActive ? 'true' : 'false');
    });
    qsa('.panel').forEach((p) => p.classList.remove('active'));
    qs('#tab-' + tab).classList.add('active');
    if (tab === 'envs') loadEnvs();
    if (tab === 'policy') loadConfig();
    if (tab === 'updates') loadUpdateStatus();
    if (tab === 'logs') loadLogs();
  }

  function historyPushHash(tab) {
    if (window.history && window.history.replaceState) {
      window.history.replaceState(null, '', '#' + tab);
    }
  }

  function applyHashRoute() {
    const h = (window.location.hash || '').replace(/^#/, '').trim().toLowerCase();
    if (h && qs('#tab-' + h)) selectTab(h);
  }

  window.addEventListener('hashchange', applyHashRoute);

  qsa('.nav-item').forEach((btn) => {
    btn.addEventListener('click', () => {
      const tab = btn.dataset.tab;
      if (window.location.hash !== '#' + tab) historyPushHash(tab);
      selectTab(tab);
    });
  });

  qs('#btn-goto-envs').addEventListener('click', () => {
    historyPushHash('envs');
    selectTab('envs');
  });
  qs('#btn-goto-updates').addEventListener('click', () => {
    historyPushHash('updates');
    selectTab('updates');
  });

  function setWizardStep(step) {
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
    if (activeTab === 'envs') renderEnvsTable();
    if (activeTab === 'updates') loadUpdateStatus();
    if (activeTab === 'logs') renderLogs();
  }
  qs('#btn-lang').addEventListener('click', toggleLang);
  qs('#wiz-btn-lang').addEventListener('click', toggleLang);

  qs('#wiz-toggle-code').addEventListener('click', () => {
    const inp = qs('#wiz-code');
    inp.type = inp.type === 'password' ? 'text' : 'password';
  });
  qs('#btn-copy-master').addEventListener('click', () => copyText(currentMasterUrl));
  qs('#btn-copy-node-id').addEventListener('click', () => copyText(currentNodeId));
  qs('#btn-copy-data-root').addEventListener('click', () => copyText(currentDataRoot));

  function renderEnvChipList(container, envs, limit) {
    container.textContent = '';
    const slice = limit ? envs.slice(0, limit) : envs;
    slice.forEach((env) => {
      const chip = document.createElement('span');
      chip.className = 'chip ' + envBadgeClass(env);
      chip.textContent = envLabel(env);
      if (env.path) chip.title = env.path;
      container.appendChild(chip);
    });
    if (limit && envs.length > limit) {
      const more = document.createElement('span');
      more.className = 'chip neutral mono';
      more.textContent = '+' + (envs.length - limit);
      container.appendChild(more);
    }
  }

  async function loadOverviewEnvs() {
    try {
      const data = await api('/api/envs');
      cachedEnvs = data.envs || [];
      cachedEnvNameOverrides = data.env_name_overrides || {};
      renderEnvChipList(qs('#overview-envs'), cachedEnvs, 10);
      const envsCountBadge = qs('#nav-envs-count');
      envsCountBadge.textContent = String(cachedEnvs.length);
      envsCountBadge.hidden = cachedEnvs.length === 0;
    } catch {
      // silent fallback
    }
  }

  async function loadWizardEnvs() {
    try {
      const data = await api('/api/envs');
      renderEnvChipList(qs('#wiz-envs'), data.envs || [], 0);
    } catch (e) {
      toast(e.message, true);
    }
  }

  function renderGpus(gpus) {
    const gpuEl = qs('#gpu-list');
    qs('#gpu-count').textContent = gpus.length ? (gpus.length + ' GPU') : '0';
    gpuEl.textContent = '';
    if (!gpus.length) {
      const empty = document.createElement('div');
      empty.className = 'idle-box';
      const title = document.createElement('div');
      title.className = 'idle-title';
      title.textContent = tr('noGpu');
      empty.appendChild(title);
      gpuEl.appendChild(empty);
      return;
    }

    const gpuColor = themeColor('--spark-gpu', '#a78bfa');
    const vramColor = themeColor('--spark-vram', '#22d3ee');

    gpus.forEach((g) => {
      const key = String(g.index);
      const memPct = g.mem_total_mb > 0 ? Math.round((g.mem_used_mb / g.mem_total_mb) * 1000) / 10 : 0;
      const utilPct = Math.round(Math.min(100, Math.max(0, g.util_percent || 0)));

      if (!history.gpuUtil[key]) history.gpuUtil[key] = [];
      if (!history.gpuVram[key]) history.gpuVram[key] = [];
      pushSample(history.gpuUtil[key], utilPct);
      pushSample(history.gpuVram[key], memPct);

      const card = document.createElement('div');
      card.className = 'gpu-card';

      const head = document.createElement('div');
      head.className = 'gpu-card-head';
      const name = document.createElement('span');
      name.className = 'gpu-name truncate';
      name.textContent = '#' + g.index + ' ' + g.name;
      const pills = document.createElement('div');
      pills.className = 'gpu-pills';
      const tempVal = Math.round(g.temp_c || 0);
      const tempPill = document.createElement('span');
      tempPill.className = tempBadgeClass(tempVal);
      tempPill.textContent = tempVal + '°C';
      pills.appendChild(tempPill);
      if (g.power_w > 0) {
        const pwrPill = document.createElement('span');
        pwrPill.className = 'badge neutral mono tabular';
        pwrPill.textContent = Math.round(g.power_w) + 'W';
        pills.appendChild(pwrPill);
      }
      head.append(name, pills);

      const grid = document.createElement('div');
      grid.className = 'gpu-metrics-grid';

      // GPU Compute block
      const m1 = document.createElement('div');
      m1.className = 'gpu-metric';
      const m1h = document.createElement('div');
      m1h.className = 'gpu-metric-head';
      const m1l = document.createElement('span');
      m1l.className = 'gpu-metric-label';
      m1l.textContent = tr('labels.gpu');
      const m1v = document.createElement('span');
      m1v.className = 'gpu-metric-val mono tabular';
      m1v.textContent = utilPct + '%';
      m1h.append(m1l, m1v);
      const p1 = document.createElement('progress');
      p1.className = meterClass(utilPct);
      p1.max = 100;
      p1.value = utilPct;
      const c1 = document.createElement('div');
      c1.className = 'chart-slot';
      c1.appendChild(buildAreaSvg(history.gpuUtil[key], 'spark-gpu', 280, 62, true, gpuColor));
      const m1sub = document.createElement('div');
      m1sub.className = 'gpu-metric-sub mono tabular';
      m1sub.textContent = tempVal + '°C' + (g.power_w > 0 ? (' · ' + Math.round(g.power_w) + 'W') : '');
      m1.append(m1h, p1, c1, m1sub);

      // VRAM block
      const m2 = document.createElement('div');
      m2.className = 'gpu-metric';
      const m2h = document.createElement('div');
      m2h.className = 'gpu-metric-head';
      const m2l = document.createElement('span');
      m2l.className = 'gpu-metric-label';
      m2l.textContent = tr('labels.vram');
      const m2v = document.createElement('span');
      m2v.className = 'gpu-metric-val mono tabular';
      m2v.textContent = memPct.toFixed(1) + '%';
      m2h.append(m2l, m2v);
      const p2 = document.createElement('progress');
      p2.className = meterClass(memPct);
      p2.max = 100;
      p2.value = Math.min(100, memPct);
      const c2 = document.createElement('div');
      c2.className = 'chart-slot';
      c2.appendChild(buildAreaSvg(history.gpuVram[key], 'spark-vram', 280, 62, true, vramColor));
      const m2sub = document.createElement('div');
      m2sub.className = 'gpu-metric-sub mono tabular';
      m2sub.textContent = g.mem_used_mb + ' / ' + g.mem_total_mb + ' MiB';
      m2.append(m2h, p2, c2, m2sub);

      grid.append(m1, m2);
      card.append(head, grid);
      gpuEl.appendChild(card);
    });
  }

  function renderUpdateBadge(state) {
    const stage = (state && state.stage) || 'idle';
    const dot = qs('#nav-update-dot');
    if (dot) dot.hidden = stage !== 'available';
    const ovBadge = qs('#overview-upd-badge');
    if (ovBadge) {
      ovBadge.className = stageBadgeClass(stage);
      ovBadge.textContent = tr('updates.stage.' + stage);
    }
  }

  function renderActiveJobs(jobs) {
    const jobsEl = qs('#active-jobs');
    qs('#jobs-badge').textContent = String(jobs.length);
    qs('#btn-kill').disabled = jobs.length === 0;
    jobsEl.textContent = '';

    if (!jobs.length) {
      const box = document.createElement('div');
      box.className = 'idle-box';
      const iconWrap = document.createElement('div');
      iconWrap.className = 'idle-icon';
      const svg = document.createElementNS(SVG_NS, 'svg');
      svg.setAttribute('viewBox', '0 0 24 24');
      svg.setAttribute('width', '16');
      svg.setAttribute('height', '16');
      svg.setAttribute('fill', 'none');
      svg.setAttribute('stroke', 'currentColor');
      svg.setAttribute('stroke-width', '2');
      svg.setAttribute('stroke-linecap', 'round');
      svg.setAttribute('stroke-linejoin', 'round');
      const poly = document.createElementNS(SVG_NS, 'polyline');
      poly.setAttribute('points', '20 6 9 17 4 12');
      svg.appendChild(poly);
      iconWrap.appendChild(svg);

      const title = document.createElement('div');
      title.className = 'idle-title';
      title.textContent = tr('overview.idleTitle');
      const sub = document.createElement('div');
      sub.className = 'idle-sub';
      sub.textContent = tr('overview.idleSub');
      box.append(iconWrap, title, sub);
      jobsEl.appendChild(box);
      return;
    }

    jobs.forEach((j) => {
      const row = document.createElement('div');
      row.className = 'job-row';

      const left = document.createElement('div');
      left.className = 'job-left';
      const name = document.createElement('span');
      name.className = 'job-name truncate';
      name.textContent = j.name || j.job_id;
      const id = document.createElement('span');
      id.className = 'mono muted small';
      id.textContent = j.job_id || '';
      left.append(name, id);

      const right = document.createElement('div');
      right.className = 'job-right';
      const st = document.createElement('span');
      st.className = 'badge info';
      st.textContent = j.status;
      const cancelBtn = document.createElement('button');
      cancelBtn.type = 'button';
      cancelBtn.className = 'btn btn-xs danger-outline';
      cancelBtn.textContent = tr('actions.cancel');
      cancelBtn.addEventListener('click', async () => {
        try {
          await api('/api/jobs/cancel', {
            method: 'POST',
            body: JSON.stringify({ job_id: j.job_id }),
          });
          toast(tr('jobCancelled'));
          loadStatus();
        } catch (e) { toast(e.message, true); }
      });
      right.append(st, cancelBtn);
      row.append(left, right);
      jobsEl.appendChild(row);
    });
  }

  async function loadStatus() {
    try {
      const s = await api('/api/status');
      const enrolled = !!s.enrolled;
      lastEnrolled = enrolled;
      paused = !!s.paused;
      currentMasterUrl = s.master_url || '';
      currentNodeId = s.node_id || '';
      currentDataRoot = s.data_root || '';

      if (wasRestarting) {
        wasRestarting = false;
        stopUpdatePolling();
        toast(tr('updates.reconnected'));
        if (activeTab === 'updates') loadUpdateStatus();
      }

      qs('#wizard-shell').hidden = enrolled;
      qs('#dashboard-shell').hidden = !enrolled;

      const verText = 'v' + (s.version || '');
      qs('#agent-version').textContent = verText;
      qs('#wiz-version').textContent = verText;
      qs('#overview-ver').textContent = verText;

      const envsCountBadge = qs('#nav-envs-count');
      if (typeof s.envs_count === 'number' && s.envs_count > 0) {
        envsCountBadge.textContent = String(s.envs_count);
        envsCountBadge.hidden = false;
      }

      renderUpdateBadge(s.update_status);

      const jobs = s.active_jobs || [];
      const dot = qs('#conn-dot');
      const stateClass = paused ? 'paused' : (jobs.length > 0 ? 'busy' : (s.connected ? 'online' : ''));
      const stateText = paused
        ? tr('paused')
        : (jobs.length > 0 ? (tr('busy') + ' (' + jobs.length + ')') : (s.connected ? tr('online') : tr('offline')));
      dot.className = 'dot ' + stateClass;
      qs('#sidebar-status-text').textContent = stateText;
      qs('#sidebar-uptime').textContent = fmtUptime(s.uptime_sec);

      const heroState = qs('#st-hero-state');
      heroState.textContent = stateText;
      heroState.className = paused ? 'badge warning' : (jobs.length > 0 ? 'badge info' : (s.connected ? 'badge success' : 'badge neutral'));

      qs('#st-host').textContent = s.hostname || '—';
      qs('#st-platform').textContent = (s.os_name || '') + (s.arch ? ('/' + s.arch) : '');
      qs('#st-cpu-model').textContent = s.cpu_model || (s.os_version || '—');
      qs('#st-uptime').textContent = fmtUptime(s.uptime_sec);
      qs('#st-master').textContent = s.master_url || tr('notEnrolled');
      qs('#st-node-id').textContent = s.node_id ? s.node_id.slice(0, 8) : '—';
      qs('#btn-copy-node-id').title = s.node_id || '';
      qs('#st-paused').textContent = paused ? tr('paused') : tr('accepting');
      qs('#st-paused').className = paused ? 'badge warning' : 'badge success';
      qs('#btn-pause').textContent = paused ? tr('resume') : tr('pause');

      const cpuPct = Math.round((Number(s.cpu_percent) || 0) * 10) / 10;
      pushSample(history.cpu, cpuPct);
      qs('#st-cpu-pct').textContent = cpuPct.toFixed(1) + '%';
      qs('#st-cpu-cores').textContent = s.cpu_cores ? (s.cpu_cores + ' ' + tr('cores')) : '—';
      const cpuBar = qs('#st-cpu-bar');
      cpuBar.className = cpuPct >= 90 ? 'meter meter-danger' : (cpuPct >= 75 ? 'meter meter-warn' : 'meter meter-accent');
      cpuBar.value = Math.min(100, cpuPct);
      const cpuSpark = qs('#spark-cpu');
      cpuSpark.textContent = '';
      cpuSpark.appendChild(buildAreaSvg(history.cpu, 'spark-cpu', 220, 34, false, themeColor('--spark-cpu', '#60a5fa')));

      const memPct = s.mem_total_bytes > 0 ? Math.min(100, Math.round((s.mem_used_bytes / s.mem_total_bytes) * 100)) : 0;
      pushSample(history.mem, memPct);
      qs('#st-mem').textContent = (s.mem_used_bytes / (1024 * 1024 * 1024)).toFixed(1) + ' / ' + (s.mem_total_bytes / (1024 * 1024 * 1024)).toFixed(1) + ' GB';
      qs('#st-mem-pct').textContent = memPct + '%';
      const memBar = qs('#st-mem-bar');
      memBar.className = meterClass(memPct);
      memBar.value = memPct;
      const memSpark = qs('#spark-mem');
      memSpark.textContent = '';
      memSpark.appendChild(buildAreaSvg(history.mem, 'spark-mem', 220, 34, false, themeColor('--spark-mem', '#4ade80')));

      const diskTotal = s.disk_total_bytes || 0;
      const diskFree = s.disk_free_bytes || 0;
      const diskUsed = Math.max(0, diskTotal - diskFree);
      const diskPct = diskTotal > 0 ? Math.min(100, Math.round((diskUsed / diskTotal) * 100)) : 0;
      qs('#st-disk').textContent = fmtBytes(diskFree) + tr('freeSuffix');
      const diskBadge = qs('#st-disk-pct');
      diskBadge.textContent = diskTotal > 0 ? (tr('usedPrefix') + diskPct + '%') : '—';
      diskBadge.className = badgeToneByPct(diskPct);
      const diskBar = qs('#st-disk-bar');
      diskBar.className = meterClass(diskPct);
      diskBar.value = diskPct;
      qs('#st-disk-total').textContent = tr('totalPrefix') + fmtBytes(diskTotal);
      qs('#st-data-root').textContent = s.data_root || '—';
      qs('#btn-copy-data-root').title = s.data_root || '';

      const pDiskSummary = qs('#policy-disk-summary');
      const pDiskBar = qs('#policy-disk-bar');
      if (pDiskSummary && pDiskBar) {
        pDiskSummary.textContent = fmtBytes(diskUsed) + ' / ' + fmtBytes(diskTotal) + ' (' + diskPct + '%)';
        pDiskBar.className = meterClass(diskPct, 'meter-lg');
        pDiskBar.value = diskPct;
      }

      const maxConc = Math.max(1, s.global_max_concurrency || 1);
      qs('#st-active-ratio').textContent = jobs.length + ' / ' + maxConc;
      const concBar = qs('#st-conc-bar');
      concBar.value = Math.min(100, Math.round((jobs.length / maxConc) * 100));
      qs('#st-conc-info').textContent = tr('maxConcPrefix') + maxConc;
      const auPill = qs('#st-auto-update-pill');
      auPill.textContent = s.auto_update ? tr('autoUpdateOn') : tr('autoUpdateOff');
      auPill.className = s.auto_update ? 'badge success' : 'badge neutral';

      const gpus = s.gpus || [];
      if (!enrolled) {
        qs('#wiz-host').textContent = s.hostname || '—';
        qs('#wiz-gpu').textContent = gpus.length ? gpus.map((g) => g.name).join(', ') : tr('noGpu');
        qs('#wiz-mem').textContent = fmtBytes(s.mem_total_bytes);
        qs('#wiz-disk').textContent = fmtBytes(diskFree);
        if (!qs('#wiz-data-root').value && s.data_root) qs('#wiz-data-root').value = s.data_root;
        if (!qs('#wiz-envs').childElementCount) loadWizardEnvs();
        return;
      }

      if (!cachedEnvs.length && !qs('#overview-envs').childElementCount) {
        loadOverviewEnvs();
      }
      renderGpus(gpus);
      renderActiveJobs(jobs);
    } catch (e) {
      if (!wasRestarting) {
        toast(tr('statusErr') + e.message, true);
      }
    }
  }

  /* Wizard Actions */
  qs('#wiz-rescan').addEventListener('click', async () => {
    const btn = qs('#wiz-rescan');
    btn.classList.add('spinning');
    try {
      await api('/api/envs/rescan', { method: 'POST', body: '{}' });
      await loadWizardEnvs();
      toast(tr('rescanned'));
    } catch (e) { toast(e.message, true); }
    finally { btn.classList.remove('spinning'); }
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
      const res = await api('/api/setup/install', {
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
      if (res && res.handed_off) {
        toast(tr('switchingBg'));
        let reconnected = false;
        for (let i = 0; i < 25; i++) {
          await new Promise((r) => setTimeout(r, 600));
          try {
            const st = await api('/api/status');
            if (st && st.enrolled) {
              reconnected = true;
              break;
            }
          } catch (_) {
            // Expected while the temporary installer exits and the solidified daemon starts.
          }
        }
        if (reconnected) {
          toast(tr('installed'));
        }
        await loadStatus();
      } else {
        toast(tr('installed'));
        await loadStatus();
      }
    } catch (e) {
      errBox.textContent = e.message;
      errBox.hidden = false;
    } finally {
      btn.disabled = false;
      spin.hidden = true;
    }
  });

  /* Environments */
  function matchesEnvKind(env, filter) {
    if (filter === 'all') return true;
    const k = String(env.kind || '').toLowerCase();
    if (filter === 'python') return k === 'python' || k === 'venv' || k === 'uv';
    if (filter === 'conda') return k === 'conda' || k === 'mamba';
    if (filter === 'matlab') return k === 'matlab';
    return true;
  }

  function getCustomEnvName(envId) {
    if (!envId) return '';
    const target = String(envId).toLowerCase();
    const key = Object.keys(cachedEnvNameOverrides).find((k) => k.toLowerCase() === target);
    return key ? (cachedEnvNameOverrides[key] || '') : '';
  }

  function openRenameEnvModal(env) {
    renamingEnvId = env.id || '';
    const customName = getCustomEnvName(renamingEnvId);
    qs('#env-name-id').textContent = env.id || '—';
    qs('#env-name-id').title = env.id || '';
    const pathRow = qs('#env-name-path-row');
    const pathEl = qs('#env-name-path');
    if (env.path) {
      pathRow.hidden = false;
      pathEl.textContent = env.path;
      pathEl.title = env.path;
    } else {
      pathRow.hidden = true;
    }
    const inp = qs('#env-name-input');
    inp.value = customName || env.name || '';
    qs('#env-name-error').hidden = true;
    qs('#env-name-reset').hidden = !customName;
    qs('#env-name-modal').hidden = false;
    inp.focus();
    inp.select();
  }

  function closeRenameEnvModal() {
    qs('#env-name-modal').hidden = true;
    renamingEnvId = '';
  }

  async function saveEnvName(envId, name) {
    const data = await api('/api/envs/name', {
      method: 'POST',
      body: JSON.stringify({ env_id: envId, name }),
    });
    cachedEnvs = data.envs || [];
    cachedEnvNameOverrides = data.env_name_overrides || {};
    renderEnvChipList(qs('#overview-envs'), cachedEnvs, 10);
    renderEnvsTable();
  }

  qs('#env-name-cancel').addEventListener('click', closeRenameEnvModal);
  qs('#env-name-modal').addEventListener('click', (ev) => {
    if (ev.target === qs('#env-name-modal')) closeRenameEnvModal();
  });
  document.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape' && !qs('#env-name-modal').hidden) {
      closeRenameEnvModal();
    }
  });
  qs('#env-name-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    if (!renamingEnvId) return;
    const errEl = qs('#env-name-error');
    const saveBtn = qs('#env-name-save');
    const resetBtn = qs('#env-name-reset');
    errEl.hidden = true;
    saveBtn.disabled = true;
    resetBtn.disabled = true;
    const nextName = qs('#env-name-input').value.trim();
    try {
      await saveEnvName(renamingEnvId, nextName);
      closeRenameEnvModal();
      toast(nextName ? tr('envs.nameSaved') : tr('envs.nameReset'));
    } catch (e) {
      errEl.textContent = e.message;
      errEl.hidden = false;
    } finally {
      saveBtn.disabled = false;
      resetBtn.disabled = false;
    }
  });
  qs('#env-name-reset').addEventListener('click', async () => {
    if (!renamingEnvId) return;
    const errEl = qs('#env-name-error');
    const saveBtn = qs('#env-name-save');
    const resetBtn = qs('#env-name-reset');
    errEl.hidden = true;
    saveBtn.disabled = true;
    resetBtn.disabled = true;
    try {
      await saveEnvName(renamingEnvId, '');
      closeRenameEnvModal();
      toast(tr('envs.nameReset'));
    } catch (e) {
      errEl.textContent = e.message;
      errEl.hidden = false;
    } finally {
      saveBtn.disabled = false;
      resetBtn.disabled = false;
    }
  });

  function renderEnvsTable() {
    const query = (qs('#env-search').value || '').trim().toLowerCase();
    const tbody = qs('#env-tbody');
    tbody.textContent = '';

    const filtered = cachedEnvs.filter((env) => {
      if (!matchesEnvKind(env, envKindFilter)) return false;
      if (!query) return true;
      const hay = [env.id, env.name, env.kind, env.version, env.path].join(' ').toLowerCase();
      return hay.includes(query);
    });

    if (!filtered.length) {
      const trEl = document.createElement('tr');
      const td = document.createElement('td');
      td.colSpan = 6;
      td.className = 'muted';
      td.textContent = tr('noEnvs');
      trEl.appendChild(td);
      tbody.appendChild(trEl);
      return;
    }

    filtered.forEach((env) => {
      const row = document.createElement('tr');

      const tdName = document.createElement('td');
      const nameWrap = document.createElement('div');
      nameWrap.className = 'env-name-cell';
      const nameSpan = document.createElement('span');
      nameSpan.className = 'env-name-text truncate';
      nameSpan.textContent = env.name || env.id;
      nameSpan.title = env.name || env.id;
      const editBtn = document.createElement('button');
      editBtn.type = 'button';
      editBtn.className = 'btn btn-xs btn-ghost';
      editBtn.textContent = tr('envs.rename');
      editBtn.setAttribute('aria-label', tr('envs.rename') + ' ' + (env.name || env.id));
      editBtn.addEventListener('click', () => openRenameEnvModal(env));
      nameWrap.append(nameSpan, editBtn);
      tdName.appendChild(nameWrap);

      const tdId = document.createElement('td');
      tdId.className = 'mono';
      tdId.textContent = env.id;

      const tdKind = document.createElement('td');
      tdKind.textContent = env.kind;

      const tdVer = document.createElement('td');
      tdVer.className = 'mono tabular';
      tdVer.textContent = shortVersion(env.version) || '—';
      if (env.version) tdVer.title = env.version;

      const tdAcc = document.createElement('td');
      const badge = document.createElement('span');
      badge.className = 'badge ' + envBadgeClass(env);
      badge.textContent = envAccessLabel(env);
      tdAcc.appendChild(badge);

      const tdPath = document.createElement('td');
      const wrap = document.createElement('div');
      wrap.className = 'path-cell-wrap';
      const pathSpan = document.createElement('span');
      pathSpan.className = 'path-text mono';
      pathSpan.textContent = env.path || '—';
      if (env.path) pathSpan.title = env.path;
      wrap.appendChild(pathSpan);
      if (env.path) {
        const copyBtn = document.createElement('button');
        copyBtn.type = 'button';
        copyBtn.className = 'btn btn-xs btn-ghost';
        copyBtn.textContent = tr('actions.copy');
        copyBtn.addEventListener('click', () => copyText(env.path));
        wrap.appendChild(copyBtn);
      }
      tdPath.appendChild(wrap);

      row.append(tdName, tdId, tdKind, tdVer, tdAcc, tdPath);
      tbody.appendChild(row);
    });
  }

  async function loadEnvs() {
    try {
      const data = await api('/api/envs');
      cachedEnvs = data.envs || [];
      cachedEnvNameOverrides = data.env_name_overrides || {};
      const envsCountBadge = qs('#nav-envs-count');
      envsCountBadge.textContent = String(cachedEnvs.length);
      envsCountBadge.hidden = cachedEnvs.length === 0;
      renderEnvChipList(qs('#overview-envs'), cachedEnvs, 10);
      renderEnvsTable();
    } catch (e) { toast(e.message, true); }
  }

  qsa('#env-kind-filters .filter-pill').forEach((pill) => {
    pill.addEventListener('click', () => {
      envKindFilter = pill.dataset.kind;
      qsa('#env-kind-filters .filter-pill').forEach((p) => p.classList.toggle('active', p === pill));
      renderEnvsTable();
    });
  });
  qs('#env-search').addEventListener('input', renderEnvsTable);

  qs('#btn-rescan').addEventListener('click', async () => {
    const btn = qs('#btn-rescan');
    btn.classList.add('spinning');
    btn.disabled = true;
    try {
      const data = await api('/api/envs/rescan', { method: 'POST', body: '{}' });
      cachedEnvs = data.envs || [];
      cachedEnvNameOverrides = data.env_name_overrides || {};
      renderEnvChipList(qs('#overview-envs'), cachedEnvs, 10);
      renderEnvsTable();
      toast(tr('rescanned'));
    } catch (e) { toast(e.message, true); }
    finally {
      btn.classList.remove('spinning');
      btn.disabled = false;
    }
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

  /* Policy & Shared Dirs */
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
      qs('#cfg-default-timeout').value = c.default_timeout_sec || 86400;
      qs('#cfg-gc-days').value = c.gc_retention_days || 30;
      qs('#cfg-gc-wm').value = c.gc_disk_high_watermark_pct || 85;
      qs('#cfg-max-bundle').value = c.max_bundle_mb || 1024;
      qs('#cfg-auto-update').checked = !!c.auto_update;
      qs('#cfg-allow-slicer').checked = c.allow_slicer !== false;
      const allowPrinterEl = qs('#cfg-allow-printer-control');
      if (allowPrinterEl) allowPrinterEl.checked = c.allow_printer_control === true;
      const allowRemoteEnvEl = qs('#cfg-allow-remote-env');
      if (allowRemoteEnvEl) allowRemoteEnvEl.checked = c.allow_remote_env_manage !== false;
      qs('#cfg-orca-bin').value = c.orca_slicer_bin || '';
      qs('#upd-auto-toggle').checked = !!c.auto_update;
      qs('#enroll-master').value = c.master_url || '';

      const list = qs('#shared-dirs-list');
      list.textContent = '';
      const map = c.shared_data_dirs || {};
      Object.keys(map).forEach((ws) => {
        (map[ws] || []).forEach((d) => addSharedDirRow(ws, d.alias, d.path));
      });
      updateSharedDirsEmpty();
      void loadSlicerStatus();
    } catch (e) { toast(e.message, true); }
  }

  let slicerPollTimer = null;
  async function loadSlicerStatus() {
    const badge = qs('#cfg-slicer-status');
    const btn = qs('#btn-install-slicer');
    if (!badge || !btn) return;
    try {
      const s = await api('/api/slicer/status');
      const st = (s.install_state || {});
      const busy = st.stage === 'checking' || st.stage === 'downloading' || st.stage === 'extracting';
      btn.disabled = busy || !s.allow_slicer;
      if (busy) {
        badge.className = 'badge info';
        badge.textContent = tr('policy.slicerInstalling') + ' ' + (st.progress_pct || 0) + '%';
        clearTimeout(slicerPollTimer);
        slicerPollTimer = setTimeout(() => { void loadSlicerStatus(); }, 1500);
      } else if (s.slicer && s.slicer.available) {
        badge.className = 'badge success';
        badge.textContent = 'OrcaSlicer ' + (s.slicer.version || tr('policy.slicerReady'));
        clearTimeout(slicerPollTimer);
      } else if (st.stage === 'failed' && st.error) {
        badge.className = 'badge danger';
        badge.title = st.error;
        badge.textContent = st.error.length > 160 ? st.error.slice(0, 160) + '…' : st.error;
      } else {
        badge.className = 'badge neutral';
        badge.title = '';
        badge.textContent = tr('policy.slicerMissing');
      }
    } catch {
      badge.className = 'badge neutral';
      badge.textContent = '—';
    }
  }

  const installSlicerBtn = qs('#btn-install-slicer');
  if (installSlicerBtn) {
    installSlicerBtn.addEventListener('click', async () => {
      try {
        await api('/api/slicer/install', { method: 'POST', body: JSON.stringify({ force: false }) });
        void loadSlicerStatus();
      } catch (e) { toast(e.message, true); }
    });
  }

  qs('#cfg-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    try {
      const au = qs('#cfg-auto-update').checked;
      await api('/api/config', {
        method: 'POST',
        body: JSON.stringify({
          data_root: qs('#cfg-data-root').value.trim(),
          global_max_concurrency: Number(qs('#cfg-max-conc').value),
          default_timeout_sec: Number(qs('#cfg-default-timeout').value),
          gc_retention_days: Number(qs('#cfg-gc-days').value),
          gc_disk_high_watermark_pct: Number(qs('#cfg-gc-wm').value),
          max_bundle_mb: Number(qs('#cfg-max-bundle').value),
          auto_update: au,
          allow_slicer: qs('#cfg-allow-slicer').checked,
          allow_printer_control: qs('#cfg-allow-printer-control') ? qs('#cfg-allow-printer-control').checked : false,
          allow_remote_env_manage: qs('#cfg-allow-remote-env') ? qs('#cfg-allow-remote-env').checked : true,
          orca_slicer_bin: qs('#cfg-orca-bin').value.trim(),
          shared_data_dirs: collectSharedDirsMap(),
        }),
      });
      qs('#upd-auto-toggle').checked = au;
      toast(tr('saved'));
      loadStatus();
    } catch (e) { toast(e.message, true); }
  });

  qs('#btn-gc').addEventListener('click', async () => {
    try {
      const r = await api('/api/gc', { method: 'POST', body: '{}' });
      toast(tr('gcDone') + ((r.purged_job_ids || []).length));
      loadStatus();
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

  /* Updates Tab */
  function startUpdatePolling() {
    if (updatePollingTimer) return;
    updatePollingTimer = setInterval(() => {
      loadUpdateStatus();
    }, 800);
  }

  function stopUpdatePolling() {
    if (!updatePollingTimer) return;
    clearInterval(updatePollingTimer);
    updatePollingTimer = null;
  }

  function stageBadgeClass(stage) {
    if (stage === 'up_to_date') return 'badge success';
    if (stage === 'available') return 'badge info';
    if (stage === 'failed') return 'badge danger';
    if (OTA_STEPS.indexOf(stage) !== -1) return 'badge info';
    return 'badge neutral';
  }

  function renderUpdateState(payload) {
    const state = payload.state || {};
    const stage = state.stage || 'idle';
    const curVer = payload.current_version || state.current_version || '';
    qs('#upd-current-version').textContent = 'v' + curVer;
    qs('#upd-platform').textContent = (payload.os || '') + '/' + (payload.arch || '');
    qs('#upd-master-url').textContent = payload.master_url || tr('notEnrolled');
    qs('#upd-auto-toggle').checked = !!payload.auto_update;
    qs('#cfg-auto-update').checked = !!payload.auto_update;

    const badge = qs('#upd-stage-badge');
    badge.className = stageBadgeClass(stage);
    badge.textContent = tr('updates.stage.' + stage);

    qs('#upd-checked-at').textContent = state.checked_at
      ? (tr('updates.lastChecked') + new Date(state.checked_at).toLocaleString())
      : tr('updates.neverChecked');

    renderUpdateBadge(state);

    const avail = state.available_release;
    const availCard = qs('#upd-available-card');
    if (avail && stage === 'available') {
      availCard.hidden = false;
      qs('#upd-avail-ver').textContent = 'v' + avail.version;
      qs('#upd-avail-size').textContent = fmtBytes(avail.size_bytes);
      const sha = avail.sha256 || '';
      qs('#upd-avail-sha').textContent = sha ? (tr('shaPrefix') + sha.slice(0, 16) + '…') : '';
      qs('#upd-avail-sha').title = sha;
      const notesEl = qs('#upd-avail-notes');
      if (avail.release_notes && avail.release_notes.trim()) {
        notesEl.textContent = avail.release_notes.trim();
        notesEl.hidden = false;
      } else {
        notesEl.hidden = true;
      }
    } else {
      availCard.hidden = true;
    }

    const activeIdx = OTA_STEPS.indexOf(stage);
    const inProgress = activeIdx !== -1;
    const progCard = qs('#upd-progress-card');
    progCard.hidden = !(inProgress || stage === 'failed');

    qsa('#ota-stepper .ota-step').forEach((el) => {
      const idx = OTA_STEPS.indexOf(el.dataset.otaStep);
      el.className = 'ota-step';
      if (stage === 'failed') {
        if (idx === 0) el.classList.add('failed');
      } else if (idx < activeIdx) {
        el.classList.add('done');
      } else if (idx === activeIdx) {
        el.classList.add('active');
      }
    });

    const pct = Math.max(0, Math.min(100, Number(state.progress_pct) || 0));
    qs('#upd-progress-pct').textContent = pct + '%';
    const bar = qs('#upd-progress-bar');
    bar.value = pct;
    bar.className = stage === 'failed' ? 'meter meter-danger meter-lg mt-10' : 'meter meter-accent meter-lg mt-10';
    qs('#upd-progress-msg').textContent = state.message || '';
    qs('#upd-restart-notice').hidden = stage !== 'restarting';

    const errBox = qs('#upd-error-box');
    if (stage === 'failed' && state.message) {
      errBox.textContent = state.message;
      errBox.hidden = false;
    } else {
      errBox.hidden = true;
    }

    if (stage === 'restarting') {
      wasRestarting = true;
      startUpdatePolling();
    } else if (inProgress) {
      startUpdatePolling();
    } else {
      stopUpdatePolling();
    }
  }

  async function loadUpdateStatus() {
    try {
      const data = await api('/api/update/status');
      renderUpdateState(data);
    } catch {
      if (wasRestarting) {
        qs('#upd-restart-notice').hidden = false;
      }
    }
  }

  qs('#btn-check-update').addEventListener('click', async () => {
    const btn = qs('#btn-check-update');
    btn.classList.add('spinning');
    btn.disabled = true;
    try {
      const data = await api('/api/update/check', { method: 'POST', body: '{}' });
      await loadUpdateStatus();
      if (!data.available_release) {
        toast(tr('updates.upToDate'));
      }
    } catch (e) {
      toast(e.message, true);
      await loadUpdateStatus();
    } finally {
      btn.classList.remove('spinning');
      btn.disabled = false;
    }
  });

  qs('#btn-apply-update').addEventListener('click', () => {
    openConfirm(
      tr('updates.confirmTitle'),
      tr('updates.confirmBody'),
      false,
      async () => {
        try {
          await api('/api/update/apply', { method: 'POST', body: '{}' });
          startUpdatePolling();
          await loadUpdateStatus();
        } catch (e) {
          toast(e.message, true);
        }
      }
    );
  });

  qs('#upd-auto-toggle').addEventListener('change', async (ev) => {
    const next = ev.target.checked;
    try {
      await api('/api/config', {
        method: 'POST',
        body: JSON.stringify({ auto_update: next }),
      });
      qs('#cfg-auto-update').checked = next;
      toast(tr('saved'));
      loadStatus();
    } catch (e) {
      ev.target.checked = !next;
      toast(e.message, true);
    }
  });

  function setSelectedFile(file) {
    const errBox = qs('#upd-upload-error');
    const info = qs('#upd-file-info');
    const btn = qs('#btn-upload-update');
    errBox.hidden = true;
    if (!file) {
      selectedUploadFile = null;
      info.hidden = true;
      btn.disabled = true;
      return;
    }
    if (file.size > 128 * 1024 * 1024) {
      selectedUploadFile = null;
      info.hidden = true;
      btn.disabled = true;
      errBox.textContent = tr('updates.fileTooLarge');
      errBox.hidden = false;
      return;
    }
    selectedUploadFile = file;
    info.textContent = file.name + ' (' + fmtBytes(file.size) + ')';
    info.hidden = false;
    btn.disabled = false;
  }

  const dropzone = qs('#upd-dropzone');
  const fileInput = qs('#upd-file-input');
  dropzone.addEventListener('click', () => fileInput.click());
  dropzone.addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter' || ev.key === ' ') {
      ev.preventDefault();
      fileInput.click();
    }
  });
  fileInput.addEventListener('change', () => setSelectedFile(fileInput.files && fileInput.files[0]));
  ['dragenter', 'dragover'].forEach((evt) => {
    dropzone.addEventListener(evt, (ev) => {
      ev.preventDefault();
      dropzone.classList.add('dragover');
    });
  });
  ['dragleave', 'drop'].forEach((evt) => {
    dropzone.addEventListener(evt, (ev) => {
      ev.preventDefault();
      dropzone.classList.remove('dragover');
    });
  });
  dropzone.addEventListener('drop', (ev) => {
    const f = ev.dataTransfer && ev.dataTransfer.files && ev.dataTransfer.files[0];
    if (f) setSelectedFile(f);
  });

  qs('#btn-upload-update').addEventListener('click', async () => {
    if (!selectedUploadFile) return;
    const errBox = qs('#upd-upload-error');
    const btn = qs('#btn-upload-update');
    const spin = qs('#upd-upload-spinner');
    errBox.hidden = true;
    btn.disabled = true;
    spin.hidden = false;
    try {
      const res = await fetch('/api/update/upload', {
        method: 'POST',
        credentials: 'same-origin',
        headers: {
          'Content-Type': 'application/octet-stream',
          'X-InfoFlow-Filename': encodeURIComponent(selectedUploadFile.name),
        },
        body: selectedUploadFile,
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
      wasRestarting = true;
      toast(tr('updates.uploadAccepted'));
      startUpdatePolling();
      await loadUpdateStatus();
    } catch (e) {
      errBox.textContent = e.message;
      errBox.hidden = false;
      await loadUpdateStatus();
    } finally {
      btn.disabled = !selectedUploadFile;
      spin.hidden = true;
    }
  });

  /* Overview actions */
  qs('#btn-pause').addEventListener('click', async () => {
    try {
      await api('/api/pause', { method: 'POST', body: JSON.stringify({ paused: !paused }) });
      await loadStatus();
      toast(paused ? tr('paused') : tr('accepting'));
    } catch (e) { toast(e.message, true); }
  });

  qs('#btn-kill').addEventListener('click', () => {
    openConfirm(
      tr('killConfirmTitle'),
      tr('killConfirmBody'),
      true,
      async () => {
        try {
          await api('/api/kill', { method: 'POST', body: '{}' });
          await loadStatus();
          toast(tr('killed'));
        } catch (e) { toast(e.message, true); }
      }
    );
  });

  /* Logs */
  function detectLogLevel(line) {
    const up = line.toUpperCase();
    if (up.includes('ERROR') || up.includes('FAILED') || up.includes('PANIC')) return 'error';
    if (up.includes('WARN') || up.includes('DISCONNECTED')) return 'warn';
    return 'info';
  }

  function renderLogs() {
    const filter = qs('#log-filter').value.trim().toLowerCase();
    const box = qs('#logs-container');
    box.textContent = '';

    const filtered = rawLogLines.filter((line) => {
      const lvl = detectLogLevel(line);
      if (logLevelFilter !== 'all' && lvl !== logLevelFilter) return false;
      if (filter && !line.toLowerCase().includes(filter)) return false;
      return true;
    });

    qs('#log-count').textContent = String(filtered.length);
    if (!filtered.length) {
      const empty = document.createElement('div');
      empty.className = 'log-empty';
      empty.textContent = tr('noLogs');
      box.appendChild(empty);
      return;
    }

    const frag = document.createDocumentFragment();
    filtered.forEach((line) => {
      const div = document.createElement('div');
      div.className = 'log-line log-' + detectLogLevel(line);
      div.textContent = line;
      frag.appendChild(div);
    });
    box.appendChild(frag);
    if (qs('#log-auto-scroll').checked) {
      box.scrollTop = box.scrollHeight;
    }
  }

  async function loadLogs() {
    try {
      const data = await api('/api/logs');
      rawLogLines = data.lines || [];
      renderLogs();
    } catch (e) { toast(e.message, true); }
  }

  qsa('#log-level-filters .filter-pill').forEach((pill) => {
    pill.addEventListener('click', () => {
      logLevelFilter = pill.dataset.level;
      qsa('#log-level-filters .filter-pill').forEach((p) => p.classList.toggle('active', p === pill));
      renderLogs();
    });
  });
  qs('#log-filter').addEventListener('input', renderLogs);
  qs('#btn-copy-logs').addEventListener('click', () => copyText(rawLogLines.join('\n')));
  qs('#btn-refresh-logs').addEventListener('click', loadLogs);

  applyTheme();
  applyI18n();
  applyHashRoute();
  loadStatus();
  setInterval(() => {
    if (!lastEnrolled && !wasRestarting) return;
    loadStatus();
    if (activeTab === 'logs' && qs('#log-auto-refresh').checked) loadLogs();
  }, 3000);
})();
