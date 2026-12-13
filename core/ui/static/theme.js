/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* Colour theme (system / light / dark), square corners, and accent colour.
 * Loaded in <head> before the stylesheet paints so a dark page never flashes light
 * and the brand accent is ready before first paint. */
(function (global) {
  const LS_THEME = "dogego_theme";
  const LS_SQUARE = "dogego_square_corners";
  const LS_ACCENT = "dogego_accent";
  const root = document.documentElement;
  const media = global.matchMedia ? global.matchMedia("(prefers-color-scheme: dark)") : null;
  const listeners = [];
  const bound = [];

  /* Default is classic DogeGo gold. Blue and other wallet-style presets stay selectable. */
  const DEFAULT_ACCENT = "#d9a70f";
  const PRESETS = [
    { id: "gold", hex: "#d9a70f", dim: "#a37d0a", soft: "#f6e6ae", on: "#141414" },
    { id: "blue", hex: "#2F6BFF", dim: "#1A46D8", soft: "#EEF3FF" },
    { id: "sky", hex: "#2196F3" },
    { id: "pink", hex: "#FF2D87" },
    { id: "purple", hex: "#7B4DFF" },
    { id: "orange", hex: "#FF7A00" },
    { id: "green", hex: "#00C48C" },
  ];

  function read(key) {
    try { return localStorage.getItem(key); } catch (_) { return null; }
  }
  function write(key, value) {
    try { localStorage.setItem(key, value); } catch (_) { /* private mode */ }
  }

  function clamp(n, lo, hi) {
    return Math.min(hi, Math.max(lo, n));
  }

  function normalizeHex(raw) {
    if (typeof raw !== "string") return null;
    let s = raw.trim().toLowerCase();
    if (s.charAt(0) === "#") s = s.slice(1);
    if (/^[0-9a-f]{3}$/.test(s)) {
      s = s.split("").map((c) => c + c).join("");
    }
    if (!/^[0-9a-f]{6}$/.test(s)) return null;
    return "#" + s;
  }

  function hexToRgb(hex) {
    const h = normalizeHex(hex);
    if (!h) return null;
    return {
      r: parseInt(h.slice(1, 3), 16),
      g: parseInt(h.slice(3, 5), 16),
      b: parseInt(h.slice(5, 7), 16),
    };
  }

  function rgbToHex(r, g, b) {
    const to = (n) => clamp(Math.round(n), 0, 255).toString(16).padStart(2, "0");
    return "#" + to(r) + to(g) + to(b);
  }

  function rgbToHsl(r, g, b) {
    r /= 255; g /= 255; b /= 255;
    const max = Math.max(r, g, b);
    const min = Math.min(r, g, b);
    const l = (max + min) / 2;
    if (max === min) return { h: 0, s: 0, l };
    const d = max - min;
    const s = l > 0.5 ? d / (2 - max - min) : d / (max + min);
    let h;
    switch (max) {
      case r: h = ((g - b) / d + (g < b ? 6 : 0)) / 6; break;
      case g: h = ((b - r) / d + 2) / 6; break;
      default: h = ((r - g) / d + 4) / 6; break;
    }
    return { h: h * 360, s, l };
  }

  function hslToRgb(h, s, l) {
    h = ((h % 360) + 360) % 360;
    s = clamp(s, 0, 1);
    l = clamp(l, 0, 1);
    if (s === 0) {
      const v = Math.round(l * 255);
      return { r: v, g: v, b: v };
    }
    const hue2rgb = (p, q, t) => {
      if (t < 0) t += 1;
      if (t > 1) t -= 1;
      if (t < 1 / 6) return p + (q - p) * 6 * t;
      if (t < 1 / 2) return q;
      if (t < 2 / 3) return p + (q - p) * (2 / 3 - t) * 6;
      return p;
    };
    const q = l < 0.5 ? l * (1 + s) : l + s - l * s;
    const p = 2 * l - q;
    const hk = h / 360;
    return {
      r: Math.round(hue2rgb(p, q, hk + 1 / 3) * 255),
      g: Math.round(hue2rgb(p, q, hk) * 255),
      b: Math.round(hue2rgb(p, q, hk - 1 / 3) * 255),
    };
  }

  function relativeLuminance(r, g, b) {
    const f = (c) => {
      const x = c / 255;
      return x <= 0.03928 ? x / 12.92 : Math.pow((x + 0.055) / 1.055, 2.4);
    };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
  }

  function mixWithWhite(rgb, amount) {
    const a = clamp(amount, 0, 1);
    return {
      r: Math.round(rgb.r + (255 - rgb.r) * a),
      g: Math.round(rgb.g + (255 - rgb.g) * a),
      b: Math.round(rgb.b + (255 - rgb.b) * a),
    };
  }

  /* Same derivation as Dogecoin Wallet Flutter Accent.deep / soft / onColor. */
  function derivePalette(hex, overrides) {
    const base = hexToRgb(hex) || hexToRgb(DEFAULT_ACCENT);
    const hsl = rgbToHsl(base.r, base.g, base.b);
    let dimHex;
    let softHex;
    if (overrides && overrides.dim) {
      dimHex = normalizeHex(overrides.dim);
    } else {
      const light = clamp(hsl.l * 0.62, 0.14, 0.42);
      const sat = clamp(hsl.s * 0.92, 0.35, 1);
      const deep = hslToRgb(hsl.h, sat, light);
      dimHex = rgbToHex(deep.r, deep.g, deep.b);
    }
    if (overrides && overrides.soft) {
      softHex = normalizeHex(overrides.soft);
    } else {
      const soft = mixWithWhite(base, 0.88);
      softHex = rgbToHex(soft.r, soft.g, soft.b);
    }
    const accentHex = normalizeHex(hex) || DEFAULT_ACCENT;
    const accentRgb = hexToRgb(accentHex);
    const softRgb = hexToRgb(softHex);
    const bright = relativeLuminance(accentRgb.r, accentRgb.g, accentRgb.b) > 0.45;
    let onHex = bright ? "#141414" : "#ffffff";
    if (overrides && overrides.on) onHex = normalizeHex(overrides.on) || onHex;
    return {
      accent: accentHex,
      dim: dimHex,
      soft: softHex,
      on: onHex,
      rgb: accentRgb.r + ", " + accentRgb.g + ", " + accentRgb.b,
      softRgb: softRgb.r + ", " + softRgb.g + ", " + softRgb.b,
      hue: hsl.h,
      bright,
    };
  }

  function findPreset(hex) {
    const n = normalizeHex(hex);
    return PRESETS.find((p) => normalizeHex(p.hex) === n) || null;
  }

  function accentHex() {
    return normalizeHex(read(LS_ACCENT)) || DEFAULT_ACCENT;
  }

  function palette() {
    const hex = accentHex();
    const preset = findPreset(hex);
    return derivePalette(hex, preset);
  }

  function preference() {
    const v = read(LS_THEME);
    return v === "light" || v === "dark" ? v : "system";
  }

  function effective() {
    const pref = preference();
    if (pref !== "system") return pref;
    return media && media.matches ? "dark" : "light";
  }

  function isSquare() {
    return read(LS_SQUARE) === "1";
  }

  function applyAccentVars(pal) {
    root.style.setProperty("--accent", pal.accent);
    root.style.setProperty("--accent-dim", pal.dim);
    root.style.setProperty("--accent-soft", pal.soft);
    root.style.setProperty("--accent-on", pal.on);
    root.style.setProperty("--accent-rgb", pal.rgb);
    root.style.setProperty("--accent-soft-rgb", pal.softRgb);
    /* Pulse / analytics tokens historically named "gold"; keep names, bind to accent. */
    root.style.setProperty("--p-gold", pal.accent);
    root.style.setProperty("--p-gold-soft", pal.soft);
    root.style.setProperty("--gold", pal.accent);

    /* Warn / alert / pending chips should follow the accent (sync dock, ov-alerts, etc.). */
    const dark = effective() === "dark";
    const base = hexToRgb(pal.accent) || hexToRgb(DEFAULT_ACCENT);
    const borderMix = {
      r: Math.round(base.r * 0.72 + 179 * 0.28),
      g: Math.round(base.g * 0.72 + 176 * 0.28),
      b: Math.round(base.b * 0.72 + 166 * 0.28),
    };
    const lightWarn = mixWithWhite(base, 0.55);
    const lightWarnHex = rgbToHex(lightWarn.r, lightWarn.g, lightWarn.b);
    if (dark) {
      root.style.setProperty("--warn", lightWarnHex);
      root.style.setProperty("--warn-bg", "rgba(" + pal.rgb + ", 0.14)");
      root.style.setProperty("--warn-border", "rgba(" + pal.rgb + ", 0.45)");
      root.style.setProperty("--dm-warn-bg", "rgba(" + pal.rgb + ", 0.12)");
      root.style.setProperty("--dm-warn-border", "rgba(" + pal.rgb + ", 0.4)");
      root.style.setProperty("--dm-warn-text", lightWarnHex);
      root.style.setProperty("--tx-pending", lightWarnHex);
      root.style.setProperty("--tx-pending-bg", "rgba(" + pal.rgb + ", 0.14)");
      root.style.setProperty("--accent-soft", "rgba(" + pal.rgb + ", 0.2)");
    } else {
      /* Soft warn wash: gold default matches #f6e6ae29 (~16% alpha), not solid soft. */
      root.style.setProperty("--warn", pal.dim);
      root.style.setProperty("--warn-bg", "rgba(" + pal.softRgb + ", 0.16)");
      root.style.setProperty("--warn-border", rgbToHex(borderMix.r, borderMix.g, borderMix.b));
      root.style.setProperty("--dm-warn-bg", "rgba(" + pal.softRgb + ", 0.16)");
      root.style.setProperty("--dm-warn-border", rgbToHex(borderMix.r, borderMix.g, borderMix.b));
      root.style.setProperty("--dm-warn-text", pal.dim);
      root.style.setProperty("--tx-pending", pal.dim);
      root.style.setProperty("--tx-pending-bg", "rgba(" + pal.softRgb + ", 0.16)");
    }
    root.dataset.accent = pal.accent;
  }

  function syncAccentControls(pal) {
    bound.forEach((b) => {
      if (b.hue) b.hue.value = String(Math.round(pal.hue));
      if (b.preview) {
        b.preview.style.background = pal.accent;
        b.preview.style.color = pal.on;
      }
      if (b.presets) {
        b.presets.querySelectorAll("[data-accent-preset]").forEach((btn) => {
          const hex = normalizeHex(btn.getAttribute("data-accent-preset"));
          const on = hex === pal.accent;
          btn.classList.toggle("is-active", on);
          btn.setAttribute("aria-pressed", on ? "true" : "false");
        });
      }
    });
  }

  function apply() {
    const theme = effective();
    root.setAttribute("data-theme", theme);
    root.style.colorScheme = theme;
    if (isSquare()) root.setAttribute("data-square", "");
    else root.removeAttribute("data-square");
    const pal = palette();
    applyAccentVars(pal);
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute("content", theme === "dark" ? "#0f1115" : pal.accent);
    bound.forEach((b) => {
      if (b.select) b.select.value = preference();
      if (b.squareCb) b.squareCb.checked = isSquare();
    });
    syncAccentControls(pal);
    listeners.forEach((fn) => { try { fn(theme); } catch (_) { /* listener error */ } });
  }

  function setPreference(pref) {
    write(LS_THEME, pref === "light" || pref === "dark" ? pref : "system");
    apply();
  }

  function setSquare(on) {
    write(LS_SQUARE, on ? "1" : "0");
    apply();
  }

  function setAccent(hex, opts) {
    const n = normalizeHex(hex) || DEFAULT_ACCENT;
    write(LS_ACCENT, n);
    if (!(opts && opts.silent)) apply();
  }

  function setAccentFromHue(hue) {
    const rgb = hslToRgb(Number(hue) || 0, 0.78, 0.52);
    setAccent(rgbToHex(rgb.r, rgb.g, rgb.b));
  }

  function onChange(fn) {
    if (typeof fn === "function") listeners.push(fn);
  }

  /* CSS custom property of the active theme (for canvas charts). */
  function cssVar(name, fallback) {
    const v = getComputedStyle(root).getPropertyValue(name).trim();
    return v || fallback;
  }

  if (media) {
    const sync = () => { if (preference() === "system") apply(); };
    if (media.addEventListener) media.addEventListener("change", sync);
    else if (media.addListener) media.addListener(sync);
  }
  global.addEventListener("storage", (e) => {
    if (e.key === LS_THEME || e.key === LS_SQUARE || e.key === LS_ACCENT) apply();
  });

  /* Binds theme select, square checkbox, and optional accent UI. */
  function bindControls(select, squareCb, accentOpts) {
    if (select) {
      select.value = preference();
      select.addEventListener("change", () => setPreference(select.value));
    }
    if (squareCb) {
      squareCb.checked = isSquare();
      squareCb.addEventListener("change", () => setSquare(squareCb.checked));
    }
    const entry = { select, squareCb };
    if (accentOpts) {
      entry.preview = accentOpts.preview || null;
      entry.presets = accentOpts.presets || null;
      entry.hue = accentOpts.hue || null;
      if (entry.presets) {
        entry.presets.querySelectorAll("[data-accent-preset]").forEach((btn) => {
          btn.addEventListener("click", () => setAccent(btn.getAttribute("data-accent-preset")));
        });
      }
      if (entry.hue) {
        entry.hue.addEventListener("input", () => setAccentFromHue(entry.hue.value));
      }
    }
    if (select || squareCb || accentOpts) bound.push(entry);
    syncAccentControls(palette());
  }

  apply();

  /* 4 chart/spark variants from the active accent (soft → main → dim → deep). */
  function seriesPalette() {
    const pal = palette();
    const base = hexToRgb(pal.accent) || hexToRgb(DEFAULT_ACCENT);
    const hsl = rgbToHsl(base.r, base.g, base.b);
    const soft = pal.soft;
    const main = pal.accent;
    const dim = pal.dim;
    const deepRgb = hslToRgb(hsl.h, clamp(hsl.s * 0.95, 0.35, 1), clamp(hsl.l * 0.42, 0.12, 0.36));
    const deep = rgbToHex(deepRgb.r, deepRgb.g, deepRgb.b);
    const softFill = "rgba(" + pal.softRgb + ", 0.55)";
    const mainFill = "rgba(" + pal.rgb + ", 0.18)";
    return {
      soft: soft,
      main: main,
      dim: dim,
      deep: deep,
      softFill: softFill,
      mainFill: mainFill,
      series: [soft, main, dim, deep],
    };
  }

  global.DogeGoTheme = {
    preference,
    effective,
    setPreference,
    isSquare,
    setSquare,
    accentHex,
    palette,
    seriesPalette,
    presets: PRESETS.slice(),
    defaultAccent: DEFAULT_ACCENT,
    setAccent,
    setAccentFromHue,
    onChange,
    cssVar,
    bindControls,
    apply,
  };
})(window);
