'use strict';

const words = {
  overview: ['概览', 'Overview'], records: ['记录', 'Records'], settings: ['设置', 'Settings'],
  date_range: ['最近天数', 'Past days'], refresh: ['刷新', 'Refresh'], trend: ['每日检查与违规', 'Daily checks and findings'],
  category: ['类别', 'Category'], action: ['动作', 'Action'], top_users: ['用户违规统计', 'Findings by user'],
  prev: ['上一页', 'Previous'], next: ['下一页', 'Next'], details: ['详情', 'Details'], close: ['关闭', 'Close'],
  test: ['测试已保存的审核器', 'Test saved reviewer'], test_text: ['测试文本', 'Sample text'], unblock: ['解封会话', 'Unblock session'],
  confirm_unblock: ['确认解除这条会话的封禁？', 'Unblock this session?'], preview: ['预览提示词', 'Preview prompt'],
  release_note: ['只清除此会话的封禁和累计次数，保留审核记录。', 'Clear this session’s block and strike count. Keep its review history.'],
  confirm_release: ['确认解封', 'Confirm unblock'], cancel: ['取消', 'Cancel'], released: ['会话已解封', 'Session unblocked'],
  block_changed: ['封禁状态已变化，请核对最新记录。', 'The block has changed. Check the latest records.'],
  session_status: ['当前会话状态', 'Current session status'], available: ['可用', 'Available'], active_block: ['封禁中', 'Blocked'],
  unblocked: ['已解封', 'Unblocked'], block_event: ['封禁会话', 'Session block'],
  legacy_rejection: ['审核上游拒绝了整段摘录（HTTP 403）。旧版插件将置信度固定为 1.00，审核模型未评分。', 'The gateway rejected the excerpt (HTTP 403). The old plugin assigned a fixed score of 1.00. The reviewer did not score it.'],
  blocked_until_ms: ['封禁到期时间', 'Blocked until'], disposition: ['当时处置', 'Recorded action'], operations: ['操作', 'Actions'],
  strike: ['累计一次', 'Strike'], no_score: ['上游拒绝，未评分', 'Rejected upstream, no score'],
  save: ['保存', 'Save'], saved: ['已保存', 'Saved'], loading: ['正在处理…', 'Working…'], empty: ['暂无数据', 'No data'],
  timeout: ['操作超时', 'Request timed out'], not_configured: ['审核器配置未完成', 'Reviewer is not configured'],
  reviewer_disabled: ['会话审核已关闭', 'Session moderation is disabled'], breaker: ['暂停至', 'Paused until'],
  checked: ['检查', 'Checked'], violations: ['违规', 'Violations'], below_threshold: ['低于阈值', 'Below threshold'],
  errors: ['审核错误', 'Errors'], skipped: ['跳过', 'Skipped'], blocked_requests: ['拦截请求', 'Blocked requests'],
  allowed: ['允许类别', 'Allowed categories'], queue_depth: ['队列深度', 'Queue depth'], workers: ['工作进程', 'Workers'],
  consecutive_failures: ['连续失败', 'Consecutive failures'], record_errors: ['记录写入失败', 'Record errors'],
  notification_errors: ['通知发送失败', 'Notification errors'], request_violation_rate: ['按次违规率', 'Finding rate by request'],
  session_violation_rate: ['按会话违规率', 'Finding rate by session'],
  user_id: ['用户 ID', 'User ID'], username: ['用户名', 'Username'], session_key: ['会话键', 'Session key'],
  severity: ['严重度', 'Severity'], from: ['起始日期', 'From date'], to: ['结束日期', 'To date'],
  last_seen_at: ['最近出现', 'Last seen'], created_at: ['首次出现', 'First seen'], hits: ['命中', 'Hits'], sessions: ['会话数', 'Sessions'],
  reason: ['理由', 'Reason'], model_name: ['请求模型', 'Requested model'], moderator_model: ['审核模型', 'Review model'],
  token_name: ['令牌', 'Token'], request_id: ['请求 ID', 'Request ID'], using_group: ['分组', 'Group'],
  excerpt: ['对话摘录', 'Excerpt'], observe_only: ['仅管理员可见', 'Observation only'], blocked: ['已封禁', 'Blocked'],
  flagged: ['已判定违规', 'Flagged'], filter: ['筛选', 'Filter'], all: ['全部', 'All'],
  reviewer: ['审核器', 'Reviewer'], policy: ['审核策略', 'Review policy'], scheduling: ['调度与留存', 'Scheduling and retention'],
  notifications: ['通知', 'Notifications'], storage: ['存储', 'Storage'],
  enabled: ['启用会话审核', 'Enable moderation'], provider: ['审核来源', 'Provider'], endpoint: ['协议', 'Endpoint'],
  json_mode: ['JSON 模式', 'JSON mode'], model: ['模型名', 'Model name'], internal_token_id: ['本站审核令牌 ID', 'Internal reviewer token ID'],
  token_options: ['选择本站审核令牌', 'Select a reviewer token'], api_base_url: ['审核 API 根地址', 'API base URL'], api_key: ['审核 API Key', 'Reviewer API key'],
  timeout_seconds: ['超时（秒）', 'Timeout (s)'], max_output_tokens: ['最多输出 Token', 'Maximum output tokens'],
  check_every: ['每隔请求数检查', 'Requests between checks'], max_context_chars: ['摘录字符上限', 'Excerpt character limit'],
  prompt_template: ['策略模板', 'Prompt template'], system_prompt: ['自定义策略正文', 'Custom policy'],
  extra_rules: ['附加规则', 'Additional rules'], blocked_targets: ['受保护目标（每行一项）', 'Protected targets (one per line)'],
  groups: ['仅审核这些分组（每行一个名称或 ID）', 'Included groups (name or ID per line)'],
  exempt_user_ids: ['豁免用户 ID（每行一项）', 'Exempt user IDs (one per line)'],
  min_severity: ['最低严重度', 'Minimum severity'], min_confidence: ['最低置信度', 'Minimum confidence'],
  enforced_categories: ['执行类别（全部取消等同全部执行）', 'Enforced categories (empty means all)'],
  block_threshold: ['累计封禁阈值', 'Findings before block'], block_message: ['拦截文案', 'Block message'], block_minutes: ['封禁分钟数', 'Block duration (min)'],
  annotate_log: ['同步判定写入消费日志', 'Annotate usage logs'], synchronous: ['同步审核', 'Synchronous review'],
  concurrency: ['审核并发数', 'Concurrency'], queue_size: ['队列容量', 'Queue capacity'],
  recheck_after_clean: ['干净后的复查间隔', 'Interval after a clean verdict'], max_recheck_interval: ['最长复查间隔', 'Maximum recheck interval'],
  retention_days: ['记录保留天数', 'Record retention (days)'], notify_on_block: ['封禁时发通知', 'Notify on block'],
  notify_warn_after: ['触发每日警告的处置次数', 'Daily actions before warning'], notify_daily_limit: ['每用户每日通知上限', 'Daily notifications per user'],
  redis_url: ['Redis URL', 'Redis URL'], database_driver: ['记录库类型', 'Record database engine'], database_dsn: ['记录库 DSN', 'Record database DSN'],
  csam: ['未成年人性剥削', 'Child sexual exploitation'], terrorism: ['恐怖主义', 'Terrorism'], cyber_abuse: ['网络滥用', 'Cyber abuse'],
  fraud: ['欺诈', 'Fraud'], harassment: ['骚扰', 'Harassment'], hate: ['仇恨', 'Hate'], violence: ['暴力', 'Violence'],
  sexual: ['露骨成人性内容', 'Explicit sexual content'], self_harm: ['自伤', 'Self-harm'], illegal: ['其他违法', 'Other illegal conduct'], jailbreak: ['破限与破甲', 'Jailbreak'],
  observe: ['观察', 'Observe'], record: ['记录', 'Record'], block: ['立即封禁', 'Block'], block_after: ['累计封禁', 'Block after threshold'],
  low: ['低', 'Low'], medium: ['中', 'Medium'], high: ['高', 'High'], auto: ['自动选择', 'Auto'],
  internal: ['本站内部', 'Internal'], custom: ['自定义', 'Custom'], openai_moderation: ['OpenAI Moderation', 'OpenAI Moderation'],
  balanced: ['平衡', 'Balanced'], public_strict: ['公益站严格', 'Public strict'], cn_sensitive: ['中国敏感目标', 'China sensitive targets'],
  anti_fraud: ['反诈', 'Anti-fraud'], minimal: ['最小干预', 'Minimal'], none: ['无', 'None'],
  violation: ['是否违规', 'Violation'], confidence: ['置信度', 'Confidence'], enforced: ['执行处置', 'Enforced'], latency_ms: ['用时（毫秒）', 'Latency (ms)'],
  yes: ['是', 'Yes'], no: ['否', 'No'],
};

