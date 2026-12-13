(() => {
  const APP = window.MONGO_GO_APP;
  if (!APP) return;

  function renderPresets() {
    const bar = document.getElementById("preset-bar");
    if (!bar) return;
    bar.textContent = "";
    const lang = APP.getLang();
    const active = APP.getActivePreset();
    for (const p of APP.PRESETS) {
      const btn = APP.el("button", {
        type: "button",
        className: "preset-btn" + (p.id === active ? " active" : ""),
        textContent: lang === "zh" ? p.labelZh : p.labelEn,
      });
      btn.addEventListener("click", () => selectPreset(p.id));
      bar.append(btn);
    }
  }

  function showBanners(warnings, errorMsg, stage) {
    const warnEl = document.getElementById("warn-banner");
    const errEl = document.getElementById("error-banner");
    if (warnEl) {
      if (warnings && warnings.length) {
        warnEl.textContent = "Warning: " + warnings.join(" | ");
        warnEl.classList.remove("hidden");
      } else {
        warnEl.textContent = "";
        warnEl.classList.add("hidden");
      }
    }
    if (errEl) {
      if (errorMsg) {
        errEl.textContent = (stage ? "[" + stage + "] " : "") + errorMsg;
        errEl.classList.remove("hidden");
      } else {
        errEl.textContent = "";
        errEl.classList.add("hidden");
      }
    }
  }

  function applyResult(res, elapsedMs) {
    const badge = document.getElementById("kind-badge");
    const timeEl = document.getElementById("compile-time");
    const outEl = document.getElementById("explain-output");

    if (timeEl) {
      timeEl.textContent = elapsedMs != null ? elapsedMs.toFixed(1) + " ms" : "";
    }

    if (res.ok) {
      if (badge) {
        badge.textContent = res.kind || "plan";
        badge.classList.remove("kind-error");
      }
      showBanners(res.warnings, "", "");
      const text = res.output || "";
      APP.setLastOutput(text);
      if (outEl) window.renderHighlightedMongo(outEl, text);
    } else {
      if (badge) {
        badge.textContent = res.stage || "error";
        badge.classList.add("kind-error");
      }
      showBanners(res.warnings, res.error || "Unknown error", res.stage);
      APP.setLastOutput("");
      if (outEl) outEl.textContent = "";
    }
  }

  function compileCurrent() {
    const inputEl = document.getElementById("sql-input");
    if (!inputEl) return;
    const src = inputEl.value.trim();
    if (!src) {
      applyResult({ ok: true, kind: "idle", output: "// Enter a SQL query to inspect its MongoDB execution plan." }, null);
      return;
    }

    if (APP.isWasmReady() && typeof window.mongoGoExplain === "function") {
      const t0 = performance.now();
      const raw = window.mongoGoExplain(src);
      const dt = performance.now() - t0;
      try {
        applyResult(JSON.parse(raw), dt);
      } catch (e) {
        applyResult({ ok: false, stage: "runtime", error: String(e) }, dt);
      }
      return;
    }

    const matched = APP.PRESETS.find((p) => p.sql.trim() === src);
    if (matched) {
      applyResult(matched.fallback, null);
    } else {
      applyResult({
        ok: false,
        stage: "preview",
        error: APP.t("playground.fallbackHint"),
      }, null);
    }
  }

  function selectPreset(id) {
    const preset = APP.PRESETS.find((p) => p.id === id);
    if (!preset) return;
    APP.setActivePreset(id);
    const inputEl = document.getElementById("sql-input");
    if (inputEl) inputEl.value = preset.sql;
    renderPresets();
    compileCurrent();
  }

  function setWasmStatus(state) {
    const pill = document.getElementById("wasm-status");
    const txt = document.getElementById("wasm-status-text");
    if (!pill || !txt) return;
    pill.classList.remove("ready", "fallback");
    if (state === "ready") {
      pill.classList.add("ready");
      txt.textContent = APP.t("playground.statusReady");
    } else if (state === "fallback") {
      pill.classList.add("fallback");
      txt.textContent = APP.t("playground.statusFallback");
    } else {
      txt.textContent = APP.t("playground.statusLoading");
    }
  }

  APP.playground = { renderPresets, compileCurrent, selectPreset, setWasmStatus };
})();
