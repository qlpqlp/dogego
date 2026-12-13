/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
/* Modern choice cards + toggle helpers (dashboard + setup wizard). */
(function (global) {
  var delegateBound = false;

  function syncChoiceCardsFor(target) {
    if (!target || !target.id) return;
    document.querySelectorAll('.choice-cards[data-target="' + target.id + '"]').forEach(function (grid) {
      var v = String(target.value || "");
      grid.querySelectorAll(".choice-card").forEach(function (c) {
        var on = c.getAttribute("data-value") === v;
        c.classList.toggle("selected", on);
        c.setAttribute("aria-selected", on ? "true" : "false");
      });
    });
  }

  function activateChoiceCard(card) {
    if (!card) return;
    var grid = card.closest(".choice-cards[data-target]");
    if (!grid) return;
    var targetId = grid.getAttribute("data-target");
    var target = document.getElementById(targetId);
    if (!target) return;
    var v = card.getAttribute("data-value");
    if (v == null) return;
    target.value = v;
    syncChoiceCardsFor(target);
    target.dispatchEvent(new Event("change", { bubbles: true }));
  }

  function bindChoiceCardDelegation() {
    if (delegateBound) return;
    delegateBound = true;
    document.addEventListener("click", function (e) {
      var card = e.target.closest && e.target.closest(".choice-cards[data-target] .choice-card");
      if (!card) return;
      e.preventDefault();
      activateChoiceCard(card);
    });
    document.addEventListener("keydown", function (e) {
      if (e.key !== "Enter" && e.key !== " ") return;
      var card = e.target.closest && e.target.closest(".choice-cards[data-target] .choice-card");
      if (!card) return;
      e.preventDefault();
      activateChoiceCard(card);
    });
  }

  function bindChoiceCards() {
    bindChoiceCardDelegation();
    document.querySelectorAll(".choice-cards[data-target]").forEach(function (grid) {
      var targetId = grid.getAttribute("data-target");
      var target = document.getElementById(targetId);
      if (target) syncChoiceCardsFor(target);
    });
  }

  function enhanceToggles(root) {
    (root || document).querySelectorAll('input[type="checkbox"]').forEach(function (el) {
      if (el.getAttribute("role") !== "switch") el.setAttribute("role", "switch");
    });
    (root || document).querySelectorAll('.seg-control input[type="radio"]').forEach(function (el) {
      if (!el.id && el.name) {
        el.id = el.name + "-" + el.value;
      }
    });
  }

  // Native file / folder picker. Browsers never expose absolute paths, so the
  // node opens the OS dialog (Explorer / Finder / zenity) and returns the path.
  // Usage: <input data-pick="folder|file" data-pick-start="datadir"
  //        data-pick-filter-name="Core wallet" data-pick-filter="wallet.dat;*.dat">
  var pickAvailable = null; // null = unknown, true/false after the probe
  var pickProbe = null;

  function pickT(key, fallback) {
    var i18n = global.DogeGoI18n;
    if (i18n && typeof i18n.t === "function") {
      var s = i18n.t(key);
      if (s && s !== key) return s;
    }
    return fallback;
  }

  function probePick() {
    if (pickProbe) return pickProbe;
    pickProbe = fetch("/api/pick", { cache: "no-store", credentials: "same-origin" })
      .then(function (r) { return r.ok ? r.json() : { available: false }; })
      .then(function (j) { pickAvailable = !!(j && j.available); return pickAvailable; })
      .catch(function () { pickAvailable = false; return false; });
    return pickProbe;
  }

  function pickTitleFor(input, kind) {
    var explicit = input.getAttribute("data-pick-title");
    if (explicit) return explicit;
    var label = input.id ? document.querySelector('label[for="' + input.id + '"]') : null;
    if (label) {
      var text = "";
      label.childNodes.forEach(function (n) { if (n.nodeType === 3) text += n.textContent; });
      text = text.replace(/\s+/g, " ").trim();
      if (text) return text;
    }
    return kind === "folder" ? pickT("common.pickFolder", "Choose a folder") : pickT("common.pickFile", "Choose a file");
  }

  function openPicker(input, btn) {
    var kind = input.getAttribute("data-pick") === "file" ? "file" : "folder";
    var body = {
      kind: kind,
      title: pickTitleFor(input, kind),
      start: (input.value || "").trim() || input.getAttribute("data-pick-start") || "",
      filter_name: input.getAttribute("data-pick-filter-name") || "",
      filter_pattern: input.getAttribute("data-pick-filter") || "",
    };
    btn.disabled = true;
    btn.classList.add("is-busy");
    return fetch("/api/pick", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
      .then(function (r) {
        if (r.status === 501) { pickAvailable = false; hidePickButtons(); return null; }
        return r.json().catch(function () { return null; });
      })
      .then(function (j) {
        if (j && j.ok && j.path) {
          input.value = j.path;
          input.dispatchEvent(new Event("input", { bubbles: true }));
          input.dispatchEvent(new Event("change", { bubbles: true }));
          input.focus();
        }
      })
      .catch(function () {})
      .then(function () {
        btn.disabled = false;
        btn.classList.remove("is-busy");
      });
  }

  function hidePickButtons() {
    document.querySelectorAll(".path-pick-row").forEach(function (row) {
      row.classList.add("path-pick-unavailable");
    });
  }

  function labelPickButton(btn) {
    var span = btn.querySelector("span[data-i18n]");
    if (span) span.textContent = pickT("common.browse", "Browse");
    btn.title = pickT("common.browseTitle", "Open the system file dialog");
  }

  function enhancePickers(root) {
    var inputs = (root || document).querySelectorAll("input[data-pick]");
    if (!inputs.length) return;
    inputs.forEach(function (input) {
      if (input.parentElement && input.parentElement.classList.contains("path-pick-row")) return;
      var row = document.createElement("div");
      row.className = "path-pick-row";
      if (pickAvailable === false) row.classList.add("path-pick-unavailable");
      input.parentNode.insertBefore(row, input);
      row.appendChild(input);
      var btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn btn-sm pick-btn";
      var icon = document.createElement("span");
      icon.className = "material-icons-round";
      icon.setAttribute("aria-hidden", "true");
      icon.textContent = input.getAttribute("data-pick") === "file" ? "file_open" : "folder_open";
      var text = document.createElement("span");
      text.setAttribute("data-i18n", "common.browse");
      text.textContent = "Browse";
      btn.appendChild(icon);
      btn.appendChild(document.createTextNode(" "));
      btn.appendChild(text);
      labelPickButton(btn);
      btn.addEventListener("click", function () {
        if (input.disabled) return;
        openPicker(input, btn);
      });
      row.appendChild(btn);
    });
    probePick().then(function (ok) { if (!ok) hidePickButtons(); });
  }

  document.addEventListener("dogego:locale", function () {
    document.querySelectorAll(".pick-btn").forEach(labelPickButton);
  });

  function init(root) {
    bindChoiceCards();
    enhanceToggles(root);
    enhancePickers(root);
  }

  global.DogeGoPick = {
    enhance: enhancePickers,
    open: openPicker,
  };

  global.DogeGoControls = {
    init: init,
    enhancePickers: enhancePickers,
    bindChoiceCards: bindChoiceCards,
    syncChoiceCardsFor: syncChoiceCardsFor,
    syncChoiceCard: function (id) {
      var t = document.getElementById(id);
      if (t) syncChoiceCardsFor(t);
    },
  };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(); });
  } else {
    init();
  }
})(window);
