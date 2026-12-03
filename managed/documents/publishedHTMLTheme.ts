// Default visual-reply tokens and head insertion from T3 v0.1.13 (LICENSE.t3).
// The receiving viewer owns navigation and the document never receives its credentials.
const theme = `<style id="skid-output-theme">
:root {
  color-scheme: light dark;
  --background: light-dark(#fcfcfc, #0a0a0a);
  --foreground: light-dark(#27272a, #f5f5f5);
  --muted: light-dark(#fafafa, #111111);
  --muted-foreground: light-dark(#71717b, #818181);
  --card: light-dark(#ffffff, #111111);
  --card-foreground: light-dark(#27272a, #f5f5f5);
  --popover: light-dark(#ffffff, #111111);
  --popover-foreground: light-dark(#27272a, #f5f5f5);
  --secondary: light-dark(#fafafa, #111111);
  --secondary-foreground: light-dark(#27272a, #f5f5f5);
  --border: light-dark(#e4e4e7, #191919);
  --input: light-dark(#d4d4d8, #1e1e1e);
  --ring: light-dark(#1b4ed8, #346bf1);
  --primary: light-dark(#1b4ed8, #346bf1);
  --primary-foreground: light-dark(#ffffff, #ffffff);
  --accent: light-dark(#1b4ed8, #346bf1);
  --accent-foreground: light-dark(#ffffff, #ffffff);
  --accent-surface: light-dark(#f4f4f5, #141414);
  --accent-surface-foreground: light-dark(#18181b, #f5f5f5);
  --destructive: light-dark(#fb2c36, #fb414a);
  --destructive-foreground: light-dark(#c10007, #ff6467);
  --destructive-surface: light-dark(#fcebec, #301214);
  --warning: light-dark(#fe9a00, #fe9a00);
  --warning-foreground: light-dark(#bb4d00, #ffb900);
  --warning-surface: light-dark(#fcf4e8, #312108);
  --code-background: light-dark(#ffffff, #111111);
  --code-foreground: light-dark(#27272a, #f5f5f5);
  --chart-1: light-dark(#1b4ed8, #346bf1);
  --success: light-dark(#10b981, #10b981);
  --success-foreground: light-dark(#047857, #34d399);
  --info: light-dark(#3b82f6, #3b82f6);
  --info-foreground: light-dark(#1d4ed8, #60a5fa);
  --chart-2: light-dark(#0d9488, #2dd4bf);
  --chart-3: light-dark(#d97706, #fbbf24);
  --chart-4: light-dark(#9333ea, #c084fc);
  --chart-5: light-dark(#e11d48, #fb7185);
  --chart-6: light-dark(#65a30d, #a3e635);
  --radius: .625rem;
  --font-sans: -apple-system, BlinkMacSystemFont, "Segoe UI", system-ui, sans-serif;
  --font-mono: "SF Mono", SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace;
}
html {box-sizing:border-box;padding:8px;background:var(--background);color:var(--foreground);font:14px/1.5 var(--font-sans);-webkit-text-size-adjust:100%}
body {margin:0}
code,kbd,pre,samp {font-family:var(--font-mono)}
:where(:focus-visible) {outline:2px solid var(--ring);outline-offset:-2px}
</style>`;

function bootstrapMarkup(markup: string): string {
  return [
    /<meta\s[^<>]*charset/i.test(markup.slice(0, 4096)) ? "" : '<meta charset="utf-8">',
    /<meta\s(?:[^"'<>]|"[^"]*"|'[^']*')*name\s*=\s*["']?viewport/i.test(markup)
      ? ""
      : '<meta name="viewport" content="width=device-width, initial-scale=1">',
    theme,
  ].join("");
}

// Blank inert content without shifting offsets so it cannot receive the bootstrap.
const blankNonMarkup = (html: string) => {
  const scan = html.replace(
    /<!--[\s\S]*?(?:-->|$)|<(script|style|textarea|title|xmp|iframe|noembed|noframes|noscript)\b[\s\S]*?(?:<\/\1\s*>|$)|<plaintext\b[\s\S]*$/gi,
    (match) => " ".repeat(match.length),
  );
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  let at = 0;
  for (const match of scan.matchAll(/<(\/?)template(?:\s(?:[^"'<>]|"[^"]*"|'[^']*')*)?\/?>/gi)) {
    if (!match[1]) {
      if (depth++ === 0) start = match.index;
    } else if (depth > 0 && --depth === 0) {
      const end = match.index + match[0].length;
      parts.push(scan.slice(at, start), " ".repeat(end - start));
      at = end;
    }
  }
  if (depth > 0) {
    parts.push(scan.slice(at, start), " ".repeat(scan.length - start));
    at = scan.length;
  }
  parts.push(scan.slice(at));
  return parts.join("");
};

export function injectHtmlRenderBootstrap(html: string): string {
  const scan = blankNonMarkup(html);
  const markup = bootstrapMarkup(scan);
  const headOpen = /<head(?:\s(?:[^"'<>]|"[^"]*"|'[^']*')*)?>/i.exec(scan);
  if (headOpen) {
    const at = headOpen.index + headOpen[0].length;
    return html.slice(0, at) + markup + html.slice(at);
  }
  const htmlOpen = /<html(?:\s(?:[^"'<>]|"[^"]*"|'[^']*')*)?>/i.exec(scan);
  if (htmlOpen) {
    const at = htmlOpen.index + htmlOpen[0].length;
    return `${html.slice(0, at)}<head>${markup}</head>${html.slice(at)}`;
  }
  const doctype = /^\s*<!doctype[^>]*>/i.exec(html);
  if (doctype) {
    const at = doctype[0].length;
    return `${html.slice(0, at)}<head>${markup}</head>${html.slice(at)}`;
  }
  return `<!doctype html><head>${markup}</head>${html}`;
}
