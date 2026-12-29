"use strict";
(() => {
  const area = document.querySelector(".app-option");
  const button = document.getElementById("install");
  const installed = document.getElementById("installed");
  const help = document.getElementById("install-help");
  if (!area || !window.isSecureContext) return;
  const standalone = matchMedia("(display-mode: standalone)");
  let pending;
  let confirmed = false;
  function confirmInstall() {
    confirmed = true;
    pending = null;
    button.hidden = true;
    installed.hidden = false;
    if (help.open) help.close();
  }
  function checkInstall() {
    if (standalone.matches || navigator.standalone) confirmInstall();
  }
  checkInstall();
  standalone.addEventListener("change", checkInstall);
  window.addEventListener("appinstalled", confirmInstall);
  window.addEventListener("beforeinstallprompt", event => {
    event.preventDefault();
    if (!confirmed) pending = event;
  });
  area.hidden = false;
  button.addEventListener("click", async () => {
    if (confirmed || button.disabled) return;
    const prompt = pending;
    pending = null;
    if (!prompt) return help.showModal();
    button.disabled = true;
    try {
      await prompt.prompt();
    } catch {
      if (!confirmed) help.showModal();
    } finally {
      button.disabled = false;
    }
  });
  function checkRelatedApps() {
    if (confirmed || !navigator.getInstalledRelatedApps) return;
    navigator.getInstalledRelatedApps().then(apps => {
      if (apps.some(app => app.platform === "webapp" &&
          app.url === location.origin + "/manifest.webmanifest")) confirmInstall();
    }).catch(() => {});
  }
  checkRelatedApps();
  window.addEventListener("focus", checkRelatedApps);
  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register("/sw.js", {updateViaCache: "none"}).catch(() => {});
  }
})();
