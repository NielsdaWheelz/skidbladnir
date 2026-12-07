import { createHash } from "node:crypto";

export function questionTarget(run: string, token: string): string {
  const occurrence = createHash("sha256").update(token).digest("hex");
  return `${run}/question/${occurrence}`;
}

export function answerSignal(action: string, target: string): string {
  return `skid-answer/${action}/${target}`;
}
