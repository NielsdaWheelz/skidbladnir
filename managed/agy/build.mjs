// Build the release's standalone ACP bridge from the pinned T3 checkout.
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
const [source, upstream, modules, output] = process.argv.slice(2).map((p) => path.resolve(p));
const { build } = await import(pathToFileURL(path.join(modules, "esbuild/lib/main.js")).href);
const workspaces = new Map();
for (const name of fs.readdirSync(path.join(upstream, "packages"))) {
  const dir = path.join(upstream, "packages", name);
  const manifest = path.join(dir, "package.json");
  if (!fs.existsSync(manifest)) continue;
  const pkg = JSON.parse(fs.readFileSync(manifest, "utf8"));
  workspaces.set(pkg.name, { dir, exports: pkg.exports });
}
const t3 = {
  name: "pinned-t3",
  setup(context) {
    context.onResolve({ filter: /^t3-antigravity\// }, ({ path: specifier }) => ({
      path: path.join(upstream, "apps/server/src", specifier.slice("t3-antigravity/".length)),
    }));
    context.onResolve({ filter: /^(@t3tools\/|effect-acp\/)/ }, ({ path: specifier }) => {
      const name = specifier.startsWith("@")
        ? specifier.split("/").slice(0, 2).join("/")
        : "effect-acp";
      const workspace = workspaces.get(name);
      const target = workspace.exports["." + specifier.slice(name.length)];
      return {
        path: path.resolve(workspace.dir, typeof target === "string" ? target : target.import),
      };
    });
  },
};
const result = await build({
  entryPoints: [path.join(source, "session.mjs")],
  nodePaths: [modules],
  plugins: [t3],
  tsconfigRaw: { compilerOptions: { target: "esnext" } },
  bundle: true,
  platform: "node",
  target: "node26",
  format: "esm",
  outfile: output,
  metafile: true,
  banner: {
    js: 'import { createRequire as __skidRequire } from "node:module"; const require = __skidRequire(import.meta.url);',
  },
});
fs.writeFileSync(path.join(process.cwd(), "agy-inputs.json"), JSON.stringify(result.metafile));
