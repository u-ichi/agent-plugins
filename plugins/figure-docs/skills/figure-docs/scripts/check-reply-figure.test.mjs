import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { evaluateFiles, evaluateHtml, loadPlaywright, scoreReport } from "./check-reply-figure.mjs";

const scriptPath = fileURLToPath(new URL("./check-reply-figure.mjs", import.meta.url));

function makeViewport(viewport, width, overrides = {}) {
  return {
    viewport,
    width,
    targetHeight: 680,
    baseFontPx: 14,
    contentWidth: Math.round(width * 0.9),
    contentHeight: 340,
    widthFillRatio: 0.91,
    centerBiasPx: 0,
    loneSvgBiasPx: 0,
    horizontalOverflow: false,
    fonts: { count: 10, min: 14, median: 16, max: 17 },
    svgFonts: { count: 6, min: 15.5, median: 16, max: 16.5 },
    labelFonts: { count: 9, min: 14, median: 16, max: 16.5 },
    svgCount: 2,
    textOverlaps: 0,
    overlapSamples: [],
    textBoxOverflows: 0,
    overflowSamples: [],
    minArrowLengthPx: 56,
    tinyArrows: 0,
    pseudoDiagram: false,
    fullWidthSpaces: 0,
    maxSvgLabelChars: 8,
    ...overrides,
  };
}

test("scoreReport: 3幅すべての基準を満たす計測結果は100点で合格になる", () => {
  const report = scoreReport(
    makeViewport("normal", 728),
    makeViewport("wide", 1144),
    makeViewport("ultrawide", 1400, { contentWidth: 1080, centerBiasPx: 0 }),
  );
  assert.equal(report.pass, true);
  assert.equal(report.score, 100);
  assert.deepEqual(report.failures, []);
});

test("scoreReport: SVG無しの文字矢印図と全角スペースを不合格にする", () => {
  const bad = { pseudoDiagram: true, fullWidthSpaces: 2, svgCount: 0 };
  const report = scoreReport(
    makeViewport("normal", 728, bad),
    makeViewport("wide", 1144, bad),
    makeViewport("ultrawide", 1400, bad),
  );
  assert.equal(report.pass, false);
  const msg = report.failures.join("\n");
  assert.match(msg, /SVG無しの文字矢印図/);
  assert.match(msg, /全角スペース\(U\+3000\)が2件/);
});

test("scoreReport: 広画面でのSVG文字膨張と高さ超過を不合格にする", () => {
  const report = scoreReport(
    makeViewport("normal", 728, {
      svgFonts: { count: 6, min: 15, median: 16, max: 16 },
      labelFonts: { count: 8, min: 14, median: 16, max: 16 },
    }),
    makeViewport("wide", 1144, {
      contentHeight: 840,
      svgFonts: { count: 6, min: 24, median: 25.6, max: 26 },
      labelFonts: { count: 8, min: 14, median: 25.6, max: 26 },
    }),
    makeViewport("ultrawide", 1400, {
      contentHeight: 1020,
      svgFonts: { count: 6, min: 29, median: 31, max: 31.5 },
      labelFonts: { count: 8, min: 14, median: 31, max: 31.5 },
    }),
  );
  assert.equal(report.pass, false);
  assert.ok(report.wideToNormalSvgScale > 1.35);
  const msg = report.failures.join("\n");
  assert.match(msg, /膨張/);
  assert.match(msg, /図ラベルが拡大しすぎ/);
  assert.match(msg, /高さ過多/);
});

test("scoreReport: 広画面の横幅使用率不足と左寄せを不合格にする", () => {
  const report = scoreReport(
    makeViewport("normal", 728),
    makeViewport("wide", 1144, { contentWidth: 520, widthFillRatio: 0.46, centerBiasPx: 596 }),
    makeViewport("ultrawide", 1400, { contentWidth: 520, widthFillRatio: 0.38, centerBiasPx: 852 }),
  );
  assert.equal(report.pass, false);
  const msg = report.failures.join("\n");
  assert.match(msg, /wide\(1144px\): 横幅使用率が低く小さく見える/);
  assert.match(msg, /wide\(1144px\): 左寄せになっている/);
  assert.match(msg, /ultrawide\(1400px\): 左寄せになっている/);
});

