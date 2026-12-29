"use strict";

const endpoint = document.getElementById("url");
endpoint.textContent = new URL("/mcp", location.origin).href;

const choices = document.getElementById("choices");
const panels = document.getElementById("examples");
const notice = document.getElementById("notice");
let dismiss;

for (const button of choices.querySelectorAll("button")) {
  button.addEventListener("click", () => {
    for (const choice of choices.children) {
      const active = choice === button;
      choice.setAttribute("aria-pressed", String(active));
      document.getElementById(choice.getAttribute("aria-controls")).hidden = !active;
    }
    notice.textContent = "";
  });
}
choices.hidden = false;

for (const button of document.querySelectorAll("[data-copy]")) {
  button.hidden = false;
  button.addEventListener("click", async () => {
    const url = button.dataset.copy === "url";
    const source = url ? endpoint : panels.querySelector(":scope > div:not([hidden]) .prompt");
    try {
      await navigator.clipboard.writeText(source.textContent);
      notice.textContent = url ? "接続先 URL をコピーしました" : "依頼文をコピーしました";
    } catch {
      const range = document.createRange();
      range.selectNodeContents(source);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      notice.textContent = "選択した文字を手動でコピーしてください";
    }
    clearTimeout(dismiss);
    dismiss = setTimeout(() => { notice.textContent = ""; }, 3200);
  });
}
