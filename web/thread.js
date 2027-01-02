// localStorage is scoped to this origin. Use the server's thread ID so
// pagination and reply anchors do not create separate preferences.
(() => {
  const field = document.getElementById("reply-name");
  if (!field) return;
  const key = "threadpaste:reply-name:" + field.dataset.thread;
  const hint = document.getElementById("name-hint");
  const forget = document.getElementById("forget-name");
  const notice = "名前は入力時にブラウザーに保存し、同じドメインのこのスレッドだけで使います。";

  function restore() {
    try {
      const saved = localStorage.getItem(key);
      forget.hidden = !saved;
      hint.textContent = notice;
      // A rejected submission can contain an intentionally blank name.
      if (!field.form.querySelector(".error")) {
        field.value = saved && saved.length <= field.maxLength ? saved : "";
      }
    } catch {
      hint.textContent = "このブラウザーでは名前の記憶を利用できません。";
    }
  }

  function remember() {
    const name = field.value.trim();
    try {
      if (name) localStorage.setItem(key, name);
      else localStorage.removeItem(key);
      forget.hidden = !name;
      if (hint.textContent !== notice) hint.textContent = notice;
    } catch {
      hint.textContent = name ? "名前を記憶できませんでした。" : "記憶した名前を消去できませんでした。";
    }
  }

  restore();
  field.addEventListener("input", event => {
    if (!event.isComposing) remember();
  });
  field.addEventListener("compositionend", remember);
  forget.addEventListener("click", () => {
    field.value = "";
    remember();
    field.focus();
  });
  window.addEventListener("pageshow", event => {
    if (event.persisted) restore();
  });
})();

// Unfinished comments stay in the page. Without scripts the reply links work.
document.addEventListener("click", event => {
  const link = event.target.closest("a.respond");
  const draft = document.querySelector("#write textarea");
  if (!link || !draft || event.defaultPrevented || event.button !== 0 ||
      event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  const number = new URL(link.href).searchParams.get("to");
  if (!/^[1-9][0-9]*$/.test(number)) return;
  event.preventDefault();
  const hint = document.getElementById("reply-hint");
  const prefix = draft.value && !draft.value.endsWith("\n") ? "\n" : "";
  const ref = prefix + ">>" + number + "\n";
  const end = draft.value.length;
  if (end + ref.length > draft.maxLength) {
    hint.textContent = "文字数の上限を超えるため、返信番号を追加できません。";
  } else {
    hint.textContent = "";
    draft.setRangeText(ref, end, end, "end");
  }
  draft.focus({preventScroll:true});
  draft.scrollTop = draft.scrollHeight;
  draft.scrollIntoView({block:"center"});
});

// Ordinary form submission works without JavaScript. Where available, direct
// that same POST into a local frame so unsent comments never leave the page.
(() => {
  const form = document.getElementById("show-image");
  if (!form || !window.ResizeObserver) return;
  form.addEventListener("submit", event => {
    const button = event.submitter;
    if (!button || button.name !== "image") return;
    const block = button.closest(".picture");
    const hint = block.querySelector(".field-hint");
    const existing = block.querySelector("iframe");
    if (existing) {
      event.preventDefault();
      existing.remove();
      button.textContent = "画像を表示";
      button.setAttribute("aria-expanded", "false");
      hint.textContent = "表示すると、この配信元に接続します。";
      return;
    }
    const frame = document.createElement("iframe");
    frame.name = "show-" + block.id;
    frame.title = block.querySelector(".caption")?.textContent || "外部画像";
    frame.height = "1";
    frame.className = "image-frame";
    block.querySelector(".image-top").after(frame);
    frame.addEventListener("load", () => {
      if (!frame.isConnected) return;
      const image = frame.contentDocument?.querySelector("img.external");
      if (!image?.naturalWidth) {
        frame.remove();
        hint.textContent = "画像を読み込めませんでした。URLや配信元の埋め込み制限をご確認ください。";
        button.textContent = "画像を表示";
        button.setAttribute("aria-expanded", "false");
        return;
      }
      hint.textContent = "";
      const resize = new ResizeObserver(() => {
        const scale = Math.min(1, frame.clientWidth / image.naturalWidth);
        frame.height = String(Math.ceil(scale * image.naturalHeight));
      });
      resize.observe(frame);
      button.addEventListener("click", () => resize.disconnect(), {once:true});
    }, {once:true});
    const url = new URL(button.formAction);
    url.searchParams.set("view", "inline");
    url.hash = "";
    button.formAction = url.href;
    button.formTarget = frame.name;
    button.textContent = "画像を隠す";
    button.setAttribute("aria-expanded", "true");
    hint.textContent = "読み込み中…";
  });
})();