test("scoreReport: 横はみ出し・文字重なり・枠はみ出し・極小矢印・文字サイズ不足を不合格にする", () => {
  const report = scoreReport(
    makeViewport("normal", 728, {
      horizontalOverflow: true,
      textOverlaps: 1,
      overlapSamples: ["注文受付 <-> 在庫引当"],
      textBoxOverflows: 1,
      overflowSamples: ["在庫引当トランザクション管理"],
      tinyArrows: 1,
      minArrowLengthPx: 12,
      fonts: { count: 8, min: 11, median: 13.5, max: 14 },
      labelFonts: { count: 7, min: 11, median: 13.5, max: 14 },
    }),
    makeViewport("wide", 1144),
    makeViewport("ultrawide", 1400),
  );
  assert.equal(report.pass, false);
  const msg = report.failures.join("\n");
  assert.match(msg, /横はみ出しあり/);
  assert.match(msg, /SVG文字の重なり1件/);
  assert.match(msg, /枠からはみ出すSVG文字1件/);
  assert.match(msg, /極小矢印あり/);
  assert.match(msg, /最小文字が小さすぎ/);
  assert.match(msg, /本文・図ラベル中央値が小さめ/);
});

const FLOW_SVG_BEFORE = `
<svg viewBox="0 0 560 190" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="変更前の在庫引当の流れ">
  <defs>
    <marker id="ah-b" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse">
      <path d="M0,0 L10,5 L0,10 z" fill="#5d6778" />
    </marker>
  </defs>
  <rect x="16" y="56" width="136" height="52" rx="8" fill="#dbe8fd" stroke="#2563eb" stroke-width="1.5" />
  <text x="84" y="88" text-anchor="middle" font-size="17.5" font-weight="700" fill="#1d3f8f">注文受付</text>
  <line x1="152" y1="82" x2="212" y2="82" stroke="#5d6778" stroke-width="2" marker-end="url(#ah-b)" />
  <text x="182" y="70" text-anchor="middle" font-size="17" fill="#5d6778">引当依頼</text>
  <rect x="212" y="56" width="136" height="52" rx="8" fill="#fde5d6" stroke="#c2410c" stroke-width="2" />
  <text x="280" y="88" text-anchor="middle" font-size="17.5" font-weight="700" fill="#9a3412">在庫サービス</text>
  <line x1="348" y1="82" x2="408" y2="82" stroke="#c2410c" stroke-width="2" stroke-dasharray="5 4" marker-end="url(#ah-b)" />
  <text x="378" y="70" text-anchor="middle" font-size="17" fill="#9a3412">直列ロック</text>
  <rect x="408" y="56" width="136" height="52" rx="8" fill="#f1f3f6" stroke="#9aa4b5" stroke-width="1.5" />
  <text x="476" y="88" text-anchor="middle" font-size="17.5" font-weight="700" fill="#27272a">決済サービス</text>
  <text x="280" y="152" text-anchor="middle" font-size="17" fill="#5d6778">決済応答まで在庫行ロックを保持</text>
</svg>`;

