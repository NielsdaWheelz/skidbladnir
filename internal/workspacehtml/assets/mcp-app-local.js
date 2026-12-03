// The trusted viewer owns consent. The app supplies content, never a machine, thread or path.
function localMCPActions(frame, request, checkDocument) {
  const shell = window.skidMcp;
  const desktop = window.webkit?.messageHandlers?.skidLocal;
  const nativeFiles = Boolean(shell || desktop);
  const utf8 = new TextEncoder();
  const object = value => value !== null && typeof value === "object" && !Array.isArray(value);
  const refuse = message => { throw new LocalAppRefusal(message); };
  const linuxBrowser = call => !nativeFiles && object(call?.linuxBrowser);
  const canSave = call => nativeFiles || (linuxBrowser(call) && call.linuxBrowser.save === true);
  async function clipboardGranted(call) {
    if (!object(call?.permissions?.clipboardWrite)) return false;
    if (nativeFiles) return true;
    if (!linuxBrowser(call) || typeof navigator.clipboard?.write !== "function" || typeof ClipboardItem !== "function") return false;
    try { return (await navigator.permissions.query({name:"clipboard-write"})).state !== "denied"; }
    catch { return true; } // Some browsers check clipboard permission at the user gesture.
  }
  let asking = false, saving = false;
  // The platform chooser may outlive the source. Check again when it returns a destination.
  window.skidAppMaySave = async () => {
    if (!saving) return false;
    try { await authorize(); return saving; }
    catch { return false; }
  };

  async function consent(call, label, detail, preview, onApprove) {
    if (asking || !document.querySelector("#page").checked) refuse("App request unavailable here");
    if (!call?.scope?.thread || !call.scope.machine || !call.scope.appId) refuse("Original app target unavailable");
    asking = true;
    const dialog = document.createElement("dialog");
    dialog.setAttribute("aria-label", label);
    const title = document.createElement("h2");
    title.textContent = label;
    const source = document.createElement("p");
    source.textContent = [call.server, call.tool, call.scope.machine, call.scope.thread].join(" · ");
    const origin = document.createElement("details");
    const summary = document.createElement("summary");
    summary.textContent = "Original call";
    const identifier = document.createElement("p");
    identifier.textContent = call.scope.appId;
    origin.append(summary, identifier);
    const body = document.createElement("p");
    body.style.cssText = "white-space:pre-wrap;overflow-wrap:anywhere;max-height:16rem;overflow:auto;font:inherit";
    body.textContent = detail;
    const buttons = document.createElement("footer");
    function button(label, act) {
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = label;
      b.onclick = act;
      buttons.append(b);
      return b;
    }
    const cancel = button("Cancel", () => dialog.close("cancel"));
    cancel.autofocus = true;
    if (preview) button("Preview", async event => {
      const b = event.currentTarget;
      b.disabled = true;
      try {
        const text = await preview();
        if (typeof text === "string") {
          body.textContent = detail + "\n\n" + text;
          b.hidden = true;
          cancel.focus();
        }
      } catch { b.textContent = "Preview unavailable"; }
      finally { b.disabled = false; }
    });
    let approval;
    button(label === "Save" && linuxBrowser(call) ? "Save…" : label, () => {
      if (onApprove) approval = onApprove().then(() => true, () => false);
      dialog.close("approved");
    });
    dialog.append(title, source, origin, body, buttons);
    document.body.append(dialog);
    try {
      await new Promise(resolve => {
        dialog.onclose = resolve;
        dialog.showModal();
      });
      if (dialog.returnValue !== "approved") refuse("Declined by user");
      if (approval) {
        if (!await approval) refuse("Clipboard write unavailable");
      } else await checkDocument();
    } finally {
      dialog.remove();
      asking = false;
    }
  }

  async function authorize() {
    await request("app/authorize");
    await checkDocument();
  }

  async function local(method, params) {
    const result = shell ? await request(method, params) : await desktop.postMessage({method, params});
    if (!result || result.isError) refuse("Local action cancelled or unavailable");
  }

  async function copy(call, text) {
    if (!await clipboardGranted(call) || typeof text !== "string" || utf8.encode(text).length > 256 * 1024)
      refuse("Clipboard write unavailable");
    if (linuxBrowser(call)) {
      await consent(call, "Copy", text, null, async () => {
        // Begin the browser write on the trusted click. Supply bytes only after the live grant and document checks.
        const blob = authorize().then(() => new Blob([text], {type:"text/plain"}));
        await navigator.clipboard.write([new ClipboardItem({"text/plain":blob})]);
      });
      return;
    }
    await consent(call, "Copy", text);
    await authorize();
    await local("client/copy-text", {text});
  }

  function download(entry) {
    const embedded = entry?.type === "resource";
    const data = embedded ? entry.resource : entry;
    if (!object(data) || (!embedded && (entry.type !== "resource_link" || typeof data.uri !== "string")))
      refuse("Expected an embedded or linked resource");
    const raw = typeof data.name === "string" && data.name.trim() ? data.name :
      (typeof data.uri === "string" && data.uri.split(/[?#]/)[0].split("/").filter(Boolean).pop()) || "download";
    const name = raw.replace(/[\\/:*?"<>|\u0000-\u001f\u007f]/gu, "-").slice(0,200);
    return {name: /^\.*$/.test(name) ? "download" : name, data, embedded};
  }

  async function fileBytes(file) {
    let item = file.data;
    if (!file.embedded) {
      const reply = await request("resources/read", {uri:item.uri});
      item = reply.contents?.find(r => r?.uri === file.data.uri);
    }
    if (!object(item)) refuse("No bytes for this resource");
    const mimeType = typeof item.mimeType === "string" ? item.mimeType : "application/octet-stream";
    let bytes;
    if (typeof item.text === "string") bytes = utf8.encode(item.text);
    else if (typeof item.blob === "string") bytes = Uint8Array.from(atob(item.blob), c => c.charCodeAt(0));
    else refuse("No bytes for this resource");
    if (bytes.length > 25 * 1024 * 1024) refuse("File too large");
    // Chunk just the conversion. It avoids argument limits and preserves all bytes.
    const chunks = [];
    for (let i=0; i<bytes.length; i+=32768) chunks.push(String.fromCharCode(...bytes.subarray(i,i+32768)));
    return {name:file.name, mimeType, data:btoa(chunks.join("")), size:bytes.length};
  }

  async function handle(call, method, params) {
    if (!object(params)) refuse("Invalid app request");
    if (method === "ui/message") {
      const blocks = Array.isArray(params.content) ? params.content : [params.content];
      if (params.role !== "user" || !blocks.length || !blocks.every(b => b?.type === "text" && typeof b.text === "string"))
        refuse("Only user text messages can be sent");
      const text = blocks.map(b => b.text).join("\n").trim();
      if (!text || text.length > 120000 || text.includes("\0")) refuse("Invalid message text");
      await consent(call, "Send", text);
      const actionId = crypto.randomUUID();
      // Observe the same ordinary input if the gateway accepted it before a reply was lost.
      const send = () => request(method, {actionId, text});
      let receipt;
      try { receipt = await send(); }
      catch {
        await checkDocument();
        try { receipt = await send(); }
        catch { refuse("Check message receipt " + actionId); }
      }
      if (receipt.actionId !== actionId) refuse("Check message receipt " + actionId);
      if (["refused","discarded","cancelled","canceled"].includes(receipt.state))
        refuse("Message " + receipt.state + " · " + actionId);
      if (!["accepted","queued","steered","completed"].includes(receipt.state)) refuse("Check message receipt " + actionId);
    } else if (method === "ui/update-model-context") {
      const {content, structuredContent} = params;
      if ((content !== undefined && (!Array.isArray(content) || !content.every(b => b?.type === "text" && typeof b.text === "string"))) ||
          (structuredContent !== undefined && !object(structuredContent))) refuse("Invalid model context");
      const update = {};
      if (content !== undefined) update.content = content.map(b => ({type:"text",text:b.text}));
      if (structuredContent !== undefined) update.structuredContent = structuredContent;
      const parts = (update.content || []).map(b => b.text);
      if (structuredContent !== undefined) parts.push(JSON.stringify(structuredContent));
      const text = parts.join("\n");
      if (utf8.encode(text).length > 16*1024) refuse("Model context exceeds 16 KiB");
      await consent(call, text.trim() ? "Update" : "Clear", text.trim() ? "Use this context for messages and steers in this conversation until replaced or cleared.\n\n" + text :
        "Clear this app’s context for future messages and steers.");
      await request(method, update);
    } else if (method === "ui/download-file") {
      if (!canSave(call) || !Array.isArray(params.contents) || !params.contents.length) refuse("File save unavailable");
      const files = params.contents.map(download);
      let saved = 0;
      try {
        for (const file of files) {
          const {size, ...bytes} = await fileBytes(file);
          const detail = [bytes.name, bytes.mimeType, size + " bytes", file.embedded ? "Embedded in this request" : file.data.uri].join("\n");
          await consent(call, "Save", detail, async () => {
            await authorize();
            if (!linuxBrowser(call)) return local("client/open-file", bytes);
            const head = Uint8Array.from(atob(bytes.data.slice(0, 4096)), c => c.charCodeAt(0));
            const sample = bytes.mimeType.startsWith("text/") || bytes.mimeType === "application/json"
              ? new TextDecoder().decode(head) : Array.from(head, n => n.toString(16).padStart(2,"0")).join(" ");
            return sample + (size > head.length ? "\n… (preview truncated)" : "");
          });
          if (!linuxBrowser(call)) await authorize();
          if (saving) refuse("A file save is already open");
          saving = true;
          try {
            if (linuxBrowser(call)) {
              const selection = await request("client/choose-file", {name:bytes.name, data:bytes.data});
              if (!selection?.ticket) refuse("Local save cancelled or unavailable");
              // The chooser returns only a ticket. Recheck the document here and the native grant at commit.
              await checkDocument();
              await request("client/commit-file", {ticket:selection.ticket});
            } else await local("client/save-file", bytes);
            saved++;
          }
          finally { saving = false; }
        }
      } catch (e) {
        if (saved) refuse(saved + " of " + files.length + " files saved");
        throw e;
      }
    } else if (method === "ui/open-link") {
      if (typeof params.url !== "string") refuse("Original local document URL required");
      let url;
      try { url = new URL(params.url); } catch { refuse("Original local document URL required"); }
      url.hash = "";
      if (url.href !== frame.src) refuse("Only the captured local document can open here");
      await consent(call, "Open", url.href);
      await authorize();
      document.querySelector("#source").click();
    } else return false;
    return true;
  }
  return {handle, copy, clipboardGranted, canSave};
}
class LocalAppRefusal extends Error {}
