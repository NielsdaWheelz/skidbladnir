import { readFileSync } from "node:fs";
import { render } from "pele";
import { extractDocumentText } from "./documentTextWorker.ts";

async function main() {
  const [, , path, extension, purpose] = process.argv;
  if (purpose === "published-html") {
    const { preparePublishedHTML } = await import("./publishedHTML.ts");
    try {
      return JSON.stringify(preparePublishedHTML(JSON.parse(readFileSync(0, "utf8"))));
    } catch (error) {
      return JSON.stringify({ error: error instanceof Error ? error.message : "Could not prepare the page." });
    }
  }
  if (purpose === "desktop-office") {
    const { desktopOfficePreview } = await import("./office/reader.ts");
    return desktopOfficePreview(path, extension);
  }
  if (purpose === "source-preview") {
    const bytes = readFileSync(0);
    const prefix = bytes.subarray(0, 1024 * 1024);
    const clipped = extension === "partial" || prefix.length < bytes.length;
    if (!prefix.includes(0)) {
      for (const encoding of ["utf-8", "gb18030"]) {
        try {
          // T3 tries the strict, bounded UTF-8 RPC first, then its one-MiB GB18030 preview.
          const text = new TextDecoder(encoding, { fatal: true }).decode(prefix, { stream: clipped });
          if (encoding === "utf-8" && prefix.length < bytes.length && extension === "complete") {
            // Mobile's subsequent response.text() decodes the full eligible UTF-8 asset.
            return JSON.stringify({ text: new TextDecoder().decode(bytes), clipped: false });
          }
          return JSON.stringify({ text, clipped });
        } catch {}
      }
    }
    return "null";
  }
  if (purpose === "diagram-preview") {
    const source = readFileSync(0, "utf8");
    // T3's MermaidViewer disallows resource URLs, markup and custom config before diagram layout.
    if (/%%\s*\{|^\s*---|<\/?[A-Za-z]|<[!?]|@\s*\{|\b(?:img|image)\s*:|url\s*\(|@import|(?:https?|data|blob|file):/im.test(source)) {
      process.exitCode = 3;
      return "";
    }
    const svg = render(source).svg;
    if (Buffer.byteLength(svg) > 64 * 1024 * 1024) {
      process.exitCode = 3;
      return "";
    }
    return svg;
  }
  return extractDocumentText(path, extension, purpose === "file-preview" ? 50 * 1024 * 1024 : undefined);
}
main().then(text => process.stdout.write(text), () => { process.exitCode = 2; });
