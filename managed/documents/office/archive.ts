// The four local formats follow the non-OpenXML branch of T3's boundedArchive.
import JSZip from "jszip";
import { PreviewError } from "./preview.ts";
import { checkZipDirectory } from "./zipDirectory.ts";

export const maxDocumentSize = 50 * 1024 * 1024;

export async function boundedArchive(bytes: ArrayBuffer): Promise<JSZip> {
  if (bytes.byteLength > maxDocumentSize) throw new PreviewError({ code: "file-too-large" });
  checkZipDirectory(bytes);
  const source = await JSZip.loadAsync(bytes).catch(() => {
    throw new PreviewError({ code: "office-invalid" });
  });
  const entries = Object.values(source.files);
  if (entries.length > 2048) throw new PreviewError({ code: "office-too-many-entries" });

  const archive = new JSZip();
  let total = 0;
  for (const entry of entries) {
    if (entry.dir) continue;
    const chunks: Uint8Array[] = [];
    let length = 0;
    await new Promise<void>((resolve, reject) => {
      // JSZip's streamed decompressor exists at runtime but is absent from its types.
      const stream = (entry as JSZip.JSZipObject & {
        internalStream(type: "uint8array"): JSZip.JSZipStreamHelper<Uint8Array>;
      }).internalStream("uint8array");
      stream.on("data", (chunk: Uint8Array) => {
        total += chunk.length;
        length += chunk.length;
        if (total > maxDocumentSize || (entry.name.endsWith(".xml") && length > 8 * 1024 * 1024)) {
          stream.pause();
          reject(new PreviewError({ code: "office-too-large-expanded" }));
        } else {
          chunks.push(chunk);
        }
      }).on("error", reject).on("end", resolve).resume();
    });
    const content = Buffer.concat(chunks, length);
    archive.file(entry.name, /\.(?:xml|rels)$/i.test(entry.name) ? officeXml(content) : content);
  }
  return archive;
}

function officeXmlDecoder(bytes: Uint8Array) {
  if ((bytes[0] === 0xff && bytes[1] === 0xfe) || (bytes[0] === 0x3c && bytes[1] === 0))
    return new TextDecoder("utf-16le");
  if ((bytes[0] === 0xfe && bytes[1] === 0xff) || (bytes[0] === 0 && bytes[1] === 0x3c))
    return new TextDecoder("utf-16be");
  const declaration = new TextDecoder().decode(bytes.subarray(0, 256));
  return new TextDecoder(/^<\?xml\s[^?]*\bencoding\s*=\s*["']([^"']+)["']/i.exec(declaration)?.[1]);
}

function officeXml(bytes: Uint8Array) {
  // Repacked XML is UTF-8, regardless of the source part's encoding.
  return officeXmlDecoder(bytes)
    .decode(bytes)
    .replace(/^(<\?xml\s[^?]*\bencoding\s*=\s*)["'][^"']+["']/i, '$1"UTF-8"');
}
