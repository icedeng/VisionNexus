import type { Package, Policy, StoragePolicy, StorageReport, Target, Task } from './types'
import { formatDate } from '../../utils/format'

export const modes: Record<string, string> = {
  quick: 'Docker 快速部署', standalone: 'Docker 独立三服务', production: 'Docker 生产运维',
  native: '原生服务', development: '源码开发环境', compose: '自管 Compose',
}
export const sources: Record<string, string> = {
  official: '官方更新服务器', github: 'GitHub Releases', private: '自定义私有更新服务器', offline: '纯离线模式',
}
export const weekdays = ['周一', '周二', '周三', '周四', '周五', '周六', '周日']
export const storageFields = [
  { key: 'backup_keep', usage: 'backups', label: '升级备份', unit: '份', countUnit: '份', recommended: 3, max: 100 },
  { key: 'package_keep', usage: 'packages', label: '历史发布包', unit: '个版本', countUnit: '个包', recommended: 3, max: 100 },
  { key: 'image_keep', usage: 'images', label: '历史 Docker 镜像', unit: '个版本', countUnit: '个镜像', recommended: 2, max: 100 },
  { key: 'history_keep', usage: 'history', label: '升级历史记录', unit: '条', countUnit: '条', recommended: 100, max: 10000 },
] as const
export function storagePolicy(p: Policy): StoragePolicy {
  return { backup_keep: p.backup_keep ?? 0, package_keep: 0, image_keep: 0, history_keep: 0, ...p.storage }
}
export function storageLimit(keep: number, unit: string) {
  return keep ? `保留最近 ${keep} ${unit}` : '不限数量'
}
export function cleanupCount(report?: StorageReport) {
  if (!report?.token) return 0
  return storageFields.reduce((count, field) => count + report[field.usage].removable, 0)
}
export function backupSummary(p: Policy, supported: boolean) {
  const keep = storagePolicy(p).backup_keep
  if (!keep) return '全部保留'
  return supported ? `保留最近 ${keep} 份成功升级备份` : `已设 ${keep} 份，待代理支持，当前全部保留`
}
export function historySummary(p: Policy, mode: string) {
  const limits = storagePolicy(p)
  return storageFields
    .filter(({ key }) => key !== 'backup_keep' && limits[key] && !(mode === 'native' && key === 'image_keep'))
    .map(({ key, label, unit }) => `${label}${storageLimit(limits[key], unit)}`)
    .join('，')
}
export function checkSummary(p: Policy) {
  if (p.source === 'offline') return '纯离线'
  if (!p.auto_check) return '仅手动检查'
  const parts = []
  const schedule = p.check_schedule || 'daily'
  if (schedule === 'daily' || schedule === 'weekly') {
    const day = schedule === 'weekly' ? weekdays[(p.check_weekday || 1) - 1] : '每天'
    parts.push(`${day} ${p.check_time}（${p.zone}）`)
  } else if (schedule === 'interval') {
    const minutes = p.interval_minutes || 0
    parts.push(minutes % 60 ? `每 ${minutes} 分钟` : `每 ${minutes / 60} 小时`)
  }
  if (p.check_on_login) parts.push('管理员登录时')
  if (p.check_on_startup) parts.push('服务启动时')
  return parts.join('、')
}
export const grades: Record<string, string> = { normal: '普通更新', data: '数据升级', major: '重大升级' }
export const artifacts: Record<string, string> = { quick: '融合镜像', service: '独立应用镜像', native: '原生程序' }
export const phaseText: Record<string, string> = {
  queued: '等待执行', validating: '校验', backing_up: '备份', importing: '准备产物', installing: '切换应用',
  checking: '健康检查', rolling_back: '正在回滚', succeeded: '升级成功', rolled_back: '已回滚',
  rollback_failed: '回滚失败', manual_recovery: '未执行回退', failed: '安装前失败', skipped: '已跳过', resolved: '人工恢复已核实',
}
export const steps = ['validating', 'backing_up', 'importing', 'installing', 'checking']
export function failedStep(phase: string, next?: string) {
  return steps.includes(phase) && ['failed', 'rolling_back', 'manual_recovery', 'rollback_failed'].includes(next || '')
}
export function active(task?: Task) {
  return !!task && ['queued', ...steps, 'rolling_back'].includes(task.phase)
}
export function needsRecovery(task?: Task) {
  return !!task && ['manual_recovery', 'rollback_failed'].includes(task.phase)
}
export function matchesRunningBuild(item: Pick<Task, 'version' | 'build'>, target?: Target) {
  return !!item.version && !!item.build && item.version === target?.version && item.build === target.build
}
export function installedPackage(item: Package, target?: Target) {
  if (!target || item.format !== 2 || !matchesRunningBuild(item, target)) return false
  const artifact = ['standalone', 'production'].includes(target.mode) ? 'service' : target.mode
  return !!item.artifact_type && item.artifact_type === artifact && item.os === target.os && item.architecture === target.architecture
}
export function phaseStyle(task: Task) {
  if (task.phase === 'succeeded' || task.phase === 'resolved') return 'online'
  if (active(task)) return 'info'
  if (needsRecovery(task) || task.phase === 'failed') return 'danger'
  return 'warning'
}
export function sourceText(source?: string) {
  if (source === 'offline') return '离线包'
  return source ? sources[source] || source : '—'
}
export function stamp(value?: string, fallback = '—') {
  return value?.startsWith('0001-') ? fallback : formatDate(value, fallback)
}
export function bytes(size?: number) {
  if (size == null || size < 0) return '待确认'
  if (size < 1024) return `${size} B`
  const step = Math.min(3, Math.floor(Math.log(size) / Math.log(1024)))
  return `${Number((size / 1024 ** step).toFixed(1))} ${['B', 'KiB', 'MiB', 'GiB'][step]}`
}
export function platform(target: Pick<Target, 'os' | 'architecture'>) {
  return `${target.os || '待确认'} / ${target.architecture || '待确认'}`
}

