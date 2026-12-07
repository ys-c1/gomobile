#!/usr/bin/env node
// V8（页面 JS 运行时）侧 JSON 编解码成本校准。
//
// 用途：internal/chunk 的 Go 扫描测的是 Go 原生端真实耗时；页面端的桥接序列化
// 以题面 3000ms 观测为锚按字节线性建模。本脚本给出同构两万条语料在 Node/V8
// 下的真实 JSON.stringify/parse 成本，证明“纯 JSON 编解码本身只有十几毫秒，
// 题面 3s 卡顿来自桥接整包编码/穿越”，以及分片后单片成本随批大小线性下降。
//
// 用法：node scripts/v8-calibrate.mjs [out.json]
// 环境需 Node 18+（本机实测 v22）。
import { writeFileSync } from 'node:fs';

const n = 20000;
const tags = ['gps', 'wifi', 'cell', 'ble'];
const recs = [];
for (let i = 0; i < n; i++) {
  recs.push({
    id: `dev-${String(i).padStart(8, '0')}`,
    type: 'fix',
    name: `点位-${i}`,
    lat: 31.0 + (i % 1000) * 0.0001,
    lon: 121.0 + (i % 900) * 0.0001,
    acc: 8 + (i % 40),
    at_ms: 1733000000000 + i * 1000,
    tags: [tags[i % 4], tags[(i + 1) % 4]],
    meta: { src: 'bridge', seq: i, ok: i % 7 !== 0 },
  });
}

const full = JSON.stringify(recs);
function timeAvg(reps, fn) {
  fn(); // 预热
  const t0 = performance.now();
  for (let r = 0; r < reps; r++) fn();
  return (performance.now() - t0) / reps;
}

const rows = [];
const fullStringifyMS = timeAvg(20, () => JSON.stringify(recs));
const fullParseMS = timeAvg(20, () => JSON.parse(full));
for (const k of [16, 32, 64, 128, 256, 512, 1000, 2000, 5000, 20000]) {
  const batch = recs.slice(0, k);
  const b = JSON.stringify(batch);
  const reps = k >= 20000 ? 20 : 200;
  rows.push({
    records: k,
    bytes: b.length,
    stringify_avg_us: +(timeAvg(reps, () => JSON.stringify(batch)) * 1000).toFixed(2),
    parse_avg_us: +(timeAvg(reps, () => JSON.parse(b)) * 1000).toFixed(2),
  });
}

const out = {
  runtime: process.version,
  platform: process.platform,
  corpus_records: n,
  corpus_bytes: full.length,
  full_stringify_avg_ms: +fullStringifyMS.toFixed(3),
  full_parse_avg_ms: +fullParseMS.toFixed(3),
  note: '纯 V8 JSON 成本；题面 3000ms 页面阻塞来自桥接整包编码/穿越，分片按元素批切分后单片成本见 rows。',
  batches: rows,
};
console.log(JSON.stringify(out, null, 2));
const outPath = process.argv[2];
if (outPath) writeFileSync(outPath, JSON.stringify(out, null, 2));
