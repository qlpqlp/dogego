/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* Fixed footer sync bar: phase label + numbers + ETA + speed (details in tooltips). */
(function (global) {
  function $(id) { return document.getElementById(id); }

  function i18nT(key, fallback) {
    const fn = global.DogeGoI18n && global.DogeGoI18n.t ? global.DogeGoI18n.t.bind(global.DogeGoI18n) : null;
    if (!fn) return fallback;
    const got = fn(key);
    return got && got !== key ? got : fallback;
  }

  // Tooltips render through tooltip.js (styled bubble). Fall back to title= only if that
  // script is missing, so the dock is never left with unlabelled bare numbers.
  function setTip(el, text) {
    if (!el) return;
    const t = text ? String(text) : "";
    if (global.DogeGoTip && global.DogeGoTip.set) {
      global.DogeGoTip.set(el, t);
      return;
    }
    if (t) {
      el.title = t;
      el.setAttribute("aria-label", t);
    } else {
      el.removeAttribute("title");
      el.removeAttribute("aria-label");
    }
  }

  function num(v) {
    const n = Number(v);
    return isFinite(n) ? n : NaN;
  }

  function bootDetail(s) {
    return s && s.dogego_boot && s.dogego_boot.detail ? String(s.dogego_boot.detail) : "";
  }

  function bootBusy(s) {
    return !!(s && s.dogego_boot && s.dogego_boot.ready === false);
  }

  /** Interrupted flush / chainstate repair / large flush still visible in boot detail. */
  function isRecovering(s) {
    if (!s) return false;
    const d = bootDetail(s).toLowerCase();
    if (d.indexOf("recovering") >= 0) return true;
    if (d.indexOf("interrupted") >= 0) return true;
    if (d.indexOf("re-applying") >= 0 || d.indexOf("reapplying") >= 0) return true;
    if (d.indexOf("verifying chainstate") >= 0) return true;
    if (d.indexOf("flushing chainstate") >= 0) return true;
    if (s.dogego_boot && s.dogego_boot.ready === false && s.dogego_boot.stage === "utxo") {
      if (d.indexOf("flush") >= 0 || d.indexOf("chainstate") >= 0) return true;
    }
    return false;
  }

  function connectLag(s) {
    if (!s) return 0;
    const lag = num(s.dogego_connect_lag);
    if (lag > 0) return lag;
    const tip = num(s.tip_height);
    const active = num(s.chain_active_height);
    if (isFinite(tip) && tip >= 0 && isFinite(active) && active >= 0 && tip > active) {
      return tip - active;
    }
    const ahead = num(s.dogego_headers_ahead_of_chainactive);
    if (ahead > 0) return ahead;
    const storedAhead = num(s.dogego_stored_bodies_ahead_connect);
    if (storedAhead > 0) return storedAhead;
    return 0;
  }

  /** Bodies downloaded but UTXO/connect still catching up (or mid-recovery). */
  function isConnectCatchUp(s) {
    if (!s) return false;
    if (isRecovering(s)) return true;
    const lag = connectLag(s);
    if (lag <= 512) return false;
    const tip = num(s.tip_height);
    const cont = num(s.contiguous_raw_height);
    const bodiesCaught = isFinite(tip) && tip >= 0 && isFinite(cont) && cont >= 0 && cont >= tip - 32;
    if (bodiesCaught) return true;
    if (s.dogego_utxo_connect_in_flight && lag > 512) return true;
    if (s.dogego_utxo_snapshot_loading && lag > 512) return true;
    return false;
  }

  /** Blocks still to download: header tip − stored bodies (never chainActive lag). */
  function remainingBlocks(s) {
    if (!s) return 0;
    if (isConnectCatchUp(s) || isRecovering(s)) {
      const lag = connectLag(s);
      if (lag > 0) return lag;
    }
    const tip = num(s.tip_height);
    const cont = num(s.contiguous_raw_height);
    if (isFinite(tip) && tip >= 0 && isFinite(cont) && cont >= 0 && tip > cont) {
      return tip - cont;
    }
    const api = num(s.remaining_download_blocks);
    if (api > 0) return api;
    const peerH = num(s.peer_start_height);
    if (isFinite(peerH) && isFinite(tip) && peerH > tip) {
      return peerH - tip;
    }
    return 0;
  }

  function needsDock(s) {
    if (!s) return false;
    if (bootBusy(s) || isRecovering(s) || isConnectCatchUp(s)) return true;
    // Chainstate at the header tip is not a block download. A body cursor a
    // few dozen blocks behind still used to keep the footer on "Downloading
    // blocks" while getdata was idle.
    const tipNow = num(s.tip_height);
    const activeNow = num(s.chain_active_height);
    if (isFinite(tipNow) && tipNow >= 0 && isFinite(activeNow) && activeNow >= 0 && tipNow - activeNow <= 16) {
      return false;
    }
    const tip = num(s.tip_height);
    const cont = num(s.contiguous_raw_height);
    const peerH = num(s.peer_start_height);
    const headerGap = (isFinite(peerH) && peerH > 0 && isFinite(tip) && tip >= 0 && peerH > tip) ? (peerH - tip) : 0;
    const bodyGap = (isFinite(tip) && tip >= 0 && isFinite(cont) && cont >= 0 && tip > cont) ? (tip - cont) : 0;
    const rem = remainingBlocks(s);
    // Near tip: hide footer unless more than 10 headers or bodies are missing.
    if (Math.max(headerGap, bodyGap, rem) <= 10) return false;
    const bodiesCaught = isFinite(tip) && tip >= 0 && isFinite(cont) && cont >= 0 && cont >= tip;
    if (s.dogego_sync_gate) return true;
    if (s.headers_syncing || s.dogego_header_catch_up_pending) return true;
    if (bodyGap > 10 || headerGap > 10 || rem > 10) return true;
    if ((s.ibd_active || s.initialblockdownload) && !bodiesCaught) return true;
    return false;
  }

  function syncPct(s) {
    const layers = syncLayers(s);
    return layers.blocks;
  }

  function syncLayers(s) {
    if (bootBusy(s) && !isConnectCatchUp(s)) {
      const b = s.dogego_boot;
      let pct = 0;
      if (b.items_total > 0) pct = Math.round(100 * b.items_done / b.items_total);
      else if (b.bytes_total > 0) pct = Math.round(100 * b.bytes_done / b.bytes_total);
      pct = Math.max(0, Math.min(100, pct));
      return { headers: pct, blocks: pct };
    }
    const tip = num(s && s.tip_height);
    const cont = num(s && s.contiguous_raw_height);
    const active = num(s && s.chain_active_height);
    const peerH = num(s && s.peer_start_height);
    const network = Math.max(
      isFinite(tip) && tip >= 0 ? tip : 0,
      isFinite(peerH) && peerH > 0 ? peerH : 0
    );
    const denom = network + 1;
    let headers = 0;
    let blocks = 0;
    if (denom > 0) {
      if (isFinite(tip) && tip >= 0) {
        headers = Math.max(0, Math.min(100, Math.round(100 * (tip + 1) / denom)));
      }
      // During connect/recovery, gold fill tracks chainActive (spendable/connect tip),
      // not stored bodies - bodies may already be 100% while UTXO replay lags.
      if (isConnectCatchUp(s) && isFinite(active) && active >= 0) {
        blocks = Math.max(0, Math.min(100, Math.round(100 * (active + 1) / denom)));
      } else if (isFinite(cont) && cont >= 0) {
        blocks = Math.max(0, Math.min(100, Math.round(100 * (cont + 1) / denom)));
      }
    }
    if (headers <= 0 && blocks <= 0) {
      const pct = num(s && s.sync_pct);
      const fallback = isFinite(pct) ? Math.max(0, Math.min(100, Math.round(pct))) : 0;
      return { headers: fallback, blocks: fallback };
    }
    if (blocks > headers) blocks = headers;
    return { headers: headers, blocks: blocks };
  }

  function phaseText(s) {
    if (!s) return i18nT("syncDock.syncing", "Syncing…");
    if (isRecovering(s)) {
      const d = bootDetail(s);
      if (d) return d;
      return i18nT("syncDock.recovering", "Recovering chainstate…");
    }
    if (bootBusy(s)) {
      return s.dogego_boot.detail || s.dogego_boot.stage || "Loading chain files…";
    }
    if (isConnectCatchUp(s)) {
      // Heights / remaining live on the right of the dock; keep the left label short.
      return i18nT("syncDock.connecting", "Connecting chainstate");
    }
    if (s.dogego_ui_loading) return i18nT("syncDock.loading", "Loading…");
    if (s.headers_syncing || s.dogego_header_catch_up_pending) {
      const peerH = num(s.peer_start_height);
      const tip = num(s.tip_height);
      const cont = num(s.contiguous_raw_height);
      if (isFinite(cont) && isFinite(tip) && cont < tip) {
        return i18nT("syncDock.headersAndBodies", "Downloading headers and blocks");
      }
      if (isFinite(peerH) && isFinite(tip) && peerH > tip) {
        return i18nT("syncDock.headers", "Downloading headers");
      }
      return i18nT("syncDock.headers", "Downloading headers");
    }
    const tip = num(s.tip_height);
    const cont = num(s.contiguous_raw_height);
    if (isFinite(tip) && tip >= 0 && isFinite(cont) && cont >= 0 && cont < tip) {
      return i18nT("syncDock.bodies", "Downloading blocks");
    }
    if (s.ibd_active || s.initialblockdownload) {
      return i18nT("syncDock.syncing", "Syncing…");
    }
    return i18nT("syncDock.synced", "Synced");
  }

  // Long recovery / boot details go on the bar; the left label keeps the short phase name.
  function splitPhase(s, full) {
    const text = String(full || "").trim();
    const sep = text.indexOf(" · ");
    if (sep > 0) {
      return { head: text.slice(0, sep).trim(), detail: text.slice(sep + 3).trim() };
    }
    if (text.length > 34 && (isRecovering(s) || bootBusy(s))) {
      return {
        head: isRecovering(s)
          ? i18nT("syncDock.recoveringShort", "Recovering chainstate")
          : i18nT("syncDock.loadingFiles", "Loading chain files"),
        detail: text,
      };
    }
    return { head: text, detail: "" };
  }

  function etaFromRate(behind, s) {
    if (!(behind > 0) || !s) return "";
    let bpm;
    if (isConnectCatchUp(s) || isRecovering(s)) {
      // Never fall back to download blk/min here: a 0 connect rate used to show
      // "1000 days" while chainstate was actively recovering.
      bpm = num(s.dogego_connect_blocks_per_minute || s.connect_blocks_per_minute);
      if (!(bpm > 1)) return "";
    } else {
      bpm = num(s.contiguous_blocks_per_minute || s.dogego_contiguous_blocks_per_minute || s.blocks_per_minute);
      if (!(bpm > 0)) return "";
    }
    const secs = Math.round((behind / bpm) * 60);
    // Hide absurd ETAs (stale rate or mid-repair); show estimating instead.
    if (secs > 14 * 86400) return "";
    if (secs < 60) return "less than a minute";
    if (secs < 3600) {
      const m = Math.round(secs / 60);
      return m === 1 ? "about 1 minute" : "about " + m + " minutes";
    }
    if (secs < 86400) {
      const h = Math.round(secs / 3600);
      return h === 1 ? "about 1 hour" : "about " + h + " hours";
    }
    const d = Math.round(secs / 86400);
    return d === 1 ? "about 1 day" : "about " + d + " days";
  }

  function etaLabel(s, behind) {
    const live = etaFromRate(behind, s);
    if (live) return live;
    if (isConnectCatchUp(s) || isRecovering(s)) {
      return i18nT("syncDock.etaEstimating", "ETA estimating…");
    }
    const eta = s && s.sync_eta != null ? String(s.sync_eta).trim() : "";
    if (eta && !/day/i.test(eta)) return eta;
    if (needsDock(s) && behind > 0) return i18nT("syncDock.etaEstimating", "ETA estimating…");
    return "";
  }

  function setBodyPad(show) {
    document.body.classList.toggle("sync-dock-visible", show);
    document.body.classList.remove("sync-dock-expanded");
  }

  function update(s) {
    const dock = $("sync-dock");
    if (!dock) return;
    const show = needsDock(s);
    const recovering = isRecovering(s);
    const connecting = isConnectCatchUp(s);
    dock.hidden = !show;
    dock.classList.toggle("sync-dock--recovering", show && recovering);
    dock.classList.toggle("sync-dock--connecting", show && connecting && !recovering);
    dock.classList.toggle("sync-dock--loading", show && bootBusy(s) && !recovering && !connecting);
    setBodyPad(show);
    if (!show) return;

    const behind = remainingBlocks(s);
    const layers = syncLayers(s);
    const pct = layers.blocks;
    const phase = phaseText(s);
    const parts = splitPhase(s, phase);
    const phaseEl = $("sync-dock-phase");
    if (phaseEl) {
      phaseEl.textContent = parts.head || phase;
      setTip(phaseEl, phase);
    }
    const trackLabel = $("sync-dock-track-label");
    if (trackLabel) {
      trackLabel.hidden = !parts.detail;
      if (trackLabel.textContent !== parts.detail) trackLabel.textContent = parts.detail;
    }
    const hdrFill = $("sync-dock-fill-headers");
    if (hdrFill) {
      hdrFill.style.width = layers.headers + "%";
    }
    const blkFill = $("sync-dock-fill-blocks");
    if (blkFill) {
      blkFill.style.width = layers.blocks + "%";
      blkFill.classList.toggle(
        "sync-dock-fill--pulse",
        recovering || connecting || layers.blocks < 3 || !!(s && s.dogego_ui_loading)
      );
    }
    const prog = $("sync-dock-progress");
    if (prog) {
      prog.classList.toggle("sync-dock-track--labeled", !!parts.detail);
      prog.setAttribute("aria-valuenow", String(pct));
      const layerTip = recovering || connecting
        ? phase + " - headers " + layers.headers + "% / chainstate " + layers.blocks + "%"
        : phase + " - headers " + layers.headers + "% / blocks " + layers.blocks + "%";
      setTip(prog, layerTip);
    }
    const bar = $("sync-dock-bar");
    if (bar) {
      const tip = recovering
        ? i18nT("syncDock.recoveringTip", "Repairing or flushing chainstate after an interrupt. The node is working; wallet spendable height waits on this.")
        : connecting
          ? i18nT("syncDock.connectingTip", "Block bodies are on disk. Chainstate (UTXO) is still connecting stored blocks to catch the header tip.")
          : i18nT("syncDock.layersTip", "Light gold: headers vs network. Gold (on top): stored blocks vs network.");
      setTip(bar, tip);
    }

    const remainEl = $("sync-dock-remain");
    if (remainEl) {
      if (bootBusy(s) && !connecting) {
        remainEl.hidden = false;
        const b = s.dogego_boot;
        if (b.items_total > 0) {
          remainEl.textContent = Number(b.items_done).toLocaleString() + " / " + Number(b.items_total).toLocaleString();
        } else if (b.bytes_total > 0) {
          remainEl.textContent = Math.round(b.bytes_done / 1048576) + " / " + Math.round(b.bytes_total / 1048576) + " MB";
        } else {
          remainEl.textContent = b.file || "";
        }
        setTip(remainEl, b.detail || "Loading chain files");
      } else if (behind > 0) {
        remainEl.hidden = false;
        remainEl.textContent = behind.toLocaleString();
        const remainTip = recovering || connecting
          ? i18nT("syncDock.remainingConnectTip", "Blocks still to connect into chainstate (header tip minus chainActive)")
          : (s && (s.headers_syncing || s.dogego_header_catch_up_pending))
            ? i18nT("syncDock.remainingHeadersTip", "Remaining headers to download")
            : i18nT("syncDock.remainingTip", "Remaining blocks to download (header tip minus stored bodies)");
        setTip(remainEl, remainTip);
      } else {
        remainEl.hidden = true;
        remainEl.textContent = "";
        setTip(remainEl, "");
      }
    }
    const etaEl = $("sync-dock-eta");
    if (etaEl) {
      if (bootBusy(s) && !connecting) {
        etaEl.textContent = s.dogego_boot.file ? ("File: " + s.dogego_boot.file) : "Starting…";
        setTip(etaEl, s.dogego_boot.detail || "");
      } else {
        const eta = etaLabel(s, behind);
        if (eta && eta === i18nT("syncDock.etaEstimating", "ETA estimating…")) {
          // No usable rate yet: a spinning sync icon says "working" without a fake time.
          if (!etaEl.querySelector(".sync-dock-spin")) {
            etaEl.innerHTML = '<span class="material-icons-round sync-dock-spin" aria-hidden="true">sync</span>';
          }
          setTip(etaEl, i18nT("syncDock.etaUnknownTip", "Working. The time left cannot be estimated yet."));
        } else {
          etaEl.textContent = eta;
          setTip(etaEl, eta
            ? (recovering || connecting
              ? i18nT("syncDock.etaConnectTip", "Estimated time to finish connecting chainstate")
              : i18nT("syncDock.etaTip", "Estimated time to finish downloading remaining blocks"))
            : "");
        }
      }
    }
    const rateEl = $("sync-dock-rate");
    if (rateEl) {
      if (recovering || connecting) {
        const bpm = num(s.dogego_connect_blocks_per_minute || s.connect_blocks_per_minute);
        rateEl.textContent = bpm > 1 ? (bpm.toFixed(bpm >= 10 ? 0 : 1) + " connect/min") : "";
        setTip(rateEl, rateEl.textContent ? i18nT("syncDock.connectRateTip", "Chainstate connect rate") : "");
      } else {
        const rateFn = global.DogeGoFormatSyncDownloadRate;
        const rate = rateFn ? rateFn(s) : "";
        rateEl.textContent = rate;
        setTip(rateEl, rate ? i18nT("syncDock.rateTip", "Block download rate") : "");
      }
    }
    const pctEl = $("sync-dock-pct");
    if (pctEl) {
      pctEl.textContent = pct + "%";
      setTip(pctEl, recovering || connecting
        ? i18nT("syncDock.pctConnectTip", "Chainstate height as a percent of network height")
        : i18nT("syncDock.pctTip", "Stored blocks (gold, on top) as a percent of network height; light gold underneath is headers"));
    }
  }

  function collapseAll() {
    /* bar-only dock: nothing to collapse */
  }

  function setOperatorCert() {
    /* operator cert lived in the removed expand panel */
  }

  global.DogeGoSyncDock = { init, update, collapseAll, setOperatorCert, remainingBlocks };
  let tapTipTimer = 0;
  function init() {
    setBodyPad(false);
    const prog = $("sync-dock-progress");
    if (prog && !prog.dataset.tapTip) {
      prog.dataset.tapTip = "1";
      // Touch screens have no hover: a tap on the bar shows the full status (the
      // on-bar text is hidden on narrow screens).
      prog.addEventListener("click", () => {
        if (!global.DogeGoTip || !global.DogeGoTip.show) return;
        global.DogeGoTip.show(prog);
        global.clearTimeout(tapTipTimer);
        tapTipTimer = global.setTimeout(() => global.DogeGoTip.hide(), 6000);
      });
    }
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})(window);
