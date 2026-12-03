import { createHash } from "node:crypto";
import { readFileSync, statSync } from "node:fs";
import { basename } from "node:path";
import { boundedArchive, maxDocumentSize } from "./archive.ts";
import { openDocument, openEpub } from "./parser.ts";
import { type Preview, PreviewError } from "./preview.ts";
import layout from "./viewer.html";
import controls from "./controls.bundle.txt";

export async function desktopOfficePreview(path: string, extension: string): Promise<string> {
  const format = extension.slice(1);
  if (format !== "odt" && format !== "odp" && format !== "ods" && format !== "epub") {
    throw Error("Unsupported desktop document format");
  }
  const name = basename(path);
  const size = statSync(path).size;
  let result: Preview["result"];
  try {
    if (size > maxDocumentSize) throw new PreviewError({ code: "file-too-large" });
    const source = Uint8Array.from(readFileSync(path));
    const archive = await boundedArchive(source.buffer);
    result = format === "epub" ? await openEpub(archive) : await openDocument(archive, format);
  } catch (error) {
    result = { type: "error", message: error instanceof PreviewError ? error.message : "This document could not be read." };
  }
  const preview: Preview = { name, size, format, result };
  const safeData = JSON.stringify(preview).replaceAll("<", "\\u003c");
  const script = controls.replace(/<\/script/gi, "<\\/script");
  const digest = createHash("sha256").update(script).digest("base64");
  return layout.replace("CONTROL_HASH", digest).replace("<!--VIEWER-->", () =>
    `<script id="preview-data" type="application/json">${safeData}</script><script>${script}</script>`
  );
}
