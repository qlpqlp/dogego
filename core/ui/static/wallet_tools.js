/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* Write a Check, Family Mode, accounting reports, and multisig. */
(function (global) {
  function $(id) {
    return document.getElementById(id);
  }

  function dialogEl() {
    return $("dogego-dialog");
  }

  function setDialogBusy(on) {
    const root = dialogEl();
    const ok = $("dogego-dialog-ok");
    const cancel = $("dogego-dialog-cancel");
    const backdrop = $("dogego-dialog-backdrop");
    if (root) {
      root._busy = !!on;
      root.classList.toggle("is-busy", !!on);
    }
    if (ok) ok.disabled = !!on;
    if (cancel) cancel.disabled = !!on;
    if (backdrop) backdrop.disabled = !!on;
  }

  function dialogValues() {
    const extra = $("dogego-dialog-extra");
    if (!extra || !extra.querySelector("[data-dialog-field]")) return null;
    const values = {};
    extra.querySelectorAll("[data-dialog-field]").forEach((el) => {
      const key = el.getAttribute("data-dialog-field");
      values[key] = el.type === "checkbox" ? !!el.checked : el.value;
    });
    return values;
  }

  function applyDialogContent(opts) {
    const root = dialogEl();
    const icon = $("dogego-dialog-icon");
    const title = $("dogego-dialog-title");
    const body = $("dogego-dialog-body");
    const extra = $("dogego-dialog-extra");
    const ok = $("dogego-dialog-ok");
    const cancel = $("dogego-dialog-cancel");
    const okLabel = $("dogego-dialog-ok-label");
    const panel = root && root.querySelector(".send-confirm-panel");
    if (icon && opts && opts.icon) icon.textContent = opts.icon;
    if (title && opts && opts.title) title.textContent = opts.title;
    if (body && opts && opts.body != null) body.textContent = opts.body;
    if (extra && opts && opts.extraHTML != null) extra.innerHTML = opts.extraHTML;
    if (okLabel && opts && opts.ok) okLabel.textContent = opts.ok;
    if (cancel && opts) {
      if (Object.prototype.hasOwnProperty.call(opts, "alert")) cancel.hidden = !!opts.alert;
      if (opts.cancel) cancel.textContent = opts.cancel;
    }
    if (ok && opts) {
      ok.classList.toggle("btn-danger", !!opts.danger);
      ok.classList.toggle("btn-primary", !opts.danger);
    }
    if (panel && opts) panel.classList.toggle("is-wide", !!opts.wide);
  }

  function closeDialog(result) {
    const root = dialogEl();
    if (!root) return;
    root.hidden = true;
    root._onOk = null;
    setDialogBusy(false);
    const resolve = root._resolve;
    root._resolve = null;
    if (typeof resolve === "function") resolve(result);
  }

  function openDialog(opts) {
    const root = dialogEl();
    if (!root) {
      return Promise.resolve(opts && opts.fallback != null ? opts.fallback : false);
    }
    if (root._resolve) closeDialog(null);
    applyDialogContent(Object.assign({ extraHTML: "", icon: "help", alert: false }, opts || {}));
    root._onOk = opts && typeof opts.onOk === "function" ? opts.onOk : null;
    setDialogBusy(false);
    root.hidden = false;
    const field = root.querySelector("[data-dialog-field]");
    if (field && field.focus) {
      setTimeout(() => {
        if (!root.hidden) field.focus();
      }, 0);
    }
    return new Promise((resolve) => {
      root._resolve = resolve;
    });
  }

  function alertAction(opts) {
    const o = Object.assign({ alert: true, icon: "info", ok: "OK" }, opts || {});
    return openDialog(o).then(() => undefined);
  }

  function confirmAction(opts) {
    return openDialog(opts).then((v) => v === true);
  }

  function bindDialogOnce() {
    const root = dialogEl();
    if (!root || root.dataset.bound) return;
    root.dataset.bound = "1";
    const backdrop = $("dogego-dialog-backdrop");
    const cancel = $("dogego-dialog-cancel");
    const ok = $("dogego-dialog-ok");
    if (backdrop) backdrop.addEventListener("click", () => {
      const root = dialogEl();
      if (root && root._busy) return;
      closeDialog(false);
    });
    if (cancel) cancel.addEventListener("click", () => {
      const root = dialogEl();
      if (root && root._busy) return;
      closeDialog(false);
    });
    root.addEventListener("keydown", (ev) => {
      if (ev.key !== "Enter" || ev.shiftKey || ev.altKey || ev.ctrlKey || ev.metaKey) return;
      const current = dialogEl();
      if (!current || current.hidden || current._busy) return;
      const target = ev.target;
      if (target && (target === ok || target === cancel || target.tagName === "TEXTAREA")) return;
      if (ok && ok.disabled) return;
      ev.preventDefault();
      ok.click();
    });
    if (ok) ok.addEventListener("click", () => {
      const root = dialogEl();
      if (root && root._busy) return;
      const values = dialogValues();
      if (root && typeof root._onOk === "function") {
        setDialogBusy(true);
        Promise.resolve(root._onOk(values)).then((stay) => {
          const still = dialogEl();
          if (!still || still.hidden) return;
          if (stay) return;
          setDialogBusy(false);
          closeDialog(values ? { ok: true, values: values } : true);
        }).catch((err) => {
          const still = dialogEl();
          if (!still || still.hidden) return;
          setDialogBusy(false);
          const body = $("dogego-dialog-body");
          if (body) body.textContent = String((err && err.message) || err || "Import failed.");
        });
        return;
      }
      if (values) {
        closeDialog({ ok: true, values: values });
        return;
      }
      closeDialog(true);
    });
  }

  global.DogeGoDialog = {
    confirm: confirmAction,
    alert: alertAction,
    open: openDialog,
    close: closeDialog,
    setBusy: setDialogBusy,
    setContent: applyDialogContent,
  };

  function tr(key, fallback) {
    if (global.DogeGoI18n && global.DogeGoI18n.t) {
      const s = global.DogeGoI18n.t(key);
      if (s && s !== key) return s;
    }
    return fallback;
  }

  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }

  function iconAct(icon, act, label, extra) {
    return '<button type="button" class="btn btn-sm' + (extra || "") + '" data-act="' + act + '">' +
      '<span class="material-icons-round" aria-hidden="true">' + icon + "</span> " + esc(label) + "</button>";
  }

  const foldOpen = { family: new Set(), check: new Set(), msig: new Set() };

  function foldIsOpen(kind, id) {
    return !!(foldOpen[kind] && foldOpen[kind].has(id));
  }

  function foldSum(kind, id, title, address, extraHtml) {
    const open = foldIsOpen(kind, id);
    return '<button type="button" class="wallet-fold-sum" data-fold="' + esc(kind) + '" data-fold-id="' + esc(id) + '" aria-expanded="' + (open ? "true" : "false") + '">' +
      '<span class="material-icons-round wallet-fold-chevron" aria-hidden="true">' + (open ? "expand_less" : "expand_more") + "</span>" +
      '<span class="wallet-fold-text"><strong>' + esc(title || "") + "</strong>" +
      '<span class="mono wallet-fold-addr">' + esc(address || "") + "</span>" +
      '<span class="wallet-fold-extra">' + (extraHtml || "") + "</span></span></button>";
  }

  function paintFoldQRs(root) {
    if (!root) return;
    root.querySelectorAll("canvas[data-qr-text]").forEach((canvas) => {
      if (canvas.dataset.qrDone === "1") return;
      const text = canvas.getAttribute("data-qr-text") || "";
      if (!text) return;
      paintQR(canvas, text);
      canvas.dataset.qrDone = "1";
    });
  }

  function bindFold(box) {
    if (!box || box.dataset.foldBound === "1") return;
    box.dataset.foldBound = "1";
    box.addEventListener("click", (ev) => {
      const btn = ev.target && ev.target.closest ? ev.target.closest(".wallet-fold-sum") : null;
      if (!btn || !box.contains(btn)) return;
      ev.preventDefault();
      const kind = btn.getAttribute("data-fold") || "";
      const id = btn.getAttribute("data-fold-id") || "";
      const article = btn.closest("article");
      const body = article && article.querySelector(".wallet-fold-body");
      if (!body || !foldOpen[kind]) return;
      const willOpen = !!body.hidden;
      body.hidden = !willOpen;
      btn.setAttribute("aria-expanded", willOpen ? "true" : "false");
      const icon = btn.querySelector(".wallet-fold-chevron");
      if (icon) icon.textContent = willOpen ? "expand_less" : "expand_more";
      if (willOpen) {
        foldOpen[kind].add(id);
        paintFoldQRs(article);
      } else {
        foldOpen[kind].delete(id);
      }
    });
  }

  function paintOpenFolds(box) {
    if (!box) return;
    box.querySelectorAll(".wallet-fold-body").forEach((body) => {
      if (!body.hidden) paintFoldQRs(body.parentElement);
    });
  }

  function api(path, init) {
    const opts = Object.assign({ cache: "no-store", credentials: "same-origin" }, init || {});
    if (global.DogeGoSecurity && global.DogeGoSecurity.guardFetch && path.indexOf("/api/wallet") === 0) {
      return global.DogeGoSecurity.guardFetch(path, opts);
    }
    return fetch(path, opts);
  }

  async function readBody(r) {
    const text = await r.text();
    try {
      return JSON.parse(text);
    } catch (_) {
      return { error: text || "Request failed." };
    }
  }

  function knownSpendLock() {
    const until = global.DogeGoWalletPassphrase && global.DogeGoWalletPassphrase.unlockedUntil
      ? Number(global.DogeGoWalletPassphrase.unlockedUntil()) || 0
      : 0;
    if (until > Date.now() / 1000) return "unlocked";
    const btn = $("topbar-lock");
    if (!btn || btn.hidden) return "unlocked";
    const icon = btn.querySelector(".material-icons-round");
    const name = icon ? String(icon.textContent || "").trim() : "";
    if (name === "lock") return "locked";
    if (name === "lock_open") return "unlocked";
    return "unknown";
  }

  function promptSpendUnlock(message) {
    if (!global.DogeGoWalletPassphrase || !global.DogeGoWalletPassphrase.ensureUnlocked) return Promise.resolve(false);
    return global.DogeGoWalletPassphrase.ensureUnlocked({
      wallet: { encrypted: true, unlocked: false },
      message: message || "Enter your wallet passphrase to continue.",
    });
  }

  async function ensureUnlocked(message) {
    const known = knownSpendLock();
    if (known === "unlocked") return true;
    if (known === "locked") return promptSpendUnlock(message);
    let wal;
    try {
      const r = await api("/api/wallet");
      if (!r.ok) return false;
      wal = await readBody(r);
    } catch (_) {
      return false;
    }
    if (!wal || typeof wal.encrypted !== "boolean") return false;
    if (!wal.encrypted || wal.unlocked === true) return true;
    return promptSpendUnlock(message);
  }

  async function postJSON(path, body, unlockMsg) {
    try {
      if (unlockMsg) {
        const ok = await ensureUnlocked(unlockMsg);
        if (!ok) return { ok: false, error: "Wallet is locked. Enter the passphrase before creating keys." };
      }
      const opts = {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body || {}),
      };
      let r = await api(path, opts);
      let data = await readBody(r);
      if (r.status === 423 || data.wallet_locked) {
        if (global.DogeGoWalletPassphrase && global.DogeGoWalletPassphrase.clearUnlocked) {
          global.DogeGoWalletPassphrase.clearUnlocked();
        }
        const ok = await forceUnlock(unlockMsg);
        if (!ok) return { ok: false, error: "Wallet is locked." };
        r = await api(path, opts);
        data = await readBody(r);
      }
      if (!r.ok) return { ok: false, error: data.error || "Request failed." };
      return { ok: true, data: data };
    } catch (_) {
      return { ok: false, error: "Could not reach the node. Wait until it is running and try again." };
    }
  }

  function forceBackup(what) {
    return new Promise((resolve) => {
      let root = $("wallet-tool-backup");
      if (!root) {
        root = document.createElement("div");
        root.id = "wallet-tool-backup";
        root.className = "wallet-tool-backup";
        root.innerHTML =
          '<div class="wallet-tool-backup-card card" role="dialog" aria-modal="true" aria-labelledby="wallet-tool-backup-title">' +
          '<h3 id="wallet-tool-backup-title">Back up this wallet</h3>' +
          '<p id="wallet-tool-backup-text"></p>' +
          '<div class="wallet-tool-actions">' +
          '<button type="button" class="btn btn-primary" id="wallet-tool-backup-dl"><span class="material-icons-round" aria-hidden="true">download</span> Download backup</button>' +
          '<button type="button" class="btn" id="wallet-tool-backup-ok" disabled><span class="material-icons-round" aria-hidden="true">check</span> I saved the backup</button>' +
          "</div></div>";
        document.body.appendChild(root);
        $("wallet-tool-backup-dl").addEventListener("click", () => {
          const a = document.createElement("a");
          a.href = "/api/wallet/backup/download";
          document.body.appendChild(a);
          a.click();
          a.remove();
          const ok = $("wallet-tool-backup-ok");
          if (ok) ok.disabled = false;
        });
        $("wallet-tool-backup-ok").addEventListener("click", () => {
          root.hidden = true;
          if (root._resolve) root._resolve();
        });
      }
      const text = $("wallet-tool-backup-text");
      if (text) text.textContent = what;
      const ok = $("wallet-tool-backup-ok");
      if (ok) ok.disabled = true;
      root.hidden = false;
      root._resolve = resolve;
    });
  }

  const BACKUP_NOTE = "Download a wallet backup now. It includes the new family member, written check, or multisig key. Importing this file later restores those records, including a check that expired and was not swept. The passphrase is still required.";

  function setMsg(id, text, bad) {
    const el = $(id);
    if (!el) return;
    el.textContent = text || "";
    el.classList.toggle("wallet-tool-msg-err", !!bad);
  }

  function dateUnix(value) {
    if (!value) return 0;
    const d = new Date(value + "T00:00:00");
    const s = Math.floor(d.getTime() / 1000);
    return isFinite(s) ? s : 0;
  }

  function fmtDate(unix) {
    const n = Number(unix) || 0;
    if (n <= 0) return "";
    return new Date(n * 1000).toLocaleDateString();
  }

  function reportZoneName() {
    try {
      return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
    } catch (_) {
      return "UTC";
    }
  }

  function reportOffset(date) {
    const d = date || new Date();
    const off = -d.getTimezoneOffset();
    const sign = off >= 0 ? "+" : "-";
    const abs = Math.abs(off);
    const hh = String(Math.floor(abs / 60)).padStart(2, "0");
    const mm = String(abs % 60).padStart(2, "0");
    return "GMT" + sign + hh + ":" + mm;
  }

  function fmtStamp(unix) {
    const n = Number(unix) || 0;
    if (n <= 0) return "";
    const d = new Date(n * 1000);
    let when = "";
    try {
      when = new Intl.DateTimeFormat(undefined, {
        year: "numeric",
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hourCycle: "h23",
      }).format(d);
    } catch (_) {
      when = d.toLocaleString();
    }
    return when + " " + reportOffset(d);
  }

  function fmtStampISO(unix) {
    const n = Number(unix) || 0;
    if (n <= 0) return "";
    const d = new Date(n * 1000);
    const pad = (x) => String(x).padStart(2, "0");
    const off = -d.getTimezoneOffset();
    const sign = off >= 0 ? "+" : "-";
    const abs = Math.abs(off);
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) +
      "T" + pad(d.getHours()) + ":" + pad(d.getMinutes()) + ":" + pad(d.getSeconds()) +
      sign + pad(Math.floor(abs / 60)) + ":" + pad(abs % 60);
  }

  function fmtDay(unix) {
    const n = Number(unix) || 0;
    if (n <= 0) return "";
    try {
      return new Intl.DateTimeFormat(undefined, { year: "numeric", month: "short", day: "numeric" }).format(new Date(n * 1000));
    } catch (_) {
      return fmtDate(n);
    }
  }

  function doge(n) {
    const x = Number(n) || 0;
    return x.toLocaleString(undefined, { maximumFractionDigits: 8 }) + " DOGE";
  }

  function reportNum(n) {
    const x = Number(n);
    if (!isFinite(x)) return 0;
    return Math.round(x * 1e8) / 1e8;
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text);
    }
    return Promise.reject(new Error("copy"));
  }

  function paintQR(canvas, text) {
    if (!canvas || !text || !global.QRCode || !global.QRCode.toCanvas) return;
    global.QRCode.toCanvas(canvas, text, {
      width: 168,
      margin: 1,
      color: { dark: "#1a1d21", light: "#ffffff" },
    }).catch(function () {});
  }

  function checkDraft() {
    return {
      pay_to: ($("check-payto") && $("check-payto").value || "").trim(),
      amount: Number($("check-amount") && $("check-amount").value) || 0,
      unlock_unix: dateUnix($("check-unlock") && $("check-unlock").value),
      expire_unix: dateUnix($("check-expire") && $("check-expire").value),
      memo: ($("check-memo") && $("check-memo").value || "").trim(),
    };
  }

  async function loadChecks() {
    const box = $("check-list");
    if (!box) return;
    let r;
    let rows;
    try {
      r = await api("/api/wallet/checks");
      rows = await readBody(r);
    } catch (_) {
      box.innerHTML = '<p class="field-hint wallet-tool-msg-err">Could not reach the node. Wait until it is running and try again.</p>';
      return;
    }
    const list = Array.isArray(rows) ? rows : [];
    if (!list.length) {
      box.innerHTML = '<p class="field-hint">' + esc(tr("pages.checks.empty", "No checks yet.")) + "</p>";
      return;
    }
    box.innerHTML = list.map((c) => {
      const status = c.status === "funded"
        ? tr("pages.checks.funded", "Funded")
        : tr("pages.checks.open", "Not funded yet");
      const when = fmtDate(c.unlock_unix) + (c.expire_unix ? " to " + fmtDate(c.expire_unix) : "");
      const open = foldIsOpen("check", c.id);
      return '<article class="card wallet-card wallet-tool-card wallet-fold" data-check-id="' + esc(c.id) + '">' +
        foldSum("check", c.id, c.pay_to, c.address, esc(doge(c.amount))) +
        '<div class="wallet-fold-body"' + (open ? "" : " hidden") + ">" +
        '<canvas class="wallet-tool-qr" id="check-qr-' + esc(c.id) + '" data-qr-text="' + esc("dogecoin:" + (c.address || "")) + '" width="168" height="168" aria-hidden="true"></canvas>' +
        '<div class="wallet-tool-meta">' +
        '<span class="label">' + esc(status) + (when ? ' · <span class="mono">' + esc(when) + "</span>" : "") + "</span>" +
        (c.memo ? '<span class="field-hint">' + esc(c.memo) + "</span>" : "") +
        (c.cashout_locked ? '<span class="field-hint">' + esc(tr("pages.checks.lockedKey", "Unlock the wallet to show the cash-out key.")) + "</span>" : "") +
        '<div class="wallet-tool-actions">' +
        iconAct("content_copy", "copy-addr", tr("pages.checks.copyAddr", "Copy address")) +
        (c.cashout_wif ? iconAct("key", "copy-key", tr("pages.checks.copyKey", "Copy cash-out key")) : "") +
        iconAct("code", "copy-redeem", tr("pages.checks.copyRedeem", "Copy redeem script")) +
        (c.status !== "funded" && c.amount > 0 ? iconAct("payments", "fund", tr("pages.checks.fund", "Fund this check"), " btn-primary") : "") +
        iconAct("delete", "remove", tr("pages.checks.remove", "Remove from list"), " btn-ghost") +
        "</div></div></div></article>";
    }).join("");
    bindFold(box);
    paintOpenFolds(box);
    list.forEach((c) => {
      const card = box.querySelector('[data-check-id="' + c.id + '"]');
      if (!card) return;
      card.addEventListener("click", (ev) => {
        const hit = ev.target && ev.target.closest ? ev.target.closest("[data-act]") : null;
        const act = hit && hit.getAttribute("data-act");
        if (!act) return;
        if (act === "copy-addr") copyText(c.address).then(() => setMsg("check-form-msg", tr("pages.checks.copied", "Copied."), false));
        if (act === "copy-key" && c.cashout_wif) copyText(c.cashout_wif).then(() => setMsg("check-form-msg", tr("pages.checks.copied", "Copied."), false));
        if (act === "copy-redeem") copyText(c.redeem_hex).then(() => setMsg("check-form-msg", tr("pages.checks.copied", "Copied."), false));
        if (act === "remove") removeCheck(c.id);
        if (act === "fund") fundCheck(c);
      });
    });
  }

  async function createCheck(andFund) {
    const draft = checkDraft();
    setMsg("check-form-msg", "", false);
    const res = await postJSON("/api/wallet/checks", draft, "Enter your wallet passphrase to create this check.");
    if (!res.ok) {
      setMsg("check-form-msg", res.error, true);
      return;
    }
    await forceBackup(BACKUP_NOTE);
    if (andFund) {
      setMsg("check-form-msg", "Check created. Sending the funds…", false);
      const funded = await fundCheck(res.data);
      if (!funded) {
        await loadChecks();
        return;
      }
    }
    setMsg("check-form-msg", andFund ? "Check created and funded." : "Check created.", false);
    const form = $("check-form");
    if (form) form.reset();
    await loadChecks();
  }

  async function fundCheck(chk) {
    if (!chk || !(Number(chk.amount) > 0) || !chk.address) {
      setMsg("check-form-msg", "Enter an amount before funding.", true);
      return false;
    }
    const ok = await ensureUnlocked("Enter your wallet passphrase to fund this check.");
    if (!ok) {
      setMsg("check-form-msg", "Wallet is locked.", true);
      return false;
    }
    const payload = { address: chk.address, amount: Number(chk.amount) };
    let r;
    let body;
    for (;;) {
      try {
        r = await api("/api/wallet/send", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(payload),
        });
      } catch (_) {
        setMsg("check-form-msg", "Could not reach the node. Wait until it is running and try again.", true);
        return false;
      }
      body = await readBody(r);
      if (r.ok || !body || !body.twofa_required || !global.DogeGoWallet2FA) break;
      const code = await global.DogeGoWallet2FA.promptCode(payload.otp ? { error: body.error } : {});
      if (!code) break;
      payload.otp = code;
    }
    if (!r.ok || !body.txid) {
      const hint = body && body.fee_hint ? " " + body.fee_hint : "";
      const why = (body && (body.error || body.broadcast_error)) || "Could not fund the check.";
      setMsg("check-form-msg", why + hint, true);
      return false;
    }
    if (body.broadcast_error) {
      setMsg("check-form-msg", "The check was not funded. " + body.broadcast_error, true);
      return false;
    }
    const mark = await postJSON("/api/wallet/checks/fund", { id: chk.id, txid: body.txid });
    if (!mark.ok) {
      setMsg("check-form-msg", "Sent " + body.txid + " but the check list was not updated. " + (mark.error || ""), true);
      return false;
    }
    setMsg("check-form-msg", "Funded. Transaction " + body.txid, false);
    await loadChecks();
    return true;
  }

  async function removeCheck(id) {
    if (!await confirmAction({
      icon: "delete",
      title: "Remove this check?",
      body: "Coins already sent to it stay at that address. This only removes it from the list.",
      ok: "Remove",
      danger: true,
    })) return;
    const r = await api("/api/wallet/checks?id=" + encodeURIComponent(id), { method: "DELETE" });
    if (!r.ok) {
      const body = await readBody(r);
      setMsg("check-form-msg", body.error || "Could not remove the check.", true);
      return;
    }
    await loadChecks();
  }

  let familyPainted = [];

  function familyCardsHtml(list) {
    return list.map((m) => {
      const locked = m.spend_locked !== false;
      const bal = doge(m.balance);
      const lockLine = locked
        ? tr("pages.family.spendLocked", "Spending is locked. This wallet cannot spend these coins until you unlock the UTXOs.")
        : tr("pages.family.spendUnlocked", "Spending is unlocked. This wallet can spend these coins.");
      const lockBtn = locked
        ? tr("pages.family.unlockUtxos", "Unlock UTXOs")
        : tr("pages.family.lockUtxos", "Lock UTXOs");
      const lockIcon = locked ? "lock_open" : "lock";
      const open = foldIsOpen("family", m.id);
      return '<article class="card wallet-card wallet-tool-card wallet-fold' + (locked ? " is-locked" : "") + '" data-family-id="' + esc(m.id) + '">' +
      foldSum("family", m.id, m.name, m.address, esc(bal)) +
      '<div class="wallet-fold-body"' + (open ? "" : " hidden") + ">" +
      '<div class="wallet-tool-qr-wrap family-addr-qr">' +
      '<canvas class="wallet-tool-qr" data-qr-text="' + esc("dogecoin:" + (m.address || "")) + '" width="168" height="168"></canvas>' +
      '<p class="field-hint">' + esc(tr("pages.family.addrQr", "Scan to send DOGE to this family wallet.")) + "</p></div>" +
      '<div class="wallet-tool-qr-wrap" data-activation-qr hidden><canvas class="wallet-tool-qr" id="family-qr-' + esc(m.id) + '" width="168" height="168"></canvas></div>' +
      '<div class="wallet-tool-meta">' +
      '<span class="label mono">' + esc(m.path || "") + "</span>" +
      '<p class="field-hint" data-spend-note>' + esc(lockLine) + "</p>" +
      '<p class="field-hint" data-qr-help hidden>' + esc(tr("pages.family.qrHelp", "Scan this in DogecoinWallet.org to enable this family member.")) + "</p>" +
      '<p class="field-hint wallet-tool-msg-err" data-qr-err hidden></p>' +
      '<div class="wallet-tool-actions">' +
      iconAct("add_card", "fund", tr("pages.family.addFunds", "Add funds"), " btn-primary") +
      iconAct("qr_code_2", "qr", tr("pages.family.showQr", "Show activation QR")) +
      iconAct(lockIcon, "spend", lockBtn) +
      iconAct("delete", "remove", tr("pages.family.remove", "Remove"), " btn-ghost") +
      "</div></div></div></article>";
    }).join("");
  }

  function bindFamilyCards(box, list) {
    list.forEach((m) => {
      const card = box.querySelector('[data-family-id="' + m.id + '"]');
      if (!card) return;
      card.addEventListener("click", (ev) => {
        const btn = ev.target && ev.target.closest ? ev.target.closest("[data-act]") : null;
        const act = btn && btn.getAttribute("data-act");
        if (!act) return;
        ev.preventDefault();
        if (act === "fund") fundFamily(m.address);
        if (act === "qr") toggleFamilyQR(card, m.id);
        if (act === "spend") setFamilySpend(m.id, m.spend_locked !== false);
        if (act === "remove") removeFamily(m.id);
      });
    });
  }

  function showFamilyMembers(list) {
    const box = $("family-list");
    if (!box) return;
    familyPainted = list.slice();
    if (!list.length) {
      box.innerHTML = '<p class="field-hint">' + esc(tr("pages.family.empty", "No family members yet.")) + "</p>";
      return;
    }
    box.innerHTML = familyCardsHtml(list);
    bindFold(box);
    paintOpenFolds(box);
    bindFamilyCards(box, list);
  }

  function fundFamily(address) {
    const addr = String(address || "").trim();
    if (!addr) return;
    location.hash = "send?to=" + encodeURIComponent(addr);
  }

  function rememberFamilyMember(m) {
    if (!m || !m.id) return;
    const row = Object.assign({}, m);
    if (row.spend_locked == null) row.spend_locked = row.spend_unlocked !== true;
    if (row.balance == null) row.balance = 0;
    const rest = familyPainted.filter((item) => item.id !== row.id);
    showFamilyMembers([row].concat(rest));
  }

  async function loadFamily() {
    const box = $("family-list");
    if (!box) return;
    let r;
    let rows;
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), 8000);
    try {
      r = await api("/api/wallet/family", { signal: ctrl.signal });
      rows = await readBody(r);
    } catch (_) {
      clearTimeout(timer);
      if (!familyPainted.length) {
        box.innerHTML = '<p class="field-hint wallet-tool-msg-err">Could not reach the node. Wait until it is running and try again.</p>';
      }
      return;
    }
    clearTimeout(timer);
    if (r.status === 423 || (rows && rows.wallet_locked)) {
      const ok = await forceUnlock("Enter your wallet passphrase to open Family Mode.");
      if (!ok) {
        if (!familyPainted.length) {
          box.innerHTML = '<p class="field-hint wallet-tool-msg-err">' + esc(tr("pages.family.locked", "Wallet is locked. Unlock it to show family members.")) + "</p>";
        }
        return;
      }
      r = await api("/api/wallet/family");
      rows = await readBody(r);
    }
    const list = Array.isArray(rows) ? rows : [];
    if (!r.ok && !list.length) {
      if (!familyPainted.length) {
        box.innerHTML = '<p class="field-hint wallet-tool-msg-err">' + esc((rows && rows.error) || "Could not load family members.") + "</p>";
      }
      return;
    }
    if (!list.length && familyPainted.length) return;
    showFamilyMembers(list);
  }

  async function forceUnlock(message) {
    if (!global.DogeGoWalletPassphrase || !global.DogeGoWalletPassphrase.ensureUnlocked) return false;
    return global.DogeGoWalletPassphrase.ensureUnlocked({
      wallet: { encrypted: true, unlocked: false },
      message: message || "Enter your wallet passphrase to continue.",
    });
  }

  async function toggleFamilyQR(card, id) {
    const wrap = card.querySelector("[data-activation-qr]");
    const canvas = card.querySelector("[data-activation-qr] canvas");
    const help = card.querySelector("[data-qr-help]");
    const btn = card.querySelector('[data-act="qr"]');
    if (wrap && !wrap.hidden) {
      wrap.hidden = true;
      if (help) help.hidden = true;
      if (canvas) canvas.width = canvas.width;
      if (btn) btn.innerHTML = '<span class="material-icons-round" aria-hidden="true">qr_code_2</span> ' + esc(tr("pages.family.showQr", "Show activation QR"));
      return;
    }
    const errEl = card.querySelector("[data-qr-err]");
    const showErr = (text) => {
      setMsg("family-form-msg", text, true);
      if (errEl) {
        errEl.hidden = !text;
        errEl.textContent = text || "";
      }
    };
    let ok = await ensureUnlocked("Enter your wallet passphrase to show this family key.");
    if (!ok) {
      showErr("Wallet is locked. Unlock it to show the QR.");
      return;
    }
    let r = await api("/api/wallet/family/qr?id=" + encodeURIComponent(id));
    let body = await readBody(r);
    if (r.status === 423 || body.wallet_locked) {
      ok = await forceUnlock("Enter your wallet passphrase to show this family key.");
      if (!ok) {
        showErr("Wallet is locked. Unlock it to show the QR.");
        return;
      }
      r = await api("/api/wallet/family/qr?id=" + encodeURIComponent(id));
      body = await readBody(r);
    }
    if (!r.ok || !body.xprv) {
      showErr(body.error || "Could not build the QR.");
      return;
    }
    if (wrap) wrap.hidden = false;
    if (help) help.hidden = false;
    if (errEl) errEl.hidden = true;
    paintQR(canvas, body.xprv);
    if (canvas && (!global.QRCode || !global.QRCode.toCanvas)) {
      showErr(body.xprv);
    }
    if (btn) btn.innerHTML = '<span class="material-icons-round" aria-hidden="true">visibility_off</span> ' + esc(tr("pages.family.hideQr", "Hide QR"));
    setMsg("family-form-msg", "", false);
  }

  async function setFamilySpend(id, lockedNow) {
    const unlock = !!lockedNow;
    const msg = unlock
      ? "Enter your wallet passphrase to unlock this member's UTXOs so this wallet can spend them."
      : "";
    const res = await postJSON("/api/wallet/family/spend", { id: id, unlocked: unlock }, msg);
    if (!res.ok) {
      setMsg("family-form-msg", res.error || "Could not change the spend lock.", true);
      return;
    }
    setMsg("family-form-msg", unlock
      ? "UTXOs unlocked. This wallet can spend this member's coins."
      : "UTXOs locked. This wallet will not spend this member's coins.", false);
    await loadFamily();
  }

  async function removeFamily(id) {
    if (!await confirmAction({
      icon: "person_remove",
      title: "Remove this family member?",
      body: "This only removes them from the family list. The address stays in Receive → Address book, and you can still export its private key. Their DogecoinWallet.org wallet keeps working if they already scanned the QR.",
      ok: "Remove",
      danger: true,
    })) return;
    const r = await api("/api/wallet/family?id=" + encodeURIComponent(id), { method: "DELETE" });
    if (!r.ok) {
      const body = await readBody(r);
      setMsg("family-form-msg", body.error || "Could not remove the member.", true);
      return;
    }
    await loadFamily();
  }

  let reportRows = [];
  let reportMeta = null;

  function inRange(tx, fromU, toU) {
    const t = Number(tx.time) || 0;
    if (t <= 0) return false;
    return t >= fromU && t < toU + 86400;
  }

  function reportKind(tx) {
    return String((tx && (tx.category || tx.tx_kind)) || "").toLowerCase();
  }

  function reportIsSend(tx) {
    const k = reportKind(tx);
    return k === "send" || k === "sent" || k === "sent_pq";
  }

  function reportIsReceive(tx) {
    const k = reportKind(tx);
    if (k === "change" || reportIsSend(tx)) return false;
    return k === "receive" || k === "received" || k === "received_pq" ||
      k === "mining" || k === "generate" || k === "immature" || k === "mining_immature";
  }

  function reportKindLabel(tx) {
    const role = String((tx && tx.pq_role) || "");
    if (role === "reveal") return "PQ Reveal";
    if (role === "send") return "PQ Send";
    const k = reportKind(tx);
    if (k === "send" || k === "sent") return "Sent";
    if (k === "sent_pq") return "PQ Send";
    if (k === "receive" || k === "received" || k === "received_pq") return "Received";
    if (k === "generate" || k === "mining") return "Mining";
    if (k === "immature" || k === "mining_immature") return "Mining (immature)";
    return String((tx && (tx.category || tx.tx_kind)) || "");
  }

  function reportKindClass(tx) {
    if (reportIsSend(tx)) return "report-kind report-kind-out";
    if (reportIsReceive(tx)) return "report-kind report-kind-in";
    return "report-kind";
  }

  function reportFee(tx) {
    if (!reportIsSend(tx)) return 0;
    const raw = tx && (tx.fee != null ? tx.fee : tx.fee_doge);
    const f = Number(raw);
    if (!isFinite(f) || f === 0) return 0;
    return Math.abs(f);
  }

  function excludeChangeRows(rows) {
    const sendIds = {};
    (rows || []).forEach((tx) => {
      if (reportIsSend(tx) && tx.txid) sendIds[String(tx.txid).toLowerCase()] = true;
    });
    return (rows || []).filter((tx) => {
      if (reportKind(tx) === "change") return false;
      if (reportIsReceive(tx) && tx.txid && sendIds[String(tx.txid).toLowerCase()]) return false;
      return true;
    });
  }

  async function loadReportTxs() {
    const items = [];
    let offset = 0;
    const limit = 100;
    for (let page = 0; page < 40; page++) {
      const r = await api("/api/wallet/txs?limit=" + limit + "&offset=" + offset + "&type=all");
      const body = await readBody(r);
      const rows = Array.isArray(body.items) ? body.items : [];
      rows.forEach((row) => items.push(row));
      offset += rows.length;
      const total = Number(body.total) || 0;
      if (!rows.length || rows.length < limit || (total && offset >= total) || body.deferred) break;
    }
    return items;
  }

  async function generateReport(ev) {
    if (ev) ev.preventDefault();
    const fromU = dateUnix($("report-from") && $("report-from").value);
    const toU = dateUnix($("report-to") && $("report-to").value);
    if (!fromU || !toU || toU < fromU) {
      setMsg("report-msg", "Pick a start date and an end date.", true);
      return;
    }
    setMsg("report-msg", "Building the report…", false);
    const all = await loadReportTxs();
    reportRows = excludeChangeRows(all.filter((tx) => inRange(tx, fromU, toU)));
    reportRows.sort((a, b) => (Number(a.time) || 0) - (Number(b.time) || 0));
    let inn = 0;
    let out = 0;
    let fees = 0;
    reportRows.forEach((tx) => {
      const amt = Math.abs(Number(tx.amount) || 0);
      if (reportIsSend(tx)) {
        out += amt;
        fees += reportFee(tx);
      } else if (reportIsReceive(tx)) inn += amt;
    });
    const net = inn - out - fees;
    const generatedUnix = Math.floor(Date.now() / 1000);
    const zone = reportZoneName();
    reportMeta = {
      from: ($("report-from") && $("report-from").value) || "",
      to: ($("report-to") && $("report-to").value) || "",
      fromLabel: fmtDay(fromU),
      toLabel: fmtDay(toU),
      generatedUnix: generatedUnix,
      generated: fmtStamp(generatedUnix),
      generatedISO: fmtStampISO(generatedUnix),
      zone: zone,
      offset: reportOffset(new Date(generatedUnix * 1000)),
      received: inn,
      sent: out,
      fees: fees,
      net: net,
      count: reportRows.length,
    };
    if ($("report-in")) $("report-in").textContent = doge(inn);
    if ($("report-out-amt")) $("report-out-amt").textContent = doge(out);
    if ($("report-fees")) $("report-fees").textContent = doge(fees);
    if ($("report-net")) {
      $("report-net").textContent = doge(net);
      $("report-net").classList.toggle("is-neg", net < 0);
      $("report-net").classList.toggle("is-pos", net > 0);
    }
    const range = $("report-range");
    if (range) range.textContent = reportMeta.fromLabel + " to " + reportMeta.toLabel;
    const gen = $("report-generated");
    if (gen) {
      gen.textContent = tr("pages.reports.generated", "Generated {when} · {zone}")
        .replace("{when}", reportMeta.generated)
        .replace("{zone}", zone);
    }
    const countEl = $("report-count");
    if (countEl) countEl.textContent = tr("pages.reports.count", reportRows.length + " transactions").replace("{n}", String(reportRows.length));
    const body = $("report-rows");
    if (body) {
      body.innerHTML = reportRows.length
        ? reportRows.map((tx) => reportRowHTML(tx, false)).join("")
        : '<tr><td class="report-empty" colspan="6">' + esc(tr("pages.reports.empty", "No wallet activity in that range.")) + "</td></tr>";
    }
    const wrap = $("report-out");
    if (wrap) wrap.hidden = false;
    setMsg("report-msg", tr("pages.reports.count", reportRows.length + " transactions").replace("{n}", String(reportRows.length)), false);
  }

  function reportRowHTML(tx, forPrint) {
    const fee = reportFee(tx);
    const feeTxt = reportIsSend(tx) ? (fee > 0 ? doge(fee) : " - ") : " - ";
    const amt = Number(tx.amount) || 0;
    const amtClass = amt < 0 ? "report-amt is-neg" : (amt > 0 ? "report-amt is-pos" : "report-amt");
    const txid = tx.txid || "";
    const txCell = forPrint
      ? esc(txid)
      : '<span class="report-txid" title="' + esc(txid) + '">' + esc(txid) + "</span>";
    return "<tr>" +
      '<td class="mono report-when">' + esc(fmtStamp(tx.time)) + "</td>" +
      '<td><span class="' + reportKindClass(tx) + '">' + esc(reportKindLabel(tx)) + "</span></td>" +
      '<td class="mono ' + amtClass + '">' + esc(doge(amt)) + "</td>" +
      '<td class="mono report-fee">' + esc(feeTxt) + "</td>" +
      '<td class="mono report-addr">' + esc(tx.address || "") + "</td>" +
      '<td class="mono report-tx">' + txCell + "</td></tr>";
  }

  function reportCSV() {
    const meta = reportMeta || {};
    const header = ["datetime", "timezone", "time_unix", "category", "amount_doge", "fee_doge", "spent_doge", "address", "txid"];
    const lines = reportRows.map((tx) => {
      const amt = reportNum(tx.amount);
      const fee = reportNum(reportFee(tx));
      const spent = reportIsSend(tx) ? reportNum(Math.abs(amt) + fee) : "";
      return [
        fmtStampISO(tx.time), meta.zone || reportZoneName(), Number(tx.time) || 0,
        reportKindLabel(tx), amt, fee || "", spent, tx.address || "", tx.txid || "",
      ].map(csvCell).join(",");
    });
    const summaryHeader = ["report", "from", "to", "generated_at", "timezone", "received_doge", "sent_doge", "fees_doge", "net_doge"];
    const summary = [
      "DogeGo wallet report", meta.fromLabel || "", meta.toLabel || "", meta.generatedISO || "",
      meta.zone || reportZoneName(), reportNum(meta.received), reportNum(meta.sent), reportNum(meta.fees), reportNum(meta.net),
    ].map(csvCell).join(",");
    return summaryHeader.join(",") + "\n" + summary + "\n\n" + header.join(",") + "\n" + lines.join("\n") + (lines.length ? "\n" : "");
  }

  function reportJSON() {
    const meta = reportMeta || {};
    const rows = reportRows.map((tx) => {
      const amt = reportNum(tx.amount);
      const fee = reportNum(reportFee(tx));
      return {
        datetime: fmtStampISO(tx.time),
        datetime_display: fmtStamp(tx.time),
        timezone: meta.zone || reportZoneName(),
        time_unix: Number(tx.time) || 0,
        category: reportKindLabel(tx),
        amount_doge: amt,
        fee_doge: fee,
        spent_doge: reportIsSend(tx) ? reportNum(Math.abs(amt) + fee) : 0,
        address: tx.address || "",
        txid: tx.txid || "",
      };
    });
    return JSON.stringify({
      title: "DogeGo wallet report",
      from: meta.from || "",
      to: meta.to || "",
      from_display: meta.fromLabel || "",
      to_display: meta.toLabel || "",
      generated_at: meta.generatedISO || "",
      generated_at_display: meta.generated || "",
      timezone: meta.zone || reportZoneName(),
      received_doge: reportNum(meta.received),
      sent_doge: reportNum(meta.sent),
      fees_doge: reportNum(meta.fees),
      net_doge: reportNum(meta.net),
      transactions: rows,
    }, null, 2);
  }

  function csvCell(v) {
    const s = v == null ? "" : String(v);
    if (/[",\n\r]/.test(s)) return '"' + s.replace(/"/g, '""') + '"';
    return s;
  }

  function download(name, mime, text) {
    const blob = new Blob([text], { type: mime });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(a.href);
  }

  function reportPrintHTML() {
    const meta = reportMeta || {};
    const rows = reportRows.length
      ? reportRows.map((tx) => reportRowHTML(tx, true)).join("")
      : '<tr><td colspan="6">No wallet activity in that range.</td></tr>';
    const css = [
      "@page{margin:14mm}",
      "body{margin:0;color:#1c1914;background:#fff;font-family:Segoe UI,system-ui,sans-serif}",
      ".sheet{padding:8px 4px 24px}",
      "header{display:flex;justify-content:space-between;gap:16px;align-items:flex-end;border-bottom:3px solid #c2a633;padding-bottom:12px;margin-bottom:16px}",
      "h1{margin:0;font-size:22px;letter-spacing:-0.02em}",
      ".brand{margin:0 0 4px;font-size:11px;font-weight:700;letter-spacing:0.14em;text-transform:uppercase;color:#8a7340}",
      ".range{margin:4px 0 0;font-size:15px;font-weight:650}",
      ".stamp{margin:4px 0 0;font-size:12px;color:#5c564c}",
      ".count{margin:0;font-size:13px;font-weight:700;color:#5c564c}",
      ".kpis{display:grid;grid-template-columns:repeat(4,1fr);gap:8px;margin:0 0 14px}",
      ".kpi{border:1px solid #e6e0d4;border-radius:10px;padding:10px 12px;background:#fbf8f1}",
      ".kpi span{display:block;font-size:11px;letter-spacing:0.04em;text-transform:uppercase;color:#6b6458}",
      ".kpi strong{display:block;margin-top:4px;font-size:16px;font-variant-numeric:tabular-nums}",
      ".note{margin:0 0 14px;font-size:12px;line-height:1.45;color:#5c564c}",
      "table{width:100%;border-collapse:collapse}",
      "th{text-align:left;font-size:11px;letter-spacing:0.04em;text-transform:uppercase;color:#6b6458;padding:8px;border-bottom:1px solid #d9d2c5}",
      "td{padding:8px;border-bottom:1px solid #eee8dc;font-size:12px;vertical-align:top}",
      "tr{break-inside:avoid}",
      ".mono{font-family:ui-monospace,Consolas,monospace;font-variant-numeric:tabular-nums}",
      ".is-neg{color:#9b2c2c}",
      ".is-pos{color:#1f6b3a}",
      ".report-kind{display:inline-block;padding:2px 8px;border-radius:999px;background:#f3efe6;font-size:11px;font-weight:700}",
      ".report-kind-in{background:#e7f6ec;color:#1f6b3a}",
      ".report-kind-out{background:#fdecec;color:#9b2c2c}",
      ".report-tx{word-break:break-all}",
    ].join("");
    return "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>DogeGo wallet report</title><style>" + css + "</style></head><body><div class=\"sheet\">" +
      "<header><div><p class=\"brand\">DogeGo</p><h1>Wallet report</h1>" +
      "<p class=\"range\">" + esc(meta.fromLabel || "") + " to " + esc(meta.toLabel || "") + "</p>" +
      "<p class=\"stamp\">Generated " + esc(meta.generated || "") + " · " + esc(meta.zone || "") + "</p></div>" +
      "<p class=\"count\">" + esc(String(meta.count || 0)) + " transactions</p></header>" +
      "<div class=\"kpis\">" +
      "<div class=\"kpi\"><span>Received</span><strong>" + esc(doge(meta.received || 0)) + "</strong></div>" +
      "<div class=\"kpi\"><span>Sent</span><strong>" + esc(doge(meta.sent || 0)) + "</strong></div>" +
      "<div class=\"kpi\"><span>Miner fees</span><strong>" + esc(doge(meta.fees || 0)) + "</strong></div>" +
      "<div class=\"kpi\"><span>Net</span><strong>" + esc(doge(meta.net || 0)) + "</strong></div></div>" +
      "<p class=\"note\">Sent is the amount sent to other addresses. Miner fees are a separate send cost and are subtracted from Net. Change from your own sends is not counted as received. Each time includes the local timezone offset. The zone name is " + esc(meta.zone || "") + ".</p>" +
      "<table><thead><tr><th>When</th><th>Type</th><th>Amount</th><th>Miner fee</th><th>Address</th><th>Transaction</th></tr></thead><tbody>" +
      rows + "</tbody></table></div></body></html>";
  }

  function printReportIframe(html) {
    let iframe = $("report-print-frame");
    if (!iframe) {
      iframe = document.createElement("iframe");
      iframe.id = "report-print-frame";
      iframe.setAttribute("title", "Printable report");
      iframe.style.cssText = "position:absolute;width:0;height:0;border:0;left:-9999px";
      document.body.appendChild(iframe);
    }
    const doc = iframe.contentWindow && iframe.contentWindow.document;
    if (!doc) {
      setMsg("report-msg", "Could not open a printable view.", true);
      return;
    }
    doc.open();
    doc.write(html);
    doc.close();
    iframe.contentWindow.focus();
    setTimeout(function () {
      try { iframe.contentWindow.print(); } catch (_) {}
    }, 50);
    setMsg("report-msg", "Opened the printable view.", false);
  }

  function printReport() {
    if (!$("report-out") || $("report-out").hidden) {
      setMsg("report-msg", "Generate a report first.", true);
      return;
    }
    const html = reportPrintHTML();
    const blob = new Blob([html], { type: "text/html;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const w = global.open(url, "dogego-report");
    if (w) {
      w.onload = function () {
        try { w.focus(); } catch (_) {}
      };
      setTimeout(function () {
        try { w.print(); } catch (_) {}
        setTimeout(function () { URL.revokeObjectURL(url); }, 120000);
      }, 250);
      setMsg("report-msg", "Opened a printable view.", false);
      return;
    }
    URL.revokeObjectURL(url);
    printReportIframe(html);
  }

  function msigKeyList() {
    return $("msig-key-list");
  }

  function collectMsigKeys() {
    const box = msigKeyList();
    if (!box) return [];
    return Array.from(box.querySelectorAll(".msig-key-input")).map((el) => el.value.trim()).filter(Boolean);
  }

  function syncMsigRequiredMax() {
    const n = $("msig-n");
    const count = Math.max(2, collectMsigKeys().length || 2);
    if (n) {
      n.max = String(Math.min(16, Math.max(count, Number(n.max) || 2)));
      if (Number(n.value) > Number(n.max)) n.value = n.max;
    }
    const hint = $("msig-key-count");
    if (hint) hint.textContent = collectMsigKeys().length + " keys · " + (n ? n.value : "1") + " required";
  }

  function addMsigKeyRow(value) {
    const box = msigKeyList();
    if (!box) return;
    const n = box.querySelectorAll(".msig-key-row").length + 1;
    const row = document.createElement("div");
    row.className = "msig-key-row";
    row.innerHTML =
      '<label class="msig-key-label">Key ' + n + "</label>" +
      '<input class="wallet-input-full mono msig-key-input" spellcheck="false" autocomplete="off" placeholder="02… or 03…" />' +
      '<button type="button" class="btn btn-ghost btn-sm msig-key-remove" title="Remove key">' +
      '<span class="material-icons-round" aria-hidden="true">close</span></button>';
    const input = row.querySelector(".msig-key-input");
    if (input && value) input.value = value;
    row.querySelector(".msig-key-remove").addEventListener("click", () => {
      if (box.querySelectorAll(".msig-key-row").length <= 2) {
        if (input) input.value = "";
        syncMsigRequiredMax();
        return;
      }
      row.remove();
      renumberMsigKeys();
      syncMsigRequiredMax();
    });
    if (input) input.addEventListener("input", syncMsigRequiredMax);
    box.appendChild(row);
    syncMsigRequiredMax();
  }

  function renumberMsigKeys() {
    const box = msigKeyList();
    if (!box) return;
    box.querySelectorAll(".msig-key-row").forEach((row, i) => {
      const lab = row.querySelector(".msig-key-label");
      if (lab) lab.textContent = "Key " + (i + 1);
    });
  }

  function resetMsigKeys(count) {
    const box = msigKeyList();
    if (!box) return;
    box.innerHTML = "";
    const n = Math.max(2, Math.min(16, count || 2));
    for (let i = 0; i < n; i++) addMsigKeyRow("");
  }

  function fillNextMsigKey(pubkey) {
    const box = msigKeyList();
    if (!box || !pubkey) return;
    const empty = Array.from(box.querySelectorAll(".msig-key-input")).find((el) => !el.value.trim());
    if (empty) {
      empty.value = pubkey;
      syncMsigRequiredMax();
      return;
    }
    if (box.querySelectorAll(".msig-key-row").length < 16) addMsigKeyRow(pubkey);
  }

  async function loadMultisig() {
    const box = $("msig-list");
    if (!box) return;
    let r;
    let rows;
    try {
      r = await api("/api/wallet/multisig");
      rows = await readBody(r);
    } catch (_) {
      box.innerHTML = '<p class="field-hint wallet-tool-msg-err">Could not reach the node. Wait until it is running and try again.</p>';
      return;
    }
    const list = Array.isArray(rows) ? rows : [];
    if (!list.length) {
      box.innerHTML = '<p class="field-hint">' + esc(tr("pages.multisig.empty", "No multisig addresses yet.")) + "</p>";
      return;
    }
    box.innerHTML = list.map((m) => {
      const open = foldIsOpen("msig", m.id);
      const need = (m.n_required != null ? m.n_required : "") + " of " + (m.m != null ? m.m : "");
      return '<article class="card wallet-card wallet-tool-card wallet-fold" data-msig-id="' + esc(m.id) + '">' +
      foldSum("msig", m.id, m.label, m.address, esc(need)) +
      '<div class="wallet-fold-body"' + (open ? "" : " hidden") + ">" +
      '<canvas class="wallet-tool-qr" id="msig-qr-' + esc(m.id) + '" data-qr-text="' + esc("dogecoin:" + (m.address || "")) + '" width="168" height="168" aria-hidden="true"></canvas>' +
      '<div class="wallet-tool-meta">' +
      '<div class="wallet-tool-actions">' +
      iconAct("send", "send", tr("pages.multisig.send", "Send to this address"), " btn-primary") +
      iconAct("content_copy", "copy-addr", tr("pages.multisig.copyAddr", "Copy address")) +
      iconAct("code", "copy-redeem", tr("pages.multisig.copyRedeem", "Copy redeem script")) +
      iconAct("delete", "remove", tr("pages.multisig.remove", "Remove from list"), " btn-ghost") +
      "</div></div></div></article>";
    }).join("");
    bindFold(box);
    paintOpenFolds(box);
    list.forEach((m) => {
      const card = box.querySelector('[data-msig-id="' + m.id + '"]');
      if (!card) return;
      card.addEventListener("click", (ev) => {
        const hit = ev.target && ev.target.closest ? ev.target.closest("[data-act]") : null;
        const act = hit && hit.getAttribute("data-act");
        if (act === "copy-addr") copyText(m.address).then(() => setMsg("msig-form-msg", tr("pages.checks.copied", "Copied."), false));
        if (act === "copy-redeem") copyText(m.redeem_hex).then(() => setMsg("msig-form-msg", tr("pages.checks.copied", "Copied."), false));
        if (act === "send") {
          location.hash = "send";
          setTimeout(() => {
            const el = $("send-to");
            if (!el) return;
            el.value = m.address;
            el.dispatchEvent(new Event("input", { bubbles: true }));
          }, 80);
        }
        if (act === "remove") removeMultisig(m.id);
      });
    });
  }

  async function removeMultisig(id) {
    if (!await confirmAction({
      icon: "delete",
      title: "Remove this multisig?",
      body: "The address stays watch-only, so coins sent there still show in the wallet. This only removes it from the list.",
      ok: "Remove",
      danger: true,
    })) return;
    const r = await api("/api/wallet/multisig?id=" + encodeURIComponent(id), { method: "DELETE" });
    if (!r.ok) {
      const body = await readBody(r);
      setMsg("msig-form-msg", body.error || "Could not remove it.", true);
      return;
    }
    await loadMultisig();
  }

  function bind() {
    const checkForm = $("check-form");
    if (checkForm && !checkForm.dataset.bound) {
      checkForm.dataset.bound = "1";
      checkForm.addEventListener("submit", (ev) => {
        ev.preventDefault();
        createCheck(false);
      });
    }
    const fundBtn = $("check-create-fund");
    if (fundBtn && !fundBtn.dataset.bound) {
      fundBtn.dataset.bound = "1";
      fundBtn.addEventListener("click", () => createCheck(true));
    }
    const familyForm = $("family-form");
    if (familyForm && !familyForm.dataset.bound) {
      familyForm.dataset.bound = "1";
      familyForm.addEventListener("submit", async (ev) => {
        ev.preventDefault();
        const name = ($("family-name") && $("family-name").value || "").trim();
        const res = await postJSON("/api/wallet/family", { name: name }, "Enter your wallet passphrase to add a family member.");
        if (!res.ok) {
          setMsg("family-form-msg", res.error, true);
          return;
        }
        rememberFamilyMember(res.data);
        await forceBackup(BACKUP_NOTE);
        setMsg("family-form-msg", "Member added. Show the QR when they are ready to scan it.", false);
        if ($("family-name")) $("family-name").value = "";
        await loadFamily();
      });
    }
    const reportForm = $("report-form");
    if (reportForm && !reportForm.dataset.bound) {
      reportForm.dataset.bound = "1";
      reportForm.addEventListener("submit", generateReport);
    }
    const csvBtn = $("report-csv");
    if (csvBtn && !csvBtn.dataset.bound) {
      csvBtn.dataset.bound = "1";
      csvBtn.addEventListener("click", () => download("dogego-report.csv", "text/csv", reportCSV()));
    }
    const jsonBtn = $("report-json");
    if (jsonBtn && !jsonBtn.dataset.bound) {
      jsonBtn.dataset.bound = "1";
      jsonBtn.addEventListener("click", () => download("dogego-report.json", "application/json", reportJSON()));
    }
    const printBtn = $("report-print");
    if (printBtn && !printBtn.dataset.bound) {
      printBtn.dataset.bound = "1";
      printBtn.addEventListener("click", printReport);
    }
    const msigForm = $("msig-form");
    if (msigForm && !msigForm.dataset.bound) {
      msigForm.dataset.bound = "1";
      msigForm.addEventListener("submit", async (ev) => {
        ev.preventDefault();
        const keys = collectMsigKeys();
        const n = Number($("msig-n") && $("msig-n").value) || 0;
        if (keys.length < 2) {
          setMsg("msig-form-msg", "Add at least two public keys.", true);
          return;
        }
        if (n < 1 || n > keys.length) {
          setMsg("msig-form-msg", "Required signatures must be between 1 and the number of keys.", true);
          return;
        }
        const res = await postJSON("/api/wallet/multisig", {
          label: ($("msig-label") && $("msig-label").value || "").trim(),
          n_required: n,
          pubkeys: keys,
        }, "Enter your wallet passphrase if this wallet is locked.");
        if (!res.ok) {
          setMsg("msig-form-msg", res.error, true);
          return;
        }
        await forceBackup(BACKUP_NOTE);
        setMsg("msig-form-msg", "Multisig address created. Download the backup before you fund it.", false);
        resetMsigKeys(2);
        await loadMultisig();
      });
    }
    const addKey = $("msig-add-key");
    if (addKey && !addKey.dataset.bound) {
      addKey.dataset.bound = "1";
      addKey.addEventListener("click", () => {
        if (msigKeyList() && msigKeyList().querySelectorAll(".msig-key-row").length >= 16) {
          setMsg("msig-form-msg", "Maximum 16 keys.", true);
          return;
        }
        addMsigKeyRow("");
      });
    }
    const req = $("msig-n");
    if (req && !req.dataset.bound) {
      req.dataset.bound = "1";
      req.addEventListener("input", syncMsigRequiredMax);
    }
    if (msigKeyList() && !msigKeyList().querySelector(".msig-key-row")) resetMsigKeys(2);
    const myKey = $("msig-mykey");
    if (myKey && !myKey.dataset.bound) {
      myKey.dataset.bound = "1";
      myKey.addEventListener("click", async () => {
        const res = await postJSON("/api/wallet/multisig/mykey", {}, "Enter your wallet passphrase to use a key from this wallet.");
        if (!res.ok || !res.data || !res.data.pubkey) {
          setMsg("msig-form-msg", (res.data && res.data.error) || res.error || "Could not read a key.", true);
          return;
        }
        fillNextMsigKey(res.data.pubkey);
        await forceBackup(BACKUP_NOTE);
        setMsg("msig-form-msg", "Added this wallet's key" + (res.data.path ? " on " + res.data.path : "") + (res.data.address ? " (" + res.data.address + ")." : "."), false);
      });
    }
  }

  function onTab(name) {
    if (name === "checks") loadChecks();
    if (name === "family") loadFamily();
    if (name === "multisig") loadMultisig();
  }

  function boot() {
    bindDialogOnce();
    bind();
    document.addEventListener("dogego:tab", (ev) => {
      const tab = ev.detail && ev.detail.tab;
      onTab(tab);
    });
    const hash = (location.hash || "").replace(/^#/, "");
    if (hash) onTab(hash);
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", boot);
  else boot();
})(typeof window !== "undefined" ? window : globalThis);
