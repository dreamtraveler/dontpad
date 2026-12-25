const $ = id => document.getElementById(id);
const root = document.documentElement;
const name = decodeURIComponent(location.pathname).replace(/^\/|\/$/g, "");
const urlFor = path => "/" + path.split("/").map(encodeURIComponent).join("/");
root.dataset.screen = name ? "editor" : "home";
try { root.dataset.theme = localStorage.theme || "light"; } catch {}

document.addEventListener("DOMContentLoaded", () => {
  function setTheme(dark) {
    root.dataset.theme = dark ? "dark" : "light";
    $("theme").querySelector("use").setAttribute("href", "/_/icons.svg#" + (dark ? "sun" : "moon"));
    $("theme").title = dark ? "切换浅色模式" : "切换深色模式";
    $("theme").setAttribute("aria-label", $("theme").title);
  }
  setTheme(root.dataset.theme === "dark");
  $("theme").onclick = () => {
    setTheme(root.dataset.theme !== "dark");
    try { localStorage.theme = root.dataset.theme; } catch {}
  };
  $("help").onclick = () => $("guide").showModal();
  document.querySelectorAll("[data-close]").forEach(b => b.onclick = () => b.closest("dialog").close());
  document.querySelectorAll("dialog").forEach(d => d.onclick = e => {
    if (e.target === d && !d.matches(":hover")) d.close();
  });
  if (name) initEditor();
  else initHome();
});

function setupForm(form, input, prefix = "") {
  input.oninput = () => input.setCustomValidity("");
  form.onsubmit = e => {
    e.preventDefault();
    const path = prefix + input.value.trim().replace(/^\/+|\/+$/g, "");
    const size = str => new TextEncoder().encode(str).length;
    const invalid = /^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)|[\x00-\x1f\x7f\\:*?"<>|]|\.$|\.zip$/i;
    if (size(path) > 512 || /^(_|uploads)(\/|$)/.test(path) || path.split("/").some(
      part => !part || size(part) > 128 || part.trim() !== part || invalid.test(part))) {
      input.setCustomValidity("请换一个简短的页面名称，例如 项目/会议");
      input.reportValidity();
      return;
    }
    location.assign(urlFor(path));
  };
}

function initHome() {
  $("host").textContent = location.host + "/";
  setupForm($("open"), $("name"));
  $("random").onclick = () => {
    const bytes = crypto.getRandomValues(new Uint8Array(8));
    $("name").value = Array.from(bytes, x => x.toString(16).padStart(2, "0")).join("");
    $("name").setCustomValidity("");
    $("name").select();
  };
}

let toastTimer;
function toast(message) {
  $("toast").textContent = message;
  $("toast").hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => $("toast").hidden = true, 2200);
}

async function copyLink() {
  const url = location.origin + ($("attachment").hidden ? "" : "/uploads") + urlFor(name);
  try {
    await navigator.clipboard.writeText(url);
  } catch {
    // The Clipboard API is usually unavailable on plain HTTP in a LAN.
    const field = document.createElement("textarea");
    field.value = url;
    document.body.append(field);
    field.select();
    let ok = false;
    try { ok = document.execCommand("copy"); } catch {}
    field.remove();
    if (!ok) return prompt("复制页面链接", url);
  }
  toast("链接已复制");
}

