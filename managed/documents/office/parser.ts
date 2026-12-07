// OpenDocument and EPUB parsing from T3 v0.1.13. See ../README.md for source and license.
import { pipe } from "effect/Function";
import { XMLParser, XMLValidator } from "fast-xml-parser";
import { decodeHTMLStrict as decodeEntities } from "entities";
import type JSZip from "jszip";
import { IMAGE_DIMENSIONS_HEADER_BYTES, readImageDimensions } from "./imageDimensions.ts";
import { PreviewError, type OfficeWorkerResult } from "./preview.ts";

const TABLE_PREVIEW_MAX_ROWS = 500;
const TABLE_PREVIEW_MAX_COLUMNS = 50;

// `text` and `attrs` hold decoded values: escaped text is decoded once, CDATA stays literal.
type XmlNode = { name: string; attrs: Record<string, string>; children: XmlNode[]; text: string };
type OrderedXml = { [key: string]: OrderedXml[] | Record<string, string> | string };
const escape = (value: string) =>
  value
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");

const namespacePrefixes: Record<string, string> = {
  "urn:oasis:names:tc:opendocument:xmlns:office:1.0": "office",
  "urn:oasis:names:tc:opendocument:xmlns:table:1.0": "table",
  "urn:oasis:names:tc:opendocument:xmlns:text:1.0": "text",
  "urn:oasis:names:tc:opendocument:xmlns:drawing:1.0": "draw",
  "urn:oasis:names:tc:opendocument:xmlns:svg-compatible:1.0": "svg",
  "urn:oasis:names:tc:opendocument:xmlns:presentation:1.0": "presentation",
  "http://www.w3.org/1999/xlink": "xlink",
  "http://www.w3.org/1999/xhtml": "",
  "http://www.idpf.org/2007/opf": "",
  "urn:oasis:names:tc:opendocument:xmlns:container": "",
};
function parseXml(source: string): XmlNode {
  // EPUB XHTML commonly declares an external DTD: discard it without resolving it. Any other
  // declaration is rejected; CDATA, comments and processing instructions pass through untouched.
  let declares = false;
  source = source.replaceAll(
    /<\?[\s\S]*?(?:\?>|$)|<!\[CDATA\[[\s\S]*?(?:]]>|$)|<!--[\s\S]*?(?:-->|$)|(<!DOCTYPE\s+[^<>[\]]*>)|(<!\s*(?:DOCTYPE|ENTITY))/gi,
    (markup, externalDoctype?: string, declaration?: string) => {
      if (declaration) declares = true;
      return externalDoctype ? " " : markup;
    },
  );
  if (source.length > 8 * 1024 * 1024 || declares || XMLValidator.validate(source) !== true)
    throw new PreviewError({ code: "xml-invalid" });
  const parser = new XMLParser({
    preserveOrder: true,
    ignoreAttributes: false,
    attributeNamePrefix: "",
    processEntities: false,
    trimValues: false,
    parseTagValue: false,
    cdataPropName: "#cdata",
  });
  const ordered = parser.parse(source) as OrderedXml[];
  let count = 0;
  function convert(
    items: OrderedXml[],
    depth: number,
    inherited: Record<string, string>,
  ): XmlNode[] {
    if (depth > 100) throw new PreviewError({ code: "xml-too-deep" });
    return items.map((item) => {
      if (++count > 100_000) throw new PreviewError({ code: "xml-too-much-content" });
      const name = Object.keys(item).find((key) => key !== ":@") ?? "#text";
      const value = item[name];
      if (name === "#cdata") {
        const literal = Array.isArray(value)
          ? value.map((part) => part["#text"] ?? "").join("")
          : "";
        return { name: "#text", attrs: {}, children: [], text: literal };
      }
      const attrs = Object.fromEntries(
        Object.entries((item[":@"] ?? {}) as Record<string, string>).map(([key, value]) => {
          // fast-xml-parser accepts raw '<' in element attributes, which can mask declarations
          // above. Processing instructions end at their first '?>', so their data may hold '<'.
          if (!name.startsWith("?") && value.includes("<"))
            throw new PreviewError({ code: "xml-invalid" });
          return [key, decodeEntities(value)];
        }),
      );
      const namespaces = Object.create(inherited) as Record<string, string>;
      for (const [key, value] of Object.entries(attrs)) {
        if (key === "xmlns") namespaces[""] = value;
        else if (key.startsWith("xmlns:")) namespaces[key.slice(6)] = value;
      }
      const expanded = (name: string, attribute = false) => {
        if (name.startsWith("#")) return name;
        const colon = name.indexOf(":");
        if (colon < 0 && attribute) return name;
        const uri = namespaces[colon < 0 ? "" : name.slice(0, colon)];
        if (!uri) return name;
        const prefix = Object.hasOwn(namespacePrefixes, uri) ? namespacePrefixes[uri] : undefined;
        const local = name.slice(colon + 1);
        return prefix === undefined
          ? "{" + uri + "}" + local
          : prefix
            ? prefix + ":" + local
            : local;
      };
      return {
        name: expanded(name),
        attrs: Object.fromEntries(
          Object.entries(attrs).map(([key, value]) => [expanded(key, true), value]),
        ),
        children: Array.isArray(value) ? convert(value, depth + 1, namespaces) : [],
        text: typeof value === "string" ? decodeEntities(value) : "",
      };
    });
  }
  return {
    name: "root",
    attrs: {},
    children: convert(ordered, 0, Object.create(null) as Record<string, string>),
    text: "",
  };
}
function find(node: XmlNode, name: string, skip?: string): XmlNode[] {
  return node.children.flatMap((child) =>
    child.name === skip
      ? []
      : child.name === name || (!name.includes(":") && child.name.endsWith(`:${name}`))
        ? [child]
        : find(child, name, skip),
  );
}
function text(node: XmlNode): string {
  if (node.name === "office:annotation") return "";
  if (node.name === "text:s") return " ".repeat(repeat(node.attrs["text:c"], 100));
  if (node.name === "text:tab") return "\t";
  if (node.name === "text:line-break") return "\n";
  return node.name === "#text" ? node.text : node.children.map(text).join("");
}
function archivePath(base: string, href: string): string | null {
  if (/^(?:[a-z][a-z\d+.-]*:|\/|\\)/i.test(href)) return null;
  const parts = base.split("/").slice(0, -1);
  let decoded: string;
  try {
    decoded = decodeURIComponent(href.split(/[?#]/, 1)[0] ?? "");
  } catch {
    return null;
  }
  for (const part of decoded.split("/")) {
    if (part === "..") {
      if (!parts.length) return null;
      parts.pop();
    } else if (part && part !== ".") parts.push(part);
  }
  return parts.join("/");
}
function imageFits(bytes: Uint8Array) {
  const size = readImageDimensions(bytes.subarray(0, IMAGE_DIMENSIONS_HEADER_BYTES));
  return size !== null && size.width <= 16_777_216 / size.height;
}
async function imageData(archive: JSZip, path: string | null): Promise<string> {
  if (!path) return "";
  const mime = (
    { png: "png", jpg: "jpeg", jpeg: "jpeg", gif: "gif", webp: "webp" } as Record<string, string>
  )[path.split(".").at(-1)?.toLowerCase() ?? ""];
  const entry = archive.file(path);
  if (!mime || !entry) return "";
  const bytes = await entry.async("uint8array");
  if (bytes.length > 4 * 1024 * 1024 || !imageFits(bytes)) return "";
  reserveMarkup(4 * Math.ceil(bytes.length / 3) + 100);
  return `data:image/${mime};base64,${await entry.async("base64")}`;
}
let markupBytes = 0;
function reserveMarkup(size: number) {
  markupBytes += size;
  if (markupBytes > 16 * 1024 * 1024) throw new PreviewError({ code: "rendered-too-large" });
}
function boundedMarkup(value: string): string {
  reserveMarkup(value.length);
  return value;
}
const HTML_TAGS = new Set([
  "p",
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
  "div",
  "span",
  "strong",
  "b",
  "em",
  "i",
  "u",
  "s",
  "ul",
  "ol",
  "li",
  "blockquote",
  "pre",
  "code",
  "table",
  "thead",
  "tbody",
  "tr",
  "th",
  "td",
  "caption",
  "figure",
  "figcaption",
  "br",
  "hr",
  "sub",
  "sup",
  "dl",
  "dt",
  "dd",
]);
async function epubHtml(node: XmlNode, archive: JSZip, base: string): Promise<string> {
  if (node.name === "#text") return pipe(text(node), escape, boundedMarkup);
  const tag =
    node.name
      .replace(/^\{[^}]*\}/, "")
      .split(":")
      .at(-1) ?? "";
  if (["head", "script", "style", "iframe", "object", "embed", "svg", "math", "form"].includes(tag))
    return "";
  if (tag === "br" || tag === "hr") return boundedMarkup(`<${tag}>`);
  if (tag === "img") {
    const src = await imageData(archive, archivePath(base, node.attrs.src ?? ""));
    return src ? `<img src="${src}" alt="${boundedMarkup(escape(node.attrs.alt ?? ""))}">` : "";
  }
  let children = "";
  for (const child of node.children) children += await epubHtml(child, archive, base);
  if (!HTML_TAGS.has(tag)) return children;
  const spans =
    tag === "td" || tag === "th"
      ? ["colspan", "rowspan"]
          .map((name) =>
            /^\d{1,4}$/.test(node.attrs[name] ?? "") ? ` ${name}="${node.attrs[name]}"` : "",
          )
          .join("")
      : "";
  reserveMarkup(tag.length * 2 + spans.length + 5);
  return `<${tag}${spans}>${children}</${tag}>`;
}
async function odfHtml(
  node: XmlNode,
  archive: JSZip,
  imageAlt = "",
  inRepeatedRow = false,
): Promise<string> {
  if (node.name === "#text") return pipe(text(node), escape, boundedMarkup);
  if (node.name === "text:s" || node.name === "text:tab")
    return boundedMarkup(
      `<span data-odf-whitespace>${node.name === "text:tab" ? "&#9;" : " ".repeat(repeat(node.attrs["text:c"], 100))}</span>`,
    );
  if (node.name === "text:line-break") return boundedMarkup("<br>");
  if (node.name === "draw:image") {
    const src = await imageData(
      archive,
      archivePath("content.xml", node.attrs["xlink:href"] ?? ""),
    );
    return src ? `<img src="${src}" alt="${boundedMarkup(escape(imageAlt))}">` : "";
  }
  if (
    [
      "office:annotation",
      "presentation:notes",
      "svg:title",
      "svg:desc",
      "text:tracked-changes",
      "office:scripts",
      "draw:object",
      "draw:object-ole",
      "text:table-of-content-source",
      "text:illustration-index-source",
      "text:table-index-source",
      "text:object-index-source",
      "text:user-index-source",
      "text:alphabetical-index-source",
      "text:bibliography-source",
      "table:covered-table-cell",
    ].includes(node.name)
  )
    return "";
  const childImageAlt =
    node.name === "draw:frame"
      ? ["svg:title", "svg:desc"]
          .map((name) => node.children.find((child) => child.name === name))
          .map((child) => (child ? text(child).trim() : ""))
          .filter(Boolean)
          .join(" ")
      : "";
  let children = "";
  const repeatedRow =
    node.name === "table:table-row"
      ? Number(node.attrs["table:number-rows-repeated"]) > 1
      : inRepeatedRow;
  for (const child of node.children)
    children += await odfHtml(child, archive, childImageAlt, repeatedRow);
  const tags: Record<string, string> = {
    "text:p": "p",
    "text:h": "h2",
    "text:span": "span",
    "text:list": "ul",
    "text:list-item": "li",
    "table:table": "table",
    "table:table-row": "tr",
    "table:table-cell": "td",
  };
  const tag = tags[node.name];
  if (!tag) return children;
  const count =
    tag === "tr"
      ? repeat(node.attrs["table:number-rows-repeated"], TABLE_PREVIEW_MAX_ROWS)
      : tag === "td"
        ? repeat(node.attrs["table:number-columns-repeated"], TABLE_PREVIEW_MAX_COLUMNS)
        : 1;
  let spans = "";
  // Spans on repeated cells or rows would multiply past the preview's table limits.
  if (tag === "td" && count === 1)
    for (const [name, attr, max] of [
      ["colspan", "table:number-columns-spanned", TABLE_PREVIEW_MAX_COLUMNS],
      ["rowspan", "table:number-rows-spanned", repeatedRow ? 1 : TABLE_PREVIEW_MAX_ROWS],
    ] as const) {
      const span = Number(node.attrs[attr]);
      if (max > 1 && Number.isSafeInteger(span) && span > 1)
        spans += ` ${name}="${Math.min(span, max)}"`;
    }
  const markup = `<${tag}${spans}>${children}</${tag}>`;
  reserveMarkup(count * markup.length - children.length);
  return markup.repeat(count);
}
function repeat(value: string | undefined, max: number) {
  const count = Number(value ?? 1);
  if (!Number.isSafeInteger(count) || count < 1)
    throw new PreviewError({ code: "repeated-content-invalid" });
  return Math.min(count, max);
}
export async function openDocument(
  archive: JSZip,
  kind: "odt" | "ods" | "odp",
): Promise<OfficeWorkerResult> {
  markupBytes = 0;
  const source = await archive.file("content.xml")?.async("string");
  if (!source) throw new PreviewError({ code: "odf-no-content" });
  const root = parseXml(source);
  if (kind === "ods") {
    const tables = find(root, "table:table");
    if (!tables.length || tables.length > 100) throw new PreviewError({ code: "ods-sheet-count" });
    let cellBytes = 0;
    return {
      type: "ods",
      sheets: tables.map((table) => {
        const rows: string[][] = [];
        let truncated = false;
        let pendingEmptyRows = 0;
        for (const row of find(table, "table:table-row")) {
          const cells: string[] = [];
          for (const cell of row.children.filter((child) =>
            ["table:table-cell", "table:covered-table-cell"].includes(child.name),
          )) {
            const value =
              cell.name === "table:covered-table-cell"
                ? ""
                : find(cell, "text:p", "office:annotation").map(text).join("\n") ||
                  cell.attrs["office:value"] ||
                  cell.attrs["office:date-value"] ||
                  cell.attrs["office:time-value"] ||
                  cell.attrs["office:boolean-value"] ||
                  cell.attrs["office:string-value"] ||
                  "";
            const count = repeat(
              cell.attrs["table:number-columns-repeated"],
              TABLE_PREVIEW_MAX_COLUMNS + 1,
            );
            if (value && cells.length + count > TABLE_PREVIEW_MAX_COLUMNS) truncated = true;
            for (let i = 0; i < count && cells.length < TABLE_PREVIEW_MAX_COLUMNS; i++) {
              if (value.length > 10_000) throw new PreviewError({ code: "ods-cell-too-large" });
              cells.push(value);
            }
          }
          while (cells.at(-1) === "") cells.pop();
          const count = repeat(row.attrs["table:number-rows-repeated"], TABLE_PREVIEW_MAX_ROWS + 1);
          if (!cells.length) {
            pendingEmptyRows = Math.min(TABLE_PREVIEW_MAX_ROWS + 1, pendingEmptyRows + count);
            continue;
          }
          while (pendingEmptyRows > 0 && rows.length < TABLE_PREVIEW_MAX_ROWS) {
            rows.push([]);
            pendingEmptyRows--;
          }
          pendingEmptyRows = 0;
          if (rows.length + count > TABLE_PREVIEW_MAX_ROWS) truncated = true;
          if (rows.length >= TABLE_PREVIEW_MAX_ROWS) break;
          for (let i = 0; i < count && rows.length < TABLE_PREVIEW_MAX_ROWS; i++) {
            cellBytes += cells.reduce((size, cell) => size + cell.length, 0);
            if (cellBytes > 8 * 1024 * 1024) throw new PreviewError({ code: "ods-too-much-text" });
            rows.push(cells);
          }
        }
        return {
          name: table.attrs["table:name"] || undefined,
          rows,
          rowCount: rows.length,
          columns: rows.length && rows.reduce((columns, row) => Math.max(columns, row.length), 1),
          truncated,
        };
      }),
    };
  }
  const pages = kind === "odp" ? find(root, "draw:page") : find(root, "office:text");
  if (!pages.length || pages.length > 500) throw new PreviewError({ code: "odf-page-count" });
  const rendered = [];
  for (const page of pages) {
    rendered.push({
      title: page.attrs["draw:name"] || undefined,
      html: await odfHtml(page, archive),
    });
  }
  return { type: "document", navigation: kind === "odp" ? "slide" : "page", pages: rendered };
}
export async function openEpub(archive: JSZip): Promise<OfficeWorkerResult> {
  markupBytes = 0;
  const container = parseXml((await archive.file("META-INF/container.xml")?.async("string")) ?? "");
  const fullPath = find(container, "rootfile")[0]?.attrs["full-path"] ?? "";
  const rootfile = [archivePath("", fullPath), fullPath].find((path) => path && archive.file(path));
  if (!rootfile) throw new PreviewError({ code: "epub-no-package" });
  const packageRoot = parseXml(await archive.file(rootfile)!.async("string"));
  const manifest = new Map(find(packageRoot, "item").map((item) => [item.attrs.id, item]));
  const spine = find(packageRoot, "itemref");
  if (!spine.length || spine.length > 500) throw new PreviewError({ code: "epub-chapter-count" });
  const pages = [];
  for (const itemref of spine) {
    const item = manifest.get(itemref.attrs.idref);
    if (!item || item.attrs["media-type"] !== "application/xhtml+xml") continue;
    const path = archivePath(rootfile, item.attrs.href ?? "");
    const entry = path ? archive.file(path) : null;
    if (!entry || !path) continue;
    const chapter = parseXml(await entry.async("string"));
    const title = text(find(chapter, "title")[0] ?? find(chapter, "h1")[0] ?? chapter).trim();
    const last = title.charCodeAt(119);
    pages.push({
      title: title.slice(0, last >= 0xd800 && last <= 0xdbff ? 119 : 120) || undefined,
      html: await epubHtml(chapter, archive, path),
    });
  }
  if (!pages.length) throw new PreviewError({ code: "epub-no-chapters" });
  return { type: "document", navigation: "chapter", pages };
}
