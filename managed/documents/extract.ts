import { readFileSync } from "node:fs";
import { render } from "pele";
import { extractDocumentText } from "./documentTextWorker.ts";

async function main() {
  const [, , path, extension, purpose] = process.argv;
  if (purpose === "diagram-preview") {
    const source = readFileSync(0, "utf8");
    // T3's MermaidViewer disallows resource URLs, markup and custom config before diagram layout.
    if (/%%\s*\{|^\s*---|<\/?[A-Za-z]|<[!?]|@\s*\{|\b(?:img|image)\s*:|url\s*\(|@import|(?:https?|data|blob|file):/im.test(source)) {
      throw new Error("Show the diagram source to inspect its configuration.");
    }
    return render(source).svg;
  }
  return extractDocumentText(path, extension, purpose === "file-preview" ? 50 * 1024 * 1024 : undefined);
}
main().then(text => process.stdout.write(text), () => { process.exitCode = 2; });
