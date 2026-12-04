// SPDX-License-Identifier: Apache-2.0
// Air-gapped, Zero-innerHTML safe DOM helper for LocalCode UI components.
(function (global) {
  "use strict";

  function clearNode(node) {
    if (!node) return;
    while (node.firstChild) {
      node.removeChild(node.firstChild);
    }
  }

  function createEl(tag, attrs, children) {
    const el = document.createElement(tag);
    if (attrs && typeof attrs === "object") {
      Object.keys(attrs).forEach(function (key) {
        const val = attrs[key];
        if (val === undefined || val === null) return;
        if (key === "className") {
          el.className = String(val);
        } else if (key === "text") {
          el.textContent = String(val);
        } else if (key.indexOf("on") === 0 && typeof val === "function") {
          el.addEventListener(key.slice(2).toLowerCase(), val);
        } else {
          el.setAttribute(key, String(val));
        }
      });
    }
    if (Array.isArray(children)) {
      children.forEach(function (child) {
        if (child === undefined || child === null) return;
        if (typeof child === "string" || typeof child === "number") {
          el.appendChild(document.createTextNode(String(child)));
        } else if (child instanceof Node) {
          el.appendChild(child);
        }
      });
    }
    return el;
  }

  global.LocalCodeDOMSafe = { clearNode: clearNode, createEl: createEl };
})(typeof window !== "undefined" ? window : globalThis);
