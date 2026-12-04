export type OfficeFormat = "odt" | "ods" | "odp" | "epub";

export type OfficeWorkerResult =
  | {
      readonly type: "document";
      readonly navigation: "page" | "slide" | "chapter";
      readonly pages: { title: string | undefined; html: string }[];
    }
  | {
      readonly type: "ods";
      readonly sheets: {
        name: string | undefined;
        rows: string[][];
        truncated: boolean;
        rowCount: number;
        columns: number;
      }[];
    };

export type Preview = { name: string; size: number; format: OfficeFormat; result: OfficeWorkerResult | { type: "error"; message: string } };

const messages = {
  "archive-path-too-long": "An archive path is too long to preview.",
  "archive-too-many-entries": "This archive contains more than 2,048 entries.",
  "epub-chapter-count": "This EPUB has no chapters or too many chapters to preview.",
  "epub-no-chapters": "This EPUB has no readable XHTML chapters.",
  "epub-no-package": "This EPUB has no readable package.",
  "file-too-large": "Preview limited to files under 50 MB.",
  "odf-no-content": "This OpenDocument file has no readable content.",
  "odf-page-count": "This document has no pages or too many pages to preview.",
  "ods-cell-too-large": "A spreadsheet cell is too large to preview.",
  "ods-sheet-count": "This workbook has no sheets or too many sheets to preview.",
  "ods-too-much-text": "This spreadsheet has too much text to preview.",
  "office-invalid": "This file is damaged, encrypted, or not a valid Office document.",
  "office-too-large-expanded": "The expanded document is too large to preview safely.",
  "office-too-many-entries": "This file contains too many archive entries to preview.",
  "rendered-too-large": "The rendered document is too large to preview.",
  "repeated-content-invalid": "This document contains invalid repeated content.",
  "xml-invalid": "This document contains invalid or unsupported XML.",
  "xml-too-deep": "This document is nested too deeply to preview.",
  "xml-too-much-content": "This document has too much content to preview.",
  "zip-directory-damaged": "This ZIP directory is damaged.",
  "zip-unreadable": "This is not a readable ZIP archive.",
  "zip64-damaged": "This ZIP64 directory is too large or damaged.",
  "zip64-unsupported": "Unsupported ZIP64 directory."
} as const;

export class PreviewError extends Error {
  constructor({ code }: { code: keyof typeof messages }) {
    super(messages[code]);
  }
}