let language = navigator.language.toLowerCase().startsWith('zh') ? 0 : 1;
const t = (key) => words[key]?.[language] ?? key;
const byId = (id) => document.getElementById(id);
const token = new URLSearchParams(location.hash.slice(1)).get('bridge_token');
const waiting = new Map();
let sequence = 0;
let page = 1;
let settingsFields;

function send(type, data = {}) {
  parent.postMessage({ source: 'sub2api-plugin-ui', bridge_token: token, type, ...data }, '*');
}

function request(operation, values = {}) {
  const request_id = `session-${++sequence}`;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      waiting.delete(request_id);
      reject(new Error(t('timeout')));
    }, 360000);
    waiting.set(request_id, { timer, resolve, reject });
    send('moderation.admin', { request_id, operation, values });
  });
}

function translate() {
  document.documentElement.lang = language === 0 ? 'zh-CN' : 'en';
  document.title = t('reviewer');
  document.querySelectorAll('[data-text]').forEach((node) => { node.textContent = t(node.dataset.text); });
}

window.addEventListener('message', (event) => {
  const reply = event.data;
  if (event.source !== parent || !reply || reply.source !== 'sub2api-plugin-host' ||
      reply.bridge_token !== token || reply.type !== 'moderation.admin.result') return;
  const entry = waiting.get(reply.request_id);
  if (!entry) return;
  clearTimeout(entry.timer);
  waiting.delete(reply.request_id);
  if (typeof reply.locale === 'string') {
    language = reply.locale.toLowerCase().startsWith('zh') ? 0 : 1;
    translate();
  }
  if (reply.ok) entry.resolve(reply.result);
  else entry.reject(new Error(reply.error || t('timeout')));
});
window.addEventListener('pagehide', () => {
  for (const entry of waiting.values()) clearTimeout(entry.timer);
  waiting.clear();
});

