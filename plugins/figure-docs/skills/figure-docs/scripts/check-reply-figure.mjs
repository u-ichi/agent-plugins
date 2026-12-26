#!/usr/bin/env node
// 対話コンソールの返信内インライン HTML 図を3幅（728px・1144px・1400px）で描画計測し採点する。
// 使い方: node check-reply-figure.mjs [--json] <file1.html> [file2.html ...]
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { pathToFileURL } from "node:url";

const require = createRequire(import.meta.url);
let cachedPlaywright = null;
let cachedGlobalNodeModules = undefined;

function getGlobalNodeModules() {
  if (cachedGlobalNodeModules !== undefined) return cachedGlobalNodeModules;
  try {
    cachedGlobalNodeModules = execFileSync("npm", ["root", "-g"], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
  } catch {
    cachedGlobalNodeModules = "";
  }
  return cachedGlobalNodeModules;
}

export function loadPlaywright() {
  if (cachedPlaywright) return cachedPlaywright;
  try {
    cachedPlaywright = require("playwright");
    return cachedPlaywright;
  } catch {}

  const envPaths = (process.env.NODE_PATH || "")
    .split(path.delimiter)
    .map((p) => p.trim())
    .filter(Boolean);
  const searchPaths = [process.cwd(), ...envPaths];
  for (const dir of searchPaths) {
    try {
      cachedPlaywright = require(require.resolve("playwright", { paths: [dir] }));
      return cachedPlaywright;
    } catch {}
  }

  const globalRoot = getGlobalNodeModules();
  if (globalRoot) {
    try {
      cachedPlaywright = require(require.resolve("playwright", { paths: [globalRoot] }));
      return cachedPlaywright;
    } catch {}
  }

  throw new Error("playwright module not found");
}

export const VIEWPORTS = [
  { name: "normal", width: 728, targetHeight: 680 },
  { name: "wide", width: 1144, targetHeight: 680 },
  { name: "ultrawide", width: 1400, targetHeight: 680 },
];

const CONSOLE_BASE_STYLE = `
:root {
  color-scheme: light;
  --background: #fcfcfc;
  --foreground: #27272a;
  --muted: #fafafa;
  --muted-foreground: #71717b;
  --card: #ffffff;
  --card-foreground: #27272a;
  --popover: #ffffff;
  --popover-foreground: #27272a;
  --secondary: #fafafa;
  --secondary-foreground: #27272a;
  --border: #e4e4e7;
  --input: #d4d4d8;
  --ring: #1b4ed8;
  --primary: #1b4ed8;
  --primary-foreground: #ffffff;
  --accent: #1b4ed8;
  --accent-foreground: #ffffff;
  --accent-surface: #f4f4f5;
  --accent-surface-foreground: #18181b;
  --destructive: #dc2626;
  --destructive-foreground: #ffffff;
  --destructive-surface: #fef2f2;
  --warning: #d97706;
  --warning-foreground: #bb4d00;
  --warning-surface: #fcf4e8;
  --success: #16a34a;
  --success-foreground: #047857;
  --info: #2563eb;
  --info-foreground: #1d4ed8;
  --code-background: #ffffff;
  --code-foreground: #27272a;
  --text-primary: #1d2430;
  --text-secondary: #5d6778;
  --text-muted: #9aa4b5;
  --text-accent: #2563eb;
  --surface-1: #f8f9fb;
  --blue-fill: #dbe8fd;
  --blue-line: #2563eb;
  --blue-text: #1d3f8f;
  --coral-fill: #fde5d6;
  --coral-line: #c2410c;
  --coral-text: #9a3412;
  --gray-fill: #f1f3f6;
  --gray-line: #9aa4b5;
  --green-fill: #dcf3e3;
  --green-line: #15803d;
  --green-text: #14532d;
  --radius: 0.625rem;
  --font-sans: "Noto Sans JP", "Hiragino Sans", "Yu Gothic", Meiryo, sans-serif;
  --font-mono: Menlo, Consolas, monospace;
}
html {
  box-sizing: border-box;
  padding: 8px;
  background: var(--background);
  color: var(--foreground);
  font-family: var(--font-sans);
  font-size: 14px;
  line-height: 1.5;
}
body { margin: 0; }
`;

function injectBaseStyle(html) {
  if (html.includes('id="console-base-style"')) return html;
  const tag = `<style id="console-base-style">${CONSOLE_BASE_STYLE}</style>`;
  if (/<head\b[^>]*>/i.test(html)) {
    return html.replace(/<head\b[^>]*>/i, (m) => `${m}\n${tag}`);
  }
  if (/<html[^>]*>/i.test(html)) {
    return html.replace(/<html[^>]*>/i, (m) => `${m}\n<head>${tag}</head>`);
  }
  if (/<!doctype[^>]*>/i.test(html)) {
    return html.replace(/<!doctype[^>]*>/i, (m) => `${m}\n${tag}`);
  }
  return `<!doctype html>\n<head>${tag}</head>\n<body>\n${html}\n</body>`;
}

function quantile(sorted, q) {
  if (!sorted.length) return 0;
  const idx = (sorted.length - 1) * q;
  const lo = Math.floor(idx);
  const hi = Math.ceil(idx);
  return lo === hi ? sorted[lo] : sorted[lo] + (sorted[hi] - sorted[lo]) * (idx - lo);
}

async function measureViewport(browser, html, { name, width, targetHeight }) {
  const page = await browser.newPage({ viewport: { width, height: targetHeight } });
  try {
    await page.setContent(injectBaseStyle(html), { waitUntil: "load" });
    await page.waitForTimeout(80);
    const data = await page.evaluate(({ vpWidth }) => {
      const baseFontPx = parseFloat(getComputedStyle(document.documentElement).fontSize) || 14;

      const isHiddenChain = (el) => {
        let cur = el;
        while (cur && cur.nodeType === 1) {
          if (cur.hasAttribute("hidden")) return true;
          const st = getComputedStyle(cur);
          if (st.display === "none" || st.visibility === "hidden" || parseFloat(st.opacity) === 0) {
            return true;
          }
          if (cur === document.body) break;
          cur = cur.parentElement;
        }
        return false;
      };

      const isVisibleBox = (el) => {
        if (!el || el.closest("defs") || isHiddenChain(el)) return false;
        const r = el.getBoundingClientRect();
        return r.width > 0.5 && r.height > 0.5;
      };

      const isVisibleGeometry = (el) => {
        if (!el || el.closest("defs") || isHiddenChain(el)) return false;
        const r = el.getBoundingClientRect();
        return r.width > 0.5 || r.height > 0.5;
      };

      const isTransparentColor = (value) => {
        if (!value || value === "transparent") return true;
        const m = value.match(/^rgba?\(([^)]+)\)$/i);
        if (!m) return false;
        const parts = m[1].split(",").map((s) => s.trim());
        return parts.length >= 4 && parseFloat(parts[3]) === 0;
      };

      const hasPaintedBox = (el) => {
        const tag = el.tagName.toUpperCase();
        if (["SVG", "IMG", "CANVAS", "TABLE", "HR", "BUTTON", "INPUT", "SELECT", "SUMMARY"].includes(tag)) {
          return true;
        }
        const st = getComputedStyle(el);
        if (!isTransparentColor(st.backgroundColor)) return true;
        if (st.boxShadow && st.boxShadow !== "none") return true;
        for (const side of ["Top", "Right", "Bottom", "Left"]) {
          const bw = parseFloat(st[`border${side}Width`]) || 0;
          const bs = st[`border${side}Style`];
          const bc = st[`border${side}Color`];
          if (bw > 0 && bs && bs !== "none" && !isTransparentColor(bc)) return true;
        }
        return false;
      };

      const htmlSizes = [];
      const svgSizes = [];
      const allLabelSizes = [];
      const textRangeRects = [];
      let fullWidthSpaces = 0;

      const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      let node;
      while ((node = walker.nextNode())) {
        const raw = node.nodeValue || "";
        if (!raw) continue;
        const el = node.parentElement;
        if (!el || el.closest("svg, script, style, noscript")) continue;
        if (isHiddenChain(el)) continue;
        const fwMatches = raw.match(/\u3000/g);
        if (fwMatches) fullWidthSpaces += fwMatches.length;
        if (!raw.trim()) continue;
        if (!isVisibleBox(el)) continue;

        const range = document.createRange();
        range.selectNodeContents(node);
        const rr = range.getBoundingClientRect();
        if (rr.width > 0.5 && rr.height > 0.5 && rr.width <= vpWidth + 4) {
          textRangeRects.push(rr);
        }

        const px = parseFloat(getComputedStyle(el).fontSize);
        if (px > 0) {
          htmlSizes.push(px);
          const tag = el.tagName.toLowerCase();
          if (!/^h[1-6]$/.test(tag) && !el.classList.contains("sec-title")) {
            allLabelSizes.push(px);
          }
        }
      }

      const svgs = Array.from(document.querySelectorAll("svg")).filter(isVisibleBox);
      let textOverlaps = 0;
      const overlapSamples = [];
      let textBoxOverflows = 0;
      const overflowSamples = [];
      let minArrowLengthPx = null;
      let tinyArrows = 0;
      let maxSvgLabelChars = 0;

      for (const svg of svgs) {
        const texts = Array.from(svg.querySelectorAll("text")).filter((t) => !t.closest("defs") && !isHiddenChain(t));
        const textRects = [];
        for (const t of texts) {
          const raw = t.textContent || "";
          const fwMatches = raw.match(/\u3000/g);
          if (fwMatches) fullWidthSpaces += fwMatches.length;
          const ctm = t.getScreenCTM();
          const scale = ctm ? Math.hypot(ctm.a, ctm.b) : 1;
          const tspans = Array.from(t.querySelectorAll("tspan")).filter((ts) => !isHiddenChain(ts) && (ts.textContent || "").trim());
          if (tspans.length > 0) {
            for (const ts of tspans) {
              const content = (ts.textContent || "").trim();
              const r = ts.getBoundingClientRect();
              if (r.width <= 0.5 || r.height <= 0.5) continue;
              const tsCtm = ts.getScreenCTM() || ctm;
              const tsScale = tsCtm ? Math.hypot(tsCtm.a, tsCtm.b) : scale;
              const fs = parseFloat(getComputedStyle(ts).fontSize) || 14;
              const renderedPx = fs * tsScale;
              svgSizes.push(renderedPx);
              allLabelSizes.push(renderedPx);
              if (content.length > maxSvgLabelChars) maxSvgLabelChars = content.length;
              textRects.push({ text: content, r, renderedPx });
            }
          } else {
            const content = raw.trim();
            if (!content) continue;
            const r = t.getBoundingClientRect();
            if (r.width <= 0.5 || r.height <= 0.5) continue;
            const fs = parseFloat(getComputedStyle(t).fontSize) || 14;
            const renderedPx = fs * scale;
            svgSizes.push(renderedPx);
            allLabelSizes.push(renderedPx);
            if (content.length > maxSvgLabelChars) maxSvgLabelChars = content.length;
            textRects.push({ text: content, r, renderedPx });
          }
        }

        for (let i = 0; i < textRects.length; i++) {
          for (let j = i + 1; j < textRects.length; j++) {
            const a = textRects[i].r;
            const b = textRects[j].r;
            const ox = Math.min(a.right, b.right) - Math.max(a.left, b.left);
            const oy = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
            if (ox > 3 && oy > 3) {
              textOverlaps++;
              if (overlapSamples.length < 3) {
                overlapSamples.push(`${textRects[i].text} <-> ${textRects[j].text}`);
              }
            }
          }
        }

        const rects = Array.from(svg.querySelectorAll("rect"))
          .filter(isVisibleBox)
          .map((el) => ({ el, r: el.getBoundingClientRect() }))
          .filter(({ r }) => r.width >= 40 && r.height >= 20 && r.height <= 90);
        for (const tr of textRects) {
          const cx = (tr.r.left + tr.r.right) / 2;
          const cy = (tr.r.top + tr.r.bottom) / 2;
          const holders = rects
            .filter(({ r }) => cx >= r.left && cx <= r.right && cy >= r.top && cy <= r.bottom)
            .sort((a, b) => a.r.width * a.r.height - b.r.width * b.r.height);
          if (holders.length > 0) {
            const h = holders[0].r;
            if (tr.r.left < h.left - 3 || tr.r.right > h.right + 3) {
              textBoxOverflows++;
              if (overflowSamples.length < 3) overflowSamples.push(tr.text);
            }
          }
        }

        const arrows = Array.from(svg.querySelectorAll("line, path, polyline")).filter((el) => {
          if (!isVisibleGeometry(el)) return false;
          if (el.hasAttribute("marker-end") || el.hasAttribute("marker-start")) return true;
          const st = getComputedStyle(el);
          return (st.markerEnd && st.markerEnd !== "none") || (st.markerStart && st.markerStart !== "none");
        });
        for (const a of arrows) {
          const r = a.getBoundingClientRect();
          const len = Math.hypot(r.width, r.height);
          if (minArrowLengthPx === null || len < minArrowLengthPx) minArrowLengthPx = len;
          if (len < 20) tinyArrows++;
        }
      }

      const bodyText = document.body.innerText || "";
      const hasStandaloneCross = Array.from(document.body.querySelectorAll("*")).some(
        (el) => !el.closest("svg, script, style, noscript") && !isHiddenChain(el) && el.children.length === 0 && (el.textContent || "").trim() === "×",
      );
      const hasArrowGlyphs = /[→←↑↓↔⇒⇐⇔⟶⟵➔➜➡▶◀]|->|<-|(?:^|\s)×(?:\s|$)/.test(bodyText) || hasStandaloneCross;
      const pseudoDiagram = svgs.length === 0 && hasArrowGlyphs;

      const paintedItems = [];
      let maxBottom = 0;
      for (const el of Array.from(document.body.querySelectorAll("*"))) {
        if (!isVisibleBox(el)) continue;
        const r = el.getBoundingClientRect();
        if (r.bottom > maxBottom) maxBottom = r.bottom;
        if (r.width <= vpWidth + 4 && hasPaintedBox(el)) {
          paintedItems.push({ el, r });
        }
      }
      for (const rr of textRangeRects) {
        if (rr.bottom > maxBottom) maxBottom = rr.bottom;
      }

      const horizontalBoxes = [...paintedItems.map((x) => x.r), ...textRangeRects];
      let minLeft = Infinity;
      let maxRight = 0;
      for (const r of horizontalBoxes) {
        if (r.left < minLeft) minLeft = r.left;
        if (r.right > maxRight) maxRight = r.right;
      }

      let loneSvgBiasPx = 0;
      for (const svg of svgs) {
        const sr = svg.getBoundingClientRect();
        if (sr.width >= vpWidth - 48) continue;
        const hasSidePainted = paintedItems.some(({ el, r }) => {
          if (el === svg || svg.contains(el) || el.contains(svg)) return false;
          const vOverlap = Math.min(sr.bottom, r.bottom) - Math.max(sr.top, r.top);
          const hOverlap = Math.min(sr.right, r.right) - Math.max(sr.left, r.left);
          return vOverlap > 20 && hOverlap <= 4;
        });
        const hasSideText = textRangeRects.some((r) => {
          const vOverlap = Math.min(sr.bottom, r.bottom) - Math.max(sr.top, r.top);
          const hOverlap = Math.min(sr.right, r.right) - Math.max(sr.left, r.left);
          return vOverlap > 12 && hOverlap <= 4;
        });
        if (!hasSidePainted && !hasSideText) {
          const leftGap = Math.max(0, sr.left);
          const rightGap = Math.max(0, vpWidth - sr.right);
          const bias = Math.round(Math.abs(leftGap - rightGap));
          if (bias > loneSvgBiasPx) loneSvgBiasPx = bias;
        }
      }

      const bodyRect = document.body.getBoundingClientRect();
      const contentWidth = maxRight > minLeft ? maxRight - minLeft : 0;
      const contentHeight = Math.ceil(Math.max(bodyRect.bottom + 8, maxBottom + 8));
      const horizontalOverflow = document.documentElement.scrollWidth > vpWidth + 2;
      const usableWidth = Math.max(1, vpWidth - 16);
      const widthFillRatio = Math.min(1, contentWidth / usableWidth);
      const leftMargin = minLeft < Infinity ? Math.max(0, minLeft) : 0;
      const rightMargin = maxRight > 0 ? Math.max(0, vpWidth - maxRight) : 0;
      const overallBiasPx = Math.round(Math.abs(leftMargin - rightMargin));
      const centerBiasPx = Math.max(overallBiasPx, loneSvgBiasPx);

      return {
        baseFontPx,
        htmlSizes,
        svgSizes,
        allLabelSizes,
        svgCount: svgs.length,
        contentWidth: Math.round(contentWidth),
        contentHeight,
        horizontalOverflow,
        widthFillRatio: Number(widthFillRatio.toFixed(3)),
        centerBiasPx,
        loneSvgBiasPx,
        textOverlaps,
        overlapSamples,
        textBoxOverflows,
        overflowSamples,
        minArrowLengthPx: minArrowLengthPx === null ? null : Number(minArrowLengthPx.toFixed(1)),
        tinyArrows,
        pseudoDiagram,
        fullWidthSpaces,
        maxSvgLabelChars,
      };
    }, { vpWidth: width });

    const allSorted = [...data.htmlSizes, ...data.svgSizes].sort((a, b) => a - b);
    const svgSorted = [...data.svgSizes].sort((a, b) => a - b);
    const labelSorted = [...data.allLabelSizes].sort((a, b) => a - b);

    const summarize = (arr) => ({
      count: arr.length,
      min: arr.length ? Number(arr[0].toFixed(1)) : 0,
      median: arr.length ? Number(quantile(arr, 0.5).toFixed(1)) : 0,
      max: arr.length ? Number(arr[arr.length - 1].toFixed(1)) : 0,
    });

    return {
      viewport: name,
      width,
      targetHeight,
      baseFontPx: data.baseFontPx,
      contentWidth: data.contentWidth,
      contentHeight: data.contentHeight,
      widthFillRatio: data.widthFillRatio,
      centerBiasPx: data.centerBiasPx,
      loneSvgBiasPx: data.loneSvgBiasPx,
      horizontalOverflow: data.horizontalOverflow,
      fonts: summarize(allSorted),
      svgFonts: summarize(svgSorted),
      labelFonts: summarize(labelSorted),
      svgCount: data.svgCount,
      textOverlaps: data.textOverlaps,
      overlapSamples: data.overlapSamples,
      textBoxOverflows: data.textBoxOverflows,
      overflowSamples: data.overflowSamples,
      minArrowLengthPx: data.minArrowLengthPx,
      tinyArrows: data.tinyArrows,
      pseudoDiagram: data.pseudoDiagram,
      fullWidthSpaces: data.fullWidthSpaces,
      maxSvgLabelChars: data.maxSvgLabelChars,
    };
  } finally {
    await page.close();
  }
}

