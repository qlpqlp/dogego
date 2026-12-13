/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/*
 * Styled hover/focus tooltips.
 *
 * One floating bubble is shared by every [data-tip] element and driven by delegated
 * listeners, so callers only set an attribute and never register their own handlers.
 * Replaces native title= popups, which cannot be styled, take ~1s to appear and are
 * suppressed while the pointer keeps moving over a live-updating number.
 */
(function (global) {
  const SHOW_DELAY_MS = 90;
  const EDGE_PAD = 8;
  const ANCHOR_GAP = 10;
  const ARROW_INSET = 14;

  let bubble = null;
  let textEl = null;
  let current = null;
  let showTimer = 0;

  function ensureBubble() {
    if (bubble && bubble.isConnected) return bubble;
    bubble = document.createElement("div");
    bubble.className = "dg-tip";
    bubble.setAttribute("role", "tooltip");
    bubble.setAttribute("aria-hidden", "true");
    textEl = document.createElement("span");
    textEl.className = "dg-tip-text";
    bubble.appendChild(textEl);
    const arrow = document.createElement("span");
    arrow.className = "dg-tip-arrow";
    bubble.appendChild(arrow);
    document.body.appendChild(bubble);
    return bubble;
  }

  function place(el) {
    const b = ensureBubble();
    const r = el.getBoundingClientRect();
    const bw = b.offsetWidth;
    const bh = b.offsetHeight;

    // Prefer above the anchor; flip under it when that would clip the viewport top.
    // The sync dock sits at the bottom of the window, so above is almost always right.
    const below = r.top - bh - ANCHOR_GAP < EDGE_PAD;
    const top = below ? r.bottom + ANCHOR_GAP : r.top - bh - ANCHOR_GAP;

    let left = r.left + r.width / 2 - bw / 2;
    const maxLeft = global.innerWidth - bw - EDGE_PAD;
    if (left > maxLeft) left = maxLeft;
    if (left < EDGE_PAD) left = EDGE_PAD;

    b.classList.toggle("dg-tip--below", below);
    b.style.left = Math.round(left) + "px";
    b.style.top = Math.round(top) + "px";

    // Keep the arrow on the anchor centre even when the bubble is clamped to an edge.
    const centre = r.left + r.width / 2 - left;
    const clamped = Math.max(ARROW_INSET, Math.min(bw - ARROW_INSET, centre));
    b.style.setProperty("--dg-tip-arrow-x", Math.round(clamped) + "px");
  }

  function tipText(el) {
    const t = el && el.getAttribute ? el.getAttribute("data-tip") : "";
    return t ? String(t).trim() : "";
  }

  function show(el) {
    const text = tipText(el);
    if (!text) return;
    const b = ensureBubble();
    textEl.textContent = text;
    b.setAttribute("aria-hidden", "false");
    current = el;
    place(el);
    b.classList.add("dg-tip--on");
  }

  function hide() {
    current = null;
    global.clearTimeout(showTimer);
    showTimer = 0;
    if (!bubble) return;
    bubble.classList.remove("dg-tip--on");
    bubble.setAttribute("aria-hidden", "true");
  }

  function queueShow(el) {
    global.clearTimeout(showTimer);
    if (current === el) return;
    // A short delay keeps the bubble from strobing while the pointer crosses the dock.
    showTimer = global.setTimeout(() => show(el), SHOW_DELAY_MS);
  }

  /**
   * adoptTitle moves a native title= (or an <abbr>/<img> alt-style hint) onto
   * data-tip the first time the pointer reaches it, so every hover text in the
   * UI uses the same styled bubble and the browser's own popup never appears.
   * Done lazily on hover: no DOM scan, works for markup rendered later.
   */
  function adoptTitle(el) {
    if (!el || !el.getAttribute) return;
    const title = el.getAttribute("title");
    if (title == null) return;
    el.removeAttribute("title");
    const t = String(title).trim();
    if (!t) return;
    if (!el.hasAttribute("data-tip")) el.setAttribute("data-tip", t);
    if (!el.hasAttribute("aria-label") && !el.hasAttribute("aria-labelledby")) el.setAttribute("aria-label", t);
  }

  function anchorFrom(target) {
    if (!target || !target.closest) return null;
    // Nearest element with either attribute; a title= inside an SVG <title>
    // child is left alone (it is not an attribute).
    // "?" help buttons open their own click popover; a hover bubble would duplicate it.
    const help = target.closest(".help-btn");
    if (help) {
      help.removeAttribute("title");
      help.removeAttribute("data-tip");
      return null;
    }
    let el = target.closest("[data-tip],[title]");
    while (el) {
      adoptTitle(el);
      if (tipText(el)) return el;
      const parent = el.parentElement;
      el = parent && parent.closest ? parent.closest("[data-tip],[title]") : null;
    }
    return null;
  }

  function onOver(e) {
    const el = anchorFrom(e.target);
    if (!el) {
      if (current) hide();
      return;
    }
    queueShow(el);
  }

  function onOut(e) {
    const el = anchorFrom(e.target);
    if (!el) return;
    // relatedTarget null = left the window; staying inside the same anchor is not a leave.
    const to = e.relatedTarget;
    if (to && el.contains(to)) return;
    hide();
  }

  /**
   * set applies (or clears) the tooltip text for an element.
   * aria-label carries the same text so screen readers get it without a title attribute.
   */
  function set(el, text) {
    if (!el) return;
    const t = text ? String(text).trim() : "";
    // Never leave a native title behind: the browser would show both popups.
    if (el.hasAttribute("title")) el.removeAttribute("title");
    if (!t) {
      el.removeAttribute("data-tip");
      el.removeAttribute("aria-label");
      if (current === el) hide();
      return;
    }
    el.setAttribute("data-tip", t);
    el.setAttribute("aria-label", t);
    if (current === el) {
      textEl.textContent = t;
      place(el); // live-updating anchors change width; keep the bubble centred
    }
  }

  function init() {
    document.addEventListener("mouseover", onOver, true);
    document.addEventListener("mouseout", onOut, true);
    document.addEventListener("focusin", (e) => {
      const el = anchorFrom(e.target);
      if (el) show(el);
      else hide();
    }, true);
    document.addEventListener("focusout", hide, true);
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") hide();
    }, true);
    // Reposition is not worth it mid-scroll: dismiss instead so the bubble never detaches.
    global.addEventListener("scroll", hide, true);
    global.addEventListener("resize", hide);
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) hide();
    });
  }

  global.DogeGoTip = { set, show, hide };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})(window);
