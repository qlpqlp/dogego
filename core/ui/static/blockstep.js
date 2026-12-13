/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* BlockStep ... interactive chain timeline explorer */
(function (global) {
  const $ = (id) => document.getElementById(id);
  const API = "/api/blockstep";
  const GENESIS_TS = 1386325540;
  let meta = null;
  let metaWaiters = null;
  let currentHeight = 0;
  let currentTime = 0;
  let historyStack = [];
  let view = "timeline";
  let loadedRoute = "";
  let routeLoading = "";
  let timelineSamples = [];
  let timelineLoadGen = 0;
  const BS_TX_PAGE = 40;
  const BS_ADDR_PAGE = 40;
  let blockTxScroll = { height: -1, offset: 0, total: 0, loading: false, observer: null };
  let addrScroll = { address: "", recvOffset: 0, recvTotal: 0, spendOffset: 0, spendTotal: 0, data: null, loading: false, observer: null, hintTxid: "", hintVout: "" };

  function curHash() {
    return (location.hash || "").replace(/^#/, "");
  }

  function setHashIfNeeded(route) {
    if (curHash() !== route) location.hash = route;
  }

  function routeAlreadyShowing(route, expectView) {
    return loadedRoute === route && view === expectView && routeLoading !== route;
  }

  function waitLoad(el, msg) {
    if (!el) return;
    if (global.DogeGoWait) global.DogeGoWait.set(el, msg);
    else el.innerHTML = "<p class=\"bs-loading\">" + (msg || "Loading…") + "</p>";
  }
  function esc(s) {
    return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }
  function matIcon(name, extraClass) {
    const cls = "material-icons-round" + (extraClass ? " " + extraClass : "");
    return '<span class="' + cls + '" aria-hidden="true">' + esc(name || "help_outline") + "</span>";
  }
  function availIcon(av, fallback) {
    return (av && (av.icon || av.emoji)) || fallback;
  }
  function flowIcon(row, fallback) {
    return row && (row.icon || row.emoji) ? (row.icon || row.emoji) : fallback;
  }
  function fmtDate(ts) {
    if (!ts) return "...";
    const d = new Date(ts * 1000);
    return d.toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
  }
  function fmtTime(ts) {
    if (!ts) return "";
    return new Date(ts * 1000).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  }
  function fmtDateTime(ts) {
    if (!ts) return "";
    const d = new Date(Number(ts) * 1000);
    if (Number.isNaN(d.getTime())) return "";
    return d.toLocaleString(undefined, {
      year: "numeric",
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
  }
  function shortHash(h) {
    if (!h || h.length < 16) return h || "...";
    return h.slice(0, 8) + "…" + h.slice(-8);
  }
  function shortAddr(a) {
    if (!a || a.length < 12) return a || "...";
    return a.slice(0, 6) + "…" + a.slice(-6);
  }

  function attrEsc(s) {
    return String(s)
      .replace(/&/g, "&amp;")
      .replace(/"/g, "&quot;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;");
  }

  async function copyClipboard(text, hintEl) {
    if (!text) return false;
    try {
      await navigator.clipboard.writeText(String(text).trim());
      if (hintEl) {
        const prevTitle = hintEl.getAttribute("title") || "";
        hintEl.classList.add("copied");
        hintEl.setAttribute("title", "Copied!");
        if (hintEl.querySelector(".bs-copy-label")) {
          const lbl = hintEl.querySelector(".bs-copy-label");
          const prevLbl = lbl.textContent;
          lbl.textContent = "Copied!";
          setTimeout(() => {
            lbl.textContent = prevLbl;
            hintEl.classList.remove("copied");
            hintEl.setAttribute("title", prevTitle);
          }, 1600);
        } else {
          setTimeout(() => {
            hintEl.classList.remove("copied");
            hintEl.setAttribute("title", prevTitle);
          }, 1600);
        }
      }
      return true;
    } catch (_) {
      return false;
    }
  }

  function copyBtnHtml(text, label) {
    if (!text) return "";
    const lbl = label || "Copy";
    return (
      '<button type="button" class="btn btn-ghost btn-sm bs-copy-btn" data-copy="' + attrEsc(text) + '" title="' + esc(lbl) + '" aria-label="' + esc(lbl) + '">' +
      matIcon("content_copy", "bs-copy-icon") +
      '<span class="bs-copy-label">Copy</span></button>'
    );
  }

  function copyRowHtml(text, className, copyLabel) {
    if (!text) return "";
    return (
      '<div class="bs-copy-row bs-copy-row-hero">' +
      '<div class="bs-copy-row-value">' +
      '<span class="' + (className || "bs-mono") + '" title="' + attrEsc(text) + '">' + esc(text) + "</span>" +
      "</div>" +
      copyBtnHtml(text, copyLabel || "Copy") +
      "</div>"
    );
  }

  function decodedStepsHtml(hex) {
    const steps = explainScript(hex);
    if (!steps.length) return "";
    let list = '<ol class="bs-script-steps">';
    steps.forEach((step) => {
      list += "<li><code>" + esc(step.name) + "</code>";
      if (step.data) list += '<pre class="bs-selectable bs-op-pre">' + esc(step.data) + "</pre>";
      list += "<span>" + esc(step.why) + "</span></li>";
    });
    return list + "</ol>";
  }

  function opReturnInlineHtml(out, carrierCount, seq) {
    const kind = out.output_kind || "";
    if (kind !== "op_return" && kind !== "pq_commitment" && kind !== "pq_carrier") return "";
    const hx = out.script_hex || "";
    const payload = out.op_return_payload || "";
    const text = out.op_return_text || "";
    const asm = out.asm || "";
    const encoded = payload || hx || asm;
    if (!encoded && !out.pq_commitment && !text) return "";
    const n = out.index != null ? out.index : seq;
    const decodeId = "bs-op-dec-" + (kind || "out") + "-" + n + "-" + seq;
    const isLock = kind === "pq_carrier";
    const isCommit = kind === "pq_commitment";
    let title = "Data";
    let note = "";
    if (isLock) {
      title = "PQ Send lock";
      const n = carrierCount > 0 ? carrierCount : 1;
      note = "This is the lock, not the commitment. The encoded hex is the same on every locked output because they all use one script: pay to the post-quantum lock. " +
        (n > 1
          ? "This proof is split into " + n + " parts, so PQ Send locks 1 DOGE in each of " + n + " outputs (" + n + " DOGE in total). One output cannot hold the whole proof."
          : "PQ Send locks 1 DOGE in this output so the proof has a standard output to travel in.") +
        " The different proof bytes are not in this script. PQ Reveal pushes each part when it spends that output.";
    } else if (isCommit) {
      title = "PQ commitment";
      note = "This is the short commitment. It is data, and these coins cannot be spent. It is not the same thing as the lock script on the 1 DOGE outputs.";
      if (out.pq_tag) note += " Tag: " + out.pq_tag + ".";
      if (out.pq_scheme) note += " Scheme: " + out.pq_scheme + ".";
      if (out.pq_commitment) note += " Commitment: " + out.pq_commitment + ".";
    } else if (text) {
      note = text;
    }
    const steps = hx ? decodedStepsHtml(hx) : "";
    const canDecode = !!(note || steps);
    let actions = "";
    if (encoded) actions += copyBtnHtml(encoded, "Copy encoded payload");
    if (hx && hx !== encoded) actions += copyBtnHtml(hx, "Copy script");
    if (canDecode) {
      actions +=
        '<button type="button" class="btn btn-ghost btn-sm bs-op-decode-btn" data-decode-target="' + esc(decodeId) + '" title="Show what this script does">' +
        matIcon("code", "bs-op-decode-icon") + '<span class="bs-op-decode-label">Decode</span></button>';
    }
    return (
      '<div class="bs-op-card">' +
      '<div class="bs-op-card-head"><span class="bs-op-card-title">' + matIcon("data_object") + esc(title) + "</span>" +
      '<div class="bs-op-inline-actions">' + actions + "</div></div>" +
      '<p class="bs-op-label">Encoded</p>' +
      '<pre class="bs-selectable bs-op-pre">' + esc(encoded || asm || hx) + "</pre>" +
      (canDecode
        ? '<div class="bs-op-decode-panel" id="' + esc(decodeId) + '" hidden>' +
          (note ? "<p>" + esc(note) + "</p>" : "") +
          (steps ? '<p class="bs-op-label">Each step</p>' + steps : "") +
          "</div>"
        : "") +
      "</div>"
    );
  }

  function pqRoleJump(kind, txid) {
    const attrs = ' data-jump-tx="' + esc(txid) + '"';
    if (window.DogeGoPQRole && window.DogeGoPQRole.badge) {
      return window.DogeGoPQRole.badge(kind, { tag: "button", extraClass: "bs-pq-carrier-jump", attrs: attrs });
    }
    const name = kind === "payment" ? "PQ Send" : "PQ Reveal";
    return '<button type="button" class="pq-role pq-role-' + (kind === "payment" ? "payment" : "reveal") + ' bs-pq-carrier-jump"' + attrs + ">" + esc(name) + "</button>";
  }

  function pqCarrierLinksHtml(carrier) {
    if (!carrier) return "";
    let links = "";
    if (carrier.txc_txid) links += pqRoleJump("payment", carrier.txc_txid);
    if (carrier.txr_txid) links += pqRoleJump("reveal", carrier.txr_txid);
    return links;
  }

  function bindOpReturnDecodeButtons(root) {
    if (!root) return;
    root.querySelectorAll(".bs-op-decode-btn").forEach((btn) => {
      if (btn.dataset.decodeBound === "1") return;
      btn.dataset.decodeBound = "1";
      btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const card = btn.closest(".bs-op-card");
        const id = btn.getAttribute("data-decode-target");
        const panel = (card && card.querySelector(".bs-op-decode-panel")) || (id ? document.getElementById(id) : null);
        if (!panel) return;
        const open = panel.hidden;
        panel.hidden = !open;
        btn.classList.toggle("is-open", open);
        const label = btn.querySelector(".bs-op-decode-label");
        if (label) label.textContent = open ? "Hide decoded" : "Decode";
      });
    });
  }

  const PQ_LOCK_HASH = "9b402803555511d15d81207d3e2cb3e6bc365e0e";
  const PQ_REDEEM = "757575757551";

  function scriptBytes(hex) {
    const clean = String(hex || "").replace(/[^0-9a-fA-F]/g, "");
    if (!clean || clean.length % 2) return null;
    const out = [];
    for (let i = 0; i < clean.length; i += 2) out.push(parseInt(clean.slice(i, i + 2), 16));
    return out;
  }

  function bytesToHex(bytes) {
    return bytes.map((b) => b.toString(16).padStart(2, "0")).join("");
  }

  function asciiPreview(bytes) {
    let s = "";
    for (let i = 0; i < bytes.length; i++) {
      const c = bytes[i];
      if (c < 32 || c > 126) return "";
      s += String.fromCharCode(c);
    }
    return s;
  }

  function opcodeInfo(op) {
    if (op >= 0x51 && op <= 0x60) {
      const n = op - 0x50;
      return ["OP_" + n, n === 1
        ? "Push the number 1. When this is the last step, the script succeeds."
        : "Push the number " + n + "."];
    }
    const known = {
      0x00: ["OP_0", "Push an empty value."],
      0x6a: ["OP_RETURN", "Mark this output as data. The coins cannot be spent. A short post-quantum commitment can sit here."],
      0x75: ["OP_DROP", "Throw away the top value. The post-quantum lock drops each proof piece, then succeeds."],
      0x76: ["OP_DUP", "Copy the top value. A normal address keeps the public key so it can be hashed and also checked against the signature."],
      0x87: ["OP_EQUAL", "The two values must match. A script-hash output uses this to check the redeem script."],
      0x88: ["OP_EQUALVERIFY", "The hash must match the address. If it does not, the spend fails."],
      0xa9: ["OP_HASH160", "Hash the value with SHA-256, then RIPEMD-160. That 20-byte hash is what a Dogecoin address stands for."],
      0xac: ["OP_CHECKSIG", "Check the signature against the public key. This is the step that proves the spender has the key."],
      0xae: ["OP_CHECKMULTISIG", "Check several signatures. A multisig address needs enough of the listed keys."],
      0xb1: ["OP_CHECKLOCKTIMEVERIFY", "The coins cannot move until the lock time in this script has passed."],
      0xb2: ["OP_CHECKSEQUENCEVERIFY", "The coins cannot move until they have aged for the time written in this script."]
    };
    return known[op] || ["OP_" + op.toString(16), "This step is part of the script."];
  }

  function explainPush(data) {
    const hx = bytesToHex(data);
    const text = asciiPreview(data);
    if (hx === PQ_LOCK_HASH) {
      return "This is the post-quantum lock. The coins are not in a normal private address. They are locked to a script whose hash is this value. That script is five OP_DROP steps and then OP_TRUE. PQ Reveal spends it by supplying the proof and that script.";
    }
    if (hx === PQ_REDEEM) {
      return "This is the redeem script for the post-quantum lock: drop five proof pieces, then succeed. Supplying this script is what unlocks the coins PQ Send set aside.";
    }
    if (text && (text.indexOf("FLC1") === 0 || text.indexOf("DIL2") === 0 || text.indexOf("RCG4") === 0)) {
      return "Proof tag " + text + ". It tells the node which post-quantum scheme these pieces belong to.";
    }
    if (data.length === 20) return "A 20-byte hash. A normal address is the hash of a public key. A script address is the hash of a redeem script.";
    if (data.length === 32) return "32 bytes of data. A post-quantum commitment is a short fingerprint stored this way.";
    if (data.length === 33 || data.length === 65) return "A public key. The signature check uses it to prove who can spend the coins.";
    if (text) return "Data that reads as " + text + ".";
    return "Data pushed onto the script stack (" + data.length + " bytes).";
  }

  function scriptSummary(hex, kind) {
    const h = String(hex || "").toLowerCase();
    if (kind === "pq_carrier" || h.indexOf("a914" + PQ_LOCK_HASH + "87") >= 0) {
      return "PQ Send lock. These coins sit in a script, not in a normal address. The script hash is the known post-quantum lock: five OP_DROP steps, then success. PQ Reveal spends them. Anyone who can build that same script can spend these coins, so they carry the proof until the reveal. They are not a private vault.";
    }
    if (kind === "reveal" || h.indexOf(PQ_REDEEM) >= 0) {
      return "PQ Reveal. This input pushes the proof pieces and the redeem script. The lock checks the script hash, drops the proof pieces, and then succeeds, which returns the locked coins minus the reveal fee.";
    }
    if (kind === "pq_commitment" || h.indexOf("6a") === 0) {
      return "Data output. OP_RETURN cannot be spent. A post-quantum send uses it to publish a short commitment next to the payment.";
    }
    if (/^76a914[0-9a-f]{40}88ac$/.test(h)) {
      return "Standard Dogecoin address. The coins belong to one public key. Spending them requires that key's signature.";
    }
    if (/^a914[0-9a-f]{40}87$/.test(h)) {
      return "Script address. The coins are locked to a script. The spender must provide the script that hashes to this value, then satisfy that script. This is how Dogecoin native scripts, including the post-quantum lock, hold coins.";
    }
    return "This is the script for this part of the transaction. Dogecoin runs it as a stack of steps. The spend succeeds only when the script finishes with a true result.";
  }

  function explainScript(hex) {
    const bytes = scriptBytes(hex);
    if (!bytes) return [];
    const steps = [];
    let i = 0;
    while (i < bytes.length && steps.length < 40) {
      const op = bytes[i];
      if (op > 0 && op <= 75) {
        const data = bytes.slice(i + 1, i + 1 + op);
        if (data.length < op) {
          steps.push({ name: "Incomplete push", why: "The script ended before this data was finished." });
          break;
        }
        steps.push({ name: "Push " + op + " bytes", data: bytesToHex(data), why: explainPush(data) });
        i += 1 + op;
        continue;
      }
      if (op === 0x4c || op === 0x4d || op === 0x4e) {
        let len = 0;
        let size = 1;
        if (op === 0x4c) { len = bytes[i + 1] || 0; size = 2; }
        if (op === 0x4d) { len = (bytes[i + 1] || 0) + ((bytes[i + 2] || 0) << 8); size = 3; }
        if (op === 0x4e) { len = (bytes[i + 1] || 0) + ((bytes[i + 2] || 0) << 8) + ((bytes[i + 3] || 0) << 16) + ((bytes[i + 4] || 0) << 24); size = 5; }
        const data = bytes.slice(i + size, i + size + len);
        steps.push({ name: "Push " + data.length + " bytes", data: bytesToHex(data), why: explainPush(data) });
        i += size + len;
        continue;
      }
      const info = opcodeInfo(op);
      steps.push({ name: info[0], why: info[1] });
      i += 1;
    }
    return steps;
  }

  function scriptContractHtml(data) {
    const parts = [];
    (data.inputs || []).forEach((inp, i) => {
      const hx = inp.script_sig_hex || "";
      if (!hx && inp.type === "coinbase") {
        parts.push({ title: "Input " + i + " · Coinbase", hex: "", kind: "coinbase", note: "New coins from mining. There is no script to unlock a previous output." });
        return;
      }
      if (!hx) return;
      const title = inp.pq_carrier_reveal ? "Input " + i + " · PQ Reveal" : "Input " + i;
      parts.push({ title: title, hex: hx, kind: inp.pq_carrier_reveal ? "reveal" : "input" });
    });
    (data.outputs || []).forEach((out) => {
      const hx = out.script_hex || "";
      if (!hx) return;
      const n = out.index != null ? out.index : 0;
      let title = "Output " + n;
      if (out.output_kind === "pq_carrier") title += " · PQ Send lock";
      else if (out.output_kind === "pq_commitment") title += " · PQ commitment";
      else if (out.output_kind === "op_return") title += " · Data";
      parts.push({ title: title, hex: hx, kind: out.output_kind || "output" });
    });
    if (!parts.length) return "";
    const id = "bs-script-all";
    let body = "";
    parts.forEach((part) => {
      const steps = part.hex ? explainScript(part.hex) : [];
      let list = "";
      steps.forEach((step) => {
        list += "<li><code>" + esc(step.name) + "</code>";
        if (step.data) list += '<pre class="bs-selectable bs-op-pre">' + esc(step.data) + "</pre>";
        list += "<span>" + esc(step.why) + "</span></li>";
      });
      body +=
        '<section class="bs-script-part"><h4>' + esc(part.title) + "</h4>" +
        "<p>" + esc(part.note || scriptSummary(part.hex, part.kind)) + "</p>" +
        (part.hex ? '<p class="bs-op-label">Encoded</p><pre class="bs-selectable bs-op-pre">' + esc(part.hex) + "</pre>" : "") +
        (list ? '<p class="bs-op-label">Each step</p><ol class="bs-script-steps">' + list + "</ol>" : "") +
        "</section>";
    });
    return (
      '<div class="bs-op-card bs-script-card">' +
      '<div class="bs-op-card-head"><span class="bs-op-card-title">' + matIcon("data_object") + "Smart Contract Script</span>" +
      '<button type="button" class="btn btn-ghost btn-sm bs-op-decode-btn" data-decode-target="' + id + '" title="Show what this script does">' +
      matIcon("code", "bs-op-decode-icon") + '<span class="bs-op-decode-label">Decode</span></button></div>' +
      '<p class="bs-script-intro">Encoded. This is Dogecoin\'s native smart contract for the transaction. Decode to see each step. A post-quantum lock holds coins in a script until PQ Reveal spends them.</p>' +
      '<div class="bs-op-decode-panel" id="' + id + '" hidden>' + body + "</div></div>"
    );
  }

  function txWhenHtml(data) {
    const t = Number(data && data.block_time);
    if (t > 0) {
      const h = data.block_height;
      let line = '<p class="bs-when-line"><strong>Block time:</strong> ' + esc(fmtDateTime(t));
      if (h !== undefined && h !== null && h !== "") {
        line += ' · <button type="button" class="btn btn-ghost btn-sm" data-jump-block="' + esc(h) + '">Block #' + esc(h) + "</button>";
      }
      line += "</p>";
      return line;
    }
    if (data && (data.source === "mempool" || data.source === "orphan")) {
      return '<p class="bs-when-line"><strong>Block time:</strong> Not in a block yet. The time is set when a miner includes this transaction.</p>';
    }
    return "";
  }

  function pqCarrierBannerHtml(carrier) {
    if (!carrier || !carrier.role) return "";
    const role = String(carrier.role);
    const links = pqCarrierLinksHtml(carrier);
    const isReveal = role === "tx_r" || role === "txr";
    let status = "PQ Reveal is still waiting. The coins are still locked in the script.";
    let revealId = "";
    if (isReveal) {
      status = "This transaction is PQ Reveal. It spends the coins PQ Send locked in a script.";
    } else if (carrier.reveal_status === "confirmed") {
      status = "PQ Reveal spent the locked coins.";
      if (carrier.txr_txid) {
        revealId = '<p class="bs-when-line"><strong>PQ Reveal:</strong> <span class="bs-mono">' + esc(carrier.txr_txid) + "</span></p>";
      }
    }
    const name = isReveal ? "PQ Reveal" : "PQ Send";
    return (
      '<div class="bs-pq-banner-wrap">' +
      '<p class="bs-pq-banner bs-pq-carrier-banner">' +
      matIcon(isReveal ? "key" : "lock", "bs-pq-banner-icon") +
      "<span><strong>" + esc(name) + "</strong>" +
      (carrier.pq_tag ? " · " + esc(carrier.pq_tag) : "") +
      " - " + esc(status) + "</span></p>" +
      (links ? '<div class="pq-role-row bs-pq-carrier-links">' + links + "</div>" : "") +
      revealId +
      "</div>"
    );
  }

  function bindCopyButtons(root) {
    if (!root) return;
    root.querySelectorAll(".bs-copy-btn").forEach((btn) => {
      if (btn.dataset.copyBound === "1") return;
      btn.dataset.copyBound = "1";
      btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const t = btn.getAttribute("data-copy");
        if (t) copyClipboard(t, btn);
      });
    });
  }

  async function api(path) {
    const r = await fetch(API + path, { cache: "no-store", credentials: "same-origin" });
    const data = await r.json();
    if (!r.ok && data.error) throw new Error(data.error);
    return data;
  }

  function setView(v) {
    view = v;
    ["timeline", "block", "tx", "address"].forEach((name) => {
      const el = $("bs-view-" + name);
      if (el) el.hidden = name !== v;
    });
    const back = $("bs-back-btn");
    if (back) back.hidden = historyStack.length === 0;
  }

  function pushHistory(state) {
    historyStack.push(state);
  }

  function navSnapshot() {
    const st = { view: view, height: currentHeight, time: currentTime };
    const parts = curHash().split("/");
    if (parts[0] !== "blockstep") return st;
    if (view === "tx" && parts[1] === "tx" && parts[2]) st.txid = decodeURIComponent(parts[2]);
    else if (view === "address" && parts[1] === "address" && parts[2]) st.address = decodeURIComponent(parts[2]);
    return st;
  }

  function popHistory() {
    if (!historyStack.length) return;
    const prev = historyStack.pop();
    restoreState(prev);
  }

  function restoreState(st) {
    if (!st) return;
    if (st.view === "timeline") {
      currentHeight = st.height || currentHeight;
      currentTime = st.time || currentTime;
      setView("timeline");
      renderTimeline();
      return;
    }
    if (st.view === "block") return openBlock(st.height, false);
    if (st.view === "tx") return openTx(st.txid, false);
    if (st.view === "address") return openAddress(st.address, false);
  }

  function notIndexedCard(icon, title, msg, tip) {
    return (
      '<div class="bs-missing-card">' +
      '<span class="bs-missing-icon">' + matIcon(icon || "info") + "</span>" +
      "<h3>" + esc(title) + "</h3>" +
      "<p>" + esc(msg) + "</p>" +
      (tip ? '<p class="bs-missing-tip">' + esc(tip) + "</p>" : "") +
      "</div>"
    );
  }

  function navigableHeight() {
    if (!meta) return 0;
    if (meta.navigable_height != null) return meta.navigable_height;
    if (meta.contiguous_bodies != null && meta.contiguous_bodies >= 0) return meta.contiguous_bodies;
    return meta.header_tip_height || 0;
  }

  function navigableTime() {
    if (!meta) return GENESIS_TS;
    if (meta.navigable_time) return meta.navigable_time;
    if (meta.header_tip_time) return meta.header_tip_time;
    return meta.timeline_end || Math.floor(Date.now() / 1000);
  }

  function timelineStart() {
    return (meta && meta.timeline_start) || GENESIS_TS;
  }

  function timelineEnd() {
    if (!meta) return Math.floor(Date.now() / 1000);
    const navT = navigableTime();
    if (navT > 0) return navT;
    return meta.timeline_end || Math.floor(Date.now() / 1000);
  }

  function yearLabel(ts) {
    return new Date(ts * 1000).getFullYear().toString();
  }

  function yearMarkers(from, to, maxLabels) {
    if (!isFinite(from) || !isFinite(to) || to <= from) {
      return [{ label: yearLabel(from), pct: 50 }];
    }
    const y0 = new Date(from * 1000).getFullYear();
    const y1 = new Date(to * 1000).getFullYear();
    if (y0 === y1) return [{ label: String(y0), pct: 0 }, { label: String(y0), pct: 100 }];
    const span = to - from;
    const out = [];
    const step = Math.max(1, Math.ceil((y1 - y0 + 1) / (maxLabels || 5)));
    for (let y = y0; y <= y1; y += step) {
      const ts = Math.floor(new Date(y, 0, 1).getTime() / 1000);
      const clamped = Math.max(from, Math.min(to, ts));
      const pct = ((clamped - from) / span) * 100;
      out.push({ label: String(y), pct });
    }
    const endPct = 100;
    if (!out.length || out[out.length - 1].pct < endPct - 2) {
      out.push({ label: String(y1), pct: endPct });
    }
    return out;
  }

  function fmtRange(from, to) {
    return fmtDate(from) + " → " + fmtDate(to);
  }

  function updateIndexNote() {
    const note = $("bs-index-note");
    if (!note) return;
    if (!meta) {
      if (note && global.DogeGoWait) global.DogeGoWait.set(note, "Checking what your node has locally…", { inline: true });
      else if (note) note.textContent = "Checking what your node has locally…";
      return;
    }
    const tip = meta.header_tip_height ?? 0;
    const nav = navigableHeight();
    const parts = [];
    if (tip > nav) {
      parts.push(
        "Explore blocks through #" + Number(nav).toLocaleString() +
        " (" + Number(tip).toLocaleString() + " headers on disk). Sync continues in the background."
      );
    }
    if (meta.indexing_note) parts.push(meta.indexing_note);
    note.textContent = parts.join(" ") || "Slide through time or open a block to explore.";
  }

  function applyMeta(m) {
    meta = m;
    const navH = navigableHeight();
    const navT = navigableTime();
    if (currentHeight == null || currentHeight === undefined || currentHeight > navH) currentHeight = navH;
    if (!currentTime || currentTime > navT) currentTime = navT;
    if (currentTime < timelineStart()) currentTime = timelineStart();
    updateIndexNote();
  }

  function bootstrapFallbackMeta() {
    if (meta) return;
    const now = Math.floor(Date.now() / 1000);
    meta = {
      timeline_start: GENESIS_TS,
      timeline_end: now,
      navigable_height: 0,
      navigable_time: GENESIS_TS,
      header_tip_height: 0,
    };
    currentHeight = 0;
    currentTime = GENESIS_TS;
    updateIndexNote();
  }

  async function loadMeta() {
    const data = await api("/meta");
    applyMeta(data);
    return data;
  }

  function ensureMeta(done) {
    if (meta) {
      done();
      return;
    }
    if (metaWaiters) {
      metaWaiters.push(done);
      return;
    }
    metaWaiters = [done];
    updateIndexNote();
    loadMeta()
      .then(() => {
        const waiters = metaWaiters || [];
        metaWaiters = null;
        waiters.forEach((fn) => fn());
      })
      .catch((e) => {
        bootstrapFallbackMeta();
        const note = $("bs-index-note");
        if (note) note.textContent += " Status unavailable: " + e.message;
        const waiters = metaWaiters || [];
        metaWaiters = null;
        waiters.forEach((fn) => fn());
      });
  }

  function renderTimeline() {
    const from = timelineStart();
    const to = timelineEnd();
    const slider = $("bs-time-slider");
    if (slider) {
      slider.min = String(from);
      slider.max = String(to);
      const val = currentTime || to;
      slider.value = String(Math.max(from, Math.min(to, val)));
      currentTime = parseInt(slider.value, 10);
    }
    $("bs-time-label") && ($("bs-time-label").textContent = fmtDate(currentTime) + " · " + fmtTime(currentTime));
    $("bs-height-label") && ($("bs-height-label").textContent = "Block #" + Number(currentHeight).toLocaleString());
    const rangeEl = $("bs-range-label");
    if (rangeEl) {
      const tip = meta && meta.header_tip_height != null ? Number(meta.header_tip_height) : null;
      let hint = "Synced range · " + fmtRange(from, to);
      if (tip != null && navigableHeight() < tip) {
        hint += " (headers at #" + tip.toLocaleString() + ")";
      }
      rangeEl.textContent = hint;
    }
    void loadTimelineSamples(from, to);
    drawTimelineTrack(from, to);
  }

  async function loadTimelineSamples(from, to) {
    const gen = ++timelineLoadGen;
    try {
      const data = await api("/timeline?from=" + from + "&to=" + to + "&points=16");
      if (gen !== timelineLoadGen) return;
      timelineSamples = Array.isArray(data.points) ? data.points : [];
      drawTimelineTrack(from, to);
    } catch (_) {
      if (gen === timelineLoadGen) timelineSamples = [];
    }
  }

  function drawTimelineTrack(from, to) {
    const track = $("bs-timeline-track");
    if (!track) return;
    const span = to - from;
    const pct = span > 0 ? ((currentTime - from) / span) * 100 : 100;
    const markers = yearMarkers(from, to, 5);
    let dots = "";
    timelineSamples.forEach((pt) => {
      const t = Number(pt.time);
      if (!isFinite(t) || t < from || t > to) return;
      const dp = span > 0 ? ((t - from) / span) * 100 : 0;
      const cls = pt.has_raw_body ? "bs-tl-dot has-body" : "bs-tl-dot header-only";
      dots += '<button type="button" class="' + cls + '" style="left:' + dp.toFixed(2) + '%" data-ts="' + t + '" title="Block #' + Number(pt.height).toLocaleString() + '"></button>';
    });
    let years = "";
    markers.forEach((m) => {
      years += '<span class="bs-tl-year" style="left:' + m.pct.toFixed(1) + '%">' + esc(m.label) + "</span>";
    });
    track.innerHTML =
      '<div class="bs-timeline-modern">' +
      '<div class="bs-tl-rail">' +
      '<div class="bs-tl-synced" style="width:' + Math.max(0, Math.min(100, pct)) + '%"></div>' +
      dots +
      '<button type="button" class="bs-tl-thumb" style="left:' + Math.max(0, Math.min(100, pct)) + '%" aria-label="Current position"></button>' +
      "</div>" +
      '<div class="bs-tl-years">' + years + "</div>" +
      "</div>";
    track.querySelectorAll(".bs-tl-dot").forEach((btn) => {
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        const ts = parseInt(btn.getAttribute("data-ts"), 10);
        if (isFinite(ts)) {
          pushHistory({ view, height: currentHeight, time: currentTime });
          syncHeightFromTime(ts).catch(() => {});
        }
      });
    });
  }

  async function syncHeightFromTime(ts) {
    const data = await api("/at-time?ts=" + encodeURIComponent(ts));
    currentTime = data.time || ts;
    let h = data.height;
    const maxH = meta ? navigableHeight() : h;
    if (h > maxH) {
      h = maxH;
      if (meta && h >= 0) {
        const hdr = await api("/at-time?ts=" + encodeURIComponent(navigableTime()));
        currentTime = hdr.time || navigableTime();
      }
    }
    currentHeight = h;
    renderTimeline();
  }

  function renderBlockTxCard(tx) {
    const typeHtml = tx.is_coinbase
      ? matIcon("generating_tokens", "bs-tx-type-icon") + " Coinbase"
      : "Transaction";
    const idxBadge = tx.indexed === false ? '<span class="bs-badge-warn">not indexed</span>' : "";
    return (
      '<div class="bs-tx-card-wrap">' +
      '<button type="button" class="bs-tx-card" data-txid="' + esc(tx.txid) + '">' +
      '<span class="bs-tx-type">' + typeHtml + "</span>" +
      "<strong>" + esc(shortHash(tx.txid)) + "</strong>" +
      "<span>" + (tx.total_doge != null ? tx.total_doge.toFixed(4) + " DOGE" : "") + "</span>" +
      idxBadge +
      "</button>" +
      copyBtnHtml(tx.txid, "Copy transaction id") +
      "</div>"
    );
  }

  function bindBlockTxCards(root) {
    if (!root) return;
    root.querySelectorAll(".bs-tx-card[data-txid]").forEach((btn) => {
      if (btn.dataset.bound) return;
      btn.dataset.bound = "1";
      btn.addEventListener("click", () => openTx(btn.getAttribute("data-txid"), true));
    });
    bindCopyButtons(root);
  }

  function teardownBlockTxScroll() {
    if (blockTxScroll.observer) {
      blockTxScroll.observer.disconnect();
      blockTxScroll.observer = null;
    }
    blockTxScroll = { height: -1, offset: 0, total: 0, loading: false, observer: null };
  }

  function setupBlockTxScroll(body, height, route) {
    if (blockTxScroll.observer) blockTxScroll.observer.disconnect();
    const sentinel = body.querySelector("#bs-block-tx-sentinel");
    if (!sentinel || blockTxScroll.offset >= blockTxScroll.total) return;
    const scrollRoot = body;
    const hasMore = () => blockTxScroll.offset < blockTxScroll.total;
    blockTxScroll.observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) void loadMoreBlockTx(body, height, route);
      },
      { root: scrollRoot, rootMargin: "120px", threshold: 0.01 }
    );
    blockTxScroll.observer.observe(sentinel);
    if (!body.dataset.blockScrollBound) {
      body.dataset.blockScrollBound = "1";
      body.addEventListener(
        "scroll",
        () => {
          if (!blockTxScroll.loading && hasMore()) {
            const rect = sentinel.getBoundingClientRect();
            const rootRect = scrollRoot.getBoundingClientRect();
            if (rect.top < rootRect.bottom + 160) void loadMoreBlockTx(body, height, route);
          }
        },
        { passive: true }
      );
    }
  }

  async function loadMoreBlockTx(body, height, route) {
    if (blockTxScroll.loading || blockTxScroll.offset >= blockTxScroll.total) return;
    blockTxScroll.loading = true;
    const sentinel = body.querySelector("#bs-block-tx-sentinel");
    if (sentinel) sentinel.classList.add("is-loading");
    try {
      const data = await api("/block?height=" + encodeURIComponent(height) + "&tx_offset=" + blockTxScroll.offset + "&tx_limit=" + BS_TX_PAGE);
      if (routeLoading !== route) return;
      const grid = body.querySelector("#bs-block-tx-grid");
      const txs = data.transactions || [];
      if (grid && txs.length) {
        grid.insertAdjacentHTML("beforeend", txs.map(renderBlockTxCard).join(""));
        bindBlockTxCards(grid);
      }
      if (data.transaction_count != null) blockTxScroll.total = Number(data.transaction_count);
      if (txs.length > 0) {
        blockTxScroll.offset += txs.length;
      } else if (blockTxScroll.offset < blockTxScroll.total) {
        blockTxScroll.total = blockTxScroll.offset;
      }
      if (sentinel) {
        sentinel.classList.remove("is-loading");
        if (blockTxScroll.offset >= blockTxScroll.total) {
          sentinel.remove();
          if (blockTxScroll.observer) blockTxScroll.observer.disconnect();
        }
      }
    } catch (_) {
      if (sentinel) {
        sentinel.classList.remove("is-loading");
        sentinel.textContent = "Could not load more";
      }
    } finally {
      blockTxScroll.loading = false;
    }
  }

  // minedByHtml renders the pool attribution read from the block's coinbase
  // (and AuxPoW parent coinbase). Unknown pools show the payout address.
  function minedByHtml(b) {
    const m = b && b.mined_by;
    if (!m) return "";
    const label = m.identified ? m.label : "Unidentified";
    let title = "";
    if (m.method === "address") title = "Known payout address " + (m.address || "");
    else if (m.method === "tag") title = "Coinbase tag " + (m.tag || "");
    else if (m.coinbase_text || m.parent_coinbase_text) title = "Coinbase: " + (m.parent_coinbase_text || m.coinbase_text);
    let html = '<p class="bs-mined-by"><span class="material-icons-round" aria-hidden="true">construction</span> Mined by ';
    html += '<strong class="bs-pool' + (m.identified ? " bs-pool-known" : "") + '" title="' + esc(title) + '">' + esc(label) + "</strong>";
    if (m.address) {
      html +=
        ' <a class="bs-pool-addr bs-mono" href="#blockstep/address/' + encodeURIComponent(m.address) + '" title="Coinbase payout address">' +
        esc(shortHash(m.address)) +
        "</a>";
    }
    if (m.auxpow) html += ' <span class="bs-pool-aux" title="Merge-mined with Litecoin (AuxPoW)">AuxPoW</span>';
    html += "</p>";
    return html;
  }

  async function openBlock(height, push) {
    const route = "blockstep/block/" + height;
    if (routeLoading === route) return;
    if (!push && routeAlreadyShowing(route, "block") && currentHeight === height) return;
    if (push) pushHistory(navSnapshot());
    routeLoading = route;
    teardownBlockTxScroll();
    currentHeight = height;
    setView("block");
    const body = $("bs-block-body");
    if (body) waitLoad(body, "Loading block…");
    try {
      const data = await api("/block?height=" + encodeURIComponent(height) + "&tx_offset=0&tx_limit=" + BS_TX_PAGE);
      if (routeLoading !== route) return;
      const b = data.block || {};
      const av = data.availability || {};
      let html =
        '<div class="bs-hero-card">' +
        '<span class="bs-hero-icon">' + matIcon(availIcon(av, "view_module")) + "</span>" +
        "<h2>Block #" + esc(b.height) + "</h2>" +
        "<p>" + esc(fmtDate(b.time)) + " · " + esc(shortHash(b.hash)) + "</p>" +
        minedByHtml(b) +
        '<p class="bs-status-pill bs-status-' + esc(av.status || "partial") + '">' + esc(av.status || "") + "</p>" +
        "</div>";
      if (!b.has_raw_block) {
        html += notIndexedCard(
          "cloud_download",
          "Block still syncing",
          data.dogego_blockstep_note || "This block header exists but the body is not on disk yet.",
          "Slide forward in time or wait for sync ... then tap again!"
        );
      } else {
        const txs = data.transactions || [];
        const txTotal = Number(data.transaction_count) || txs.length;
        blockTxScroll.height = height;
        blockTxScroll.offset = txs.length;
        blockTxScroll.total = txTotal;
        html += '<div class="bs-tx-grid" id="bs-block-tx-grid">';
        if (!txs.length) {
          html += notIndexedCard("inbox", "Empty or parsing", "No transactions decoded for this block.", "");
        } else {
          html += txs.map(renderBlockTxCard).join("");
        }
        html += "</div>";
        if (txs.length && txTotal > txs.length) {
          html += '<div class="bs-scroll-sentinel" id="bs-block-tx-sentinel" aria-hidden="true"><span class="bs-scroll-spinner"></span></div>';
        }
      }
      if (body) body.innerHTML = html;
      bindBlockTxCards(body);
      setupBlockTxScroll(body, height, route);
      loadedRoute = route;
      setHashIfNeeded(route);
    } catch (e) {
      if (routeLoading === route && body) body.innerHTML = notIndexedCard("error_outline", "Oops", String(e.message), "");
    } finally {
      if (routeLoading === route) routeLoading = "";
    }
  }

  async function openTx(txid, push, force) {
    const route = "blockstep/tx/" + encodeURIComponent(txid);
    if (routeLoading === route) return;
    if (!push && !force && routeAlreadyShowing(route, "tx")) return;
    if (push) pushHistory(navSnapshot());
    routeLoading = route;
    setView("tx");
    const body = $("bs-tx-body");
    if (body) waitLoad(body, "Loading transaction…");
    try {
      const data = await api("/tx?txid=" + encodeURIComponent(txid));
      if (routeLoading !== route) return;
      if (!data.found) {
        body.innerHTML = notIndexedCard(
          availIcon(data.availability, "search_off"),
          "Not found locally",
          data.availability?.message || "Transaction not on this node.",
          data.dogego_tip
        );
        loadedRoute = route;
        return;
      }
      const av = data.availability || {};
      const pq = data.pq_commitment || null;
      let badgeHtml = "";
      if (data.source === "mempool" || av.status === "mempool") {
        badgeHtml = '<div class="bs-tx-status-badge bs-tx-status-mempool">' + matIcon("pending_actions") + '<span>Mempool · Unconfirmed</span></div>';
      } else if (data.source === "orphan" || av.status === "orphan") {
        badgeHtml = '<div class="bs-tx-status-badge bs-tx-status-orphan">' + matIcon("hourglass_empty") + '<span>Orphan · Waiting for parent transaction</span></div>';
      } else if (data.source === "chain" || av.status === "ready") {
        badgeHtml = '<div class="bs-tx-status-badge bs-tx-status-confirmed">' + matIcon("check_circle") + '<span>Confirmed on-chain</span></div>';
      }
      let html =
        '<div class="bs-hero-card">' +
        '<span class="bs-hero-icon">' + matIcon(availIcon(av, "receipt_long")) + "</span>" +
        "<h2>Transaction</h2>" +
        copyRowHtml(txid, "bs-mono bs-txid-full", "Copy transaction id") +
        badgeHtml +
        txWhenHtml(data) +
        "<p>" + esc(av.message || "") + "</p>";
      const carrierBanner = pqCarrierBannerHtml(data.pq_carrier || null);
      html += carrierBanner;
      if (!carrierBanner && pq && pq.tag) {
        html +=
          '<p class="bs-pq-banner">' +
          matIcon("lock", "bs-pq-banner-icon") +
          "<span><strong>PQ commitment</strong> · " + esc(pq.tag) +
          (pq.scheme ? " · " + esc(pq.scheme) : "") +
          "</span></p>";
      }
      if (data.fee_doge != null && isFinite(Number(data.fee_doge))) {
        html += '<p class="bs-fee-line"><strong>Fee:</strong> ' + Number(data.fee_doge).toFixed(8) + " DOGE</p>";
      }
      html += "</div>";
      html += scriptContractHtml(data);
      html += '<div class="bs-flow"><h3>Inputs</h3><div class="bs-flow-list">';
      (data.inputs || []).forEach((inp) => {
        if (inp.type === "coinbase") {
          html += '<div class="bs-flow-item bs-flow-coinbase">' + matIcon(flowIcon(inp, "generating_tokens"), "bs-flow-icon") + "<span>" + esc(inp.label) + "</span></div>";
          return;
        }
        const jump = inp.can_jump ? ' data-jump-tx="' + esc(inp.prev_txid) + '"' : "";
        const amt = inp.doge != null ? '<strong class="bs-flow-amt">' + Number(inp.doge).toFixed(8) + " DOGE</strong>" : "";
        const copyTx = inp.prev_txid ? '<div class="bs-flow-copy-slot">' + copyBtnHtml(inp.prev_txid, "Copy transaction id") + "</div>" : "";
        const openIn = inp.can_jump
          ? '<button type="button" class="btn btn-ghost btn-sm bs-jump-btn"' + jump + ' title="Open previous transaction">' + matIcon("open_in_new") + "</button>"
          : "";
        html +=
          '<div class="bs-flow-item-row">' +
          '<div class="bs-flow-item' + (inp.can_jump ? " bs-jump" : " bs-dim") + '">' +
          matIcon(flowIcon(inp, inp.can_jump ? "arrow_back" : "help_outline"), "bs-flow-icon") +
          '<div class="bs-flow-main bs-selectable">' + amt +
          '<span class="bs-mono">' + esc(inp.prev_txid || "") + " · vout " + inp.prev_vout + "</span>" +
          "<small>" + esc(inp.hint || "") + "</small></div>" +
          openIn +
          "</div>" +
          copyTx +
          "</div>";
      });
      html += '</div><h3>Outputs</h3><div class="bs-flow-list">';
      const carrierCount = (data.outputs || []).filter((out) => out.output_kind === "pq_carrier").length;
      (data.outputs || []).forEach((out, seq) => {
        const voutN = out.index != null ? out.index : seq;
        const spendTx = out.spend_txid || "";
        const jumpTx = spendTx ? ' data-jump-tx="' + esc(spendTx) + '"' : "";
        const jumpAddr = !spendTx && out.can_jump
          ? ' data-jump-addr="' + esc(out.address) + '" data-hint-txid="' + esc(txid) + '" data-hint-vout="' + voutN + '"'
          : "";
        const jump = jumpTx || jumpAddr;
        const amt = out.doge != null ? '<strong class="bs-flow-amt">' + Number(out.doge).toFixed(8) + " DOGE</strong>" : "";
        const addr = out.address
          ? '<span class="bs-mono bs-flow-addr" title="' + attrEsc(out.address) + '">' + esc(out.address) + "</span>"
          : (out.asm ? '<span class="bs-mono">' + esc(out.asm) + "</span>" : "");
        const canJump = spendTx || out.can_jump;
        const copyAddr = out.address ? '<div class="bs-flow-copy-slot">' + copyBtnHtml(out.address, "Copy address") + "</div>" : "";
        const opInline = opReturnInlineHtml(out, carrierCount, seq);
        const openOut = canJump
          ? '<button type="button" class="btn btn-ghost btn-sm bs-jump-btn"' + jump + ' title="Open">' + matIcon("open_in_new") + "</button>"
          : "";
        html +=
          '<div class="bs-flow-item-row bs-flow-out-row">' +
          '<div class="bs-flow-item' + (canJump ? " bs-jump" : " bs-dim") + '">' +
          matIcon(flowIcon(out, spendTx ? "link" : out.can_jump ? "account_balance_wallet" : "call_made"), "bs-flow-icon") +
          '<div class="bs-flow-main bs-selectable">' + amt + addr +
          "<small>" + esc(out.hint || "") + "</small></div>" +
          openOut +
          "</div>" +
          copyAddr +
          (opInline ? '<div class="bs-flow-op-slot">' + opInline + "</div>" : "") +
          "</div>";
      });
      html += "</div></div>";
      if (body) body.innerHTML = html;
      body.querySelectorAll("[data-jump-tx]").forEach((el) => {
        el.addEventListener("click", () => openTx(el.getAttribute("data-jump-tx"), true));
      });
      body.querySelectorAll("[data-jump-block]").forEach((el) => {
        el.addEventListener("click", () => openBlock(Number(el.getAttribute("data-jump-block")), true));
      });
      body.querySelectorAll("[data-jump-addr]").forEach((el) => {
        el.addEventListener("click", () =>
          openAddress(
            el.getAttribute("data-jump-addr"),
            true,
            el.getAttribute("data-hint-txid") || "",
            el.getAttribute("data-hint-vout")
          )
        );
      });
      bindCopyButtons(body);
      bindOpReturnDecodeButtons(body);
      body.querySelectorAll(".bs-pq-carrier-jump").forEach((btn) => {
        btn.addEventListener("click", (e) => {
          e.preventDefault();
          const id = btn.getAttribute("data-jump-tx");
          if (id) openTx(id, true);
        });
      });
      loadedRoute = route;
      setHashIfNeeded(route);
    } catch (e) {
      if (routeLoading === route && body) body.innerHTML = notIndexedCard("error_outline", "Oops", String(e.message), "");
    } finally {
      if (routeLoading === route) routeLoading = "";
    }
  }

  function teardownAddrScroll() {
    if (addrScroll.observer) {
      addrScroll.observer.disconnect();
      addrScroll.observer = null;
    }
    addrScroll = { address: "", recvOffset: 0, recvTotal: 0, spendOffset: 0, spendTotal: 0, data: null, loading: false, observer: null, hintTxid: "", hintVout: "" };
  }

  async function loadMoreAddrPage(body, route) {
    if (addrScroll.loading) return;
    const needRecv = addrScroll.recvOffset < addrScroll.recvTotal;
    const needSpend = addrScroll.spendOffset < addrScroll.spendTotal;
    if (!needRecv && !needSpend) return;
    addrScroll.loading = true;
    const sentinel = body.querySelector("#bs-addr-scroll-sentinel");
    if (sentinel) {
      sentinel.classList.add("is-loading");
      sentinel.hidden = false;
    }
    updateAddrScrollFooter(body);
    try {
      let url = "/address?address=" + encodeURIComponent(addrScroll.address);
      url += "&recv_offset=" + addrScroll.recvOffset + "&recv_limit=" + BS_ADDR_PAGE;
      url += "&spend_offset=" + addrScroll.spendOffset + "&spend_limit=" + BS_ADDR_PAGE;
      if (addrScroll.hintTxid) url += "&hint_txid=" + encodeURIComponent(addrScroll.hintTxid);
      if (addrScroll.hintVout !== "" && Number(addrScroll.hintVout) >= 0) url += "&hint_vout=" + encodeURIComponent(addrScroll.hintVout);
      const data = await api(url);
      if (routeLoading !== route) return;
      const recvGrid = body.querySelector("#bs-addr-recv-grid");
      const spendGrid = body.querySelector("#bs-addr-spend-grid");
      const newRecv = data.matching_outputs || [];
      const newSpend = data.matching_spends || [];
      if (addrScroll.data) {
        addrScroll.data.matching_outputs = (addrScroll.data.matching_outputs || []).concat(newRecv);
        addrScroll.data.matching_spends = (addrScroll.data.matching_spends || []).concat(newSpend);
      }
      const filterQ = (body.querySelector(".bs-addr-filter") && body.querySelector(".bs-addr-filter").value.trim()) || "";
      if (recvGrid && newRecv.length) {
        recvGrid.insertAdjacentHTML("beforeend", renderAddressHitCards(newRecv, "receive", filterQ, true));
      }
      if (spendGrid && newSpend.length) {
        spendGrid.insertAdjacentHTML("beforeend", renderAddressHitCards(newSpend, "spend", filterQ, true));
      }
      addrScroll.recvOffset += newRecv.length;
      addrScroll.spendOffset += newSpend.length;
      if (data.matching_output_count != null) addrScroll.recvTotal = Number(data.matching_output_count);
      if (data.matching_spend_count != null) addrScroll.spendTotal = Number(data.matching_spend_count);
      bindAddressBody(body, addrScroll.address, addrScroll.data);
      updateAddrScrollFooter(body);
      if (sentinel) {
        sentinel.classList.remove("is-loading");
        if (addrScroll.recvOffset >= addrScroll.recvTotal && addrScroll.spendOffset >= addrScroll.spendTotal) {
          sentinel.remove();
          const foot = body.querySelector("#bs-addr-scroll-footer");
          if (foot) foot.hidden = true;
          if (addrScroll.observer) addrScroll.observer.disconnect();
        }
      }
    } catch (_) {
      if (sentinel) sentinel.classList.remove("is-loading");
    } finally {
      addrScroll.loading = false;
    }
  }

  function setupAddrScroll(body, route) {
    if (addrScroll.observer) addrScroll.observer.disconnect();
    const sentinel = body.querySelector("#bs-addr-scroll-sentinel");
    if (!sentinel) return;
    if (addrScroll.recvOffset >= addrScroll.recvTotal && addrScroll.spendOffset >= addrScroll.spendTotal) {
      sentinel.remove();
      return;
    }
    const scrollRoot = body;
    const hasMore = () =>
      addrScroll.recvOffset < addrScroll.recvTotal || addrScroll.spendOffset < addrScroll.spendTotal;
    addrScroll.observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) void loadMoreAddrPage(body, route);
      },
      { root: scrollRoot, rootMargin: "120px", threshold: 0.01 }
    );
    addrScroll.observer.observe(sentinel);
    if (!body.dataset.addrScrollBound) {
      body.dataset.addrScrollBound = "1";
      body.addEventListener(
        "scroll",
        () => {
          if (!addrScroll.loading && hasMore()) {
            const rect = sentinel.getBoundingClientRect();
            const rootRect = scrollRoot.getBoundingClientRect();
            if (rect.top < rootRect.bottom + 160) void loadMoreAddrPage(body, route);
          }
        },
        { passive: true }
      );
    }
  }

  async function openAddress(address, push, hintTxid, hintVout) {
    const route = "blockstep/address/" + encodeURIComponent(address);
    if (routeLoading === route) return;
    if (!push && routeAlreadyShowing(route, "address")) return;
    if (push) pushHistory(navSnapshot());
    routeLoading = route;
    teardownAddrScroll();
    setView("address");
    const body = $("bs-addr-body");
    if (body) waitLoad(body, "Sniffing address…");
    try {
      let url = "/address?address=" + encodeURIComponent(address) + "&recv_offset=0&recv_limit=" + BS_ADDR_PAGE + "&spend_offset=0&spend_limit=" + BS_ADDR_PAGE;
      if (hintTxid) url += "&hint_txid=" + encodeURIComponent(hintTxid);
      if (hintVout != null && hintVout !== "" && Number(hintVout) >= 0) url += "&hint_vout=" + encodeURIComponent(hintVout);
      const data = await api(url);
      if (routeLoading !== route) return;
      if (!data.found) {
        body.innerHTML = notIndexedCard(
          availIcon(data.availability, "cloud_off"),
          "Cannot explore yet",
          data.availability?.message || "",
          data.dogego_tip
        );
        loadedRoute = route;
        return;
      }
      addrScroll.address = address;
      addrScroll.hintTxid = hintTxid || "";
      addrScroll.hintVout = hintVout != null ? String(hintVout) : "";
      addrScroll.data = data;
      addrScroll.recvOffset = (data.matching_outputs || []).length;
      addrScroll.recvTotal = Number(data.matching_output_count) || addrScroll.recvOffset;
      addrScroll.spendOffset = (data.matching_spends || []).length;
      addrScroll.spendTotal = Number(data.matching_spend_count) || addrScroll.spendOffset;
      renderAddressBody(body, address, data);
      setupAddrScroll(body, route);
      loadedRoute = route;
      setHashIfNeeded(route);
    } catch (e) {
      if (routeLoading === route && body) body.innerHTML = notIndexedCard("error_outline", "Oops", String(e.message), "");
    } finally {
      if (routeLoading === route) routeLoading = "";
    }
  }

  function addrHitMatchesFilter(hit, q) {
    if (!q) return true;
    q = q.toLowerCase();
    const blob = [hit.txid, hit.height, hit.vout, hit.vin, hit.prev_txid].filter((x) => x != null).join(" ").toLowerCase();
    return blob.includes(q);
  }

  function addrHitTypeChip(kind, h) {
    if (kind === "spend") {
      return '<span class="wallet-tx-type wallet-tx-type-out"><span class="material-icons-round" aria-hidden="true">north_east</span>Sent</span>';
    }
    if (h.spend_txid) {
      return '<span class="wallet-tx-type wallet-tx-type-out"><span class="material-icons-round" aria-hidden="true">north_east</span>Spent</span>';
    }
    return '<span class="wallet-tx-type wallet-tx-type-in"><span class="material-icons-round" aria-hidden="true">south_west</span>Received</span>';
  }

  function addrHitConfBadge(h, kind) {
    if (h.height === -1) {
      return '<span class="wallet-tx-conf pending" title="Mempool">·</span>';
    }
    if (kind === "receive" && h.spend_height >= 0) {
      return '<span class="wallet-tx-conf confirmed" title="Spent in block ' + h.spend_height + '">' + h.spend_height + "</span>";
    }
    if (h.height >= 0) {
      return '<span class="wallet-tx-conf confirmed" title="Block ' + h.height + '">' + h.height + "</span>";
    }
    return '<span class="wallet-tx-conf" title="Unknown">-</span>';
  }

  function addrHitRowHtml(h, kind, idx) {
    const doge = h.value_satoshi != null ? h.value_satoshi / 1e8 : 0;
    const isIn = kind === "receive" && !h.spend_txid;
    const openTxid = kind === "receive" && h.spend_txid ? h.spend_txid : h.txid;
    let meta;
    if (kind === "spend") {
      meta = "vin " + h.vin + (h.prev_txid ? " · spends " + shortHash(h.prev_txid) : "");
    } else if (h.spend_txid) {
      meta = "vout " + h.vout + " → spent in " + shortHash(h.spend_txid);
    } else {
      meta = "vout " + h.vout + " · unspent";
    }
    const when = Number(h.time) > 0 ? fmtDateTime(h.time) : "";
    const blockLabel = h.height === -1 ? "mempool" : when ? when + " · block #" + h.height : "block #" + h.height;
    const amtStr = (isIn ? "+" : "-") + Math.abs(doge).toFixed(4);
    const txidLine = openTxid
      ? '<span class="wallet-tx-row-txid mono" title="' + esc(openTxid) + '">' + esc(openTxid) + "</span>"
      : "";
    return (
      '<div class="wallet-tx-row bs-addr-tx-row" role="button" tabindex="0" data-addr-idx="' + idx + '" data-txid="' + esc(openTxid) + '"' +
      (h.height >= 0 ? ' data-block="' + h.height + '"' : "") +
      (kind === "receive" && h.txid ? ' data-recv-txid="' + esc(h.txid) + '"' : "") +
      ' title="View transaction">' +
      '<div class="wallet-tx-row-main">' +
      '<div class="wallet-tx-row-top">' + addrHitTypeChip(kind, h) + addrHitConfBadge(h, kind) + "</div>" +
      '<div class="wallet-tx-row-amt wallet-tx-amt ' + (isIn ? "in" : "out") + '">' + esc(amtStr) + " DOGE</div>" +
      '<div class="wallet-tx-row-sub">' +
      '<span class="wallet-tx-row-date">' + esc(blockLabel) + "</span>" +
      '<span class="wallet-tx-row-addr mono">' + esc(meta) + "</span>" +
      "</div>" +
      txidLine +
      "</div>" +
      '<div class="wallet-tx-row-side">' +
      (openTxid ? '<button type="button" class="wallet-tx-row-copy bs-addr-copy" data-copy-txid="' + esc(openTxid) + '" title="Copy txid" aria-label="Copy txid"><span class="material-icons-round">content_copy</span></button>' : "") +
      '<span class="material-icons-round wallet-tx-row-chevron" aria-hidden="true">chevron_right</span>' +
      "</div></div>"
    );
  }

  function renderAddressHitCards(hits, kind, filterQ, cardsOnly) {
    const filtered = (hits || []).filter((h) => addrHitMatchesFilter(h, filterQ));
    if (!filtered.length) {
      if (cardsOnly) return "";
      return '<p class="bs-missing-tip">No ' + (kind === "spend" ? "spends" : "receives") + (filterQ ? " match your filter" : " in the recent window") + ".</p>";
    }
    let html = cardsOnly ? "" : '<div class="wallet-tx-feed bs-addr-feed">';
    filtered.forEach((h, i) => {
      html += addrHitRowHtml(h, kind, i);
    });
    if (!cardsOnly) html += "</div>";
    return html;
  }

  function bindAddressBody(body, address, data) {
    body.querySelectorAll(".bs-addr-tx-row[data-txid]").forEach((row) => {
      if (row.dataset.bound) return;
      row.dataset.bound = "1";
      const open = () => openTx(row.getAttribute("data-txid"), true);
      row.addEventListener("click", (e) => {
        if (e.target.closest(".wallet-tx-row-copy, .bs-addr-copy")) return;
        open();
      });
      row.addEventListener("keydown", (e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          open();
        }
      });
    });
    body.querySelectorAll(".bs-addr-copy[data-copy-txid]").forEach((btn) => {
      if (btn.dataset.copyBound) return;
      btn.dataset.copyBound = "1";
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        const txid = btn.getAttribute("data-copy-txid");
        if (txid && navigator.clipboard) navigator.clipboard.writeText(txid).catch(() => {});
      });
    });
    const filter = body.querySelector(".bs-addr-filter");
    if (filter && !filter.dataset.bound) {
      filter.dataset.bound = "1";
      filter.addEventListener("input", () => {
        const q = filter.value.trim().toLowerCase();
        body.querySelectorAll(".bs-addr-feed .bs-addr-tx-row").forEach((row) => {
          if (!q) {
            row.hidden = false;
            return;
          }
          const blob = (row.textContent || "").toLowerCase();
          row.hidden = !blob.includes(q);
        });
      });
    }
    bindCopyButtons(body);
  }

  function renderAddressBody(body, address, data, filterQ) {
    if (!body) return;
    const av = data.availability || {};
    const bal = data.utxo_balance || {};
    let html =
      '<div class="bs-hero-card">' +
      '<span class="bs-hero-icon">' + matIcon(availIcon(av, "wallet")) + "</span>" +
      "<h2>Address</h2>" +
      copyRowHtml(address, "bs-mono", "Copy address") +
      "<p>" + esc(av.message || "") + "</p>" +
      '<div class="bs-addr-stat-row">';
    if (bal.available) {
      html +=
        '<div class="bs-addr-stat"><strong>' + Number(bal.total_doge || 0).toFixed(8) + " DOGE</strong><span>Confirmed balance · " + (bal.utxo_count || 0) + " UTXO</span></div>";
    } else if (bal.error) {
      html += '<div class="bs-addr-stat"><strong>...</strong><span>Balance: ' + esc(bal.error) + "</span></div>";
    }
    if (data.total_received_doge_window != null) {
      html += '<div class="bs-addr-stat"><strong>' + Number(data.total_received_doge_window).toFixed(4) + " DOGE</strong><span>Received in stored blocks</span></div>";
    }
    if (data.total_spent_doge_window != null && Number(data.total_spent_doge_window) > 0) {
      html += '<div class="bs-addr-stat"><strong>' + Number(data.total_spent_doge_window).toFixed(4) + " DOGE</strong><span>Spent in window</span></div>";
    }
    html += "</div></div>";
    html += '<div class="bs-addr-toolbar"><input type="search" class="bs-addr-filter" placeholder="Filter by txid, block, vout…" value="' + esc(filterQ || "") + '" /></div>';
    const hits = data.matching_outputs || [];
    const spends = data.matching_spends || [];
    html += '<div class="bs-addr-section"><h3>Received outputs</h3><div class="wallet-tx-feed bs-addr-feed" id="bs-addr-recv-grid">' + renderAddressHitCards(hits, "receive", filterQ, true) + "</div></div>";
    html += '<div class="bs-addr-section"><h3>Spent inputs</h3><div class="wallet-tx-feed bs-addr-feed" id="bs-addr-spend-grid">' + renderAddressHitCards(spends, "spend", filterQ, true) + "</div></div>";
    if (!hits.length && !spends.length && data.dogego_empty_reason) {
      html += '<p class="bs-missing-tip">' + esc(data.dogego_empty_reason) + "</p>";
    }
    if (addrScroll.recvOffset < addrScroll.recvTotal || addrScroll.spendOffset < addrScroll.spendTotal || data.has_more) {
      html +=
        '<div class="wallet-tx-scroll-footer" id="bs-addr-scroll-footer" hidden>' +
        '<div class="wallet-tx-progress-track"><div class="wallet-tx-progress-fill"></div></div>' +
        '<span class="wallet-tx-progress-count">0 / 0</span>' +
        '<span class="wallet-tx-progress-hint">Scroll for more</span>' +
        "</div>";
      html += '<div class="bs-scroll-sentinel" id="bs-addr-scroll-sentinel" aria-hidden="true"><span class="bs-scroll-spinner"></span></div>';
    }
    if (data.truncated && !data.indexed) {
      html += '<p class="bs-missing-tip">Showing first matches only ... full history needs deeper indexing.</p>';
    }
    if (data.dogego_note) {
      html += '<p class="bs-missing-tip">' + esc(data.dogego_note) + "</p>";
    }
    body.innerHTML = html;
    updateAddrScrollFooter(body);
    bindAddressBody(body, address, data);
  }

  function updateAddrScrollFooter(body) {
    const foot = body && body.querySelector("#bs-addr-scroll-footer");
    if (!foot) return;
    const recvShown = addrScroll.recvOffset;
    const recvTotal = addrScroll.recvTotal;
    const spendShown = addrScroll.spendOffset;
    const spendTotal = addrScroll.spendTotal;
    const total = recvTotal + spendTotal;
    const shown = recvShown + spendShown;
    if (recvShown >= recvTotal && spendShown >= spendTotal) {
      foot.hidden = true;
      return;
    }
    foot.hidden = false;
    const pct = total > 0 ? Math.min(100, Math.round((shown / total) * 100)) : 0;
    const fill = foot.querySelector(".wallet-tx-progress-fill");
    const count = foot.querySelector(".wallet-tx-progress-count");
    if (fill) fill.style.width = pct + "%";
    if (count) count.textContent = shown.toLocaleString() + " / " + total.toLocaleString();
  }

  function stepBlock(delta) {
    const maxH = meta ? navigableHeight() : currentHeight + delta;
    const h = Math.max(0, Math.min(maxH, currentHeight + delta));
    openBlock(h, true);
  }

  function onShow() {
    const root = $("panel-blockstep");
    if (!root) return;
    const raw = curHash();
    const deep = raw.startsWith("blockstep/");
    const finish = () => {
      if (deep) {
        if (loadedRoute === raw || routeLoading === raw) return;
        parseHashRoute();
        return;
      }
      loadedRoute = raw;
      setView("timeline");
      renderTimeline();
    };
    if (root.dataset.loaded !== "1") {
      root.dataset.loaded = "1";
      if (!deep) {
        setView("timeline");
        currentTime = currentTime || GENESIS_TS;
        currentHeight = currentHeight || 0;
        renderTimeline();
        updateIndexNote();
      }
    }
    ensureMeta(finish);
  }

  function refreshTx(txid) {
    if (!txid) return;
    const route = "blockstep/tx/" + encodeURIComponent(txid);
    if (view === "tx" && loadedRoute === route) {
      void openTx(txid, false, true);
    }
  }

  function parseHashRoute() {
    const raw = curHash();
    const parts = raw.split("/");
    if (parts[0] !== "blockstep") return;
    if (parts[1] === "block" && parts[2]) {
      openBlock(parseInt(parts[2], 10), false);
    } else if (parts[1] === "tx" && parts[2]) {
      openTx(decodeURIComponent(parts[2]), false);
    } else if (parts[1] === "address" && parts[2]) {
      openAddress(decodeURIComponent(parts[2]), false);
    } else {
      loadedRoute = raw;
      setView("timeline");
    }
  }

  function bindUI() {
    $("bs-back-btn")?.addEventListener("click", popHistory);
    $("bs-prev-block")?.addEventListener("click", () => stepBlock(-1));
    $("bs-next-block")?.addEventListener("click", () => stepBlock(1));
    $("bs-jump-genesis")?.addEventListener("click", async () => {
      ensureMeta(async () => {
        pushHistory({ view, height: currentHeight, time: currentTime });
        await syncHeightFromTime(timelineStart());
        setView("timeline");
      });
    });
    $("bs-jump-tip")?.addEventListener("click", () => {
      ensureMeta(() => {
        pushHistory({ view, height: currentHeight, time: currentTime });
        currentHeight = navigableHeight();
        currentTime = navigableTime();
        renderTimeline();
        setView("timeline");
      });
    });
    $("bs-open-block")?.addEventListener("click", () => openBlock(currentHeight, true));
    const slider = $("bs-time-slider");
    if (slider) {
      let timer = null;
      slider.addEventListener("input", () => {
        currentTime = parseInt(slider.value, 10);
        $("bs-time-label") && ($("bs-time-label").textContent = fmtDate(currentTime) + " · " + fmtTime(currentTime));
        drawTimelineTrack(parseInt(slider.min, 10), parseInt(slider.max, 10));
        clearTimeout(timer);
        timer = setTimeout(() => {
          syncHeightFromTime(currentTime).catch(() => {});
        }, 200);
      });
    }
  }

  bindUI();
  global.DogeGoBlockStep = { onShow, parseHashRoute, openTx, openBlock, openAddress, refreshTx };
})(window);
