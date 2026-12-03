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
    const response = await fetch("rpc", {method:"POST", headers:{"Content-Type":"application/json"},
      body:JSON.stringify({method, params})});
    if (!response.ok) throw new Error((await response.text()).trim() || "App request failed");
    return response.json();
  }

  const status = document.createElement("output");
  status.setAttribute("role","status");
  document.querySelector("nav").after(status);
  let port, started = false, ready = false, pending = 0;
  let call;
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
        post({id, result:{protocolVersion:"2026-01-26",hostInfo:{name:"skid",version:"1"},
          hostCapabilities:{serverResources:{},serverTools:{},sandbox:{}},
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
      else fail(id, -32601, "Method unavailable", method);
    } catch { fail(id, -32000, "App request unavailable", method); }
    finally { pending--; }
  }

  // A frame window survives navigation. Only the first document's private port can
  // attest to incoming window messages and receive original inputs and results.
  const waiting = new Map();
  let sequence = 0, linked = false;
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
        if (!waiting.has(data?.alive)) return;
        const message = waiting.get(data.alive);
        waiting.delete(data.alive);
        void receive(message);
      };
      return;
    }
    if (!port || waiting.size >= 256 || event.data?.jsonrpc !== "2.0") return;
    let json;
    try { json = JSON.stringify(event.data); } catch { return; }
    if (!json || new TextEncoder().encode(json).length > 256 * 1024) return;
    const probe = ++sequence;
    waiting.set(probe, JSON.parse(json));
    port.postMessage({alive:probe});
  });
})();
