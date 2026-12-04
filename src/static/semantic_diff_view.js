// SPDX-License-Identifier: Apache-2.0
// Bilingual (DE / EN) Side-by-Side Semantic Refactoring Diff Preview (Zero-CDN, Zero-innerHTML).
(function (global) {
  "use strict";

  function renderSemanticDiffCard(container, diffReport, lang) {
    const dom = global.LocalCodeDOMSafe;
    if (!container || !dom || !diffReport) return;
    dom.clearNode(container);
    const isDE = String(lang || "de").toLowerCase().indexOf("de") === 0;
    const title = isDE
      ? "Semantische Refactoring-Vorschau"
      : "Semantic Refactoring Preview";
    const complexityLabel = isDE
      ? "Kognitive Komplexität: "
      : "Cognitive Complexity: ";
    const callersLabel = isDE
      ? "Aktualisierte Referenzen: "
      : "Updated References: ";

    const header = dom.createEl("div", { className: "lc-semantic-diff-header" }, [
      dom.createEl("strong", { text: title + " — " + (diffReport.target_symbol || "") }),
      dom.createEl("span", {
        className: "lc-semantic-diff-badge",
        text:
          complexityLabel +
          String(diffReport.before_cognitive_complexity || 0) +
          " -> " +
          String(diffReport.after_cognitive_complexity || 0) +
          " | " +
          callersLabel +
          String(diffReport.references_updated || 0),
      }),
    ]);

    const summary = dom.createEl("p", {
      className: "lc-semantic-diff-summary",
      text: isDE
        ? diffReport.summary_de || diffReport.summary_en || ""
        : diffReport.summary_en || diffReport.summary_de || "",
    });

    container.appendChild(dom.createEl("section", { className: "lc-semantic-diff-card" }, [header, summary]));
  }

  global.LocalCodeSemanticDiff = { renderSemanticDiffCard: renderSemanticDiffCard };
})(typeof window !== "undefined" ? window : globalThis);
