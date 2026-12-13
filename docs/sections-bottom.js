(() => {
  const APP = window.MONGO_GO_APP;
  if (!APP) return;
  const el = APP.el;

  const FEATURES = [
    { key: "sql", icon: "SQL", accent: true },
    { key: "binary", icon: "17M", accent: false },
    { key: "mongosh", icon: "JS", accent: false },
    { key: "export", icon: "CSV", accent: false },
    { key: "profiles", icon: "ENV", accent: false },
    { key: "repl", icon: ">_", accent: false },
  ];

  const COMPARE_ROWS = ["r1", "r2", "r3", "r4", "r5", "r6"];

  function buildFeatures() {
    const cards = FEATURES.map((f) =>
      el("article", { className: f.accent ? "card card-accent" : "card" },
        el("div", { className: "card-icon", textContent: f.icon }),
        el("h3", { "data-i18n": "features." + f.key + ".title", textContent: APP.t("features." + f.key + ".title") }),
        el("p", { "data-i18n": "features." + f.key + ".desc", textContent: APP.t("features." + f.key + ".desc") })
      )
    );
    return el("section", { id: "features", className: "section" },
      el("div", { className: "container" },
        el("div", { className: "section-header centered" },
          el("p", { className: "eyebrow", "data-i18n": "features.eyebrow", textContent: APP.t("features.eyebrow") }),
          el("h2", { className: "section-title", "data-i18n": "features.title", textContent: APP.t("features.title") })
        ),
        el("div", { className: "bento-grid" }, ...cards)
      )
    );
  }

  function buildCompare() {
    const rows = COMPARE_ROWS.map((r) =>
      el("tr", null,
        el("td", { "data-i18n": "compare." + r + ".k", textContent: APP.t("compare." + r + ".k") }),
        el("td", { className: "col-highlight", "data-i18n": "compare." + r + ".v1", textContent: APP.t("compare." + r + ".v1") }),
        el("td", { "data-i18n": "compare." + r + ".v2", textContent: APP.t("compare." + r + ".v2") }),
        el("td", { "data-i18n": "compare." + r + ".v3", textContent: APP.t("compare." + r + ".v3") })
      )
    );
    return el("section", { id: "compare", className: "section" },
      el("div", { className: "container" },
        el("div", { className: "section-header centered" },
          el("p", { className: "eyebrow", "data-i18n": "compare.eyebrow", textContent: APP.t("compare.eyebrow") }),
          el("h2", { className: "section-title", "data-i18n": "compare.title", textContent: APP.t("compare.title") })
        ),
        el("div", { className: "table-wrap" },
          el("table", { className: "compare-table" },
            el("thead", null,
              el("tr", null,
                el("th", { "data-i18n": "compare.dim", textContent: APP.t("compare.dim") }),
                el("th", { className: "col-highlight", textContent: "mongo-go" }),
                el("th", { "data-i18n": "compare.mongosh", textContent: APP.t("compare.mongosh") }),
                el("th", { "data-i18n": "compare.gui", textContent: APP.t("compare.gui") })
              )
            ),
            el("tbody", null, ...rows)
          )
        )
      )
    );
  }

  function buildInstall() {
    const snippet1 = [
      "$ mongo-go mongodb://localhost:27017/shop --save-profile local",
      "$ mongo-go --profile local --connect-timeout 5s --slow-query 200ms",
      "rs0 [primary] shop> \\timing on",
    ].join("\n");

    const snippet2 = [
      "rs0 [primary] shop> \\format table",
      "rs0 [primary] shop> SELECT region, COUNT(*) AS cnt, SUM(amount) AS total",
      "  -> FROM orders WHERE status = 'paid' GROUP BY region ORDER BY total DESC;",
      "rs0 [primary] shop> \\format csv",
      "rs0 [primary] shop> \\out paid_orders.csv",
    ].join("\n");

    return el("section", { id: "install", className: "section" },
      el("div", { className: "container" },
        el("div", { className: "section-header centered" },
          el("p", { className: "eyebrow", "data-i18n": "install.eyebrow", textContent: APP.t("install.eyebrow") }),
          el("h2", { className: "section-title", "data-i18n": "install.title", textContent: APP.t("install.title") })
        ),
        el("div", { className: "quickstart-grid" },
          el("div", { className: "terminal-pane" },
            el("div", { className: "pane-header" },
              el("span", { className: "pane-label", "data-i18n": "install.card1", textContent: APP.t("install.card1") })
            ),
            el("pre", { className: "code-block", textContent: snippet1 })
          ),
          el("div", { className: "terminal-pane" },
            el("div", { className: "pane-header" },
              el("span", { className: "pane-label", "data-i18n": "install.card2", textContent: APP.t("install.card2") })
            ),
            el("pre", { className: "code-block", textContent: snippet2 })
          )
        )
      )
    );
  }

  function buildFooter() {
    return el("footer", { className: "footer" },
      el("div", { className: "container footer-inner" },
        el("div", null,
          el("strong", { textContent: "mongo-go" }),
          el("span", { className: "footer-sep", textContent: "·" }),
          el("span", { "data-i18n": "footer.license", textContent: APP.t("footer.license") })
        ),
        el("div", { className: "footer-links" },
          el("a", { href: APP.repoUrl(""), target: "_blank", rel: "noopener", textContent: "GitHub" }),
          el("a", { href: APP.repoUrl("/releases"), target: "_blank", rel: "noopener", "data-i18n": "footer.releases", textContent: APP.t("footer.releases") }),
          el("a", { href: APP.repoUrl("/blob/master/CHANGELOG.md"), target: "_blank", rel: "noopener", textContent: "CHANGELOG" })
        )
      )
    );
  }

  APP.buildBottomSections = () => [buildFeatures(), buildCompare(), buildInstall(), buildFooter()];
})();
