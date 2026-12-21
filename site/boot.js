(() => {
  const APP = window.MONGO_GO_APP;
  if (!APP) return;

  function getInstallCmd(os) {
    const repo = APP.repoUrl ? APP.repoUrl("") : "";
    const modPath = repo.replace(/^https?:\/\//, "");
    const ver = APP.VERSION || "latest";
    if (os === "release") return ver === "latest" ? "gh release download -R wgzhao/mongo-go" : "gh release download " + ver + " -R wgzhao/mongo-go";
    if (os === "source") return "git clone " + repo + " && cd mongo-go && make build";
    return "go install " + modPath + "/cmd/mongo-go@" + ver;
  }

  let activeOs = "go";

  function renderHeroCopy() {
    const titleEl = document.getElementById("hero-title");
    const subEl = document.getElementById("hero-subtitle");
    const lang = APP.getLang();
    if (titleEl) {
      titleEl.textContent = "";
      if (lang === "zh") {
        titleEl.append(
          APP.el("span", { className: "hero-title-main" },
            "用 ",
            APP.el("span", { className: "text-gradient hero-nowrap", textContent: "原生 SQL" }),
            " 驾驭 MongoDB"
          ),
          APP.el("span", { className: "hero-tagline" },
            "零 Node.js",
            APP.el("span", { className: "hero-dot", "aria-hidden": "true", textContent: "·" }),
            "单二进制",
            APP.el("span", { className: "hero-dot", "aria-hidden": "true", textContent: "·" }),
            "即开即用"
          )
        );
      } else {
        titleEl.append(
          APP.el("span", { className: "hero-title-main" },
            "Query MongoDB with ",
            APP.el("span", { className: "text-gradient hero-nowrap", textContent: "Native SQL" })
          ),
          APP.el("span", { className: "hero-tagline" },
            "Zero Node.js",
            APP.el("span", { className: "hero-dot", "aria-hidden": "true", textContent: "·" }),
            "Single Binary"
          )
        );
      }
    }
    if (subEl) {
      subEl.textContent = "";
      if (lang === "zh") {
        subEl.append(
          "纯 Go 打造的轻量级 ",
          APP.el("code", { textContent: "mongosh" }),
          " 兼容终端，内置支持 CTE、子查询、",
          APP.el("code", { textContent: "UNNEST" }),
          " 与 ",
          APP.el("code", { textContent: "UPSERT" }),
          " 的零依赖 SQL 引擎，毫秒级冷启动。"
        );
      } else {
        subEl.append(
          "A lightweight ",
          APP.el("code", { textContent: "mongosh" }),
          "-compatible CLI written in pure Go with a built-in SQL engine supporting CTEs, subqueries, ",
          APP.el("code", { textContent: "UNNEST" }),
          ", ",
          APP.el("code", { textContent: "UPSERT" }),
          ", and instant cold starts."
        );
      }
    }
  }

  function applyI18n() {
    const lang = APP.getLang();
    document.documentElement.lang = lang === "zh" ? "zh-CN" : "en";
    const toggle = document.getElementById("lang-toggle");
    if (toggle) toggle.textContent = lang === "zh" ? "EN" : "中文";
    document.querySelectorAll("[data-i18n]").forEach((node) => {
      const key = node.getAttribute("data-i18n");
      if (key) node.textContent = APP.t(key);
    });
    renderHeroCopy();
    if (APP.playground) {
      const statusEl = document.getElementById("wasm-status");
      const mode = APP.isWasmReady()
        ? "ready"
        : (statusEl && statusEl.classList.contains("fallback") ? "fallback" : "loading");
      APP.playground.renderPresets();
      APP.playground.setWasmStatus(mode);
    }
  }

  function bindCopy(btnId, getText) {
    const btn = document.getElementById(btnId);
    if (!btn) return;
    btn.addEventListener("click", async () => {
      const text = getText();
      if (!text || !navigator.clipboard) return;
      try {
        await navigator.clipboard.writeText(text);
        btn.textContent = APP.t("common.copied");
        btn.classList.add("copied");
        setTimeout(() => {
          btn.textContent = APP.t("common.copy");
          btn.classList.remove("copied");
        }, 1600);
      } catch {
        // Ignore clipboard errors in restricted contexts.
      }
    });
  }

  function mountPage() {
    const main = document.getElementById("page-main");
    if (!main) return;
    main.textContent = "";
    if (APP.buildTopSections) {
      for (const sec of APP.buildTopSections()) main.append(sec);
    }
    if (APP.buildBottomSections) {
      for (const sec of APP.buildBottomSections()) main.append(sec);
    }

    const pillEl = document.getElementById("version-pill");
    if (pillEl && APP.VERSION) pillEl.textContent = APP.VERSION;

    const cmdEl = document.getElementById("install-cmd");
    if (cmdEl) cmdEl.textContent = getInstallCmd(activeOs);

    document.querySelectorAll(".install-tab").forEach((tab) => {
      tab.addEventListener("click", () => {
        activeOs = tab.getAttribute("data-os") || "go";
        document.querySelectorAll(".install-tab").forEach((tNode) => {
          const isAct = tNode === tab;
          tNode.classList.toggle("active", isAct);
          tNode.setAttribute("aria-selected", String(isAct));
        });
        if (cmdEl) cmdEl.textContent = getInstallCmd(activeOs);
      });
    });

    bindCopy("copy-install", () => getInstallCmd(activeOs));
    bindCopy("copy-output", () => APP.getLastOutput());

    const langBtn = document.getElementById("lang-toggle");
    if (langBtn) {
      langBtn.addEventListener("click", () => {
        APP.setLang(APP.getLang() === "zh" ? "en" : "zh");
        applyI18n();
      });
    }

    const runBtn = document.getElementById("run-btn");
    if (runBtn) runBtn.addEventListener("click", () => APP.playground.compileCurrent());

    const sqlInput = document.getElementById("sql-input");
    if (sqlInput) {
      sqlInput.addEventListener("input", () => {
        clearTimeout(APP.getTimer());
        APP.setTimer(setTimeout(() => APP.playground.compileCurrent(), 180));
      });
      sqlInput.addEventListener("keydown", (e) => {
        if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
          e.preventDefault();
          APP.playground.compileCurrent();
        } else if (e.key === "Tab") {
          e.preventDefault();
          const start = sqlInput.selectionStart;
          const end = sqlInput.selectionEnd;
          sqlInput.value = sqlInput.value.slice(0, start) + "  " + sqlInput.value.slice(end);
          sqlInput.selectionStart = sqlInput.selectionEnd = start + 2;
        }
      });
    }

    applyI18n();
    if (APP.PRESETS.length) APP.playground.selectPreset(APP.PRESETS[0].id);

    if (typeof window.loadMongoGoWasm === "function") {
      window.loadMongoGoWasm(
        () => {
          APP.setWasmReady(true);
          APP.playground.setWasmStatus("ready");
          APP.playground.compileCurrent();
        },
        () => {
          APP.setWasmReady(false);
          APP.playground.setWasmStatus("fallback");
          APP.playground.compileCurrent();
        }
      );
    }
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", mountPage);
  } else {
    mountPage();
  }
})();