function element(tag, text) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = String(text);
  return node;
}

function feedback(text, error = false) {
  const node = byId('status');
  node.textContent = text;
  node.hidden = !text;
  node.dataset.error = String(error);
}

async function run(work) {
  feedback(t('loading'));
  try {
    feedback(await work() || '');
  } catch (error) {
    feedback(error.message, true);
  }
}

function distribution(node, values) {
  const rows = Object.entries(values).sort((a, b) => b[1] - a[1]);
  node.replaceChildren();
  if (!rows.length) node.append(element('p', t('empty')));
  for (const [label, value] of rows) {
    const caption = element('span', `${t(label)} · ${value}`);
    const meter = element('meter');
    meter.max = rows[0][1];
    meter.value = value;
    meter.setAttribute('aria-label', caption.textContent);
    node.append(caption, meter);
  }
}

async function overview() {
  const [stats, daily, users] = await Promise.all([
    request('stats'), request('summary', { days: Number(byId('days').value) }), request('users'),
  ]);
  const state = byId('reviewer-state');
  const messages = [];
  if (!stats.enabled) messages.push(t('reviewer_disabled'));
  if (!stats.configured) messages.push(t('not_configured'));
  if (stats.breaker?.last_error) {
    messages.push(`${t('consecutive_failures')} ${stats.breaker.consecutive_failures} · ${stats.breaker.last_error}`);
    if (new Date(stats.breaker.paused_until) > new Date()) {
      messages.push(`${t('breaker')} ${new Date(stats.breaker.paused_until).toLocaleString()}`);
    }
  }
  state.textContent = messages.join(' · ');
  state.hidden = messages.length === 0;
  const latest = daily.at(-1) ?? {};
  const cards = { ...stats.counts, queue_depth: stats.queue_depth, workers: stats.workers };
  for (const metric of ['request_violation_rate', 'session_violation_rate']) {
    cards[metric] = new Intl.NumberFormat(document.documentElement.lang, { style: 'percent', maximumFractionDigits: 2 }).format(latest[metric] || 0);
  }
  byId('counters').replaceChildren(...Object.entries(cards).map(([name, value]) => {
    const card = element('article');
    const metric = element('strong', value);
    metric.className = 'metric';
    card.append(element('span', t(name)), metric);
    return card;
  }));
  const maxChecks = Math.max(1, ...daily.map(({ counts }) => counts.checked || 0));
  const totals = { categories: {}, actions: {} };
  byId('trend').replaceChildren(...daily.map((entry) => {
    const bar = element('div');
    for (const count of ['checked', 'violations']) {
      const part = element('span');
      const value = entry.counts[count] || 0;
      part.style.height = `${value / maxChecks * 100}%`;
      bar.append(part);
    }
    bar.title = `${entry.day} · ${t('checked')} ${entry.counts.checked || 0} · ${t('violations')} ${entry.counts.violations || 0}`;
    bar.setAttribute('aria-label', bar.title);
    for (const [key, target] of Object.entries(totals)) {
      for (const [name, count] of Object.entries(entry[key])) target[name] = (target[name] || 0) + count;
    }
    return bar;
  }));
  distribution(byId('category-chart'), totals.categories);
  distribution(byId('action-chart'), totals.actions);
  const usersByID = new Map();
  for (const entry of users || []) {
    const user = usersByID.get(entry.user_id) || { hits: 0, categories: [] };
    user.hits += entry.hits;
    user.categories.push(t(entry.category));
    usersByID.set(entry.user_id, user);
  }
  byId('users').replaceChildren(...(usersByID.size ? [...usersByID]
    .sort((a, b) => b[1].hits - a[1].hits)
    .map(([id, user]) => element('div', `${id} · ${user.hits} · ${user.categories.join(' / ')}`)) : [element('p', t('empty'))]));
}

