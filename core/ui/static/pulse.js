// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
//
// pulse.js renders explorer-style chain metrics (KPI cards with sparklines,
// area charts, pool share bar, transfer bands, latest blocks) from
// GET /api/blockstats. Pure inline SVG; no chart library.
(function (global) {
  "use strict";

  const API = "/api/blockstats";
  const REFRESH_MS = 30000;
  const POOL_COLORS = ["#2FA968", "#D9A70F", "#2563EB", "#C0392B", "#7C3AED", "#0891B2", "#DB2777", "#8A8984"];

  let data = null;
  let fetching = false;
  let timer = null;
  let sparkDays = 30;
  const intervalMode = { tx: "daily" };
  let tipEl = null;

  function $all(sel, root) {
    return Array.from((root || document).querySelectorAll(sel));
  }
  function esc(s) {
    return String(s == null ? "" : s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
  }
  function nf(n, opts) {
    if (n == null || !isFinite(n)) return "-";
    return Number(n).toLocaleString(undefined, opts || { maximumFractionDigits: 0 });
  }
  function compact(n, digits) {
    if (n == null || !isFinite(n)) return "-";
    const abs = Math.abs(n);
    const d = digits == null ? 1 : digits;
    if (abs >= 1e12) return (n / 1e12).toFixed(d) + "T";
    if (abs >= 1e9) return (n / 1e9).toFixed(d) + "B";
    if (abs >= 1e6) return (n / 1e6).toFixed(d) + "M";
    if (abs >= 1e3) return (n / 1e3).toFixed(d) + "K";
    return abs >= 100 ? n.toFixed(0) : n.toFixed(d);
  }
  function hashrate(hs) {
    if (!hs || !isFinite(hs)) return "-";
    const units = ["H/s", "KH/s", "MH/s", "GH/s", "TH/s", "PH/s", "EH/s"];
    let i = 0;
    let v = hs;
    while (v >= 1000 && i < units.length - 1) {
      v /= 1000;
      i++;
    }
    return v.toFixed(v >= 100 ? 0 : 2) + " " + units[i];
  }
  function bytes(n) {
    if (!n || !isFinite(n)) return "-";
    if (n >= 1 << 20) return (n / (1 << 20)).toFixed(2) + " MB";
    if (n >= 1024) return (n / 1024).toFixed(1) + " KB";
    return n.toFixed(0) + " B";
  }
  function secs(s) {
    if (!s || !isFinite(s)) return "-";
    if (s >= 3600) return (s / 3600).toFixed(1) + " h";
    if (s >= 90) return (s / 60).toFixed(1) + " min";
    return s.toFixed(s >= 10 ? 0 : 1) + " s";
  }
  function ago(ts) {
    if (!ts) return "";
    const d = Math.max(0, Math.floor(Date.now() / 1000 - ts));
    if (d < 60) return d + "s ago";
    if (d < 3600) return Math.floor(d / 60) + "m ago";
    if (d < 86400) return Math.floor(d / 3600) + "h " + Math.floor((d % 3600) / 60) + "m ago";
    return Math.floor(d / 86400) + "d ago";
  }
  function dayLabel(unix) {
    return new Date(unix * 1000).toLocaleDateString(undefined, { month: "short", day: "numeric" });
  }
  function hourLabel(unix) {
    return new Date(unix * 1000).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit" });
  }
  function delta(cur, prev) {
    if (!prev || !isFinite(prev) || !isFinite(cur)) return null;
    return ((cur - prev) / prev) * 100;
  }

  // ---- SVG primitives -----------------------------------------------------
  // Charts are drawn in a fixed-width viewBox; the height is re-derived from
  // the rendered box (see fitPlot) so text and dots keep their proportions at
  // any card size instead of being stretched by preserveAspectRatio="none".
  const W = 1000;
  const H = 260;
  const H_MIN = 110;
  const H_MAX = 700;
  const PAD = { l: 8, r: 8, t: 18, b: 26 };

  function clampH(h) {
    if (!isFinite(h) || h <= 0) return H;
    return Math.round(Math.min(H_MAX, Math.max(H_MIN, h)));
  }

  function scale(values, opts, Hc) {
    opts = opts || {};
    Hc = Hc || H;
    let max = -Infinity;
    let min = Infinity;
    values.forEach((v) => {
      if (v == null || !isFinite(v)) return;
      if (v > max) max = v;
      if (v < min) min = v;
    });
    if (!isFinite(max)) {
      max = 1;
      min = 0;
    }
    if (opts.target != null) {
      max = Math.max(max, opts.target * 1.1);
    }
    if (opts.fromZero !== false) min = 0;
    if (max === min) max = min + 1;
    const innerW = W - PAD.l - PAD.r;
    const innerH = Hc - PAD.t - PAD.b;
    const n = Math.max(values.length, 1);
    return {
      x: (i) => PAD.l + (n === 1 ? innerW / 2 : (i / (n - 1)) * innerW),
      y: (v) => PAD.t + innerH - ((v - min) / (max - min)) * innerH,
      max,
      min,
      innerH,
      innerW,
    };
  }

  function gridLines(sc) {
    let grid = "";
    for (let g = 0; g <= 4; g++) {
      const y = PAD.t + (sc.innerH * g) / 4;
      grid += '<line class="grid" x1="' + PAD.l + '" x2="' + (W - PAD.r) + '" y1="' + y.toFixed(1) + '" y2="' + y.toFixed(1) + '"/>';
    }
    return grid;
  }

  function svgOpen(cls, Hc, aria) {
    return '<svg class="pulse-svg' + (cls ? " " + cls : "") + '" viewBox="0 0 ' + W + " " + Hc + '" preserveAspectRatio="none" role="img" aria-label="' + esc(aria || "chart") + '">';
  }

  // Wraps a chart builder so renderPlot can re-run it with the viewBox height
  // that matches the rendered box.
  function withRebuild(build) {
    const c = build(H);
    if (c && typeof c === "object") {
      c.H = H;
      c.rebuild = (Hc) => {
        const n = build(Hc);
        if (n && typeof n === "object") {
          n.H = Hc;
          n.rebuild = c.rebuild;
        }
        return n;
      };
    }
    return c;
  }

  function areaChart(series, opts) {
    opts = opts || {};
    const values = series.map((p) => (p.v == null ? 0 : p.v));
    if (!values.length) return '<div class="pulse-plot-empty">No data yet</div>';
    return withRebuild((Hc) => {
      const sc = scale(values, opts, Hc);
      const pts = values.map((v, i) => [sc.x(i), sc.y(v)]);
      const line = pts.map((p, i) => (i ? "L" : "M") + p[0].toFixed(1) + " " + p[1].toFixed(1)).join(" ");
      const base = (PAD.t + sc.innerH).toFixed(1);
      const area = line + " L" + pts[pts.length - 1][0].toFixed(1) + " " + base + " L" + pts[0][0].toFixed(1) + " " + base + " Z";
      let target = "";
      if (opts.target != null) {
        const ty = sc.y(opts.target).toFixed(1);
        target = '<line class="target" x1="' + PAD.l + '" x2="' + (W - PAD.r) + '" y1="' + ty + '" y2="' + ty + '"/>';
      }
      const fmt = opts.format || ((v) => nf(v));
      const yTop = '<text class="axis" x="' + PAD.l + '" y="' + (PAD.t - 6) + '">' + esc(fmt(sc.max)) + "</text>";
      const first = series[0];
      const last = series[series.length - 1];
      const xLabels =
        '<text class="axis" x="' + PAD.l + '" y="' + (Hc - 8) + '">' + esc(opts.label ? opts.label(first) : "") + "</text>" +
        '<text class="axis end" x="' + (W - PAD.r) + '" y="' + (Hc - 8) + '">' + esc(opts.label ? opts.label(last) : "") + "</text>";
      const svg =
        svgOpen("", Hc, opts.aria) +
        gridLines(sc) + target +
        '<path class="area" d="' + area + '"/>' +
        '<path class="line" d="' + line + '"/>' +
        '<line class="plot-guide" x1="0" x2="0" y1="' + PAD.t + '" y2="' + (PAD.t + sc.innerH) + '" style="display:none"/>' +
        '<circle class="plot-dot" r="5" cx="0" cy="0" style="display:none"/>' +
        yTop + xLabels +
        "</svg>" +
        '<div class="plot-tip" style="display:none"></div>';
      return { html: svg, pts, series, fmt, label: opts.label };
    });
  }

  function sparkline(values) {
    if (!values || values.length < 2) return "";
    const w = 120;
    const h = 36;
    let max = -Infinity;
    let min = Infinity;
    values.forEach((v) => {
      if (v > max) max = v;
      if (v < min) min = v;
    });
    if (!isFinite(max) || max === min) {
      // Flat series: draw a level line through the middle instead of the floor.
      const v = isFinite(min) ? min : 0;
      max = v + 1;
      min = v - 1;
    }
    const pts = values.map((v, i) => ((i / (values.length - 1)) * w).toFixed(1) + "," + (h - 3 - ((v - min) / (max - min)) * (h - 6)).toFixed(1));
    return '<svg class="kpi-spark" viewBox="0 0 ' + w + " " + h + '" preserveAspectRatio="none" aria-hidden="true"><polyline points="' + pts.join(" ") + '"/></svg>';
  }

  function bindHover(wrap, chart) {
    if (!chart || !chart.pts) return;
    const svg = wrap.querySelector("svg");
    const tip = wrap.querySelector(".plot-tip");
    const guide = wrap.querySelector(".plot-guide");
    const dot = wrap.querySelector(".plot-dot");
    if (!svg || !tip) return;
    const move = (ev) => {
      const r = svg.getBoundingClientRect();
      const fx = ((ev.clientX - r.left) / r.width) * W;
      let best = 0;
      let bd = Infinity;
      chart.pts.forEach((p, i) => {
        const d = Math.abs(p[0] - fx);
        if (d < bd) {
          bd = d;
          best = i;
        }
      });
      const p = chart.pts[best];
      const s = chart.series[best];
      guide.style.display = "";
      guide.setAttribute("x1", p[0]);
      guide.setAttribute("x2", p[0]);
      let dotY = p[1];
      if (chart.multi) {
        const ys = (s.ys || []).filter((y) => y != null);
        dotY = ys.length ? Math.min.apply(null, ys) : PAD.t;
        tip.innerHTML = '<span class="plot-tip-k">' + esc(s.label || "") + "</span>" + (s.lines || []).map((l) => '<span class="plot-tip-v">' + esc(l) + "</span>").join("");
      } else {
        tip.innerHTML = '<span class="plot-tip-k">' + esc(chart.label ? chart.label(s) : "") + '</span><span class="plot-tip-v">' + esc(chart.fmt(s.v || 0)) + "</span>" + (s.extra ? '<span class="plot-tip-x">' + esc(s.extra) + "</span>" : "");
      }
      dot.style.display = "";
      dot.setAttribute("cx", p[0]);
      dot.setAttribute("cy", dotY);
      tip.style.display = "";
      const Hc = chart.H || H;
      const px = (p[0] / W) * r.width;
      const left = Math.min(Math.max(px - tip.offsetWidth / 2, 0), r.width - tip.offsetWidth);
      tip.style.left = left + "px";
      tip.style.top = Math.max(0, (dotY / Hc) * r.height - tip.offsetHeight - 14) + "px";
    };
    const leave = () => {
      tip.style.display = "none";
      guide.style.display = "none";
      dot.style.display = "none";
    };
    svg.addEventListener("mousemove", move);
    svg.addEventListener("mouseleave", leave);
    svg.addEventListener("touchstart", (e) => { if (e.touches[0]) move(e.touches[0]); }, { passive: true });
    svg.addEventListener("touchmove", (e) => { if (e.touches[0]) move(e.touches[0]); }, { passive: true });
    svg.addEventListener("touchend", leave);
  }

  // Re-derive the viewBox height from the SVG's rendered box so a 1000-unit
  // wide drawing is never squashed or stretched. No-op while hidden (0×0);
  // the ResizeObserver installed by renderPlot refits once visible.
  function fitPlot(wrap) {
    const chart = wrap && wrap._pulseChart;
    if (!chart || typeof chart.rebuild !== "function") return;
    const svg = wrap.querySelector("svg.pulse-svg");
    if (!svg) return;
    const r = svg.getBoundingClientRect();
    if (r.width < 20 || r.height < 20) return;
    const want = clampH((W * r.height) / r.width);
    if (Math.abs(want - (chart.H || H)) < 3) return;
    const next = chart.rebuild(want);
    if (!next || typeof next !== "object") return;
    wrap._pulseChart = next;
    wrap.innerHTML = next.html;
    bindHover(wrap, next);
  }

  function watchPlot(wrap) {
    if (wrap._pulseRO || typeof ResizeObserver === "undefined") return;
    let raf = 0;
    wrap._pulseRO = new ResizeObserver(() => {
      if (raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        fitPlot(wrap);
      });
    });
    wrap._pulseRO.observe(wrap);
  }

  function renderPlot(wrap, chart) {
    if (!wrap) return;
    if (typeof chart === "string") {
      wrap._pulseChart = null;
      wrap.innerHTML = chart;
      return;
    }
    wrap._pulseChart = chart;
    wrap.innerHTML = chart.html;
    bindHover(wrap, chart);
    watchPlot(wrap);
    fitPlot(wrap);
  }

  // Multiple series sharing one x axis (e.g. outbound / inbound peers). Each
  // entry: { name, color, points: [{ v, label? }] }. Hover shows every series.
  function linesChart(list, opts) {
    opts = opts || {};
    const series = (list || []).filter((s) => s && s.points && s.points.length);
    if (!series.length) return '<div class="pulse-plot-empty">' + esc(opts.empty || "No data yet") + "</div>";
    const n = Math.max.apply(null, series.map((s) => s.points.length));
    const all = [];
    series.forEach((s) => s.points.forEach((p) => all.push(p.v == null ? 0 : p.v)));
    const legend = '<ul class="pulse-legend">' + series.map((s) => '<li><i style="background:' + esc(s.color) + '"></i>' + esc(s.name) + "</li>").join("") + "</ul>";
    return withRebuild((Hc) => {
      const sc = scale(all, opts, Hc);
      if (opts.integer && sc.max - sc.min < 4) {
        // Peer counts: keep whole-number headroom so 1 → 2 is not a cliff.
        const max = Math.max(4, Math.ceil(sc.max));
        sc.y = (v) => PAD.t + sc.innerH - ((v - sc.min) / (max - sc.min)) * sc.innerH;
        sc.max = max;
      }
      const base = (PAD.t + sc.innerH).toFixed(1);
      const xAt = (i) => PAD.l + (n === 1 ? sc.innerW / 2 : (i / (n - 1)) * sc.innerW);
      let paths = "";
      const ptsBySeries = series.map((s) => {
        const off = n - s.points.length;
        const pts = s.points.map((p, i) => [xAt(i + off), sc.y(p.v == null ? 0 : p.v)]);
        const line = pts.map((p, i) => (i ? "L" : "M") + p[0].toFixed(1) + " " + p[1].toFixed(1)).join(" ");
        const area = line + " L" + pts[pts.length - 1][0].toFixed(1) + " " + base + " L" + pts[0][0].toFixed(1) + " " + base + " Z";
        paths += '<path class="area" style="fill:' + esc(s.color) + '" d="' + area + '"/>';
        paths += '<path class="line" style="stroke:' + esc(s.color) + '" d="' + line + '"/>';
        return pts;
      });
      const fmt = opts.format || ((v) => nf(v));
      const yTop = '<text class="axis" x="' + PAD.l + '" y="' + (PAD.t - 6) + '">' + esc(fmt(sc.max)) + "</text>";
      const first = series[0].points[0];
      const last = series[0].points[series[0].points.length - 1];
      const xLabels =
        '<text class="axis" x="' + PAD.l + '" y="' + (Hc - 8) + '">' + esc(opts.label ? opts.label(first, 0) : "") + "</text>" +
        '<text class="axis end" x="' + (W - PAD.r) + '" y="' + (Hc - 8) + '">' + esc(opts.label ? opts.label(last, n - 1) : "") + "</text>";
      const svg =
        svgOpen("multi", Hc, opts.aria) +
        gridLines(sc) + paths +
        '<line class="plot-guide" x1="0" x2="0" y1="' + PAD.t + '" y2="' + (PAD.t + sc.innerH) + '" style="display:none"/>' +
        '<circle class="plot-dot" r="5" cx="0" cy="0" style="display:none"/>' +
        yTop + xLabels +
        "</svg>" +
        '<div class="plot-tip" style="display:none"></div>' +
        legend;
      // Hover model: x positions from the longest series; tooltip lists all.
      const pts = [];
      const hover = [];
      for (let i = 0; i < n; i++) {
        pts.push([xAt(i), PAD.t]);
        hover.push({
          v: null,
          label: opts.label ? opts.label(series[0].points[i] || last, i) : "",
          lines: series.map((s) => {
            const off = n - s.points.length;
            const p = s.points[i - off];
            return p ? s.name + ": " + fmt(p.v == null ? 0 : p.v) : null;
          }).filter(Boolean),
          ys: ptsBySeries.map((sp, si) => {
            const off = n - series[si].points.length;
            return sp[i - off] ? sp[i - off][1] : null;
          }),
        });
      }
      return { html: svg, pts, series: hover, fmt: () => "", label: (s) => s.label, multi: true };
    });
  }

  // Vertical columns (histogram / bucket counts). items: [{ k, v, extra? }].
  function columnChart(items, opts) {
    opts = opts || {};
    const rows = items || [];
    if (!rows.length) return '<div class="pulse-plot-empty">' + esc(opts.empty || "No data yet") + "</div>";
    const values = rows.map((r) => (r.v == null ? 0 : r.v));
    const n = rows.length;
    return withRebuild((Hc) => {
      const sc = scale(values, opts, Hc);
      const slot = sc.innerW / n;
      const bw = Math.max(6, slot * 0.62);
      const base = PAD.t + sc.innerH;
      let cols = "";
      const pts = [];
      rows.forEach((r, i) => {
        const x = PAD.l + slot * i + (slot - bw) / 2;
        const y = sc.y(values[i]);
        const h = Math.max(values[i] > 0 ? 3 : 0, base - y);
        cols += '<rect class="col" x="' + x.toFixed(1) + '" y="' + (base - h).toFixed(1) + '" width="' + bw.toFixed(1) + '" height="' + h.toFixed(1) + '" rx="4" ry="4"/>';
        pts.push([x + bw / 2, base - h]);
      });
      const fmt = opts.format || ((v) => nf(v));
      const yTop = '<text class="axis" x="' + PAD.l + '" y="' + (PAD.t - 6) + '">' + esc(fmt(sc.max)) + "</text>";
      const xLabels =
        '<text class="axis" x="' + PAD.l + '" y="' + (Hc - 8) + '">' + esc(rows[0].k) + "</text>" +
        '<text class="axis end" x="' + (W - PAD.r) + '" y="' + (Hc - 8) + '">' + esc(rows[n - 1].k) + "</text>";
      const svg =
        svgOpen("cols", Hc, opts.aria) +
        gridLines(sc) + cols +
        '<line class="plot-guide" x1="0" x2="0" y1="' + PAD.t + '" y2="' + base + '" style="display:none"/>' +
        '<circle class="plot-dot" r="5" cx="0" cy="0" style="display:none"/>' +
        yTop + xLabels +
        "</svg>" +
        '<div class="plot-tip" style="display:none"></div>';
      return { html: svg, pts, series: rows.map((r) => ({ v: r.v, k: r.k, extra: r.extra })), fmt, label: (s) => s.k };
    });
  }

  // Horizontal bars with the band layout. items: [{ k, v, text?, sub?, color?, max? }].
  function hbars(items, opts) {
    opts = opts || {};
    const rows = items || [];
    if (!rows.length) return '<div class="pulse-plot-empty">' + esc(opts.empty || "No data yet") + "</div>";
    const max = opts.max != null ? opts.max : Math.max.apply(null, rows.map((r) => Number(r.v) || 0));
    const fmt = opts.format || ((v) => nf(v));
    return (
      '<div class="bands' + (opts.wide ? " bands-wide" : "") + '"' + (opts.labelW ? ' style="--band-k:' + esc(opts.labelW) + '"' : "") + ">" +
      rows
        .map((r) => {
          const v = Number(r.v) || 0;
          const w = max > 0 ? Math.min(100, (v / max) * 100) : 0;
          const bg = r.color ? ' style="width:' + w.toFixed(2) + "%;background:" + esc(r.color) + '"' : ' style="width:' + w.toFixed(2) + '%"';
          return (
            '<div class="band" title="' + esc(r.title || r.k + " · " + fmt(v)) + '">' +
            '<span class="band-k">' + esc(r.k) + "</span>" +
            '<span class="band-bar"><i' + bg + "></i></span>" +
            '<span class="band-n">' + esc(r.text != null ? r.text : fmt(v)) + "</span>" +
            '<span class="band-s">' + esc(r.sub != null ? r.sub : (max > 0 ? ((v / max) * 100).toFixed(1) + "%" : "")) + "</span>" +
            "</div>"
          );
        })
        .join("") +
      "</div>" +
      (opts.foot ? '<p class="pulse-foot">' + esc(opts.foot) + "</p>" : "")
    );
  }

  // ---- Sections -------------------------------------------------------------
  function kpiCard(k, v, d, spark, opts) {
    opts = opts || {};
    let badge = "";
    if (d != null && isFinite(d)) {
      const cls = opts.invert ? (d <= 0 ? "up" : "down") : d >= 0 ? "up" : "down";
      badge = '<span class="kpi-d ' + cls + '">' + (d >= 0 ? "▲" : "▼") + " " + Math.abs(d).toFixed(1) + "%</span>";
    }
    return (
      '<article class="kpi' + (opts.on ? " on" : "") + '" title="' + esc(opts.title || "") + '">' +
      '<div class="kpi-k">' + esc(k) + "</div>" +
      '<div class="kpi-v">' + esc(v) + "</div>" +
      '<div class="kpi-row">' + badge + '<span class="kpi-sub">' + esc(opts.sub || "vs previous 24 h") + "</span></div>" +
      spark +
      "</article>"
    );
  }

  // The last daily bucket is always the partial current day; charts and
  // sparklines end at the last complete UTC day (the KPI value itself covers
  // the rolling last 24 h).
  function sparkOf(kpi) {
    const all = (kpi && kpi.spark) || [];
    const s = all.length > 1 ? all.slice(0, -1) : all;
    return sparkline(s.slice(Math.max(0, s.length - sparkDays)));
  }

  function renderKpis(root, s, six) {
    const el = root.querySelector("[data-pulse-kpis]");
    if (!el) return;
    const cards = [];
    cards.push(kpiCard("Transactions / day", compact(s.tx_per_day.value, 1), delta(s.tx_per_day.value, s.tx_per_day.prev), sparkOf(s.tx_per_day), { title: nf(s.tx_per_day.value) + " transactions in the last 24 h" }));
    cards.push(kpiCard("Fees / day", compact(s.fees_per_day.value, 1) + " Ð", delta(s.fees_per_day.value, s.fees_per_day.prev), sparkOf(s.fees_per_day), { title: nf(s.fees_per_day.value, { maximumFractionDigits: 2 }) + " DOGE paid in fees in the last 24 h" }));
    cards.push(kpiCard("Hashrate", hashrate(s.hashrate.value), delta(s.hashrate.value, s.hashrate.prev), sparkOf(s.hashrate), { title: "Estimated from difficulty and block times over 24 h" }));
    cards.push(kpiCard("Block interval", secs(s.block_interval.value), delta(s.block_interval.value, s.block_interval.prev), sparkOf(s.block_interval), { invert: true, title: "Mean time between consecutive blocks (target 60 s)" }));
    if (six) {
      cards.push(kpiCard("Volume / day", compact(s.volume_per_day.value, 1) + " Ð", delta(s.volume_per_day.value, s.volume_per_day.prev), sparkOf(s.volume_per_day), { title: "Sum of non-coinbase outputs in the last 24 h" }));
      cards.push(kpiCard("Avg block size", bytes(s.block_size.value), delta(s.block_size.value, s.block_size.prev), sparkOf(s.block_size), { title: "Mean P2P block payload over 24 h" }));
    }
    el.innerHTML = cards.join("");
  }

  function daySeries(s, key, days) {
    const d = (s.days || []).filter((p) => !p.partial && p.blocks > 0);
    return d.slice(Math.max(0, d.length - days)).map((p) => ({ v: p[key], unix: p.unix, day: p.day, partial: p.partial, blocks: p.blocks }));
  }

  function renderTx(root, s) {
    const wrap = root.querySelector('[data-pulse-plot="tx"]');
    if (!wrap) return;
    const days = Number(wrap.dataset.days) || 30;
    const tag = root.querySelector('[data-pulse-tag="tx"]');
    if (intervalMode.tx === "hourly" && root.dataset.pulse === "analytics") {
      const series = (s.hours || []).map((h) => ({ v: h.txs, unix: h.unix, blocks: h.blocks }));
      if (tag) tag.textContent = "7 d · hourly";
      renderPlot(wrap, areaChart(series, { aria: "Transactions per hour", label: (p) => hourLabel(p.unix), format: (v) => nf(v) + " tx" }));
      return;
    }
    const series = daySeries(s, "txs", days).map((p) => ({ v: p.v, unix: p.unix, extra: p.blocks + " blocks" + (p.partial ? " · today so far" : "") }));
    if (tag) tag.textContent = days + " d";
    renderPlot(wrap, areaChart(series, { aria: "Transactions per day", label: (p) => dayLabel(p.unix), format: (v) => nf(v) + " tx" }));
  }

  function renderSimpleDaily(root, s, name, key, fmt, aria) {
    const wrap = root.querySelector('[data-pulse-plot="' + name + '"]');
    if (!wrap) return;
    const days = Number(wrap.dataset.days) || 90;
    const series = daySeries(s, key, days).map((p) => ({ v: p.v, unix: p.unix, extra: p.blocks + " blocks" + (p.partial ? " · today so far" : "") }));
    renderPlot(wrap, areaChart(series, { aria, label: (p) => dayLabel(p.unix), format: fmt }));
  }

  function renderInterval(root, s) {
    const wrap = root.querySelector('[data-pulse-plot="interval"]');
    if (!wrap) return;
    const series = (s.hours || []).filter((h) => h.blocks > 1).map((h) => ({ v: h.avg_interval_sec, unix: h.unix, extra: h.blocks + " blocks · max " + secs(h.max_interval_sec) }));
    renderPlot(wrap, areaChart(series, { aria: "Average time between blocks per hour", target: 60, label: (p) => hourLabel(p.unix), format: (v) => secs(v) }));
  }

  function renderPools(root, s) {
    const el = root.querySelector("[data-pulse-pools]");
    if (!el) return;
    const tag = root.querySelector('[data-pulse-tag="pools"]');
    if (tag) tag.textContent = s.pools_days + " d · " + nf(s.pools_blocks) + " blocks";
    const pools = s.pools || [];
    if (!pools.length) {
      el.innerHTML = '<div class="pulse-plot-empty">No attributed blocks yet</div>';
      return;
    }
    let bar = '<div class="pool-bar" role="img" aria-label="Block share by mining pool">';
    let legend = '<ul class="pool-legend">';
    pools.forEach((p, i) => {
      const unid = p.name === "Unidentified";
      const other = p.name === "Other";
      const color = unid ? "" : other ? "#DAD8D0" : POOL_COLORS[i % POOL_COLORS.length];
      const style = unid ? "" : 'style="background:' + color + '"';
      bar += '<span class="pool-seg' + (unid ? " unid" : "") + '" ' + style + ' data-w="' + p.share.toFixed(2) + '" title="' + esc(p.name + " · " + p.blocks + " blocks · " + p.share.toFixed(1) + "%") + '"></span>';
      const swatch = unid ? '<i class="pool-sw unid"></i>' : '<i class="pool-sw" style="background:' + color + '"></i>';
      const name = p.address && !p.known
        ? '<a class="pool-name mono" href="#blockstep/address/' + encodeURIComponent(p.address) + '" title="Unknown pool · payout address">' + esc(p.address.slice(0, 10) + "…" + p.address.slice(-4)) + "</a>"
        : '<span class="pool-name">' + esc(p.name) + "</span>";
      legend += "<li>" + swatch + name + '<span class="pool-n">' + nf(p.blocks) + '</span><span class="pool-s">' + p.share.toFixed(1) + "%</span></li>";
    });
    bar += "</div>";
    legend += "</ul>";
    el.innerHTML = bar + legend;
    $all(".pool-seg", el).forEach((seg) => {
      seg.style.width = seg.dataset.w + "%";
    });
  }

  function renderBands(root, s) {
    const el = root.querySelector("[data-pulse-bands]");
    if (!el) return;
    const tag = root.querySelector('[data-pulse-tag="bands"]');
    const bands = s.bands || [];
    const total = bands.reduce((a, b) => a + b.count, 0);
    if (tag) tag.textContent = "24 h · " + nf(total) + " transfers";
    if (!total) {
      el.innerHTML = '<div class="pulse-plot-empty">No transfers in the last 24 h of stored blocks</div>';
      return;
    }
    const maxLog = Math.log10(Math.max.apply(null, bands.map((b) => b.count)) + 1);
    el.innerHTML =
      '<div class="bands">' +
      bands
        .map((b) => {
          const w = maxLog > 0 ? (Math.log10(b.count + 1) / maxLog) * 100 : 0;
          const share = ((b.count / total) * 100).toFixed(1);
          return (
            '<div class="band" title="' + esc(b.count + " transfers of " + b.label + " DOGE") + '">' +
            '<span class="band-k">' + esc(b.label) + " Ð</span>" +
            '<span class="band-bar"><i style="width:' + w.toFixed(1) + '%"></i></span>' +
            '<span class="band-n">' + nf(b.count) + "</span>" +
            '<span class="band-s">' + share + "%</span>" +
            "</div>"
          );
        })
        .join("") +
      "</div>" +
      '<p class="pulse-foot">Bucketed by total output value of each non-coinbase transaction (log-scaled bars).</p>';
  }

  function renderRecent(root, s) {
    const el = root.querySelector("[data-pulse-recent]");
    if (!el) return;
    const rows = s.recent || [];
    if (!rows.length) {
      el.innerHTML = '<div class="pulse-plot-empty">No stored blocks yet</div>';
      return;
    }
    el.innerHTML =
      '<table class="pulse-table"><thead><tr><th>Height</th><th>Age</th><th>Mined by</th><th class="num">Txs</th><th class="num">Size</th><th class="num">Fees</th><th class="num">Interval</th></tr></thead><tbody>' +
      rows
        .map((r) => {
          const pool = r.known
            ? '<span class="pool-pill known">' + esc(r.pool) + "</span>"
            : r.pool !== "Unidentified"
              ? '<a class="pool-pill mono" href="#blockstep/address/' + encodeURIComponent(r.pool) + '" title="Unknown pool · payout address">' + esc(r.pool.slice(0, 8) + "…" + r.pool.slice(-4)) + "</a>"
              : '<span class="pool-pill unid">Unidentified</span>';
          return (
            "<tr>" +
            '<td><a class="mono" href="#blockstep/block/' + r.height + '">' + nf(r.height) + "</a>" + (r.auxpow ? ' <span class="pulse-aux" title="Merge-mined (AuxPoW)">aux</span>' : "") + "</td>" +
            '<td class="muted">' + esc(ago(r.time)) + "</td>" +
            "<td>" + pool + "</td>" +
            '<td class="num">' + nf(r.txs) + "</td>" +
            '<td class="num">' + esc(bytes(r.size)) + "</td>" +
            '<td class="num">' + (r.fees_doge ? nf(r.fees_doge, { maximumFractionDigits: 2 }) + " Ð" : "-") + "</td>" +
            '<td class="num">' + (r.interval_sec ? esc(secs(r.interval_sec)) : "-") + "</td>" +
            "</tr>"
          );
        })
        .join("") +
      "</tbody></table>";
  }

  function renderRoot(root) {
    if (!root || !data) return;
    const empty = root.querySelector("[data-pulse-empty]");
    if (!data.available || !data.summary || !data.summary.have) {
      if (empty) {
        empty.hidden = false;
        empty.textContent = data.note || "Block statistics appear once this node has stored recent block bodies.";
      }
      root.classList.add("pulse-waiting");
      return;
    }
    root.classList.remove("pulse-waiting");
    if (empty) empty.hidden = true;
    const s = data.summary;
    const sub = root.querySelector("[data-pulse-sub]");
    if (sub) {
      sub.textContent =
        "From " + nf(s.have) + " stored blocks (" + s.coverage_pct.toFixed(0) + "% of the last " + nf(s.window) + ") · tip " + nf(s.tip) + " · last 24 h vs the day before";
    }
    renderKpis(root, s, root.dataset.pulse === "analytics");
    renderTx(root, s);
    renderPools(root, s);
    renderSimpleDaily(root, s, "fees", "fees_doge", (v) => nf(v, { maximumFractionDigits: 1 }) + " Ð", "Fees per day");
    renderInterval(root, s);
    renderBands(root, s);
    renderSimpleDaily(root, s, "hashrate", "hashrate_hs", hashrate, "Network hashrate per day");
    renderSimpleDaily(root, s, "size", "avg_size", bytes, "Average block size per day");
    renderSimpleDaily(root, s, "volume", "volume_doge", (v) => compact(v, 2) + " Ð", "Volume per day");
    renderRecent(root, s);
  }

  function renderAll() {
    $all("[data-pulse]").forEach(renderRoot);
  }

  function visibleRoots() {
    return $all("[data-pulse]").filter((r) => {
      const panel = r.closest(".panel");
      return panel && panel.classList.contains("active");
    });
  }

  async function load(force) {
    if (fetching) return;
    if (!force && !visibleRoots().length) return;
    fetching = true;
    try {
      const r = await fetch(API + "?days=90", { cache: "no-store", credentials: "same-origin" });
      data = await r.json();
      renderAll();
    } catch (e) {
      // keep last good render
    } finally {
      fetching = false;
    }
  }

  function schedule() {
    if (timer) clearInterval(timer);
    timer = setInterval(() => {
      if (document.hidden) return;
      void load(false);
    }, REFRESH_MS);
  }

  function bind() {
    document.addEventListener("click", (ev) => {
      const rangeBtn = ev.target.closest("[data-pulse-range]");
      if (rangeBtn) {
        sparkDays = Number(rangeBtn.dataset.pulseRange) || 30;
        $all("[data-pulse-range]").forEach((b) => b.classList.toggle("active", b === rangeBtn));
        renderAll();
        return;
      }
      const ivBtn = ev.target.closest("[data-pulse-interval]");
      if (ivBtn) {
        intervalMode[ivBtn.dataset.pulseInterval] = ivBtn.dataset.value;
        $all('[data-pulse-interval="' + ivBtn.dataset.pulseInterval + '"]').forEach((b) => b.classList.toggle("active", b === ivBtn));
        renderAll();
      }
    });
    document.addEventListener("dogego:tab", (ev) => {
      const tab = ev.detail && ev.detail.tab;
      if (tab === "overview" || tab === "analytics") void load(true);
    });
    document.addEventListener("dogego:boot-ready", () => void load(false));
    window.addEventListener("resize", () => {
      // Tooltips are positioned from the live SVG box; charts are responsive via viewBox.
    });
  }

  function init() {
    bind();
    schedule();
    void load(false);
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init);
  else init();

  // Shared primitives so the rest of the dashboard (Node health, Activity,
  // Analytics sync/timing cards) draws in the same style.
  global.DogeGoPulse = {
    reload: () => load(true),
    areaChart,
    linesChart,
    columnChart,
    hbars,
    sparkline,
    renderPlot,
    kpiCard,
    fmt: { nf, compact, bytes, secs, hashrate, ago, dayLabel, hourLabel },
  };
})(window);
