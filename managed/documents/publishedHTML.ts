// Image discovery and CSS sizing follow T3 v0.1.13, bc0f04da (LICENSE.t3).
import { constants, openSync, closeSync, fstatSync, readSync, realpathSync } from "node:fs";
import { injectHtmlRenderBootstrap } from "./publishedHTMLTheme.ts";
import { extname, isAbsolute, sep } from "node:path";

const IMAGE_LIMIT = 10 * 1024 * 1024;
const PAGE_LIMIT = 25 * 1024 * 1024;
const CSS_SOURCE =
  /<!--[\s\S]*?(?:-->|$)|<style\b[^>]*(?:>|$)([\s\S]*?)(?:<\/style\s*>|$)|\sstyle\s*=\s*(?:"([^"]*)(?:"|$)|'([^']*)(?:'|$)|([^\s>]+))/gi;
// vb and vmax follow the frame height too; vmin stays, as the frame width caps it.
// The lookbehind skips base64 runs, such as an inlined image that happens to contain "1vh",
// and identifiers such as the class `.h-100vmax`, while a negative `-50vh` still counts.
const VIEWPORT_HEIGHT_UNIT =
  /(?<![\w.+/]|[\w-]-)(?:\d+(?:\.\d+)?|\.\d+)[sld]?v(?:h|b|max)(?![\w-])/i;


const IMAGE_MIME_TYPES: Record<string, string> = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  avif: "image/avif",
  svg: "image/svg+xml",
  bmp: "image/bmp",
  ico: "image/x-icon",
};
const IMAGE_EXTENSIONS = Object.keys(IMAGE_MIME_TYPES).join("|");
const ABSOLUTE_PATH = String.raw`(?:/(?!/)|[a-z]:[\\/])`;
const LOCAL_IMAGE_PATTERN = new RegExp(
  String.raw`(["'\x60])(${ABSOLUTE_PATH}(?:(?!\1)[^\r\n]){0,2048}?\.(?:${IMAGE_EXTENSIONS}))\1` +
    String.raw`|url\(\s*(${ABSOLUTE_PATH}[^\s"'\x60()]{0,2048}?\.(?:${IMAGE_EXTENSIONS}))\s*\)`,
  "gid",
);
const HTML_TAG_END = String.raw`(?:[^"'<>]|"[^"]*(?:"|$)|'[^']*(?:'|$))*(?:>|$)`;
const HTML_COMMENT_CONTEXT = new RegExp(
  String.raw`<!--(?:-?>|[\s\S]*?(?:--!?>|$))|<(script|style|textarea|title|xmp|iframe|noembed|noframes|noscript)(?=[\s/>])${HTML_TAG_END}[\s\S]*?(?:</\1(?=[\s/>])${HTML_TAG_END}|$)|<plaintext(?=[\s/>])[\s\S]*$|<[a-z!/]${HTML_TAG_END}`,
  "gi",
);

const findLocalImages = (html: string) =>
  Array.from(
    // Preserve raw text and quoted attributes; blank only comments without shifting offsets.
    html
      .replace(HTML_COMMENT_CONTEXT, (source) =>
        source.startsWith("<!--") ? source.replace(/[^\r\n]/g, " ") : source,
      )
      .matchAll(LOCAL_IMAGE_PATTERN),
  ).flatMap((match) => {
    const span = match.indices?.[2] ?? match.indices?.[3];
    return span ? [{ start: span[0], end: span[1], path: html.slice(span[0], span[1]) }] : [];
  });

// Inside a JS string literal a Windows path's backslashes are escaped.
const filePathFor = (reference: string) =>
  /^[a-z]:/i.test(reference) ? reference.replaceAll("\\\\", "\\") : reference;

const dataUriPrefix = (path: string) =>
  `data:${IMAGE_MIME_TYPES[path.slice(path.lastIndexOf(".") + 1).toLowerCase()] ?? "application/octet-stream"};base64,`;

const latin1 = (bytes: Uint8Array, start: number, end: number) =>
  String.fromCharCode(...bytes.subarray(start, end));

// Validate bytes, not filenames, so renamed files or symlinks cannot inline secrets.
const isImageBytes = (bytes: Uint8Array) => {
  const head = latin1(bytes, 0, 12);
  if (
    head.startsWith("\x89PNG") ||
    head.startsWith("\xff\xd8\xff") ||
    head.startsWith("GIF8") ||
    head.startsWith("\0\0\x01\0") ||
    (head.startsWith("BM") && head.slice(6, 10) === "\0\0\0\0") ||
    (head.startsWith("RIFF") && head.slice(8, 12) === "WEBP") ||
    /^ftyp(?:avif|avis|mif1)$/.test(head.slice(4, 12))
  ) {
    return true;
  }
  return hasSvgRoot(new TextDecoder().decode(bytes.subarray(0, 4096)));
};

const after = (text: string, token: string, from: number) => {
  const at = text.indexOf(token, from);
  return at === -1 ? -1 : at + token.length;
};

