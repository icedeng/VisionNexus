import type { ComponentKind, ComponentMode, ComponentPlan, Policy, UpgradeComponent } from './types'

export const componentNames: Record<ComponentKind, string> = {
  platform: '视频平台', gateway: '公网接入网关', upgrader: '宿主机升级代理', sightcore: 'SightCore 分析服务', 'sightcore-worker': 'SightCore 执行节点',
}
export const modeNames: Record<ComponentMode, string> = { notify: '仅通知', download: '自动下载', install: '自动安装' }
export const planPhases: Record<string, string> = {
  draft: '待预检', ready: '待确认', scheduled: '已预约', queued: '等待执行', running: '执行中', restarting: '正在重启',
  verifying: '验证中', succeeded: '升级成功', failed: '升级失败', cancelled: '已取消', rolled_back: '已回退',
  recovery_required: '需人工恢复', resolved: '人工恢复已核实', partial: '部分完成', skipped: '已跳过', pending: '等待执行', rolling_back: '正在回退',
}
export const phaseLabel = (phase: string) => planPhases[phase] || phase || '待执行'
export const finalPhases = ['succeeded', 'failed', 'cancelled', 'rolled_back', 'partial', 'skipped', 'recovery_required', 'resolved']
export const finished = (plan: ComponentPlan) => finalPhases.includes(plan.phase)
export const submitted = (plan: ComponentPlan) => !['draft', 'ready'].includes(plan.phase)
export const activePlan = (plan: ComponentPlan) => submitted(plan) && !finished(plan)
export const cancellable = (plan: ComponentPlan) => ['draft', 'ready', 'scheduled', 'queued'].includes(plan.phase) ||
  (['running', 'restarting', 'verifying'].includes(plan.phase) && plan.steps?.some((s, i) => i > 0 && s.phase === 'queued'))
export const observed = (item: UpgradeComponent) => item.component.startsWith('sightcore') && item.instance_id.includes(':')
export function planStyle(phase: string) {
  if (phase === 'succeeded') return 'online'
  if (['failed', 'recovery_required'].includes(phase)) return 'danger'
  return finalPhases.includes(phase) ? 'warning' : 'info'
}
export function canSelect(item: UpgradeComponent) {
  return !!(!observed(item) && item.artifact_id && item.latest && item.version && item.latest !== item.version && !item.error && !item.blocked?.length)
}
export function checkFailure(message?: string) {
  switch (message) {
    case '当前通道尚未发布版本索引': return { label: '尚未发布', style: 'info' }
    case '当前通道尚未发布兼容清单':
    case '更新源缺少签名文件，请联系发布方':
    case '组件索引与兼容清单不同步': return { label: '发布不完整', style: 'warning' }
    case '更新源连接失败，请检查网络和证书': return { label: '连接失败', style: 'warning' }
    case '更新源拒绝访问，请检查读取权限': return { label: '无权访问', style: 'warning' }
    case '更新索引签名无效':
    case '组件签名校验失败，请核对更新源和公钥': return { label: '签名校验失败', style: 'danger' }
    default: return { label: '检查失败', style: 'warning' }
  }
}
export function componentState(item: UpgradeComponent) {
  if (item.error) return checkFailure(item.error)
  if (observed(item)) return { label: '只读', style: 'info' }
  if (item.blocked?.length) return { label: '需维护', style: 'warning' }
  if (!item.version) return { label: '构建待识别', style: '' }
  if (canUpgrade(item)) return { label: '可升级', style: 'info' }
  if (item.latest && item.latest !== item.version) return { label: item.component === 'platform' ? '待下载' : '待核实', style: 'info' }
  if (item.latest === item.version && item.checked_at && !item.checked_at.startsWith('0001-')) return { label: '已是最新', style: 'online' }
  return { label: '待检查', style: '' }
}
// 服务端决定依赖顺序。确认前逐一复核预检返回的实例、产物和来源，禁止扩大用户勾选范围。
export function matchesSelection(plan: ComponentPlan, selection: UpgradeComponent[]) {
  const steps = plan.steps || []
  return selection.length > 0 && steps.length === selection.length && new Set(selection.map(i => i.instance_id)).size === steps.length &&
    selection.every(item => steps.some(step =>
    step.instance_id === item.instance_id && step.component === item.component && step.artifact_id === item.artifact_id &&
    step.from === item.version && step.to === item.latest && (!item.sha256 || item.sha256 === step.sha256)))
}

export function strategy(item: UpgradeComponent, policy: Policy): ComponentMode {
  return item.component === 'platform'
    ? policy.auto_install ? 'install' : policy.auto_download ? 'download' : 'notify'
    : item.policy?.mode || 'notify'
}
export function canUpgrade(item: UpgradeComponent) {
  return canSelect(item) || !!(item.component === 'platform' && item.version && item.latest && item.latest !== item.version &&
    item.sha256 && !item.error && !item.blocked?.length)
}
export function inventorySummary(items: UpgradeComponent[], label = (item: UpgradeComponent) => componentState(item).label) {
  const counts = new Map<string, number>()
  for (const item of items) {
    const state = label(item)
    counts.set(state, (counts.get(state) || 0) + 1)
  }
  if (counts.get('已是最新') === items.length) return `共 ${items.length} 个组件，均为最新版本`
  return [`共 ${items.length} 个组件`, ...[...counts].map(([state, n]) => `${n} 个${state}`)].join(' · ')
}