export function manualSteps(target: Target) {
  const verify = '检查 /health 返回的版本和构建、管理端静态资源、数据库结构及媒体回调，抽查实时预览与录像回放。'
  const recover = '失败时先核实数据库和配置仍兼容，再恢复旧应用。结构不明时隔离现场，保存故障数据，在独立实例验证备份，禁止直接覆盖业务库。'
  switch (target.mode) {
    case 'quick':
      return ['安排应用和媒体服务共同停机，等录像、取证和下载结束后暂停写入。',
        '保存原镜像 ID、.env、应用配置、密钥和 zlm.ini。为 SQLite 做一致性备份，或停服关闭数据库后复制并验证。外部数据库须另行核验备份。',
        '校验同架构融合镜像，更新 VISIONNEXUS_IMAGE 并重建融合容器，保留数据和媒体挂载。', verify, recover]
    case 'standalone': case 'production':
      return ['仅重启应用。预览和管理连接会短暂中断，请避开录像、取证、下载和其他发布或备份任务。',
        '记录 Compose 项目、运行目录、旧镜像 ID、PostgreSQL 与 ZLM 的容器 ID 和启动时间。备份数据库、配置、密钥和 .env，验证备份可读。',
        '校验同架构独立应用镜像，仅更新 VISIONNEXUS_SERVICE_IMAGE_TAG 并重建应用服务，保留 PostgreSQL、ZLM 和全部挂载。',
        '核对 PostgreSQL 与 ZLM 的容器 ID、启动时间和录像挂载均未变化。' + verify, recover]
    case 'native': {
      const service = target.os === 'windows' ? '通过 Windows 服务停止应用，等待文件句柄释放，保留服务账号、权限和旧启动路径。'
        : target.os === 'darwin' ? '使用 launchd 停止应用，核验目标平台签名与配置权限。' : '通过 systemd 停止应用，保留旧版 current 指向。'
      return ['安排维护时间，等关键任务结束后停止写入。', '备份数据库、配置和密钥并验证可读，确认配置、业务数据、录像、备份和升级器均位于版本目录外。',
        service + '将已校验的程序、www/ 和许可文件部署到独立版本目录，切换启动路径并启动服务。', verify, recover]
    }
    case 'development': return ['核对目标标签和提交，保留本地修改。由开发人员或 CI/CD 构建，禁止直接覆盖源码工作区。']
    default: return ['先请运维核对部署拓扑、项目和服务名、镜像平台、运行目录、数据挂载及数据库类型。',
      '确认停机影响、备份可用性和恢复方案后，按实际部署方式选择匹配的产物和替换步骤。', verify, recover]
  }
}
