import * as NodeServices from "@effect/platform-node/NodeServices";
import * as Effect from "effect/Effect";
import { readFileSync } from "node:fs";
import { captureHtmlScreenshot, measureHtmlHeights, type HtmlRenderBrowserError } from "./headlessChrome.ts";
import themes from "./themes.json" with { type: "json" };

// Pinned t3 loads a fresh document per width. Its bootstrap consumes the theme fragment.
const widths = [320, 375, 430, 520, 640, 728, 860, 1000, 1144];
const [, , operation, executable] = process.argv;
if (!executable || !["preview", "measure"].includes(operation ?? "")) {
  throw new Error("expected preview or measure and a verified browser executable");
}
const { html, width = 728, appearance = "dark" } = JSON.parse(readFileSync(0, "utf8"));
if (typeof html !== "string" || !Number.isInteger(width) || width < 240 || width > 1600 ||
    (appearance !== "dark" && appearance !== "light")) {
  throw new Error("invalid browser preview input");
}
const theme = appearance === "light" ? themes.light : themes.dark;
const urlFragment = "#t3-theme=" + encodeURIComponent(JSON.stringify(theme));
const page = { executable, html, urlFragment };
const render = Effect.gen(function* () {
  if (operation === "preview") {
    const result = yield* captureHtmlScreenshot({ ...page, width, appearance });
    return { ...result, width };
  }
  return yield* measureHtmlHeights({ ...page, widths }).pipe(Effect.timeout("6 seconds"));
});

function describe(error: HtmlRenderBrowserError) {
  const diagnostic = error.output?.trim();
  if (diagnostic?.includes("Running as root without --no-sandbox")) {
    return "Chrome's sandbox requires a non-root host user.";
  }
  if (diagnostic?.includes("No usable sandbox")) {
    return "Chrome could not start its sandbox. Check this Linux host's user namespace and AppArmor policy.";
  }
  return [error.message, diagnostic ?? error.cause?.toString()].filter(Boolean).join(" ");
}

const stop = new AbortController();
process.on("SIGTERM", () => stop.abort());
process.on("SIGINT", () => stop.abort());
try {
  const result = await Effect.runPromise(
    render.pipe(
      Effect.catchTag("HtmlRenderBrowserError", error => Effect.fail(new Error(describe(error)))),
      Effect.provide(NodeServices.layer),
    ),
    { signal: stop.signal },
  );
  process.stdout.write(JSON.stringify(result));
} catch (error) {
  console.error(error instanceof Error ? error.message : String(error));
  process.exitCode = 1;
}
