/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* Top transaction flight bar: background broadcast retry + live status polling. */
(function (global) {
  const STORAGE_KEY = "dogego_tx_flights";
  const POLL_MS = 2500;
  const RETRY_MS = 12000;
  const MAX_AGE_MS = 48 * 60 * 60 * 1000;
  let timer = null;

  function $(id) { return document.getElementById(id); }

  function loadFlights() {
    try {
      const raw = sessionStorage.getItem(STORAGE_KEY);
      const arr = raw ? JSON.parse(raw) : [];
      return Array.isArray(arr) ? arr : [];
    } catch (_) {
      return [];
    }
  }

  function saveFlights(list) {
    try {
      sessionStorage.setItem(STORAGE_KEY, JSON.stringify(list));
    } catch (_) {}
  }

  function esc(s) {
    return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/"/g, "&quot;");
  }

  function flightErrorFull(raw) {
    let s = String(raw || "");
    const hexAt = s.toLowerCase().indexOf("txr_hex:");
    if (hexAt >= 0) s = s.slice(0, hexAt).trim();
    return s;
  }

  function flightErrorText(raw) {
    const s = flightErrorFull(raw);
    if (s.length > 160) return s.slice(0, 157) + "...";
    return s;
  }

  function pqText(key, fallback) {
    const t = window.DogeGoI18n && window.DogeGoI18n.t && window.DogeGoI18n.t(key);
    return t && t !== key ? t : fallback;
  }

  function pqRoleBadge(kind, opts) {
    opts = opts || {};
    const payment = kind === "payment" || kind === "tx_c" || kind === "txc";
    const name = payment
      ? pqText("pages.send.pqPaymentName", "PQ Send")
      : pqText("pages.send.pqRevealName", "PQ Reveal");
    const hint = payment
      ? pqText("pages.send.pqPaymentHint", "Sends the DOGE and locks coins that carry the proof.")
      : pqText("pages.send.pqRevealHint", "Publishes the proof and returns those coins, minus a small fee.");
    const icon = payment ? "lock" : "key";
    const cls = payment ? "payment" : "reveal";
    const tag = opts.tag || "span";
    const type = tag === "button" ? ' type="button"' : "";
    const extraClass = opts.extraClass ? " " + opts.extraClass : "";
    return (
      "<" + tag + type + ' class="pq-role pq-role-' + cls + extraClass + '" title="' + esc(hint) + '"' + (opts.attrs || "") + ">" +
      '<span class="material-icons-round" aria-hidden="true">' + icon + "</span>" +
      '<span class="pq-role-name">' + esc(name) + "</span></" + tag + ">"
    );
  }

  const expandedFlights = new Set();

  function shortTxid(txid) {
    if (!txid || txid.length < 16) return txid || "";
    return txid.slice(0, 8) + "…" + txid.slice(-8);
  }

  function statusLabel(st, f) {
    if (f && f.last_error && st !== "confirmed" && st !== "mempool") {
      return "Send failed";
    }
    switch (st) {
      case "queued": return "Queued";
      case "signing": return "Signing…";
      case "broadcasting": return "Broadcasting…";
      case "mempool": return "In mempool";
      case "confirmed": return "Confirmed";
      case "failed": return "Send failed";
      default: return "Tracking…";
    }
  }

  function statusClass(st, f) {
    if (st === "confirmed") return "ok";
    if (st === "failed" || (f && f.last_error && st !== "mempool")) return "err";
    if (st === "mempool") return "mempool";
    if (st === "broadcasting") return "broadcast";
    if (st === "signing") return "signing";
    if (st === "queued") return "queued";
    return "idle";
  }

  function hasBusyFlight() {
    const now = Date.now();
    return loadFlights().some((f) => {
      if (!f) return false;
      if (f.status === "signing" || f.status === "queued" || String(f.txid).startsWith("pending-") || String(f.txid).startsWith("q-")) return true;
      if (f.status === "broadcasting" && now - (f.created_at || 0) < 3 * 60 * 1000) return true;
      return false;
    });
  }

  function flightPhase(st) {
    if (st === "confirmed") return "success";
    if (st === "failed") return "failed";
    if (st === "mempool") return "mempool";
    if (st === "broadcasting") return "broadcast";
    if (st === "queued") return "queued";
    if (st === "signing") return "signing";
    return "idle";
  }

  function pruneFlights(list) {
    const now = Date.now();
    return list.filter((f) => {
      if (!f || !f.txid) return false;
      if (String(f.txid).startsWith("pending-")) {
        const age = now - (f.created_at || 0);
        if (age > 120000) return false;
      }
      if (f.status === "confirmed" && now - (f.updated_at || f.created_at || 0) > 10 * 60 * 1000) return false;
      if (now - (f.created_at || 0) > MAX_AGE_MS) return false;
      return true;
    });
  }

  function statusIcon(st) {
    switch (st) {
      case "queued": return "schedule";
      case "signing": return "draw";
      case "broadcasting": return "cell_tower";
      case "mempool": return "hourglass_top";
      case "confirmed": return "check_circle";
      case "failed": return "error_outline";
      default: return "sync";
    }
  }

  function statusDetail(f) {
    if (f.last_error) return f.last_error;
    if (f.status === "confirmed") {
      if (Number(f.confirmations) > 0) {
        return f.confirmations + " confirmation" + (f.confirmations === 1 ? "" : "s");
      }
      return pqText("pages.flight.storyConfirmed", "This payment is in a block.");
    }
    if (f.status === "mempool" || f.in_mempool) return "Waiting for block";
    if (f.status === "broadcasting") return "Propagating to network";
    if (f.status === "signing") {
      if (f.signing_detail) return f.signing_detail;
      return "Funding and signing";
    }
    if (f.status === "queued") return "Waiting for node to be ready";
    if (f.status === "failed") return "Send failed";
    return "Tracking";
  }

  function setBodyPad(on) {
    document.body.classList.toggle("tx-flight-visible", on);
  }

  function shuttleHtml(f) {
    const phase = flightPhase(f.status);
    const endIcon =
      f.status === "confirmed" ? "check_circle"
        : f.status === "failed" ? "error_outline"
          : f.status === "mempool" ? "hourglass_top"
            : "cell_tower";
    const logo = (typeof window !== "undefined" && window.DogeGoLogo) || "/dogecoin.svg";
    return (
      '<div class="tx-flight-shuttle tx-flight-phase-' + phase + '" aria-hidden="true">' +
      '<span class="tx-flight-shuttle-track"></span>' +
      '<img src="' + esc(logo) + '" alt="" class="tx-flight-shuttle-doge" />' +
      '<span class="material-icons-round tx-flight-shuttle-end">' + endIcon + "</span>" +
      "</div>"
    );
  }

  function flightShowsProof(f) {
    if (f && f.pq) return true;
    const blob = ((f && f.last_error) || "") + " " + ((f && f.signing_detail) || "");
    return /proof|post-quantum|tx_c|tx_r|\bTX_C\b|\bTX_R\b|reveal/i.test(blob);
  }

  function flightStory(f) {
    const full = flightErrorFull(f && f.last_error);
    if (full && f.status !== "confirmed") return full;
    const detail = f && f.signing_detail;
    switch (f && f.status) {
      case "confirmed":
        return pqText("pages.flight.storyConfirmed", "This payment is in a block.");
      case "mempool":
        return pqText("pages.flight.storyMempool", "This node accepted it. Waiting for a miner to include it in a block.");
      case "broadcasting":
        return pqText("pages.flight.storyBroadcast", "Signed. Announcing it to peers.");
      case "signing":
        return detail || pqText("pages.flight.storySigning", "Building and signing the payment.");
      case "queued":
        return pqText("pages.flight.storyQueued", "Waiting until the node can broadcast.");
      case "failed":
        return full || pqText("pages.flight.storyFailed", "The send did not complete.");
      default:
        return full || detail || "";
    }
  }

  function flightFact(label, value) {
    if (value == null || value === "") return "";
    return '<div><dt>' + esc(label) + "</dt><dd>" + value + "</dd></div>";
  }

  function flightDetailsHtml(f) {
    const isPending = String(f.txid).startsWith("pending-");
    const when = f.created_at ? new Date(f.created_at).toLocaleString() : "";
    const txLabel = isPending
      ? esc(pqText("pages.flight.notBroadcast", "Not broadcast yet"))
      : '<span class="mono">' + esc(f.txid) + "</span>";
    const conf = f.status === "confirmed" || Number(f.confirmations) > 0
      ? String(Number(f.confirmations) || 1)
      : (isPending ? "" : "0");
    let facts = flightFact(pqText("pages.flight.status", "Status"), esc(statusLabel(f.status, f)));
    if (f.amount != null) facts += flightFact(pqText("pages.flight.amount", "Amount"), esc(Number(f.amount).toFixed(8) + " DOGE"));
    if (f.address) facts += flightFact(pqText("pages.flight.to", "To"), '<span class="mono">' + esc(f.address) + "</span>");
    facts += flightFact(pqText("pages.flight.transaction", "Transaction"), txLabel);
    if (when) facts += flightFact(pqText("pages.flight.started", "Started"), esc(when));
    if (conf !== "") facts += flightFact(pqText("pages.flight.confirmations", "Confirmations"), esc(conf));
    const story = flightStory(f);
    let proof = "";
    if (flightShowsProof(f)) {
      proof =
        '<div class="pq-role-row">' + pqRoleBadge("payment") + pqRoleBadge("reveal") + "</div>" +
        '<p class="tx-flight-proof-note">' + esc(pqText("pages.flight.pqPairNote", "A post-quantum send is two transactions. PQ Send moves the DOGE and locks coins. PQ Reveal publishes the proof and returns those coins, minus a small fee.")) + "</p>";
    }
    return (
      '<div class="tx-flight-details">' +
      (story ? '<p class="tx-flight-story">' + esc(story) + "</p>" : "") +
      proof +
      '<dl class="tx-flight-facts">' + facts + "</dl>" +
      "</div>"
    );
  }

  function syncFlightOffset() {
    const bar = $("tx-flight-bar");
    if (!bar) return;
    const h = bar.offsetHeight || 44;
    document.documentElement.style.setProperty("--tx-flight-offset", h + "px");
    const inner = bar.querySelector(".tx-flight-inner");
    if (!inner) return;
    const top = bar.getBoundingClientRect().top;
    let limit = window.innerHeight - top - 8;
    const dock = document.querySelector(".sync-dock");
    const nav = document.querySelector(".bottom-nav");
    if (dock) {
      const r = dock.getBoundingClientRect();
      if (r.height > 8 && r.top > top) limit = Math.min(limit, r.top - top - 8);
    }
    if (nav && getComputedStyle(nav).display !== "none") {
      const r = nav.getBoundingClientRect();
      if (r.height > 8 && r.top > top) limit = Math.min(limit, r.top - top - 8);
    }
    inner.style.maxHeight = Math.max(120, Math.round(limit)) + "px";
  }

  function revealExpandedDetails() {
    const bar = $("tx-flight-bar");
    if (!bar) return;
    syncFlightOffset();
    const inner = bar.querySelector(".tx-flight-inner");
    const details = bar.querySelector(".tx-flight-row.is-expanded .tx-flight-details");
    if (!inner || !details) return;
    const delta = details.getBoundingClientRect().top - inner.getBoundingClientRect().top;
    inner.scrollTop += delta - 6;
  }

  function render() {
    const bar = $("tx-flight-bar");
    if (!bar) return;
    let list = pruneFlights(loadFlights());
    saveFlights(list);
    if (!list.length) {
      bar.hidden = true;
      setBodyPad(false);
      return;
    }
    bar.hidden = false;
    setBodyPad(true);
    const items = list.map((f) => {
      const txid = esc(f.txid);
      const isPending = String(f.txid).startsWith("pending-");
      const cls = statusClass(f.status, f);
      const label = esc(statusLabel(f.status, f));
      const detail = esc(statusDetail(f));
      const errHtml = f.last_error
        ? '<span class="tx-flight-error" title="' + esc(flightErrorText(f.last_error)) + '">' + esc(flightErrorText(f.last_error)) + "</span>"
        : "";
      const amt = f.amount != null ? '<span class="tx-flight-amt">' + Number(f.amount).toFixed(4) + " DOGE</span>" : "";
      const dest = f.address ? "→ " + esc(shortTxid(f.address)) : "";
      const link = isPending
        ? '<span class="tx-flight-link tx-flight-link-pending">…</span>'
        : '<a class="tx-flight-link" href="#blockstep/tx/' + txid + '" title="Open in BlockStep">' + esc(shortTxid(f.txid)) + "</a>";
      const detailExtra = [detail, dest].filter(Boolean).join(" · ");
      const open = expandedFlights.has(f.txid);
      const expandLabel = open
        ? pqText("pages.flight.hideDetails", "Hide details")
        : pqText("pages.flight.showDetails", "Show details");
      return (
        '<div class="tx-flight-row ' + cls + (open ? " is-expanded" : "") + '" data-txid="' + txid + '">' +
        shuttleHtml(f) +
        '<div class="tx-flight-compact">' +
        '<span class="tx-flight-status">' + label + "</span>" +
        amt +
        (errHtml || (detailExtra ? '<span class="tx-flight-sep">·</span><span class="tx-flight-detail-inline">' + detailExtra + "</span>" : "")) +
        '<span class="tx-flight-sep">·</span>' +
        link +
        "</div>" +
        flightDetailsHtml(f) +
        '<div class="tx-flight-actions">' +
        '<button type="button" class="tx-flight-expand-btn" data-txid="' + txid + '" aria-expanded="' + (open ? "true" : "false") + '" aria-label="' + esc(expandLabel) + '"><span class="material-icons-round">expand_more</span></button>' +
        '<button type="button" class="tx-flight-dismiss" data-txid="' + txid + '" aria-label="Dismiss"><span class="material-icons-round">close</span></button>' +
        "</div></div>"
      );
    }).join("");
    bar.innerHTML = '<div class="tx-flight-inner">' + items + "</div>";
    requestAnimationFrame(syncFlightOffset);
  }

  function updateFlight(txid, patch) {
    const list = loadFlights();
    let found = false;
    for (let i = 0; i < list.length; i++) {
      if (list[i].txid === txid) {
        list[i] = Object.assign({}, list[i], patch, { updated_at: Date.now() });
        found = true;
        break;
      }
    }
    if (!found && patch) {
      list.unshift(Object.assign({ txid: txid, created_at: Date.now(), updated_at: Date.now() }, patch));
    }
    saveFlights(pruneFlights(list));
    render();
  }

  function trackSend(opts) {
    const txid = (opts && opts.txid) || "";
    if (!txid) return;
    const err = String((opts && (opts.broadcast_error || opts.last_error)) || "").trim();
    const st = err ? "failed" : ((opts && opts.status) || "broadcasting");
    const patch = {
      hex: opts.hex || "",
      amount: opts.amount,
      address: opts.address,
      status: st,
      confirmations: 0,
      last_error: err,
    };
    if (opts && opts.pq != null) patch.pq = !!opts.pq;
    updateFlight(txid, patch);
    ensureTimer();
  }

  function trackQueued(pendingId, opts) {
    const id = pendingId || ("pending-" + Date.now());
    const patch = {
      status: "queued",
      amount: opts && opts.amount,
      address: opts && opts.address,
      last_error: "",
    };
    if (opts && opts.pq != null) patch.pq = !!opts.pq;
    updateFlight(id, patch);
    ensureTimer();
    return id;
  }

  function trackFailure(id, opts) {
    const err = String((opts && (opts.error || opts.last_error || opts.broadcast_error)) || "Send failed").trim();
    const flightId = id || ("pending-" + Date.now());
    const patch = {
      status: "failed",
      amount: opts && opts.amount,
      address: opts && opts.address,
      hex: (opts && opts.hex) || "",
      last_error: err,
    };
    if (opts && opts.pq != null) patch.pq = !!opts.pq;
    updateFlight(flightId, patch);
    ensureTimer();
    return flightId;
  }

  function trackSigning(opts) {
    const id = "pending-" + Date.now();
    const patch = {
      status: "signing",
      signing_detail: "Funding and signing",
      amount: opts && opts.amount,
      address: opts && opts.address,
      hex: "",
    };
    if (opts && opts.pq != null) patch.pq = !!opts.pq;
    updateFlight(id, patch);
    return id;
  }

  function updateSigningFlight(pendingId, detail) {
    if (!pendingId || !String(pendingId).startsWith("pending-")) return;
    updateFlight(pendingId, {
      status: "signing",
      signing_detail: detail || "Funding and signing",
    });
  }

  async function pollOne(f) {
    if (!f || !f.txid || String(f.txid).startsWith("pending-")) return;
    const prevStatus = f.status;
    const prevMempool = !!f.in_mempool;
    const prevConf = Number(f.confirmations) || 0;
    try {
      const r = await fetch("/api/wallet/tx-flight?txid=" + encodeURIComponent(f.txid), { cache: "no-store", credentials: "same-origin" });
      if (!r.ok) return;
      const j = await r.json();
      const st = j.status || f.status;
      const conf = Number(j.confirmations) || 0;
      const inMempool = !!j.in_mempool;
      updateFlight(f.txid, {
        status: st,
        confirmations: conf,
        in_mempool: inMempool,
      });
      const confirmed = st === "confirmed" || conf >= 1;
      const leftMempool = prevMempool && !inMempool;
      const newlyConfirmed = confirmed && prevStatus !== "confirmed" && prevConf < 1;
      if (newlyConfirmed || (leftMempool && confirmed)) {
        notifyTxSettled(f.txid, { status: st, confirmations: conf, in_mempool: inMempool });
      }
    } catch (_) {}
  }

  function notifyTxSettled(txid, detail) {
    if (!txid) return;
    try {
      global.dispatchEvent(new CustomEvent("dogego-tx-settled", {
        detail: Object.assign({ txid: txid }, detail || {}),
      }));
    } catch (_) {}
  }

  async function retryOne(f) {
    if (!f || !f.hex || f.status === "confirmed" || f.status === "signing") return;
    const age = Date.now() - (f.last_retry_at || 0);
    if (age < RETRY_MS) return;
    updateFlight(f.txid, { last_retry_at: Date.now() });
    try {
      const r = await fetch("/api/wallet/broadcast", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({ hex: f.hex }),
      });
      const j = await r.json().catch(() => ({}));
      if (r.ok) {
        updateFlight(f.txid, {
          status: j.status || "broadcasting",
          last_error: "",
        });
      } else if (j.error) {
        updateFlight(f.txid, { last_error: j.error, status: "failed" });
      }
    } catch (e) {
      updateFlight(f.txid, { last_error: String(e), status: "failed" });
    }
  }

  async function tick() {
    let list = pruneFlights(loadFlights());
    saveFlights(list);
    if (!list.length) {
      if (timer) {
        clearInterval(timer);
        timer = null;
      }
      render();
      return;
    }
    if (!hasBusyFlight()) {
      for (const f of list) {
        await pollOne(f);
        await retryOne(f);
      }
    }
    render();
  }

  function ensureTimer() {
    if (timer) return;
    timer = setInterval(() => { void tick(); }, POLL_MS);
    void tick();
  }

  function dismiss(txid) {
    expandedFlights.delete(txid);
    const list = loadFlights().filter((f) => f.txid !== txid);
    saveFlights(list);
    render();
    if (!list.length && timer) {
      clearInterval(timer);
      timer = null;
    }
  }

  function init() {
    render();
    const list = loadFlights();
    if (list.length) ensureTimer();
    const bar = $("tx-flight-bar");
    if (bar) {
      bar.addEventListener("click", (e) => {
        const dismissBtn = e.target.closest(".tx-flight-dismiss");
        if (dismissBtn) {
          e.preventDefault();
          dismiss(dismissBtn.getAttribute("data-txid"));
          return;
        }
        const expandBtn = e.target.closest(".tx-flight-expand-btn");
        if (expandBtn) {
          e.preventDefault();
          const id = expandBtn.getAttribute("data-txid");
          if (!id) return;
          if (expandedFlights.has(id)) expandedFlights.delete(id);
          else expandedFlights.add(id);
          render();
          if (expandedFlights.has(id)) revealExpandedDetails();
        }
      });
    }
  }

  global.DogeGoPQRole = { badge: pqRoleBadge };
  global.DogeGoTxFlight = {
    init,
    trackSend,
    trackSigning,
    updateSigningFlight,
    trackQueued,
    trackFailure,
    dismiss,
    render,
    hasBusyFlight,
  };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})(window);