export function scoreReport(normal, wide, ultrawide) {
  let score = 100;
  const failures = [];
  const warnings = [];
  const hints = [];

  for (const v of [normal, wide, ultrawide]) {
    const tag = `${v.viewport}(${v.width}px)`;
    const fwCount = v.fullWidthSpaces ?? 0;

    if (v.pseudoDiagram) {
      score -= 35;
      failures.push(`${tag}: SVG無しの文字矢印図`);
      hints.push("HTMLの要素と文字矢印をやめ、SVGの矢印と枠で描く");
    }
    if (v.horizontalOverflow) {
      score -= 20;
      failures.push(`${tag}: 横はみ出しあり`);
      hints.push("横幅を可変にし scrollWidth <= viewportWidth に収める");
    }
    if (fwCount > 0) {
      score -= 15;
      failures.push(`${tag}: 全角スペース(U+3000)が${fwCount}件`);
      hints.push("全角スペースを半角スペースや余白に替える");
    }
    if (v.textOverlaps > 0) {
      score -= 15;
      failures.push(`${tag}: SVG文字の重なり${v.textOverlaps}件 (${(v.overlapSamples ?? []).join(", ")})`);
      hints.push("重なっている文字の座標・間隔を広げる");
    }
    if (v.textBoxOverflows > 0) {
      score -= 12;
      failures.push(`${tag}: 枠からはみ出すSVG文字${v.textBoxOverflows}件 (${(v.overflowSamples ?? []).join(", ")})`);
      hints.push("枠幅を広げるかラベルを改行する");
    }
    if (v.tinyArrows > 0) {
      score -= 12;
      failures.push(`${tag}: 極小矢印あり (最短 ${v.minArrowLengthPx}px < 20px)`);
      hints.push("要素間を広げ矢印を24px以上にする");
    }

    if (v.fonts.min > 0 && v.fonts.min < 13) {
      score -= 18;
      failures.push(`${tag}: 最小文字が小さすぎ (${v.fonts.min}px < 13px)`);
      hints.push("最小文字を 13px 以上に引き上げる");
    }

    if (v.labelFonts.median > 0 && v.labelFonts.median < 15) {
      score -= 15;
      failures.push(`${tag}: 本文・図ラベル中央値が小さめ (${v.labelFonts.median}px < 15px)`);
      hints.push("図ラベル・本文の中央値を 15〜18px (1.07〜1.29rem) 帯へ上げる");
    } else if (v.labelFonts.median > 18) {
      score -= 15;
      failures.push(`${tag}: 本文・図ラベル中央値が大きすぎ (${v.labelFonts.median}px > 18px)`);
      hints.push("図ラベル・本文の中央値を 15〜18px 帯へ抑える");
    }
    if (v.labelFonts.max > 21) {
      score -= 18;
      failures.push(`${tag}: 図ラベルが拡大しすぎ (${v.labelFonts.max}px > 21px)`);
      hints.push("SVGの拡大上限を2列レイアウトや最大幅指定で抑え、21px以内に収める");
    }

    if (v.contentHeight > 660) {
      score -= 22;
      failures.push(`${tag}: 高さ過多で全体像が1画面に収まらない (${v.contentHeight}px > 660px)`);
      hints.push("広画面は2列横並び、狭画面はタブ切替にして高さ 600px 以内へ収める");
    } else if (v.contentHeight > 600) {
      score -= 5;
      warnings.push(`${tag}: 高さがやや高め (${v.contentHeight}px)`);
    }
  }

  for (const v of [normal, wide, ultrawide]) {
    const hasConstrainedOuterBias = v.contentWidth > 0 && v.contentWidth < v.width - 48 && v.centerBiasPx > 24;
    const hasLoneSvgBias = (v.loneSvgBiasPx ?? 0) > 24;
    if (hasConstrainedOuterBias || hasLoneSvgBias) {
      score -= 10;
      failures.push(`${v.viewport}(${v.width}px): 左寄せになっている (左右余白差 ${v.centerBiasPx}px)`);
      hints.push("外枠に margin: 0 auto、SVG ラッパーに justify-content: center を指定して中央揃えにする");
    }
  }

  if (wide.widthFillRatio < 0.75) {
    score -= 18;
    failures.push(`wide(1144px): 横幅使用率が低く小さく見える (${Math.round(wide.widthFillRatio * 100)}% < 75%)`);
    hints.push("広画面 (@media (min-width: 900px)) で2列グリッドや 900〜1080px 幅へ広げる");
  }

  let wideToNormalSvgScale = 1;
  if (normal.svgFonts.median > 0 && wide.svgFonts.median > 0) {
    wideToNormalSvgScale = Number((wide.svgFonts.median / normal.svgFonts.median).toFixed(2));
    if (wideToNormalSvgScale > 1.35) {
      score -= 15;
      failures.push(`SVG文字が広画面で ${wideToNormalSvgScale}倍に膨張 (${normal.svgFonts.median}px -> ${wide.svgFonts.median}px)`);
      hints.push("広画面で1枚のSVGを単純拡大せず、2列グリッドや最大幅指定で 1.0〜1.25倍に抑える");
    }
  }

  score = Math.max(0, score);
  const pass = failures.length === 0 && score >= 85;
  return {
    pass,
    score,
    wideToNormalSvgScale,
    failures,
    warnings,
    hints: Array.from(new Set(hints)),
    normal,
    wide,
    ultrawide,
  };
}

