/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* Wallet 2FA (TOTP): send code prompt and Settings → Wallet enrollment card. */
(function (global) {
  let pendingResolve = null;

  function $(id) {
    return document.getElementById(id);
  }

  function tr(key, fallback) {
    if (global.DogeGoI18n && global.DogeGoI18n.t) {
      const s = global.DogeGoI18n.t(key);
      if (s && s !== key) return s;
    }
    return fallback;
  }

  function setErr(el, msg) {
    if (!el) return;
    el.textContent = msg || "";
    el.hidden = !msg;
    el.classList.toggle("show", !!msg);
  }

  function setMsg(msg, isErr) {
    const el = $("st-2fa-msg");
    if (!el) return;
    el.textContent = msg || "";
    el.classList.toggle("err-text", !!isErr);
  }

  async function postJSON(url, body) {
    const r = await fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "same-origin",
      cache: "no-store",
      body: JSON.stringify(body || {}),
    });
    const data = await r.json().catch(() => ({}));
    return { ok: r.ok, data: data };
  }

  /* ---- send / approval code prompt ---- */

  function closePrompt(code) {
    const modal = $("wallet-otp-modal");
    if (modal) modal.hidden = true;
    const input = $("wallet-otp-input");
    if (input) input.value = "";
    setErr($("wallet-otp-err"), "");
    const fn = pendingResolve;
    pendingResolve = null;
    if (fn) fn(code || null);
  }

  function promptCode(opts) {
    opts = opts || {};
    if (pendingResolve) return Promise.resolve(null);
    const modal = $("wallet-otp-modal");
    if (!modal) return Promise.resolve(null);
    const msg = $("wallet-otp-msg");
    if (msg) {
      msg.textContent = opts.message ||
        tr("modals.walletOtpSendLead", "This transaction is above your 2FA amount. Enter the code from your authenticator app.");
    }
    setErr($("wallet-otp-err"), opts.error || "");
    const input = $("wallet-otp-input");
    if (input) {
      input.value = "";
      setTimeout(() => input.focus(), 50);
    }
    modal.hidden = false;
    return new Promise((resolve) => {
      pendingResolve = resolve;
    });
  }

  function needsSendCode(wal, amount) {
    if (!wal || wal.twofa_enabled !== true) return false;
    const th = Number(wal.twofa_send_threshold);
    return isFinite(th) && th > 0 && Number(amount) > th;
  }

  /* ---- Settings card ---- */

  let lastStatus = null;

  function show(id, on) {
    const el = $(id);
    if (el) el.hidden = !on;
  }

  function renderStatus(st, errMsg) {
    lastStatus = st;
    const status = $("st-2fa-status");
    show("st-2fa-enroll", false);
    if (errMsg) {
      if (status) status.textContent = errMsg;
      show("st-2fa-begin", false);
      show("st-2fa-manage", false);
      return;
    }
    if (st && st.enabled) {
      if (status) {
        status.textContent = tr("settings.wallet2faOn", "2FA is on.") + " " +
          tr("settings.wallet2faOnDetail", "Transactions above {amount} DOGE need a code. Recovery codes left: {left}.")
            .replace("{amount}", String(st.send_threshold))
            .replace("{left}", String(st.recovery_codes_left || 0));
      }
      const th = $("st-2fa-manage-threshold");
      if (th && document.activeElement !== th) th.value = String(st.send_threshold);
      show("st-2fa-begin", false);
      show("st-2fa-manage", true);
    } else {
      if (status) status.textContent = tr("settings.wallet2faOff", "2FA is off.");
      show("st-2fa-begin", true);
      show("st-2fa-manage", false);
    }
  }

  async function refreshStatus() {
    if (!$("st-wallet-2fa")) return;
    try {
      const r = await fetch("/api/wallet/2fa", { credentials: "same-origin", cache: "no-store" });
      const data = await r.json().catch(() => ({}));
      if (!r.ok) {
        renderStatus(null, data.error || ("HTTP " + r.status));
        return;
      }
      renderStatus(data, "");
    } catch (e) {
      renderStatus(null, String(e && e.message || e));
    }
  }

  // Runs a wallet-unlocked action; prompts for the passphrase once if the wallet is locked.
  async function withUnlocked(fn) {
    let res = await fn();
    if (!res.ok && res.data && res.data.wallet_locked && global.DogeGoWalletPassphrase) {
      const ok = await global.DogeGoWalletPassphrase.promptUnlock({
        message: tr("settings.wallet2faUnlockLead", "Enter your wallet passphrase to change 2FA settings."),
      });
      if (!ok) return res;
      res = await fn();
    }
    return res;
  }

  async function beginEnroll() {
    setMsg("");
    const res = await withUnlocked(() => postJSON("/api/wallet/2fa/begin"));
    if (!res.ok) {
      setMsg(res.data.error || "Could not start 2FA setup.", true);
      return;
    }
    const secretEl = $("st-2fa-secret");
    if (secretEl) secretEl.textContent = res.data.secret || "";
    const th = $("st-2fa-enroll-threshold");
    if (th && res.data.send_threshold) th.value = String(res.data.send_threshold);
    const canvas = $("st-2fa-qr");
    if (canvas && global.QRCode && global.QRCode.toCanvas && res.data.otpauth_uri) {
      global.QRCode.toCanvas(canvas, res.data.otpauth_uri, {
        width: 200,
        margin: 1,
        color: { dark: "#1a1d21", light: "#ffffff" },
      }, () => {});
    }
    show("st-2fa-begin", false);
    show("st-2fa-enroll", true);
    const code = $("st-2fa-enroll-code");
    if (code) {
      code.value = "";
      code.focus();
    }
  }

  function clearEnroll() {
    const secretEl = $("st-2fa-secret");
    if (secretEl) secretEl.textContent = "";
    const canvas = $("st-2fa-qr");
    if (canvas && canvas.getContext) canvas.getContext("2d").clearRect(0, 0, canvas.width, canvas.height);
    const code = $("st-2fa-enroll-code");
    if (code) code.value = "";
  }

  async function confirmEnroll() {
    const code = ($("st-2fa-enroll-code") || {}).value || "";
    const th = parseFloat(($("st-2fa-enroll-threshold") || {}).value);
    if (!code.trim()) {
      setMsg(tr("modals.walletOtpNeeded", "Enter the 6-digit code from your authenticator app."), true);
      return;
    }
    if (!(th > 0)) {
      setMsg(tr("settings.wallet2faThresholdBad", "Enter a positive DOGE amount."), true);
      return;
    }
    const res = await withUnlocked(() => postJSON("/api/wallet/2fa/confirm", { code: code.trim(), send_threshold: th }));
    if (!res.ok) {
      setMsg(res.data.error || "Could not turn on 2FA.", true);
      return;
    }
    clearEnroll();
    show("st-2fa-enroll", false);
    const codesEl = $("st-2fa-recovery-codes");
    if (codesEl) codesEl.textContent = (res.data.recovery_codes || []).join("\n");
    show("st-2fa-recovery", true);
    setMsg(tr("settings.wallet2faEnabledMsg", "2FA is on. Unlock and large sends now need a code."));
    renderStatus(res.data, "");
    show("st-2fa-manage", false);
    applyWalletSnap(res.data);
  }

  function applyWalletSnap(st) {
    if (typeof global.DogeGoApplyWallet2FAState === "function" && st) {
      global.DogeGoApplyWallet2FAState({
        twofa_enabled: st.enabled === true,
        twofa_send_threshold: st.enabled ? st.send_threshold : undefined,
      });
    }
  }

  async function saveThreshold() {
    const code = ($("st-2fa-manage-code") || {}).value || "";
    const th = parseFloat(($("st-2fa-manage-threshold") || {}).value);
    if (!code.trim()) {
      setMsg(tr("modals.walletOtpNeeded", "Enter the 6-digit code from your authenticator app."), true);
      return;
    }
    if (!(th > 0)) {
      setMsg(tr("settings.wallet2faThresholdBad", "Enter a positive DOGE amount."), true);
      return;
    }
    const res = await postJSON("/api/wallet/2fa/threshold", { code: code.trim(), send_threshold: th });
    const codeEl = $("st-2fa-manage-code");
    if (codeEl) codeEl.value = "";
    if (!res.ok) {
      setMsg(res.data.error || "Could not save.", true);
      return;
    }
    setMsg(tr("settings.wallet2faThresholdSaved", "Saved."));
    renderStatus(res.data, "");
    applyWalletSnap(res.data);
  }

  async function disable2FA() {
    const code = ($("st-2fa-manage-code") || {}).value || "";
    if (!code.trim()) {
      setMsg(tr("modals.walletOtpNeeded", "Enter the 6-digit code from your authenticator app."), true);
      return;
    }
    const res = await withUnlocked(() => postJSON("/api/wallet/2fa/disable", { code: code.trim() }));
    const codeEl = $("st-2fa-manage-code");
    if (codeEl) codeEl.value = "";
    if (!res.ok) {
      setMsg(res.data.error || "Could not turn off 2FA.", true);
      return;
    }
    setMsg(tr("settings.wallet2faDisabledMsg", "2FA is off."));
    renderStatus(res.data, "");
    applyWalletSnap(res.data);
  }

  function bindUI() {
    $("wallet-otp-cancel") && $("wallet-otp-cancel").addEventListener("click", () => closePrompt(null));
    $("wallet-otp-backdrop") && $("wallet-otp-backdrop").addEventListener("click", () => closePrompt(null));
    $("wallet-otp-go") && $("wallet-otp-go").addEventListener("click", () => {
      const v = (($("wallet-otp-input") || {}).value || "").trim();
      if (!v) {
        setErr($("wallet-otp-err"), tr("modals.walletOtpNeeded", "Enter the 6-digit code from your authenticator app."));
        return;
      }
      closePrompt(v);
    });
    $("wallet-otp-input") && $("wallet-otp-input").addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        $("wallet-otp-go") && $("wallet-otp-go").click();
      }
    });

    const card = $("st-wallet-2fa");
    if (!card) return;
    card.addEventListener("toggle", () => {
      if (card.open) void refreshStatus();
    });
    $("st-2fa-begin") && $("st-2fa-begin").addEventListener("click", () => void beginEnroll());
    $("st-2fa-confirm") && $("st-2fa-confirm").addEventListener("click", () => void confirmEnroll());
    $("st-2fa-enroll-cancel") && $("st-2fa-enroll-cancel").addEventListener("click", () => {
      clearEnroll();
      show("st-2fa-enroll", false);
      show("st-2fa-begin", true);
    });
    $("st-2fa-recovery-copy") && $("st-2fa-recovery-copy").addEventListener("click", () => {
      const txt = ($("st-2fa-recovery-codes") || {}).textContent || "";
      if (navigator.clipboard && txt) void navigator.clipboard.writeText(txt);
    });
    $("st-2fa-recovery-done") && $("st-2fa-recovery-done").addEventListener("click", () => {
      const codesEl = $("st-2fa-recovery-codes");
      if (codesEl) codesEl.textContent = "";
      show("st-2fa-recovery", false);
      renderStatus(lastStatus, "");
    });
    $("st-2fa-threshold-save") && $("st-2fa-threshold-save").addEventListener("click", () => void saveThreshold());
    $("st-2fa-disable") && $("st-2fa-disable").addEventListener("click", () => void disable2FA());
  }

  global.DogeGoWallet2FA = {
    promptCode,
    needsSendCode,
    refreshStatus,
  };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", bindUI);
  } else {
    bindUI();
  }
})(typeof window !== "undefined" ? window : globalThis);
