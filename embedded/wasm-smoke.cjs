#!/usr/bin/env node
/**
 * v5 #4 验收：wasm 内核冒烟（sqlformat/sqlrisk/masking 各 ≥3 用例经 node 执行）。
 *
 * 用法（需先 `bash embedded/build.sh` 产出 dbcore.wasm）：
 *   GOROOT=<go root> node embedded/wasm-smoke.cjs
 *
 * 若 wasm 产物不存在，脚本明确报错退出（不冒充绿）。
 */
const fs = require('node:fs');
const path = require('node:path');

const here = __dirname;
const wasmPath = path.join(here, '..', 'build', 'embedded', 'dbcore.wasm');
if (!fs.existsSync(wasmPath)) {
  console.error('[wasm-smoke] MISSING dbcore.wasm — run: bash embedded/build.sh');
  process.exit(1);
}

const goroot = process.env.GOROOT || require('node:child_process').execFileSync('go', ['env', 'GOROOT'], { encoding: 'utf8' }).trim();
const wasmExecPath = path.join(goroot, 'lib', 'wasm', 'wasm_exec.js');
if (!fs.existsSync(wasmExecPath)) {
  console.error(`[wasm-smoke] MISSING ${wasmExecPath}`);
  process.exit(1);
}

require(wasmExecPath);

(async () => {
  const go = new Go();
  const bytes = fs.readFileSync(wasmPath);
  const result = await WebAssembly.instantiate(bytes, go.importObject);
  // Go wasm 的 main 会退出；用事件循环保持实例存活直到我们拿到导出。
  go.run(result.instance);
  // 导出函数在 init() 中挂到 globalThis；等待一个 tick 让 init 完成。
  await new Promise((r) => setImmediate(r));

  if (typeof globalThis.dbcore_dispatch !== 'function') {
    console.error('[wasm-smoke] dbcore_dispatch export missing — ABI drift (Gate 17)');
    process.exit(1);
  }

  const cases = {
    sqlrisk: [
      { sql: 'SELECT * FROM users' },
      { sql: 'INSERT INTO t VALUES (1)' },
      { sql: 'DELETE FROM users' },
    ],
    sqlformat: [
      { sql: 'select a,b from t' },
      { sql: 'select * from t where a=1' },
      { sql: 'UPDATE t SET a=1' },
    ],
    masking: [
      { columns: ['id', 'email'], rows: [[1, 'a@example.com']] },
      { columns: ['id', 'email'], rows: [[2, 'b@example.com']] },
      { columns: ['card'], rows: [['4111111111111111']] },
    ],
  };

  let total = 0;
  for (const [capability, inputs] of Object.entries(cases)) {
    for (const input of inputs) {
      const req = JSON.stringify({ capability, input });
      const raw = globalThis.dbcore_dispatch(req);
      const res = JSON.parse(raw);
      if (res.error || !res.output) {
        console.error(`[wasm-smoke] FAIL ${capability}: ${raw}`);
        process.exit(1);
      }
      total++;
    }
    console.log(`[wasm-smoke] ${capability}: ${inputs.length} case(s) OK`);
  }
  console.log(`[wasm-smoke] all ${total} case(s) passed via node`);
  process.exit(0);
})().catch((e) => { console.error(e); process.exit(1); });