const FLOW_SVG_AFTER = `
<svg viewBox="0 0 560 190" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="変更後の在庫引当の流れ">
  <defs>
    <marker id="ah-a" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse">
      <path d="M0,0 L10,5 L0,10 z" fill="#15803d" />
    </marker>
  </defs>
  <rect x="16" y="56" width="136" height="52" rx="8" fill="#dbe8fd" stroke="#2563eb" stroke-width="1.5" />
  <text x="84" y="88" text-anchor="middle" font-size="17.5" font-weight="700" fill="#1d3f8f">注文受付</text>
  <line x1="152" y1="82" x2="212" y2="82" stroke="#15803d" stroke-width="2" marker-end="url(#ah-a)" />
  <text x="182" y="70" text-anchor="middle" font-size="17" fill="#14532d">仮引当記録</text>
  <rect x="212" y="56" width="136" height="52" rx="8" fill="#dcf3e3" stroke="#15803d" stroke-width="2" />
  <text x="280" y="88" text-anchor="middle" font-size="17.5" font-weight="700" fill="#14532d">在庫サービス</text>
  <line x1="348" y1="82" x2="408" y2="82" stroke="#15803d" stroke-width="2" marker-end="url(#ah-a)" />
  <text x="378" y="70" text-anchor="middle" font-size="17" fill="#14532d">非同期確定</text>
  <rect x="408" y="56" width="136" height="52" rx="8" fill="#dcf3e3" stroke="#15803d" stroke-width="1.5" />
  <text x="476" y="88" text-anchor="middle" font-size="17.5" font-weight="700" fill="#14532d">決済サービス</text>
  <text x="280" y="152" text-anchor="middle" font-size="17" fill="#14532d">仮引当で即時解放し決済後に確定</text>
</svg>`;

const GOOD_RESPONSIVE_HTML = `<!doctype html>
<html lang="ja">
<head>
<meta charset="utf-8">
<style>
  .fig-root {
    max-width: 1080px;
    margin: 0 auto;
  }
  .fig-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 10px;
  }
  .fig-title {
    margin: 0;
    font-size: 1.2rem;
    font-weight: 700;
  }
  .tabs {
    display: flex;
    gap: 8px;
  }
  .tabs button {
    font: inherit;
    font-size: 1rem;
    padding: 4px 12px;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--card);
    color: var(--foreground);
    cursor: pointer;
  }
  .tabs button[aria-selected="true"] {
    background: var(--primary);
    border-color: var(--primary);
    color: var(--primary-foreground);
    font-weight: 700;
  }
  .panels {
    display: block;
  }
  .panel {
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 12px;
  }
  .panel[data-active="false"] {
    display: none;
  }
  .panel-heading {
    margin: 0 0 6px;
    font-size: 1.07rem;
    font-weight: 700;
  }
  .svg-wrap {
    display: flex;
    justify-content: center;
  }
  .svg-wrap svg {
    width: 100%;
    max-width: 560px;
    height: auto;
    display: block;
  }
  .summary {
    margin: 10px 0 0;
    font-size: 1.07rem;
  }
  @media (min-width: 900px) {
    .tabs {
      display: none;
    }
    .panels {
      display: grid;
      grid-template-columns: 1fr 1fr;
      gap: 16px;
    }
    .panel[data-active="false"] {
      display: block;
    }
  }
</style>
</head>
<body>
  <div class="fig-root">
    <div class="fig-header">
      <h3 class="fig-title">変更前後の在庫引当の流れ</h3>
      <div class="tabs" role="tablist">
        <button type="button" role="tab" aria-selected="true" data-tab="before">変更前</button>
        <button type="button" role="tab" aria-selected="false" data-tab="after">変更後</button>
      </div>
    </div>
    <div class="panels">
      <section class="panel" data-panel="before" data-active="true">
        <div class="panel-heading">変更前の直列ロック</div>
        <div class="svg-wrap">${FLOW_SVG_BEFORE}</div>
      </section>
      <section class="panel" data-panel="after" data-active="false">
        <div class="panel-heading">変更後の仮引当と非同期確定</div>
        <div class="svg-wrap">${FLOW_SVG_AFTER}</div>
      </section>
    </div>
    <p class="summary">仮引当の分離により決済待ちの在庫行ロック保持を解消する。</p>
  </div>
  <script>
    for (const btn of document.querySelectorAll(".tabs button")) {
      btn.addEventListener("click", () => {
        const target = btn.dataset.tab;
        for (const b of document.querySelectorAll(".tabs button")) {
          b.setAttribute("aria-selected", String(b === btn));
        }
        for (const p of document.querySelectorAll(".panel")) {
          p.dataset.active = String(p.dataset.panel === target);
        }
      });
    }
  </script>
</body>
</html>`;

