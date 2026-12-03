// Only an MCP app viewer includes this script. Its shell owns the originating call.
(() => {
  const frame = document.querySelector(".page");
  frame.setAttribute("sandbox", "allow-scripts");
  const native = window.skidMcp;
  let nextRequest = 0;
  const replies = new Map();
  if (native) native.onmessage = event => {
    const {id, result, error} = JSON.parse(event.data);
    const pending = replies.get(id);
    if (!pending) return;
    replies.delete(id);
    if (error) pending.reject(new Error(error));
    else pending.resolve(result);
  };
  async function request(method, params = {}) {
    if (native) {
      const id = ++nextRequest;
      return new Promise((resolve, reject) => {
        replies.set(id, {resolve, reject});
        native.postMessage(JSON.stringify({id, method, params}));
      });
    }
    const response = await fetch(method === "client/choose-file" ? "rpc?choose-file" : "rpc", {method:"POST", headers:{"Content-Type":"application/json"},
      body:JSON.stringify({method, params})});
    if (!response.ok) throw new Error((await response.text()).trim() || "App request failed");
    return response.json();
  }

  const status = document.createElement("output");
  status.setAttribute("role","status");
  document.querySelector("nav").after(status);
  let port, started = false, ready = false, pending = 0;
  let call;
  const actions = localMCPActions(frame, request, async () => {
    if (!document.querySelector("#page").checked || !await originalDocument())
      throw new LocalAppRefusal("The original app is no longer selected");
  });
  const post = data => port.postMessage({message:{jsonrpc:"2.0", ...data}, origin:location.origin});
  const fail = (id, code, message, action) => {
    const source = [call?.server, call?.tool].filter(Boolean).join(" / ");
    status.textContent = [source, action, message].filter(Boolean).join(" · ");
    post({id, error:{code, message}});
  };
  async function receive(message) {
    if (!message || message.jsonrpc !== "2.0" || typeof message.method !== "string") return;
    const {id, method, params = {}} = message;
    if (id === undefined) {
      if (method === "ui/notifications/initialized" && started && !ready) {
        ready = true;
        post({method:"ui/notifications/tool-input", params:{arguments:call.arguments}});
        post({method:"ui/notifications/tool-result", params:call.toolResult});
      }
      return;
    }
    if (typeof id !== "string" && !Number.isSafeInteger(id)) return;
    if (pending >= 16) { fail(id, -32000, "Too many requests in flight"); return; }
    pending++;
    try {
      if (method === "ui/initialize") {
        call ??= await request("open");
        started = true;
        const clipboard = await actions.clipboardGranted(call);
        if (clipboard) port.postMessage({clipboard:true});
        post({id, result:{protocolVersion:"2026-01-26",hostInfo:{name:"skid",version:"1"},
          hostCapabilities:{serverResources:{},serverTools:{},openLinks:{},message:{text:{}},
            updateModelContext:{text:{},structuredContent:{}}, ...(actions.canSave(call) ? {downloadFile:{}} : {}),
            sandbox:clipboard ? {permissions:{clipboardWrite:{}}} : {}},
          hostContext:{styles:{variables:{}},containerDimensions:{width:frame.clientWidth,height:frame.clientHeight},displayMode:"fullscreen",availableDisplayModes:["fullscreen"],
            platform:native?"mobile":"desktop",locale:navigator.language,timeZone:Intl.DateTimeFormat().resolvedOptions().timeZone,theme:matchMedia("(prefers-color-scheme:dark)").matches?"dark":"light"}}});
      } else if (method === "ping") post({id, result:{}});
      else if (!ready) fail(id, -32000, "App has not initialized");
      else if (method === "resources/read") {
        if (typeof params?.uri !== "string" || !params.uri.trim()) fail(id, -32602, "Resource URI required");
        else post({id, result:await request(method, {uri:params.uri})});
      } else if (method === "tools/call") {
        const {name, arguments:args = {}} = params ?? {};
        if (typeof name !== "string" || !name.trim() || !args || typeof args !== "object" || Array.isArray(args)) {
          fail(id, -32602, "Tool name and object arguments required"); return;
        }
        const info = await request("tools/info", {name});
        if (info.callable !== true || info.readOnly !== true) fail(id, -32000, "This app can only call read-only tools", name);
        else post({id, result:await request(method, {name, arguments:args})});
      } else if (method === "ui/request-display-mode") post({id,result:{mode:"fullscreen"}});
      else if (await actions.handle(call, method, params)) {
        if (method === "ui/download-file") {
          const count = params.contents.length;
          status.textContent = count === 1 ? "File saved" : count + " files saved";
        }
        post({id, result:{}});
      }
      else fail(id, -32601, "Method unavailable", method);
    } catch (e) { fail(id, -32000, e instanceof LocalAppRefusal ? e.message : "App request unavailable", method); }
    finally { pending--; }
  }

  // A frame window survives navigation. Only the first document's private port can
  // attest to incoming window messages and receive original inputs and results.
  const waiting = new Map();
  let sequence = 0, linked = false;
  function originalDocument() {
    if (!port || waiting.size >= 256) return Promise.resolve(false);
    const probe = ++sequence;
    return new Promise(resolve => {
      const timer = setTimeout(() => { waiting.delete(probe); resolve(false); }, 1500);
      waiting.set(probe, () => { clearTimeout(timer); resolve(true); });
      port.postMessage({alive:probe});
    });
  }
  addEventListener("message", event => {
    if (event.source !== frame.contentWindow || event.origin !== "null") return;
    if (!linked) {
      linked = true;
      if (event.data?.skid !== "mcp-document" || event.ports.length !== 1) {
        status.textContent = "App bridge unavailable for this document";
        return;
      }
      port = event.ports[0];
      port.onmessage = ({data}) => {
        if (ready && typeof data?.copyText === "string") {
          void actions.copy(call, data.copyText).then(
            () => port.postMessage({copied:true}),
            () => port.postMessage({copied:false}));
          return;
        }
        const done = waiting.get(data?.alive);
        if (done) { waiting.delete(data.alive); done(); }
      };
      return;
    }
    if (!port || waiting.size >= 256 || event.data?.jsonrpc !== "2.0") return;
    let json;
    try { json = JSON.stringify(event.data); } catch { return; }
    if (!json) return;
    if (new TextEncoder().encode(json).length > 256 * 1024) {
      const {id, method} = event.data;
      if (method === "ui/download-file" && (typeof id === "string" || Number.isSafeInteger(id))) {
        void originalDocument().then(current => {
          if (current) fail(id, -32600, "Message too large.", method);
        });
      }
      return;
    }
    const message = JSON.parse(json);
    void originalDocument().then(current => { if (current) void receive(message); });
  });
})();