function setupUploads(refresh) {
  const panel = $("pages"), folders = $("folders"), picker = $("files");
  const button = $("upload"), message = $("upload-status");
  function expand(open) {
    panel.hidden = !open;
    folders.setAttribute("aria-expanded", String(open));
  }
  folders.onclick = () => expand(panel.hidden);
  async function upload(files) {
    if (!files.length || button.disabled) return;
    expand(true);
    button.disabled = true;
    message.classList.remove("error");
    const errors = [];
    for (const [i, file] of files.entries()) {
      message.textContent = "正在上传 " + (i + 1) + "/" + files.length + " · " + file.name;
      if (file.size > 32 * 1024 * 1024) {
        errors.push(file.name + " 超过 32 MiB");
        continue;
      }
      try {
        const url = "/_/upload" + urlFor(name) + "?name=" + encodeURIComponent(file.name);
        const res = await fetch(url, {method: "POST", body: file, signal: AbortSignal.timeout(120000)});
        if (!res.ok) errors.push(file.name + " · " + (await res.text()).trim());
      } catch {
        errors.push(file.name + " 上传失败，请检查网络");
      }
    }
    button.disabled = false;
    message.classList.toggle("error", errors.length > 0);
    const count = files.length - errors.length;
    message.textContent = errors.join("\n");
    if (count) {
      toast("已上传 " + count + " 个文件");
      refresh();
    }
  }
  button.onclick = () => picker.click();
  picker.onchange = () => {
    upload(Array.from(picker.files));
    picker.value = "";
  };
  // Only accept files over the subpage controls. Keep normal text dragging intact.
  function overPanel(e) {
    return !button.disabled && e.target.closest?.("#folders, #pages");
  }
  window.addEventListener("dragover", e => {
    if (!e.dataTransfer.types.includes("Files")) return;
    e.preventDefault();
    const active = !!overPanel(e);
    if (active) expand(true);
    panel.classList.toggle("dragging", active);
    e.dataTransfer.dropEffect = active ? "copy" : "none";
  });
  window.addEventListener("dragleave", e => {
    if (!e.relatedTarget) panel.classList.remove("dragging");
  });
  window.addEventListener("drop", e => {
    if (!e.dataTransfer.types.includes("Files")) return;
    e.preventDefault();
    panel.classList.remove("dragging");
    if (overPanel(e)) upload(Array.from(e.dataTransfer.files));
  });
}