const hasSvgRoot = (text: string) => {
  let at = 0;
  while (at !== -1) {
    while (/\s/.test(text.charAt(at))) at += 1;
    if (text.startsWith("<?", at)) at = after(text, "?>", at + 2);
    else if (text.startsWith("<!--", at)) at = after(text, "-->", at + 4);
    else if (text.slice(at, at + 9).toLowerCase() === "<!doctype") at = afterDoctype(text, at + 9);
    // XML names are case-sensitive, and only these characters can end one here.
    else return /^<svg[ \t\r\n/>]/.test(text.slice(at, at + 5));
  }
  return false;
};

const afterDoctype = (text: string, from: number) => {
  let inSubset = false;
  let at = from;
  while (at !== -1 && at < text.length) {
    const char = text[at];
    if (char === '"' || char === "'") at = after(text, char, at + 1);
    else if (inSubset && text.startsWith("<!--", at)) at = after(text, "-->", at + 4);
    else if (inSubset && text.startsWith("<?", at)) at = after(text, "?>", at + 2);
    else if (char === ">" && !inSubset) return at + 1;
    else {
      if (char === "[") inSubset = true;
      else if (char === "]") inSubset = false;
      at += 1;
    }
  }
  return -1;
};

function readFile(path: string, limit: number, privateRoot: string, allowedRoots: string[] | null, page: boolean): Buffer {
  if (!isAbsolute(path) || path.startsWith("//")) throw new Error("Choose an absolute local file.");
  const resolved = realpathSync(path);
  if (resolved === privateRoot || resolved.startsWith(privateRoot + sep)) {
    throw new Error("The selected file is private to skid.");
  }
  if (allowedRoots && !allowedRoots.some(root => resolved.startsWith(root.endsWith(sep) ? root : root + sep))) {
    throw new Error("The file is outside the selected workspace.");
  }
  if (page && !/^\.html?$/i.test(extname(resolved))) throw new Error("Choose an HTML document.");
  const fd = openSync(resolved, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK);
  try {
    const info = fstatSync(fd);
    if (!info.isFile() || ((page || allowedRoots !== null) && info.nlink !== 1)) throw new Error("Choose a regular file.");
    if (info.size > limit) throw new RangeError(page ? "HTML exceeds 25 MiB." : "An image exceeds 10 MiB.");
    const bytes = Buffer.alloc(info.size);
    let offset = 0;
    while (offset < bytes.length) {
      const count = readSync(fd, bytes, offset, bytes.length - offset, null);
      if (!count) throw new Error("File changed while reading.");
      offset += count;
    }
    return bytes;
  } finally {
    closeSync(fd);
  }
}

export function preparePublishedHTML(input: {
  html?: string; path?: string; privateRoot: string; allowedRoots: string[] | null; preview: boolean;
}): {html: string; missing: string[]} {
  const root = realpathSync(input.privateRoot);
  const allowedRoots = input.allowedRoots?.map(root => realpathSync(root)) ?? null;
  let source: string;
  if (input.path !== undefined && input.html === undefined) {
    const bytes = readFile(input.path, PAGE_LIMIT, root, allowedRoots, true);
    source = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    if (!/^\s*<(?:!doctype\s+html|html)[\s>]/i.test(source)) throw new Error("Choose an HTML document.");
  } else if (typeof input.html === "string" && input.path === undefined && input.html.length > 0 && input.html.length <= 512000) {
    source = input.html;
  } else {
    throw new Error("Pass one HTML document or one HTML path.");
  }
  for (const [, sheet, doubleQuoted, singleQuoted, unquoted] of source.matchAll(CSS_SOURCE)) {
    const found = VIEWPORT_HEIGHT_UNIT.exec(sheet ?? doubleQuoted ?? singleQuoted ?? unquoted ?? "");
    if (found) throw new Error(`Use content or fixed sizing instead of ${found[0]}.`);
  }
  source = injectHtmlRenderBootstrap(source);
  let size = Buffer.byteLength(source);
  if (size > PAGE_LIMIT) throw new RangeError("The prepared HTML exceeds 25 MiB.");
  const images = new Map<string, string | null>();
  const chunks: string[] = [];
  let offset = 0;
  for (const ref of findLocalImages(source)) {
    if (!images.has(ref.path)) {
      let value = null;
      try {
        const bytes = readFile(filePathFor(ref.path), IMAGE_LIMIT, root, allowedRoots, false);
        if (isImageBytes(bytes)) value = dataUriPrefix(ref.path) + bytes.toString("base64");
      } catch (error) {
        if (error instanceof RangeError) throw error;
      }
      images.set(ref.path, value);
    }
    const value = images.get(ref.path);
    if (value == null) continue;
    size += value.length - Buffer.byteLength(ref.path);
    if (size > PAGE_LIMIT) throw new RangeError("The HTML with embedded images exceeds 25 MiB.");
    chunks.push(source.slice(offset, ref.start), value);
    offset = ref.end;
  }
  const missing = [...images.keys()].filter(path => images.get(path) === null);
  if (!input.preview && missing.length) throw new Error(`Could not embed these local images: ${missing.join(", ")}`);
  chunks.push(source.slice(offset));
  return {html: chunks.join(""), missing};
}
