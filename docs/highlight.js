window.renderHighlightedMongo = function (container, text) {
  container.textContent = "";
  const tokenRe = /(\/\/[^\n]*|\bdb\.[A-Za-z0-9_]+\.(?:aggregate|find|insertOne|insertMany|updateOne|updateMany|deleteMany|bulkWrite)\b|"(?:\\.|[^"\\])*"(?=\s*:)|"(?:\\.|[^"\\])*"|\b(?:true|false|null)\b|-?\d+(?:\.\d+)?\b)/g;
  let lastIndex = 0;
  let match;
  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      container.append(text.slice(lastIndex, match.index));
    }
    const tok = match[0];
    const span = document.createElement("span");
    if (tok.startsWith("//")) {
      span.className = "tok-comment";
    } else if (tok.startsWith("db.")) {
      span.className = "tok-method";
    } else if (tok.startsWith('"')) {
      const after = text.slice(match.index + tok.length);
      if (/^\s*:/.test(after)) {
        span.className = tok.startsWith('"$') ? "tok-op" : "tok-key";
      } else {
        span.className = "tok-str";
      }
    } else if (tok === "true" || tok === "false" || tok === "null") {
      span.className = "tok-bool";
    } else {
      span.className = "tok-num";
    }
    span.textContent = tok;
    container.append(span);
    lastIndex = match.index + tok.length;
  }
  if (lastIndex < text.length) {
    container.append(text.slice(lastIndex));
  }
};