function initEditor() {
  const text = $("text");
  const api = "/_/page" + urlFor(name);
  document.title = name + " · Dontpad";
  $("copy").onclick = copyLink;
  $("download").href = urlFor(name) + ".zip";
  const parts = name.split("/");
  parts.forEach((part, i) => {
    const el = document.createElement(i === parts.length - 1 ? "strong" : "a");
    if (el.tagName === "A") el.href = urlFor(parts.slice(0, i + 1).join("/"));
    el.textContent = el.title = part;
    $("crumbs").append(el);
  });
  $("crumbs").scrollLeft = $("crumbs").scrollWidth;
  setupForm($("new-child"), $("child"), name + "/");
  setupUploads(sync);
  let childList;
  function showChildren(children, files = []) {
    const key = JSON.stringify([children, files]);
    if (key === childList) return;
    childList = key;
    function item(child, file) {
      const link = document.createElement("a");
      link.href = (file ? "/uploads" : "") + urlFor(name + "/" + child);
      if (file) {
        link.download = child;
        link.setAttribute("aria-label", "下载 " + child);
      }
      const icon = file ? "download" : "document";
      link.innerHTML = '<svg><use href="/_/icons.svg#' + icon + '"/></svg><span></span>';
      link.lastElementChild.textContent = child;
      return link;
    }
    $("children").replaceChildren(...children.map(c => item(c, false)), ...files.map(f => item(f, true)));
  }

  const narrow = matchMedia("(max-width: 700px)");
  const workspace = $("workspace");
  let previewTimer, previewRequest, retryPreview = false;
  function updatePreview() {
    clearTimeout(previewTimer);
    previewRequest?.abort();
    retryPreview = false;
    $("count").textContent = text.value.length + " 字符";
    if (workspace.dataset.mode === "edit") return;
    const output = $("preview");
    if (!text.value) {
      output.replaceChildren();
      return;
    }
    previewTimer = setTimeout(async () => {
      if (new Blob([text.value]).size > 1048576) {
        output.textContent = "内容超过 1 MiB";
        return;
      }
      const controller = previewRequest = new AbortController();
      try {
        const response = await fetch("/_/preview", {method: "POST", body: text.value, signal: controller.signal});
        const html = await response.text();
        if (controller.signal.aborted) return;
        if (response.ok) output.innerHTML = html;
        else output.textContent = response.status === 413 ? "内容超过 1 MiB" : "预览暂不可用";
      } catch {
        if (controller.signal.aborted) return;
        retryPreview = true;
        output.textContent = "无法连接到预览服务";
      }
    }, 160);
  }
  function changeMode(mode) {
    workspace.dataset.mode = mode;
    for (const b of $("modes").children) b.setAttribute("aria-pressed", String(b.dataset.mode === mode));
    updatePreview();
  }
  changeMode(narrow.matches ? "edit" : "split");
  narrow.onchange = () => {
    if (narrow.matches && workspace.dataset.mode === "split") changeMode("edit");
  };
  for (const b of $("modes").children) b.onclick = () => changeMode(b.dataset.mode);

  let version, dirty = false, busy = false, composing = false, other, saveTimer;
  function status(message, state = "") {
    $("status").textContent = message;
    $("status").dataset.state = state;
  }
  function applyPage(page) {
    version = page.version;
    text.value = page.text;
    text.disabled = false;
    dirty = false;
    updatePreview();
  }
  function compare() {
    $("local").value = text.value;
    $("remote").value = other.text;
    $("versions").showModal();
  }
  $("compare").onclick = compare;
  function resolve(keepLocal) {
    $("versions").close();
    $("conflict").hidden = true;
    if (keepLocal) version = other.version;
    else applyPage(other);
    other = null;
    sync();
  }
  $("keep").onclick = () => resolve(true);
  $("accept").onclick = () => resolve(false);

  // Serialize polls and saves. A poll started before a keystroke must never replace that edit.
  async function sync() {
    if (busy || composing || other || workspace.hidden) return;
    busy = true;
    const saving = dirty;
    const value = text.value;
    const query = version === undefined ? "" : "?version=" + version;
    if (saving) status("保存中", "pending");
    try {
      const options = {signal: AbortSignal.timeout(15000)};
      if (saving) {
        const size = new Blob([value]).size;
        if (size > 1048576) return status("超过 1 MiB，未保存", "error");
        Object.assign(options, {method: "PUT", body: value, keepalive: size < 64000});
      }
      const res = await fetch(api + query, options);
      if (res.status === 413) return status("超过 1 MiB，未保存", "error");
      if (!res.ok && res.status !== 409) throw new Error();
      const page = await res.json();
      if (page.file) {
        if (dirty) return status("同名附件已存在，请复制内容到其他页面", "error");
        workspace.hidden = $("download").hidden = $("status").hidden = true;
        $("file-link").href = "/uploads" + urlFor(name);
        $("attachment").hidden = false;
        return;
      }
      showChildren(page.children, page.files);
      if (res.status === 409) {
        other = page;
        $("conflict").hidden = false;
        status("版本冲突", "error");
        compare();
        return;
      }
      if (saving) {
        version = page.version;
        dirty = value !== text.value;
      } else if (!dirty && !composing && page.version !== version) {
        applyPage(page);
      }
      if (retryPreview) updatePreview();
      status(dirty ? "等待保存" : "已同步", dirty ? "pending" : "");
    } catch {
      status(dirty ? "未保存，正在重试" : "连接中断，正在重试", "error");
    } finally {
      busy = false;
    }
  }

  function changed() {
    dirty = true;
    if (!other) status("等待保存", "pending");
    updatePreview();
    clearTimeout(saveTimer);
    saveTimer = setTimeout(sync, 500);
  }
  text.oninput = changed;
  text.oncompositionstart = () => composing = true;
  text.oncompositionend = () => composing = false;
  function format(type) {
    if (text.disabled) return;
    if (workspace.dataset.mode === "preview") changeMode("edit");
    text.focus();
    const [prefix, suffix = ""] = {
      heading: ["## "], list: ["- "], bold: ["**", "**"], italic: ["*", "*"],
      code: ["`", "`"], link: ["[", "](https://)"]
    }[type];
    let start = text.selectionStart;
    const end = text.selectionEnd;
    if (!suffix) start = text.value.slice(0, start).lastIndexOf("\n") + 1;
    const selected = text.value.slice(start, end);
    text.setRangeText(prefix + selected + suffix, start, end);
    text.setSelectionRange(start + prefix.length, end + prefix.length);
    changed();
  }
  for (const b of $("format").children) b.onclick = () => format(b.dataset.format);
  document.addEventListener("keydown", e => {
    if (!(e.ctrlKey || e.metaKey)) return;
    const key = e.key.toLowerCase();
    if (key === "s") {
      e.preventDefault();
      sync();
    } else if (e.target === text && (key === "b" || key === "i")) {
      e.preventDefault();
      format(key === "b" ? "bold" : "italic");
    }
  });
  $("download").onclick = async e => {
    if (!dirty) return;
    e.preventDefault();
    await sync();
    if (dirty) toast("请在同步完成后下载");
    else location.assign($("download").href);
  };
  window.addEventListener("beforeunload", e => {
    if (!dirty && !$("upload").disabled) return;
    if (dirty) sync();
    e.preventDefault();
    e.returnValue = true;
  });
  document.addEventListener("visibilitychange", () => {
    if (dirty || !document.hidden) sync();
  });
  setInterval(() => { if (!document.hidden || dirty) sync(); }, 2000);
  sync();
}
