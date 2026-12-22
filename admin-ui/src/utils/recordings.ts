/** 将服务本地时间转换为兼容各浏览器的时间格式。 */
export function recordingTime(value?: string) {
  return value ? new Date(value.replace(" ", "T")).getTime() : NaN;
}
export function localDateInput(value: Date) {
  return `${value.getFullYear()}-${String(value.getMonth() + 1).padStart(
    2,
    "0"
  )}-${String(value.getDate()).padStart(2, "0")}`;
}
export function calendarCells(month: string): (string | null)[] {
  const first = new Date(`${month}-01T00:00:00`);
  const offset = (first.getDay() + 6) % 7;
  const count = new Date(
    first.getFullYear(),
    first.getMonth() + 1,
    0
  ).getDate();
  return Array.from({ length: 42 }, (_, index) => {
    const day = index - offset + 1;
    return day > 0 && day <= count
      ? `${month}-${String(day).padStart(2, "0")}`
      : null;
  });
}
/** 平台录像按左闭右开区间查询，结束时间为下一自然日或月的零点。 */
export function recordingDateRange(value: string, wholeMonth = false) {
  const start = new Date(`${wholeMonth ? `${value}-01` : value}T00:00:00`);
  const end = new Date(start);
  if (wholeMonth) end.setMonth(end.getMonth() + 1);
  else end.setDate(end.getDate() + 1);
  return { start_ms: start.getTime(), end_ms: end.getTime() };
}
/** 编码各路径段，保留目录结构；不接受父目录、绝对地址及反斜杠。 */
export function recordingMediaPath(path: string) {
  const segments = path.replace(/^\/+/, "").split("/");
  if (
    segments.some(
      (part) => !part || part === "." || part === ".." || /[\\:]/.test(part)
    )
  )
    throw new Error("录像文件路径无效");
  return `/static/recordings/${segments.map(encodeURIComponent).join("/")}`;
}

// 采用与录像查询一致的左闭右开区间，不依赖服务端返回顺序。
export function eventSegments<T extends { start_ms: number; end_ms: number; delete_flag?: boolean }>(items: T[], time: number) {
  let before: T | undefined, after: T | undefined, match: T | undefined
  for (const item of items) {
    if (item.delete_flag || item.end_ms <= item.start_ms) continue
    if (item.end_ms <= time) {
      if (!before || item.end_ms > before.end_ms) before = item
    } else if (item.start_ms > time) {
      if (!after || item.start_ms < after.start_ms) after = item
    } else if (!match || item.start_ms > match.start_ms) match = item
  }
  return { before, after, match }
}

/** 媒体节点返回实时状态，策略只用于说明期望值。 */
export function recordingLabel(channel: import('../types/api').ApiChannel) {
  const enabled = channel.ext?.record_mode === 'always'
  if (channel.recording_status === 'recording') return enabled ? '正在录制' : '策略已关闭，仍在录制'
  if (channel.recording_status === 'idle') return enabled ? '策略已开启，当前未录制' : '未录制'
  return enabled ? '策略已开启，录制状态未知' : '录制状态未知'
}