const PSEUDO_AND_FULLWIDTH_HTML = `<!doctype html>
<html lang="ja"><body>
  <div style="display:flex;gap:8px;font-size:15px">
    <span>注文受付</span><span>　→　</span><span>在庫サービス</span><span>　×　</span><span>決済サービス</span>
  </div>
</body></html>`;

const BLOWUP_AND_TALL_HTML = `<!doctype html>
<html lang="ja"><body>
  <svg viewBox="0 0 560 440" style="width:100%;height:auto;display:block" xmlns="http://www.w3.org/2000/svg">
    <defs>
      <marker id="ah-tall" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto">
        <path d="M0,0 L10,5 L0,10 z" fill="#5d6778" />
      </marker>
    </defs>
    <rect x="40" y="40" width="180" height="56" rx="8" fill="#dbe8fd" stroke="#2563eb" />
    <text x="130" y="74" text-anchor="middle" font-size="14">注文受付</text>
    <line x1="220" y1="68" x2="340" y2="68" stroke="#5d6778" stroke-width="2" marker-end="url(#ah-tall)" />
    <rect x="340" y="40" width="180" height="56" rx="8" fill="#dcf3e3" stroke="#15803d" />
    <text x="430" y="74" text-anchor="middle" font-size="14">在庫サービス</text>
    <rect x="40" y="340" width="480" height="60" rx="8" fill="#f1f3f6" stroke="#9aa4b5" />
    <text x="280" y="376" text-anchor="middle" font-size="14">広画面で単一SVGを横100%拡大すると文字も高さも膨張する</text>
  </svg>
</body></html>`;

const NARROW_LEFT_ALIGNED_HTML = `<!doctype html>
<html lang="ja"><body>
  <div>
    <h3 style="margin:0 0 8px;font-size:16px">在庫引当の流れ</h3>
    <svg viewBox="0 0 500 200" width="500" height="200" style="display:block" xmlns="http://www.w3.org/2000/svg">
      <defs>
        <marker id="ah-n" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto">
          <path d="M0,0 L10,5 L0,10 z" fill="#5d6778" />
        </marker>
      </defs>
      <rect x="20" y="60" width="180" height="52" rx="8" fill="#dbe8fd" stroke="#2563eb" />
      <text x="110" y="92" text-anchor="middle" font-size="16">注文受付</text>
      <line x1="200" y1="86" x2="300" y2="86" stroke="#5d6778" stroke-width="2" marker-end="url(#ah-n)" />
      <rect x="300" y="60" width="180" height="52" rx="8" fill="#dcf3e3" stroke="#15803d" />
      <text x="390" y="92" text-anchor="middle" font-size="16">在庫サービス</text>
    </svg>
  </div>
</body></html>`;

const OVERLAP_AND_TINY_ARROW_HTML = `<!doctype html>
<html lang="ja"><body>
  <div style="max-width:960px;margin:0 auto">
    <svg viewBox="0 0 920 220" style="width:100%;height:auto;display:block" xmlns="http://www.w3.org/2000/svg">
      <defs>
        <marker id="ah-o" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto">
          <path d="M0,0 L10,5 L0,10 z" fill="#5d6778" />
        </marker>
      </defs>
      <rect x="40" y="60" width="60" height="44" rx="6" fill="#dbe8fd" stroke="#2563eb" />
      <text x="70" y="88" text-anchor="middle" font-size="16">枠幅を超える長いサービス名</text>
      <line x1="100" y1="82" x2="112" y2="82" stroke="#5d6778" stroke-width="2" marker-end="url(#ah-o)" />
      <rect x="112" y="60" width="180" height="44" rx="6" fill="#dcf3e3" stroke="#15803d" />
      <text x="202" y="88" text-anchor="middle" font-size="16">在庫サービス</text>
      <text x="206" y="90" text-anchor="middle" font-size="16">重複ラベル</text>
    </svg>
  </div>
</body></html>`;