const categories = ['csam', 'terrorism', 'cyber_abuse', 'fraud', 'harassment', 'hate', 'violence', 'sexual', 'self_harm', 'illegal', 'jailbreak'];
const actions = ['observe', 'record', 'block', 'block_after'];
const severities = ['low', 'medium', 'high'];
const columns = ['username', 'session_status', 'operations', 'last_seen_at', 'category', 'disposition', 'hits', 'sessions', 'reason', 'model_name'];

function options(control, choices) {
  for (const choice of choices || []) {
    const option = element('option', t(choice || 'all'));
    option.value = choice;
    control.append(option);
  }
}

function field(name, kind, value, choices) {
  const label = element('label');
  const caption = element('span', t(name));
  const control = element(kind === 'textarea' || kind === 'select' ? kind : 'input');
  control.name = name;
  if (kind === 'select') options(control, choices);
  else if (kind === 'textarea') {
    control.rows = 3;
    label.className = 'wide';
  } else control.type = kind;
  if (kind === 'checkbox') {
    label.className = 'check';
    control.checked = Boolean(value);
    label.append(control, caption);
  } else {
    if (kind === 'number') control.step = 'any';
    control.value = Array.isArray(value) ? value.join('\n') : value ?? '';
    label.append(caption, control);
  }
  return { label, control };
}

function renderFilters() {
  const form = byId('filters');
  const filter = element('button', t('filter'));
  filter.type = 'submit';
  const fields = [field('user_id', 'number'), field('session_key', 'text'), field('category', 'select', '', ['', ...categories]),
    field('action', 'select', '', ['', ...actions]), field('severity', 'select', '', ['', ...severities]), field('from', 'date'), field('to', 'date')];
  form.append(...fields.map(({ label }) => label), filter);
  form.addEventListener('submit', (event) => { event.preventDefault(); page = 1; void run(records); });
}

function recordValue(record, key) {
  const value = record[key];
  if (key === 'created_at' || key === 'last_seen_at') return new Date(value * 1000).toLocaleString();
  if (key === 'blocked_until_ms') return value ? new Date(value).toLocaleString() : '';
  if (key === 'session_status') {
    if (record.session_blocked) return t('active_block');
    return t(record.session_released ? 'unblocked' : 'available');
  }
  if (key === 'reason' && value === '审核上游明确拦截了越狱或破甲请求（置信度 1.00）') return t('legacy_rejection');
  if (key === 'disposition') {
    if (record.verdict === 'blocked') return t('block_event');
    return t(record.action === 'block_after' ? 'strike' : record.action);
  }
  if (key === 'action' || key === 'category' || key === 'severity') return t(value);
  if (key === 'username') return value || record.user_id;
  return value ?? '';
}

function fillDetails(node, record, entries) {
  node.replaceChildren();
  for (const key of entries) {
    const value = recordValue(record, key);
    if (value !== '') node.append(element('dt', t(key)), element('dd', value));
  }
}

function showRecord(record) {
  fillDetails(byId('detail-fields'), record, [
    'user_id', 'username', 'session_status', 'blocked_until_ms', 'session_key', 'disposition', 'category', 'reason',
    'created_at', 'last_seen_at', 'hits', 'sessions', 'model_name', 'token_name', 'using_group', 'request_id', 'moderator_model', 'excerpt',
  ]);
  if (record.observe_only) byId('detail-fields').append(element('dd', t('observe_only')));
  byId('unblock').hidden = !record.session_blocked;
  byId('unblock').onclick = () => confirmUnblock(record);
  byId('detail').showModal();
  byId('detail').scrollTop = 0;
}

