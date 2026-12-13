/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* Wallet file passphrase unlock (encryptwallet / walletpassphrase); separate from dashboard PIN. */
(function (global) {
  const DEFAULT_TIMEOUT = 600;
  let pendingResolve = null;
  let unlockedUntilSec = 0;

  function $(id) {
    return document.getElementById(id);
  }

  function hideUnlockErr(errEl) {
    if (!errEl) return;
    errEl.textContent = "";
    errEl.hidden = true;
    errEl.classList.remove("show");
  }

  function showUnlockErr(errEl, msg) {
    if (!errEl) return;
    errEl.textContent = msg;
    errEl.hidden = false;
    errEl.classList.add("show");
  }

  function tr(key, fallback) {
    if (global.DogeGoI18n && global.DogeGoI18n.t) {
      const s = global.DogeGoI18n.t(key);
      if (s && s !== key) return s;
    }
    return fallback;
  }

  function showOtpField(show) {
    const field = $("wallet-unlock-otp-field");
    if (field) field.hidden = !show;
  }

  async function refreshOtpField(wal) {
    if (wal && typeof wal.twofa_enabled === "boolean") {
      showOtpField(wal.twofa_enabled);
      return;
    }
    try {
      const r = await fetch("/api/wallet/2fa", { credentials: "same-origin", cache: "no-store" });
      const body = await r.json().catch(() => ({}));
      showOtpField(r.ok && body.enabled === true);
    } catch (_) {}
  }

  function closeModal(ok) {
    const modal = $("wallet-unlock-modal");
    if (modal) modal.hidden = true;
    const pass = $("wallet-unlock-pass");
    if (pass) pass.value = "";
    const otp = $("wallet-unlock-otp");
    if (otp) otp.value = "";
    hideUnlockErr($("wallet-unlock-err"));
    const fn = pendingResolve;
    pendingResolve = null;
    if (fn) fn(!!ok);
  }

  async function unlockRequest(passphrase, timeout, otp) {
    const payload = { passphrase: passphrase, timeout: timeout };
    if (otp) payload.otp = otp;
    const r = await fetch("/api/wallet/unlock", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "same-origin",
      cache: "no-store",
      body: JSON.stringify(payload),
    });
    const body = await r.json().catch(() => ({}));
    if (!r.ok) {
      const err = new Error(body.error || ("HTTP " + r.status));
      err.walletLocked = body.wallet_locked === true;
      err.twofaRequired = body.twofa_required === true;
      throw err;
    }
    if (body && body.unlocked === true) {
      const until = Number(body.unlocked_until) || 0;
      const hold = Number(timeout) > 0 ? Number(timeout) : 86400 * 365;
      unlockedUntilSec = until > 0 ? until : (Date.now() / 1000 + hold);
      try { sessionStorage.setItem("dogego_spend_unlock_until", String(unlockedUntilSec)); } catch (_) {}
    } else {
      unlockedUntilSec = 0;
      try { sessionStorage.removeItem("dogego_spend_unlock_until"); } catch (_) {}
    }
    if (typeof global.DogeGoApplyWalletUnlockState === "function") {
      global.DogeGoApplyWalletUnlockState(body);
    }
    return body;
  }

  async function lockWallet() {
    const r = await fetch("/api/wallet/lock", {
      method: "POST",
      credentials: "same-origin",
      cache: "no-store",
    });
    const body = await r.json().catch(() => ({}));
    if (!r.ok) {
      throw new Error(body.error || ("HTTP " + r.status));
    }
    unlockedUntilSec = 0;
    try { sessionStorage.removeItem("dogego_spend_unlock_until"); } catch (_) {}
    if (typeof global.DogeGoApplyWalletUnlockState === "function") {
      global.DogeGoApplyWalletUnlockState(body);
    }
    return body;
  }

  function bindUI() {
    $("wallet-unlock-cancel") && $("wallet-unlock-cancel").addEventListener("click", () => closeModal(false));
    $("wallet-unlock-backdrop") && $("wallet-unlock-backdrop").addEventListener("click", () => closeModal(false));
    $("wallet-unlock-go") && $("wallet-unlock-go").addEventListener("click", async () => {
      const passEl = $("wallet-unlock-pass");
      const errEl = $("wallet-unlock-err");
      const btn = $("wallet-unlock-go");
      const pass = passEl ? passEl.value : "";
      if (!pass) {
        showUnlockErr(errEl, "Enter your wallet passphrase.");
        return;
      }
      const timeoutEl = $("wallet-unlock-timeout");
      const timeout = timeoutEl ? parseInt(timeoutEl.value, 10) : DEFAULT_TIMEOUT;
      const otpField = $("wallet-unlock-otp-field");
      const otpEl = $("wallet-unlock-otp");
      const otp = otpEl && otpField && !otpField.hidden ? otpEl.value.trim() : "";
      if (otpField && !otpField.hidden && !otp) {
        showUnlockErr(errEl, tr("modals.walletOtpNeeded", "Enter the 6-digit code from your authenticator app."));
        otpEl && otpEl.focus();
        return;
      }
      if (btn) btn.disabled = true;
      try {
        await unlockRequest(pass, isFinite(timeout) && timeout >= 0 ? timeout : DEFAULT_TIMEOUT, otp);
        closeModal(true);
      } catch (e) {
        if (e.twofaRequired) {
          showOtpField(true);
          otpEl && otpEl.focus();
          showUnlockErr(errEl, tr("modals.walletOtpNeeded", "Enter the 6-digit code from your authenticator app."));
        } else {
          if (otpEl) otpEl.value = "";
          showUnlockErr(errEl, e.message || String(e));
        }
      } finally {
        if (btn) btn.disabled = false;
      }
    });
    ["wallet-unlock-pass", "wallet-unlock-otp"].forEach((id) => {
      $(id) && $(id).addEventListener("keydown", (e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          $("wallet-unlock-go") && $("wallet-unlock-go").click();
        }
      });
    });
  }

  function promptUnlock(opts) {
    opts = opts || {};
    if (pendingResolve) {
      return Promise.resolve(false);
    }
    const modal = $("wallet-unlock-modal");
    const msg = $("wallet-unlock-msg");
    const pass = $("wallet-unlock-pass");
    if (!modal) return Promise.resolve(false);
    if (msg) {
      msg.textContent = opts.message ||
        "Your wallet file is encrypted. Enter the passphrase to load spend keys (same as walletpassphrase in Core).";
    }
    if (pass) {
      pass.value = "";
      setTimeout(() => pass.focus(), 50);
    }
    hideUnlockErr($("wallet-unlock-err"));
    const otp = $("wallet-unlock-otp");
    if (otp) otp.value = "";
    showOtpField(false);
    refreshOtpField(opts.wallet);
    modal.hidden = false;
    return new Promise((resolve) => {
      pendingResolve = resolve;
    });
  }

  async function ensureUnlocked(opts) {
    const wal = opts && opts.wallet;
    if (!wal || wal.encrypted !== true || wal.unlocked === true) return true;
    return promptUnlock(opts);
  }

  function unlockedUntil() {
    if (unlockedUntilSec > Date.now() / 1000) return unlockedUntilSec;
    try {
      const stored = Number(sessionStorage.getItem("dogego_spend_unlock_until")) || 0;
      if (stored > Date.now() / 1000) {
        unlockedUntilSec = stored;
        return stored;
      }
    } catch (_) {}
    return unlockedUntilSec;
  }

  function clearUnlocked() {
    unlockedUntilSec = 0;
    try { sessionStorage.removeItem("dogego_spend_unlock_until"); } catch (_) {}
  }

  global.DogeGoWalletPassphrase = {
    bindUI,
    promptUnlock,
    ensureUnlocked,
    unlock: unlockRequest,
    lock: lockWallet,
    unlockedUntil,
    clearUnlocked,
    defaultTimeout: DEFAULT_TIMEOUT,
  };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", bindUI);
  } else {
    bindUI();
  }
})(typeof window !== "undefined" ? window : globalThis);