let chromium = null;
try {
  chromium = loadPlaywright().chromium;
} catch {}

let sharedBrowser = null;

test("見本の切替図と head のない HTML を標準モードで測る", { skip: !chromium }, async () => {
  const html = execFileSync(process.execPath, ["stepper.mjs", "examples/expense-approval.json"], {
    cwd: path.dirname(scriptPath), encoding: "utf8", stdio: ["ignore", "pipe", "pipe"],
  });
  const sample = await evaluateHtml(html, { browser: sharedBrowser });
  assert.deepEqual(sample.failures, []);
  const short = await evaluateHtml('<!doctype html><html><body><svg width="100%" height="100"></svg></body></html>', { browser: sharedBrowser });
  assert.ok(short.normal.contentHeight < 150);
});

test("個別の tspan、CSS の矢じり、単独の掛け算記号を見落とさない", { skip: !chromium }, async () => {
  const measure = html => evaluateHtml(html, { browser: sharedBrowser });
  const { normal } = await measure(`<svg width="100%" height="120">
    <text><tspan x="50" y="50" font-size="8">文字</tspan><tspan x="50" y="50" font-size="16">重複</tspan></text>
    <path d="M10 80H20" stroke="black" style="marker-end:url(#arrow)"/></svg>`);
  assert.equal(normal.fonts.min, 8);
  assert.equal(normal.textOverlaps, 1);
  assert.equal(normal.tinyArrows, 1);
  const cross = await measure('<div style="display:flex"><b>A</b><span>×</span><b>B</b></div>');
  assert.equal(cross.normal.pseudoDiagram, true);
});

test("通常幅だけの左寄せと文字サイズの境界外を不合格にする", () => {
  for (const overrides of [{ loneSvgBiasPx: 412 }, ...[14.9, 18.1].map(median => ({ labelFonts: { median, max: 19 } }))]) {
    const report = scoreReport(makeViewport("normal", 728, overrides), makeViewport("wide", 1144), makeViewport("ultrawide", 1400));
    assert.equal(report.pass, false);
  }
});
before(async () => {
  if (chromium) sharedBrowser = await chromium.launch();
});
after(async () => {
  if (sharedBrowser) await sharedBrowser.close();
});

test(
  "evaluateHtml: レスポンシブ2列・中央揃え・狭幅タブの正常系HTMLが3幅すべて通過し100点になる",
  { skip: !chromium && "playwright が無い" },
  async () => {
    const report = await evaluateHtml(GOOD_RESPONSIVE_HTML);
    assert.equal(report.pass, true, `failures: ${report.failures.join("; ")}`);
    assert.equal(report.score, 100, `warnings: ${report.warnings.join("; ")}`);
    assert.deepEqual(report.failures, []);
    assert.ok(report.wide.widthFillRatio >= 0.75);
    assert.ok(report.wide.centerBiasPx <= 24);
    assert.ok(report.ultrawide.centerBiasPx <= 24);
    assert.ok(report.wideToNormalSvgScale <= 1.35);
  },
);

test(
  "evaluateHtml: SVG無しの文字矢印図と全角スペースを実ブラウザ計測で不合格にする",
  { skip: !chromium && "playwright が無い" },
  async () => {
    const report = await evaluateHtml(PSEUDO_AND_FULLWIDTH_HTML, { browser: sharedBrowser });
    assert.equal(report.pass, false);
    assert.equal(report.normal.pseudoDiagram, true);
    assert.ok(report.normal.fullWidthSpaces >= 2);
    const msg = report.failures.join("\n");
    assert.match(msg, /SVG無しの文字矢印図/);
    assert.match(msg, /全角スペース\(U\+3000\)/);
  },
);

