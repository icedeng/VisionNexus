import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
const { outputText } = ts.transpileModule(
  readFileSync(new URL("../src/utils/recordings.ts", import.meta.url), "utf8"),
  { compilerOptions: { module: ts.ModuleKind.ESNext } }
);
const {
  calendarCells,
  eventSegments,
  recordingDateRange,
  recordingMediaPath,
  recordingTime,
  recordingLabel,
  localDateInput,
} = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString("base64")}`
);

test("完整月历保留月份边界，周一起始，支持闰年和跨年", () => {
  const november = calendarCells("2026-11");
  assert.equal(november[6], "2026-11-01");
  assert.equal(november[8], "2026-11-03");
  assert.equal(november.filter(Boolean).length, 30);
  assert.equal(calendarCells("2024-02").filter(Boolean).length, 29);
  assert.ok(calendarCells("2026-12").includes("2026-12-31"));
  assert.equal(calendarCells("2027-01").filter(Boolean).length, 31);
});
test("平台录像按本地自然日或月查询，相邻区间共用零点边界", () => {
  const day = recordingDateRange("2026-11-03");
  assert.equal(new Date(day.start_ms).getHours(), 0);
  assert.equal(localDateInput(new Date(day.end_ms - 1)), "2026-11-03");
  assert.equal(day.end_ms, recordingDateRange("2026-11-04").start_ms);
  const month = recordingDateRange("2026-12", true);
  assert.equal(localDateInput(new Date(month.start_ms)), "2026-12-01");
  assert.equal(localDateInput(new Date(month.end_ms - 1)), "2026-12-31");
  assert.equal(month.end_ms, recordingDateRange("2027-01", true).start_ms);
  assert.equal(
    recordingTime("2026-11-03 14:39:19"),
    new Date(2026, 10, 3, 14, 39, 19).getTime()
  );
});
test("回放编码原始文件路径，拒绝目录穿越和外部地址", () => {
  assert.equal(
    recordingMediaPath("/rtp/ch1/2026-11-03/a b#?.mp4"),
    "/static/recordings/rtp/ch1/2026-11-03/a%20b%23%3F.mp4"
  );
  for (const path of [
    "",
    "../file.mp4",
    "rtp/../file.mp4",
    "rtp/./file.mp4",
    "https://other/file.mp4",
    "rtp\\file.mp4",
  ])
    assert.throws(() => recordingMediaPath(path));
});

test("事件匹配忽略已删除片段，边界归入下一段并按时间寻找前后最近录像", () => {
  const left = { start_ms: 10, end_ms: 20 }, right = { start_ms: 20, end_ms: 30 };
  assert.equal(eventSegments([left, right], 20).match, right);
  const gap = eventSegments([{ start_ms: 50, end_ms: 60 }, { ...right, delete_flag: true }, left, { start_ms: 40, end_ms: 45 }], 24);
  assert.equal(gap.match, undefined);
  assert.equal(gap.before, left);
  assert.equal(gap.after.start_ms, 40);
});

test("录像策略与媒体节点实际状态分别展示", () => {
  const channel = { ext: { record_mode: "always" } };
  assert.equal(recordingLabel(channel), "策略已开启，录制状态未知");
  assert.equal(recordingLabel({ ...channel, recording_status: "idle" }), "策略已开启，当前未录制");
  assert.equal(recordingLabel({ ...channel, recording_status: "recording" }), "正在录制");
  assert.equal(recordingLabel({ recording_status: "recording" }), "策略已关闭，仍在录制");
});

test("录像执行失败仍回读已保存策略，回读失败时不沿用旧的录制状态", async () => {
  const { outputText } = ts.transpileModule(
    readFileSync(new URL("../src/services/recordingStatus.ts", import.meta.url), "utf8"),
    { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }
  );
  const mod = {};
  const api = {
    async recordMode() { throw new Error("媒体节点未执行"); },
    async channel(id, includeStatus) {
      assert.equal(includeStatus, true);
      return { data: { id, ext: { record_mode: "always" }, recording_status: "idle" } };
    },
  };
  new Function("exports", "require", outputText)(mod, () => ({ api, errorMessage: e => e.message }));
  const channel = { id: "ch1", ext: { record_mode: "none" } };
  await assert.rejects(mod.syncRecording(channel, "always"), /媒体节点未执行/);
  assert.equal(channel.ext.record_mode, "always");
  assert.equal(channel.recording_status, "idle");
  api.channel = async () => { throw new Error("连接失败"); };
  await assert.rejects(mod.syncRecording(channel), /无法核对/);
  assert.equal(channel.ext.record_mode, "always");
  assert.equal(channel.recording_status, "unknown");
});