export async function evaluateHtml(html, options = {}) {
  const ownBrowser = !options.browser;
  const browser = options.browser ?? (await loadPlaywright().chromium.launch());
  try {
    const [normal, wide, ultrawide] = await Promise.all(
      VIEWPORTS.map((vp) => measureViewport(browser, html, vp)),
    );
    return scoreReport(normal, wide, ultrawide);
  } finally {
    if (ownBrowser) await browser.close();
  }
}

export async function evaluateFiles(filePaths) {
  const { chromium } = loadPlaywright();
  const browser = await chromium.launch();
  const results = [];
  try {
    for (const filePath of filePaths) {
      const html = fs.readFileSync(filePath, "utf8");
      const report = await evaluateHtml(html, { browser });
      results.push({ file: path.basename(filePath), ...report });
    }
  } finally {
    await browser.close();
  }
  return results;
}

function isCliEntry() {
  const entry = process.argv[1];
  if (!entry) return false;
  try {
    if (pathToFileURL(path.resolve(entry)).href === import.meta.url) return true;
    return pathToFileURL(fs.realpathSync(entry)).href === import.meta.url;
  } catch {
    return false;
  }
}

if (isCliEntry()) {
  const rawArgs = process.argv.slice(2);
  let jsonOutput = false;
  const files = [];
  for (const arg of rawArgs) {
    if (arg === "--json") {
      jsonOutput = true;
    } else if (arg === "--help" || arg === "-h") {
      console.log("使い方: node check-reply-figure.mjs [--json] <file1.html> [file2.html ...]");
      process.exit(0);
    } else {
      files.push(arg);
    }
  }
  if (!files.length) {
    console.error("使い方: node check-reply-figure.mjs [--json] <file1.html> [file2.html ...]");
    process.exit(2);
  }
  const results = await evaluateFiles(files);
  if (jsonOutput) {
    console.log(JSON.stringify(results, null, 2));
  } else {
    for (const r of results) {
      const status = r.pass ? "PASS" : "FAIL";
      console.log(
        `[${status}] ${r.file} | score=${r.score}/100 | normal(728): h=${r.normal.contentHeight}px fill=${Math.round(r.normal.widthFillRatio * 100)}% font=${r.normal.fonts.min}/${r.normal.labelFonts.median}/${r.normal.labelFonts.max}px | wide(1144): h=${r.wide.contentHeight}px fill=${Math.round(r.wide.widthFillRatio * 100)}% font=${r.wide.fonts.min}/${r.wide.labelFonts.median}/${r.wide.labelFonts.max}px | ultra(1400): centerBias=${r.ultrawide.centerBiasPx}px | svgScale=${r.wideToNormalSvgScale}x`,
      );
      for (const f of r.failures) console.log(`  FAIL: ${f}`);
      for (const w of r.warnings) console.log(`  WARN: ${w}`);
      if (!r.pass) {
        for (const h of r.hints) console.log(`  HINT: ${h}`);
      }
    }
  }
  if (results.some((r) => !r.pass)) process.exitCode = 1;
}
