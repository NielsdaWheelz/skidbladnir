import DOMPurify from "dompurify";
import paperLayout from "./paper.html";
import type { Preview } from "./preview.ts";

const preview: Preview = JSON.parse(document.getElementById("preview-data")!.textContent!);
document.title = preview.name;
const get = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;
const select = get<HTMLSelectElement>("sections");
const previous = get<HTMLButtonElement>("previous");
const next = get<HTMLButtonElement>("next");
const smaller = get<HTMLButtonElement>("smaller");
const larger = get<HTMLButtonElement>("larger");
const reset = get<HTMLButtonElement>("reset");
const paper = get<HTMLIFrameElement>("paper");
const grid = get("grid");
const details = get("details");
const notice = get("notice");

function sanitizeDocumentHtml(source: string): string {
  const fragment = DOMPurify.sanitize(source, {
    RETURN_DOM_FRAGMENT: true,
    ALLOWED_TAGS: [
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
      "img",
    ],
    ALLOWED_ATTR: ["src", "alt", "colspan", "rowspan", "data-odf-whitespace"],
  });
  for (const image of fragment.querySelectorAll("img")) {
    if (
      !/^data:image\/(png|jpeg|gif|webp);base64,[a-z\d+/]*={0,2}$/i.test(
        image.getAttribute("src") ?? "",
      )
    )
      image.remove();
  }
  const container = document.createElement("div");
  container.append(fragment);
  return container.innerHTML;
}

function columnName(index: number): string {
  let name = "";
  for (let n = index + 1; n > 0; n = Math.floor((n - 1) / 26)) {
    name = String.fromCharCode(65 + ((n - 1) % 26)) + name;
  }
  return name;
}

function open(result: Exclude<Preview["result"], { type: "error" }>) {
  const sheet = result.type === "ods";
  const unit = sheet ? "sheet" : result.navigation;
  const label = unit[0]!.toUpperCase() + unit.slice(1);
  const count = sheet ? result.sheets.length : result.pages.length;
  const size = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 }).format(preview.size / 1024) + " KiB";
  let current = 0;
  let zoom = 1;
  const sectionName = (i: number) => (result.type === "ods" ? result.sheets[i]!.name : result.pages[i]!.title) || label + " " + (i + 1);
  const hasPicker = unit === "sheet" || unit === "chapter";
  if (hasPicker && count > 1) {
    select.hidden = false;
    select.setAttribute("aria-label", label);
    for (let i = 0; i < count; i++) select.add(new Option(sectionName(i), String(i)));
  }
  get("nav").hidden = count < 2;
  get("position").hidden = hasPicker;
  previous.textContent = "Previous " + unit;
  next.textContent = "Next " + unit;
  get("info").hidden = false;
  get("zoom").hidden = sheet;

  function show() {
    const ordinal = label + " " + (current + 1) + " of " + count;
    previous.disabled = current === 0;
    next.disabled = current + 1 === count;
    get("position").textContent = ordinal;
    select.value = String(current);
    notice.hidden = false;
    if (result.type === "ods") {
      const data = result.sheets[current]!;
      const name = sectionName(current);
      details.textContent = [ordinal, data.rowCount + (data.rowCount === 1 ? " row" : " rows"), data.columns + (data.columns === 1 ? " column" : " columns"), size].join(" · ");
      notice.textContent = "Cell values only. Charts, images, and formatting are not shown." +
        (data.truncated ? " Limited to 500 rows and 50 columns." : "");
      grid.hidden = false;
      grid.setAttribute("aria-label", name);
      grid.replaceChildren();
      if (!data.rowCount) {
        grid.textContent = "This sheet is empty.";
        return;
      }
      const table = document.createElement("table");
      table.setAttribute("aria-label", name);
      const header = table.createTHead().insertRow();
      const rowNumber = document.createElement("th");
      rowNumber.setAttribute("aria-label", "Row");
      header.append(rowNumber);
      for (let i = 0; i < data.columns; i++) {
        const cell = document.createElement("th");
        cell.scope = "col";
        cell.textContent = columnName(i);
        header.append(cell);
      }
      const body = table.createTBody();
      data.rows.forEach((values, i) => {
        const row = body.insertRow();
        const number = document.createElement("th");
        number.scope = "row";
        number.textContent = String(i + 1);
        row.append(number);
        for (let col = 0; col < data.columns; col++) row.insertCell().textContent = values[col] ?? "";
      });
      grid.append(table);
      grid.scrollTo(0, 0);
      return;
    }
    const page = result.pages[current]!;
    const extent = unit === "chapter" ? ordinal : count + " " + unit + (count === 1 ? "" : "s");
    details.textContent = [extent, size].join(" · ");
    notice.hidden = preview.format === "epub";
    notice.textContent = "Text and images. Layout and embedded objects may differ from the original.";
    paper.hidden = false;
    paper.title = preview.name + ": " + sectionName(current);
    const html = sanitizeDocumentHtml(page.html);
    paper.srcdoc = paperLayout
      .replace("PAGE_FONT", String(15 * zoom))
      .replace("PAGE_WIDTH", String(860 * zoom))
      .replace("<!--CONTENT-->", () => html);
    get("percent").textContent = Math.round(zoom * 100) + "%";
    smaller.disabled = zoom <= .5;
    larger.disabled = zoom >= 2;
    reset.disabled = zoom === 1;
  }
  previous.onclick = () => { if (current > 0) { current--; show(); } };
  next.onclick = () => { if (current + 1 < count) { current++; show(); } };
  select.onchange = () => { current = select.selectedIndex; show(); };
  smaller.onclick = () => { zoom = Math.max(.5, zoom - .25); show(); };
  larger.onclick = () => { zoom = Math.min(2, zoom + .25); show(); };
  reset.onclick = () => { zoom = 1; show(); };
  show();
}

if (preview.result.type === "error") {
  const error = get("error");
  error.textContent = preview.result.message;
  error.hidden = false;
} else {
  open(preview.result);
}
