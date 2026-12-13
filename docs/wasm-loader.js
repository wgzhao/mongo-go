window.loadMongoGoWasm = async function (onReady, onFallback) {
  try {
    if (typeof window.Go !== "function") {
      throw new Error("Go WASM runtime unavailable");
    }
    const go = new window.Go();
    window.__onMongoGoWasmReady = onReady;
    const resp = await fetch("wasm/sql.wasm");
    if (!resp.ok) throw new Error("sql.wasm not found");
    const bytes = await resp.arrayBuffer();
    const result = await WebAssembly.instantiate(bytes, go.importObject);
    go.run(result.instance);
  } catch {
    onFallback();
  }
};
