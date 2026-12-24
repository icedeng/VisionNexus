import type { CascadePlatformStatus, SipPeerSecretStatus, SipUpstream } from '../../types/api'

type EditableUpstream = SipUpstream & {
  keepalive_seconds: number;
  password_input: string;
  password_configured: boolean;
  clear_password: boolean;
  signal_digest_seed_configured: boolean;
  clear_signal_digest_seed: boolean;
  shared_channels: string[];
  channel_id_map_input: string;
  media_allowed_cidrs_input: string;
  monitor_user_identity: NonNullable<SipUpstream["monitor_user_identity"]>;
  trusted_gateway_ids_input: string;
  allowed_user_ids_input: string;
  allowed_organizations_input: string;
  allowed_categories_input: string;
  allowed_ranks_input: string;
};

export function validChannelID(id?: string) {
  return Boolean(id && /^\d{20}$/.test(id));
}

export function parseChannelBatch(text: string, selected: ReadonlySet<string>) {
  const ids = text.split(/[\s,，;；]+/).filter(Boolean);
  const invalid = ids.find(id => !validChannelID(id));
  const additions = invalid ? [] : [...new Set(ids.filter(id => !selected.has(id)))];
  return { invalid, additions, count: ids.length };
}

function listInput(values?: string[]) {
  return (values || []).join("\n");
}

function parseListInput(value: string) {
  return value.split(/[\s,，]+/).filter(Boolean);
}

// Go 的 Duration 既可能是纳秒整数，也可能是 1m30s 这样的组合时长。
function durationSeconds(value?: number | string) {
  if (!value || value === '0s') return 60;
  if (typeof value === 'number') return value / 1_000_000_000;
  const units: Record<string, number> = { h: 3600, m: 60, s: 1, ms: .001, 'µs': 1e-6, ns: 1e-9 };
  return Array.from(value.matchAll(/([\d.]+)(ms|µs|ns|h|m|s)/g))
    .reduce((sum, [, amount, unit]) => sum + Number(amount) * units[unit], 0);
}

export function editableUpstream(
  item: Partial<SipUpstream> = {},
  secretStatus: SipPeerSecretStatus = {},
): EditableUpstream {
  return {
    name: item.name || "",
    access_gateway_id: item.access_gateway_id || "",
    enabled: item.enabled ?? true,
    server_id: item.server_id || "",
    domain: item.domain || "",
    host: item.host || "",
    port: item.port ?? 0,
    transport: (item.transport?.toLowerCase() || "udp") as SipUpstream["transport"],
    tls_ca: item.tls_ca || "",
    tls_crl: item.tls_crl || "",
    tls_cert: item.tls_cert || "",
    tls_key: item.tls_key || "",
    tls_server_name: item.tls_server_name || "",
    local_id: item.local_id || "",
    local_domain: item.local_domain || "",
    local_host: item.local_host || "",
    local_port: item.local_port || 0,
    password: "",
    password_input: "",
    password_configured: Boolean(secretStatus.password_configured),
    clear_password: false,
    register_certificate_auth: item.register_certificate_auth ? { ...item.register_certificate_auth } : undefined,
    signal_digest_seed: "",
    signal_digest_seed_configured: Boolean(secretStatus.signal_digest_seed_configured),
    clear_signal_digest_seed: false,
    monitor_user_identity: {
      enabled: !!(item.monitor_user_identity?.enabled || item.monitor_user_identity?.required),
      required: item.monitor_user_identity?.required ?? false,
      local_gateway_id: item.monitor_user_identity?.local_gateway_id || "",
      remote_gateway_id: item.monitor_user_identity?.remote_gateway_id || "",
      local_user_id: item.monitor_user_identity?.local_user_id || "",
      local_organization: item.monitor_user_identity?.local_organization || "",
      local_category: item.monitor_user_identity?.local_category || "",
      local_rank: item.monitor_user_identity?.local_rank || "",
      trusted_gateway_ids: item.monitor_user_identity?.trusted_gateway_ids || [],
      allowed_user_ids: item.monitor_user_identity?.allowed_user_ids || [],
      allowed_organizations: item.monitor_user_identity?.allowed_organizations || [],
      allowed_categories: item.monitor_user_identity?.allowed_categories || [],
      allowed_ranks: item.monitor_user_identity?.allowed_ranks || [],
      max_hops: item.monitor_user_identity?.max_hops || 8,
    },
    trusted_gateway_ids_input: listInput(item.monitor_user_identity?.trusted_gateway_ids),
    allowed_user_ids_input: listInput(item.monitor_user_identity?.allowed_user_ids),
    allowed_organizations_input: listInput(item.monitor_user_identity?.allowed_organizations),
    allowed_categories_input: listInput(item.monitor_user_identity?.allowed_categories),
    allowed_ranks_input: listInput(item.monitor_user_identity?.allowed_ranks),
    version: (normalizeVersion(item.version) || "1.0") as SipUpstream["version"],
    expires: item.expires ?? 3600,
    keepalive_interval: item.keepalive_interval || 0,
    keepalive_seconds: durationSeconds(item.keepalive_interval),
    alarm_dispatch_enabled: item.alarm_dispatch_enabled ?? false,
    shared_channels: [...(item.shared_channels || [])],
    channel_id_map: item.channel_id_map || {},
    channel_id_map_input: Object.keys(item.channel_id_map || {}).length
      ? JSON.stringify(item.channel_id_map, null, 2)
      : "",
    media_allowed_cidrs: item.media_allowed_cidrs || [],
    media_allowed_cidrs_input: (item.media_allowed_cidrs || []).join("\n"),
  };
}

