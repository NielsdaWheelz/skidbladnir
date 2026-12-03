import { extractDocumentText } from "./documentTextWorker.ts";

const [, , path, extension] = process.argv;
extractDocumentText(path, extension).then(
  text => process.stdout.write(text),
  () => { process.exitCode = 2; },
);