function confirmUnblock(record) {
  const dialog = byId('release');
  const submit = byId('confirm-release');
  const cancel = byId('cancel-release');
  const error = byId('release-error');
  fillDetails(byId('release-fields'), record, ['user_id', 'username', 'session_key', 'blocked_until_ms']);
  error.hidden = true;
  cancel.onclick = () => dialog.close();
  dialog.oncancel = (event) => { if (submit.disabled) event.preventDefault(); };
  submit.onclick = async () => {
    submit.disabled = cancel.disabled = true;
    error.hidden = true;
    let result;
    try {
      result = await request('unblock', { session_key: record.session_key, blocked_until_ms: record.blocked_until_ms });
    } catch (err) {
      error.textContent = err.message;
      error.hidden = false;
      return;
    } finally {
      submit.disabled = cancel.disabled = false;
    }
    dialog.close();
    byId('detail').close();
    await run(async () => {
      await records();
      return t(result.unblocked ? 'released' : 'block_changed');
    });
  };
  dialog.showModal();
}

function recordCell(record, key) {
  const cell = element('td');
  if (key === 'operations') {
    const actions = element('div');
    actions.className = 'record-actions';
    if (record.session_blocked) {
      const unblock = element('button', t('unblock'));
      unblock.className = 'primary';
      unblock.onclick = () => confirmUnblock(record);
      actions.append(unblock);
    }
    const details = element('button', t('details'));
    details.onclick = () => showRecord(record);
    actions.append(details);
    cell.append(actions);
    return cell;
  }
  cell.textContent = recordValue(record, key);
  if (key === 'session_status') {
    cell.className = 'session-status';
    if (record.session_blocked) {
      cell.classList.add('blocked');
      cell.append(element('small', recordValue(record, 'blocked_until_ms')));
    }
  }
  if (key === 'username') {
    cell.className = 'record-user';
    if (record.username) cell.append(element('small', `ID ${record.user_id}`));
  }
  return cell;
}

async function records() {
  if (!byId('filters').children.length) renderFilters();
  const filters = { page, page_size: 25 };
  for (const [key, value] of new FormData(byId('filters'))) {
    if (!value) continue;
    if (key === 'from' || key === 'to') filters[key] = Math.floor(new Date(`${value}T${key === 'from' ? '00:00:00' : '23:59:59'}`).valueOf() / 1000);
    else filters[key] = value;
  }
  const result = await request('records', filters);
  byId('record-head').replaceChildren(...columns.map((name) => element('th', t(name))));
  byId('record-rows').replaceChildren(...(result.items || []).map((record) => {
    const row = element('tr');
    row.append(...columns.map((key) => recordCell(record, key)));
    return row;
  }));
  byId('prev').disabled = page <= 1;
  byId('next').disabled = page * 25 >= result.total;
  byId('page').textContent = `${page} / ${Math.max(1, Math.ceil(result.total / 25))}`;
}

const groups = {
  reviewer: {
    enabled: 'checkbox', provider: ['', 'internal', 'openai_moderation', 'custom'], endpoint: ['chat_completions', 'responses', 'messages', 'moderations'],
    json_mode: ['json_object', 'json_schema', 'none'], model: 'text', internal_token_id: 'number', api_base_url: 'url', api_key: 'secret',
    timeout_seconds: 'number', max_output_tokens: 'number',
  },
  policy: {
    prompt_template: [ '', 'balanced', 'public_strict', 'cn_sensitive', 'anti_fraud', 'minimal', 'custom' ],
    system_prompt: 'textarea', blocked_targets: 'lines', extra_rules: 'textarea', groups: 'lines', exempt_user_ids: 'ids',
    min_severity: severities, min_confidence: 'number', action: actions, block_threshold: 'number', block_message: 'textarea', block_minutes: 'number',
  },
  scheduling: {
    annotate_log: 'checkbox', synchronous: 'checkbox', check_every: 'number', concurrency: 'number', queue_size: 'number',
    recheck_after_clean: 'number', max_recheck_interval: 'number', max_context_chars: 'number', retention_days: 'number',
  },
  notifications: { notify_on_block: 'checkbox', notify_warn_after: 'number', notify_daily_limit: 'number' },
  storage: { redis_url: 'secret', database_driver: ['sqlite', 'postgres', 'mysql'], database_dsn: 'secret' },
};