test(
  "evaluateHtml: 広画面でのSVG膨張と高さ660px超過を実ブラウザ計測で不合格にする",
  { skip: !chromium && "playwright が無い" },
  async () => {
    const report = await evaluateHtml(BLOWUP_AND_TALL_HTML, { browser: sharedBrowser });
    assert.equal(report.pass, false);
    assert.ok(report.wideToNormalSvgScale > 1.35);
    assert.ok(report.wide.contentHeight > 660);
    assert.ok(report.wide.labelFonts.max > 21.5);
    const msg = report.failures.join("\n");
    assert.match(msg, /膨張/);
    assert.match(msg, /図ラベルが拡大しすぎ/);
    assert.match(msg, /高さ過多/);
  },
);

test(
  "evaluateHtml: 広画面で狭すぎる固定幅かつ左寄せの図を実ブラウザ計測で不合格にする",
  { skip: !chromium && "playwright が無い" },
  async () => {
    const report = await evaluateHtml(NARROW_LEFT_ALIGNED_HTML, { browser: sharedBrowser });
    assert.equal(report.pass, false);
    assert.ok(report.wide.widthFillRatio < 0.75);
    assert.ok(report.wide.centerBiasPx > 24);
    assert.ok(report.ultrawide.centerBiasPx > 24);
    const msg = report.failures.join("\n");
    assert.match(msg, /横幅使用率が低く小さく見える/);
    assert.match(msg, /wide\(1144px\): 左寄せになっている/);
    assert.match(msg, /ultrawide\(1400px\): 左寄せになっている/);
  },
);

test(
  "evaluateHtml: SVG文字重なり・枠はみ出し・水平20px未満の極小矢印を実ブラウザ計測で不合格にする",
  { skip: !chromium && "playwright が無い" },
  async () => {
    const report = await evaluateHtml(OVERLAP_AND_TINY_ARROW_HTML, { browser: sharedBrowser });
    assert.equal(report.pass, false);
    assert.ok(report.normal.textOverlaps > 0);
    assert.ok(report.normal.textBoxOverflows > 0);
    assert.ok(report.normal.tinyArrows > 0);
    const msg = report.failures.join("\n");
    assert.match(msg, /SVG文字の重なり/);
    assert.match(msg, /枠からはみ出すSVG文字/);
    assert.match(msg, /極小矢印あり/);
  },
);

test(
  "evaluateFiles と CLI --json: ファイル評価結果のJSONと終了コードを返す",
  { skip: !chromium && "playwright が無い" },
  async () => {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "check-reply-figure-"));
    const goodFile = path.join(tmpDir, "good.html");
    const badFile = path.join(tmpDir, "bad.html");
    try {
      fs.writeFileSync(goodFile, GOOD_RESPONSIVE_HTML);
      fs.writeFileSync(badFile, PSEUDO_AND_FULLWIDTH_HTML);

      const results = await evaluateFiles([goodFile, badFile]);
      assert.equal(results.length, 2);
      assert.equal(results[0].file, "good.html");
      assert.equal(results[0].pass, true);
      assert.equal(results[1].file, "bad.html");
      assert.equal(results[1].pass, false);

      const stdout = execFileSync(process.execPath, [scriptPath, "--json", goodFile], {
        encoding: "utf8",
      });
      const parsed = JSON.parse(stdout);
      assert.equal(parsed.length, 1);
      assert.equal(parsed[0].pass, true);
      assert.equal(parsed[0].score, 100);

      assert.throws(
        () => execFileSync(process.execPath, [scriptPath, "--json", badFile], { encoding: "utf8" }),
        (err) => {
          const failedJson = JSON.parse(err.stdout);
          return err.status === 1 && failedJson[0].pass === false;
        },
      );
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  },
);