export function upstreamPayload(item: EditableUpstream): SipUpstream {
  const sharedChannels = item.shared_channels;
  const channelIDMap: Record<string, string> = {};
  if (item.channel_id_map_input.trim()) {
    let parsed: unknown;
    try { parsed = JSON.parse(item.channel_id_map_input); }
    catch { throw new Error("编码映射格式错误，请填写有效的 JSON 对象"); }
    if (!parsed || Array.isArray(parsed) || typeof parsed !== "object") throw new Error("编码映射必须是 JSON 对象");
    const selected = new Set(sharedChannels);
    for (const [key, value] of Object.entries(parsed)) {
      if (!selected.has(key.trim())) throw new Error(`映射来源 ${key} 未共享，请重新勾选或移除对应映射`);
      if (typeof value !== 'string' || !validChannelID(value.trim())) throw new Error(`请将 ${key} 的目标编码填写为带引号的 20 位数字`);
      channelIDMap[key.trim()] = value.trim();
    }
    const targets = sharedChannels.map(id => channelIDMap[id] || id);
    if (new Set(targets).size !== targets.length) throw new Error("上级可见的通道编码不能重复");
  }
  return {
    name: item.name.trim(),
    access_gateway_id: item.access_gateway_id?.trim() || undefined,
    enabled: item.enabled,
    server_id: item.server_id.trim(),
    domain: item.domain?.trim(),
    host: item.host.trim(),
    port: item.port || 0,
    transport: item.transport || "udp",
    tls_ca: item.tls_ca?.trim(),
    tls_crl: item.tls_crl?.trim(),
    tls_cert: item.tls_cert?.trim(),
    tls_key: item.tls_key?.trim(),
    tls_server_name: item.tls_server_name?.trim(),
    local_id: item.local_id?.trim(),
    local_domain: item.local_domain?.trim(),
    local_host: item.local_host?.trim(),
    local_port: item.local_port || undefined,
    password: item.clear_password || item.password_input === "" ? undefined : item.password_input,
    register_certificate_auth: item.register_certificate_auth ? { ...item.register_certificate_auth } : undefined,
    signal_digest_seed: item.clear_signal_digest_seed || item.signal_digest_seed === ""
      ? undefined
      : item.signal_digest_seed,
    monitor_user_identity: {
      enabled: Boolean(item.monitor_user_identity.enabled),
      required: Boolean(item.monitor_user_identity.required),
      local_gateway_id: item.monitor_user_identity.local_gateway_id?.trim(),
      remote_gateway_id: item.monitor_user_identity.remote_gateway_id?.trim(),
      local_user_id: item.monitor_user_identity.local_user_id?.trim(),
      local_organization: item.monitor_user_identity.local_organization?.trim(),
      local_category: item.monitor_user_identity.local_category?.trim(),
      local_rank: item.monitor_user_identity.local_rank?.trim(),
      trusted_gateway_ids: parseListInput(item.trusted_gateway_ids_input),
      allowed_user_ids: parseListInput(item.allowed_user_ids_input),
      allowed_organizations: parseListInput(item.allowed_organizations_input),
      allowed_categories: parseListInput(item.allowed_categories_input),
      allowed_ranks: parseListInput(item.allowed_ranks_input),
      max_hops: item.monitor_user_identity.max_hops || 8,
    },
    version: item.version,
    expires: item.expires || 0,
    keepalive_interval: Math.round(item.keepalive_seconds * 1_000_000_000),
    alarm_dispatch_enabled: Boolean(item.alarm_dispatch_enabled),
    shared_channels: sharedChannels,
    channel_id_map: channelIDMap,
    media_allowed_cidrs: item.media_allowed_cidrs_input
      .split(/[\s,]+/)
      .map((value) => value.trim())
      .filter(Boolean),
  };
}

export const versions = ["1.0", "1.1", "2.0", "3.0"] as const;
export const errorStates = new Set(["error", "failed", "expired", "stopped"]);
const versionRanks: Record<string, number> = { "1.0": 1, "1.1": 2, "2.0": 3, "3.0": 4 };

export function normalizeVersion(value?: string) {
  const normalized = String(value || "").trim().toLowerCase();
  return ({
    "2011": "1.0",
    "2014": "1.1",
    "2011-supplement-2014": "1.1",
    "2016": "2.0",
    "2022": "3.0",
  } as Record<string, string>)[normalized] || normalized;
}

export function versionLabel(value?: string) {
  const normalized = normalizeVersion(value);
  return ({
    "1.0": "2011（1.0）",
    "1.1": "2014（1.1）",
    "2.0": "2016（2.0）",
    "3.0": "2022（3.0）",
  } as Record<string, string>)[normalized] || value || "版本未知";
}

function versionRank(value?: string) {
  return versionRanks[normalizeVersion(value)] || 0;
}

export function isVersionDowngrade(item: CascadePlatformStatus) {
  if (!item.negotiated_version || !item.configured_version) return false;
  const negotiated = versionRank(item.negotiated_version);
  const configured = versionRank(item.configured_version);
  return negotiated > 0 && configured > 0 && negotiated < configured;
}

export function statusLabel(item: CascadePlatformStatus) {
  if (item.registered) return "已注册";
  const state = String(item.state || "").trim().toLowerCase();
  return ({
    starting: "正在启动",
    retrying: "等待重试",
    stopping: "正在停止",
    stopped: "已停止",
    expired: "注册已过期",
    error: "异常",
    failed: "注册失败",
    connecting: "连接中",
    registering: "注册中",
  } as Record<string, string>)[state] || (state ? item.state : "未注册");
}

export function statusTone(item: CascadePlatformStatus) {
  if (item.registered) return "online";
  const state = String(item.state || "").toLowerCase();
  return errorStates.has(state) ? "offline" : "pending";
}

export function displayName(platform: SipUpstream) {
  return platform.name.trim() || platform.server_id.trim() || "未命名平台";
}