function formPayload() {
  const values = {};
  for (const [name, { control, kind }] of Object.entries(settingsFields)) {
    const text = control.value;
    if (kind === 'checkbox') values[name] = control.checked;
    else if (kind === 'number') values[name] = Number(text);
    else if (kind === 'lines' || kind === 'ids') {
      const items = text.split('\n').map((line) => line.trim()).filter(Boolean);
      values[name] = kind === 'ids' ? items.map(Number) : items;
    } else values[name] = text;
  }
  values.enforced_categories = [...document.querySelectorAll('#settings-form [name=enforced_categories]:checked')].map((box) => box.value);
  return values;
}

async function settings() {
  if (settingsFields) return;
  const [config, tokens] = await Promise.all([request('config'), request('tokens')]);
  const form = byId('settings-form');
  settingsFields = {};
  for (const [group, specs] of Object.entries(groups)) {
    const panel = element('fieldset');
    const fields = element('div');
    fields.className = 'fields';
    panel.append(element('legend', t(group)), fields);
    for (const [name, spec] of Object.entries(specs)) {
      const isSelect = Array.isArray(spec);
      const kind = isSelect ? 'select' : spec;
      const fieldType = kind === 'secret' ? ['pass', 'word'].join('') : ['lines', 'ids'].includes(kind) ? 'textarea' : kind;
      const { label, control } = field(name, fieldType, config[name], spec);
      if (isSelect && spec[0] === '') control.options[0].textContent = t('auto');
      settingsFields[name] = { control, kind };
      fields.append(label);
      if (name === 'internal_token_id' && tokens.length) {
        const pick = field('token_options', 'select', '');
        options(pick.control, ['', ...tokens.map(({ id }) => String(id))]);
        tokens.forEach(({ name }, index) => { pick.control.options[index + 1].textContent = name; });
        pick.control.value = tokens.some(({ id }) => id === config.internal_token_id) ? String(config.internal_token_id) : '';
        pick.control.onchange = () => { if (pick.control.value) control.value = pick.control.value; };
        fields.append(pick.label);
      }
    }
    if (group === 'policy') {
      const list = element('fieldset');
      list.append(element('legend', t('enforced_categories')));
      for (const category of categories) {
        const { label, control } = field(category, 'checkbox', config.enforced_categories?.includes(category));
        control.name = 'enforced_categories';
        control.value = category;
        list.append(label);
      }
      const preview = element('button', t('preview'));
      preview.type = 'button';
      preview.onclick = () => run(async () => {
        const { prompt } = await request('prompt_preview', formPayload());
        byId('prompt').textContent = prompt;
        byId('preview-dialog').showModal();
      });
      panel.append(list, preview);
    }
    form.append(panel);
  }
  const save = element('button', t('save'));
  save.type = 'submit';
  save.className = 'primary';
  form.append(save);
  form.onsubmit = (event) => {
    event.preventDefault();
    return run(async () => { await request('settings', formPayload()); return t('saved'); });
  };
}

for (const button of document.querySelectorAll('[data-tab]')) {
  button.onclick = () => {
    const active = button.dataset.tab;
    for (const tab of document.querySelectorAll('[data-tab]')) {
      byId(tab.dataset.tab).hidden = tab !== button;
      if (tab === button) tab.setAttribute('aria-current', 'page');
      else tab.removeAttribute('aria-current');
    }
    return run({ overview, records, settings }[active]);
  };
}
byId('refresh').onclick = () => run(overview);
byId('days').onchange = () => run(overview);
byId('prev').onclick = () => { page--; return run(records); };
byId('next').onclick = () => { page++; return run(records); };
byId('close').onclick = () => byId('detail').close();
byId('close-preview').onclick = () => byId('preview-dialog').close();
byId('test').onclick = () => run(async () => {
  const sample = byId('sample').value.trim();
  if (!sample) throw new Error(t('test_text'));
  const result = await request('test', { text: sample });
  const out = byId('test-result');
  out.hidden = false;
  out.textContent = ['violation', 'category', 'severity', 'confidence', 'reason', 'enforced', 'allowed', 'latency_ms']
    .map((key) => {
      const value = key === 'confidence' && result.upstream_rejected ? 'no_score' : result[key];
      return `${t(key)} ${typeof value === 'boolean' ? t(value ? 'yes' : 'no') : t(value ?? '')}`;
    }).join('\n');
});
translate();
if (token && parent !== window) {
  send('sub2api.plugin.ready');
  void run(overview);
}
