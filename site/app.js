(() => {
  const VERSION = window.MONGO_GO_VERSION || "latest";
  const PRESETS = window.MONGO_GO_PRESETS || [];
  const I18N = window.MONGO_GO_I18N || { en: {}, zh: {} };

  let currentLang = navigator.language && navigator.language.toLowerCase().startsWith("zh") ? "zh" : "en";
  let wasmReady = false;
  let activePresetId = PRESETS.length ? PRESETS[0].id : "";
  let lastRawOutput = "";
  let debounceTimer = null;

  function t(key) {
    const raw = (I18N[currentLang] && I18N[currentLang][key]) || I18N.en[key] || key;
    return typeof raw === "string" ? raw.replace(/\{version\}/g, VERSION) : raw;
  }

  function el(tag, attrs, ...children) {
    const node = document.createElement(tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        if (k === "className") node.className = v;
        else if (k === "textContent") node.textContent = v;
        else node.setAttribute(k, v);
      }
    }
    for (const ch of children) {
      if (ch != null) node.append(ch);
    }
    return node;
  }

  window.MONGO_GO_APP = { t, el, VERSION, PRESETS, getLang: () => currentLang, setLang: (l) => { currentLang = l; }, isWasmReady: () => wasmReady, setWasmReady: (v) => { wasmReady = v; }, getActivePreset: () => activePresetId, setActivePreset: (id) => { activePresetId = id; }, getLastOutput: () => lastRawOutput, setLastOutput: (s) => { lastRawOutput = s; }, getTimer: () => debounceTimer, setTimer: (tm) => { debounceTimer = tm; } };
})();
