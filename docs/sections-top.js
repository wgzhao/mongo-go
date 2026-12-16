(() => {
  const APP = window.MONGO_GO_APP;
  if (!APP) return;
  const el = APP.el;

  function repoUrl(suffix) {
    const link = document.querySelector(".nav-actions a");
    const base = link ? link.href.replace(/\/$/, "") : "";
    return base + suffix;
  }

  function buildHero() {
    return el("section", { className: "hero" },
      el("div", { className: "container hero-inner" },
        el("div", { className: "hero-badge" },
          el("span", { className: "dot-green", "aria-hidden": "true" }),
          el("span", { "data-i18n": "hero.badge", textContent: APP.t("hero.badge") })
        ),
        el("h1", { className: "hero-title", id: "hero-title" }),
        el("p", { className: "hero-subtitle", id: "hero-subtitle" }),
        el("div", { className: "hero-cta" },
          el("a", { href: "#playground", className: "btn-primary", "data-i18n": "hero.tryPlayground", textContent: APP.t("hero.tryPlayground") }),
          el("a", {
            href: repoUrl(APP.VERSION && APP.VERSION !== "latest" ? "/releases/tag/" + APP.VERSION : "/releases/latest"),
            target: "_blank",
            rel: "noopener",
            className: "btn-secondary",
            "data-i18n": "hero.download",
            textContent: APP.t("hero.download"),
          })
        ),
        el("div", { className: "quick-install" },
          el("div", { className: "install-tabs", role: "tablist" },
            el("button", { type: "button", className: "install-tab active", "data-os": "go", role: "tab", "aria-selected": "true", textContent: "Go Install" }),
            el("button", { type: "button", className: "install-tab", "data-os": "release", role: "tab", "aria-selected": "false", textContent: "GitHub Release" }),
            el("button", { type: "button", className: "install-tab", "data-os": "source", role: "tab", "aria-selected": "false", textContent: "Build from Source" })
          ),
          el("div", { className: "install-cmd-row" },
            el("code", { id: "install-cmd" }),
            el("button", { type: "button", id: "copy-install", className: "copy-btn", "data-i18n": "common.copy", textContent: APP.t("common.copy") })
          )
        )
      )
    );
  }

  function buildPlayground() {
    return el("section", { id: "playground", className: "section" },
      el("div", { className: "container" },
        el("div", { className: "section-header" },
          el("div", null,
            el("p", { className: "eyebrow", "data-i18n": "playground.eyebrow", textContent: APP.t("playground.eyebrow") }),
            el("h2", { className: "section-title", "data-i18n": "playground.title", textContent: APP.t("playground.title") }),
            el("p", { className: "section-desc", "data-i18n": "playground.desc", textContent: APP.t("playground.desc") })
          ),
          el("div", { id: "wasm-status", className: "wasm-status" },
            el("span", { className: "status-dot", "aria-hidden": "true" }),
            el("span", { id: "wasm-status-text", "data-i18n": "playground.statusLoading", textContent: APP.t("playground.statusLoading") })
          )
        ),
        el("div", { id: "preset-bar", className: "preset-bar", role: "group", "aria-label": "SQL Presets" }),
        el("div", { className: "playground-grid" },
          el("div", { className: "terminal-pane" },
            el("div", { className: "pane-header" },
              el("div", { className: "pane-title" },
                el("span", { className: "traffic-dots", "aria-hidden": "true" }, el("span"), el("span"), el("span")),
                el("span", { className: "pane-label", textContent: "SQL Input" })
              ),
              el("div", { className: "pane-meta" },
                el("span", { className: "kbd-hint", textContent: "Cmd/Ctrl + Enter" }),
                el("button", { type: "button", id: "run-btn", className: "btn-run", "data-i18n": "playground.compile", textContent: APP.t("playground.compile") })
              )
            ),
            el("textarea", { id: "sql-input", className: "sql-editor", spellcheck: "false", "aria-label": "SQL Input" })
          ),
          el("div", { className: "terminal-pane" },
            el("div", { className: "pane-header" },
              el("div", { className: "pane-title" },
                el("span", { className: "pane-label", "data-i18n": "playground.outputLabel", textContent: APP.t("playground.outputLabel") })
              ),
              el("div", { className: "pane-meta" },
                el("span", { id: "kind-badge", className: "kind-badge", textContent: "aggregate" }),
                el("span", { id: "compile-time", className: "compile-time" }),
                el("button", { type: "button", id: "copy-output", className: "copy-btn small", "data-i18n": "common.copy", textContent: APP.t("common.copy") })
              )
            ),
            el("div", { id: "warn-banner", className: "banner banner-warn hidden" }),
            el("div", { id: "error-banner", className: "banner banner-error hidden" }),
            el("pre", { id: "explain-output", className: "explain-code" })
          )
        )
      )
    );
  }

  APP.repoUrl = repoUrl;
  APP.buildTopSections = () => [buildHero(), buildPlayground()];
})();
